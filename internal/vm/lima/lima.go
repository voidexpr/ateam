// Package lima is the Lima driver of ateam's VMs (vm.Driver): the VMs
// are made, started and stopped by the limactl command line, and their
// network is held as vm.Driver's documentation says, by a sandbox around
// Lima's host process on macOS (confine.go) and by QEMU's own user
// network on Linux (qemu.go).
package lima

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/ateam/internal/vm"
)

// Driver drives the VMs through the limactl command line, in a Lima home
// of ateam's own: apart from the user's Lima and Colima VMs, whose config
// would otherwise be merged into ours.
type Driver struct {
	// Home is the Lima home (LIMA_HOME).
	Home string
	// Self is the ateam executable: on Linux QEMU is started through it.
	Self string
	// GOOS is the system; "" for this one.
	GOOS string
	// Out gets what limactl prints while it works (a start takes seconds
	// and says what it waits for); nil discards it.
	Out io.Writer

	// run runs limactl: tests replace it.
	run func(ctx context.Context, home string, c limaCall) ([]byte, error)
	// processArgs is the command line of a process: tests replace it.
	processArgs func(pid int) ([]string, error)
}

var _ vm.Driver = (*Driver)(nil)

// Name is "lima".
func (l *Driver) Name() string { return "lima" }

func (l *Driver) goos() string {
	if l.GOOS != "" {
		return l.GOOS
	}
	return runtime.GOOS
}

// limaCall is one run of limactl.
type limaCall struct {
	args []string
	// out gets its progress lines; nil discards them.
	out io.Writer
	// wrap is a command to run limactl under (a sandbox's), limactl's
	// path and arguments appended; nil for limactl itself.
	wrap []string
	// env is added to its environment, NAME=VALUE.
	env []string
	// stdin is its input; nil for none.
	stdin io.Reader
}

// socketPathMax is what a Unix socket path holds on macOS, the shorter of
// the two systems. Lima keeps its sockets in an instance's folder.
const socketPathMax = 104

// longestSocket is the longest socket name Lima makes in an instance's
// folder: its ssh control socket, with a random suffix.
const longestSocket = "ssh.sock.1234567890123456"

// MinLimaVersion is the oldest limactl the VMs are driven with.
const MinLimaVersion = "2.2"

func (l *Driver) exec(ctx context.Context, out io.Writer, args ...string) ([]byte, error) {
	return l.call(ctx, limaCall{args: args, out: out})
}

func (l *Driver) call(ctx context.Context, c limaCall) ([]byte, error) {
	if l.run != nil {
		return l.run(ctx, l.Home, c)
	}
	return runLimactl(ctx, l.Home, c)
}

// limactlPath finds limactl.
func limactlPath() (string, error) {
	path, err := exec.LookPath("limactl")
	if err != nil {
		return "", errors.New("limactl is not installed: the VMs of ateam run on Lima (https://lima-vm.io, `brew install lima`)")
	}
	return path, nil
}

// runLimactl runs limactl with home as its Lima home and returns what it
// wrote to its output. What it writes to its error output (its progress)
// goes to out, and to the error when it fails.
func runLimactl(ctx context.Context, home string, c limaCall) ([]byte, error) {
	args, out := c.args, c.out
	path, err := limactlPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	argv := append(slices.Clone(c.wrap), path)
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], args...)...)
	cmd.Env = append(append(os.Environ(), "LIMA_HOME="+home), c.env...)
	cmd.Stdin = c.stdin
	// limactl writes a REJECTED file into its working folder for a config
	// it refuses: not into whatever folder ateam was started in.
	cmd.Dir = home
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if out != nil {
		cmd.Stderr = io.MultiWriter(&stderr, out)
	}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if lines := strings.Split(msg, "\n"); len(lines) > 6 {
			msg = strings.Join(lines[len(lines)-6:], "\n")
		}
		return stdout.Bytes(), fmt.Errorf("limactl %s: %w\n%s", strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

// Check says what keeps the VMs from working on this machine: no limactl,
// one too old, or a Lima home too deep for the sockets Lima puts in a
// VM's folder (name is the longest VM name to fit, "" for none yet).
func (l *Driver) Check(ctx context.Context, name string) error {
	if got := len(filepath.Join(l.dir(name), longestSocket)); got >= socketPathMax {
		return fmt.Errorf("the Lima home %s is too deep for a VM named %q: its sockets would have paths of %d bytes, and a socket path holds %d", l.Home, name, got, socketPathMax-1)
	}
	out, err := l.exec(ctx, nil, "--version")
	if err != nil {
		return err
	}
	// "limactl version 2.2.1"
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return fmt.Errorf("limactl --version printed nothing")
	}
	version := fields[len(fields)-1]
	if !versionAtLeast(version, MinLimaVersion) {
		return fmt.Errorf("limactl %s is too old: ateam drives Lima %s or newer", version, MinLimaVersion)
	}
	return nil
}

// versionAtLeast compares dotted versions by their numbers; a part that is
// not a number counts as 0.
func versionAtLeast(got, want string) bool {
	g, w := strings.Split(got, "."), strings.Split(want, ".")
	for i := range w {
		var a, b int
		if i < len(g) {
			a, _ = strconv.Atoi(strings.TrimLeft(g[i], "v"))
		}
		b, _ = strconv.Atoi(w[i])
		if a != b {
			return a > b
		}
	}
	return true
}

// List returns the VMs of the Lima home, by name.
func (l *Driver) List(ctx context.Context) ([]vm.Instance, error) {
	out, err := l.exec(ctx, nil, "list", "--json")
	if err != nil {
		return nil, err
	}
	var list []vm.Instance
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 4<<20) // a line holds the VM's whole config
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var inst vm.Instance
		if err := json.Unmarshal(line, &inst); err != nil {
			return nil, fmt.Errorf("limactl list: %w", err)
		}
		list = append(list, inst)
	}
	return list, sc.Err()
}

// mountArgs are the limactl arguments that give a VM mounts and no other
// folder: Lima's templates mount the home otherwise.
func mountArgs(mounts []vm.Mount) []string {
	if len(mounts) == 0 {
		return []string{"--mount-none"}
	}
	var args []string
	for _, m := range mounts {
		args = append(args, "--mount-only", m.String())
	}
	return args
}

// freePort returns a TCP port of the loopback that is free now.
func freePort() (int, error) {
	addr, err := vm.FreeLoopbackPort()
	if err != nil {
		return 0, err
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(port)
}

// Clone makes the VM `to` as a copy of the stopped VM `from`, seeing the
// folders of mounts and no other, with a fixed ssh port on this machine:
// by itself Lima takes another port at each start, and what confines the
// VM names the port.
func (l *Driver) Clone(ctx context.Context, from, to string, mounts []vm.Mount) error {
	sshPort, err := freePort()
	if err != nil {
		return err
	}
	args := append([]string{"clone", "--tty=false", from, to}, mountArgs(mounts)...)
	if _, err := l.exec(ctx, l.Out, args...); err != nil {
		return err
	}
	// Lima (2.2.1, 2.3.1) leaves a clone's socket folder with no
	// permission at all, and its Docker socket forward then fails.
	if err := os.Chmod(filepath.Join(l.dir(to), "sock"), 0o750); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return l.edit(ctx, to, fmt.Sprintf(".ssh.localPort = %d", sshPort))
}

// dockerSocketForward is the Lima port-forward rule that puts a VM's
// Docker socket where DockerSocket says. A VM with no Docker has no such
// socket, and the rule forwards nothing.
const dockerSocketForward = `{"guestSocket":"/var/run/docker.sock","hostSocket":"{{.Dir}}/sock/docker.sock"}`

// CreateBase makes the stopped VM name from a Lima template, given as
// text: with no folder of this machine whatever the template mounts, no
// container engine of Lima's own (its archive would be fetched at the
// first start, by a host process that is confined then), a fixed ssh port
// and the Docker socket's forward where DockerSocket says.
func (l *Driver) CreateBase(ctx context.Context, name string, def vm.BaseDefinition) error {
	sshPort, err := freePort()
	if err != nil {
		return err
	}
	// limactl reads a template from a file: one of ateam's own, for the
	// time of the call.
	if err := os.MkdirAll(l.Home, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(l.Home, ".template-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(def.Template)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if _, err := l.exec(ctx, l.Out, "create", "--name="+name, "--tty=false", "--mount-none", "--containerd=none", file.Name()); err != nil {
		return err
	}
	return l.edit(ctx, name, fmt.Sprintf(".ssh.localPort = %d", sshPort),
		`.portForwards = ([(.portForwards // [])[] | select(.guestSocket != "/var/run/docker.sock")] + [`+dockerSocketForward+`])`)
}

// startUnder starts a stopped VM with limactl run under wrap, a sandbox's
// command: Lima's host process for the VM, which limactl starts and
// leaves running, is then inside that sandbox too. env is added to the
// environment of both.
func (l *Driver) startUnder(ctx context.Context, name string, wrap, env []string, timeout string) error {
	_, err := l.call(ctx, limaCall{args: []string{"start", "--tty=false", "--timeout", timeout, name}, out: l.Out, wrap: wrap, env: env})
	if err != nil {
		return fmt.Errorf("%w%s", err, l.bigLog(name))
	}
	return nil
}

// bigLogBytes is past what the log of Lima's host process holds after a
// start, even a failed one: some hundred kilobytes.
const bigLogBytes = 64 << 20

// bigLog is what a failed start adds when the log of Lima's host process
// is far larger than a start writes: that process was writing in a loop
// (637 GB in a night, 2026-12-22), and its log is still on the disk.
func (l *Driver) bigLog(name string) string {
	log := filepath.Join(l.dir(name), "ha.stderr.log")
	info, err := os.Stat(log)
	if err != nil || info.Size() < bigLogBytes {
		return ""
	}
	return fmt.Sprintf("\nThe log of Lima's host process is %d MiB (%s): it was writing in a loop. Remove the file once the VM is stopped", info.Size()>>20, log)
}

// How long limactl waits for a VM to be ready: a start, and the start an
// image is built by, during which the template's scripts install what
// they install.
const (
	startTimeout = "5m"
	buildTimeout = "30m"
)

// edit changes the config of a stopped VM, by yq expressions.
func (l *Driver) edit(ctx context.Context, name string, exprs ...string) error {
	args := []string{"edit", "--tty=false"}
	for _, e := range exprs {
		args = append(args, "--set", e)
	}
	_, err := l.exec(ctx, l.Out, append(args, name)...)
	return err
}

// SetMounts replaces the mounts of a stopped VM.
func (l *Driver) SetMounts(ctx context.Context, name string, mounts []vm.Mount) error {
	args := append([]string{"edit", "--tty=false"}, mountArgs(mounts)...)
	_, err := l.exec(ctx, l.Out, append(args, name)...)
	return err
}

// replaceInConfig replaces, in the config file of a stopped VM, each old
// by the new that follows it; the file must hold every old. For values
// that must not be written on a command line.
func (l *Driver) replaceInConfig(name string, oldNew ...string) error {
	path := filepath.Join(l.dir(name), "lima.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for i := 0; i < len(oldNew); i += 2 {
		if !bytes.Contains(data, []byte(oldNew[i])) {
			return fmt.Errorf("%s does not hold what limactl was told to write in it", path)
		}
		data = bytes.ReplaceAll(data, []byte(oldNew[i]), []byte(oldNew[i+1]))
	}
	tmp := path + ".ateam"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Exec runs a command in a running VM, as its user, with stdin as its
// input, and returns its output; what it writes to its error output goes
// to Out. A command that fails is an error.
func (l *Driver) Exec(ctx context.Context, name string, stdin io.Reader, command ...string) ([]byte, error) {
	return l.call(ctx, limaCall{args: shellArgs(name, command), stdin: stdin, out: l.Out})
}

// Command is limactl's shell in a VM that runs, never one it would start:
// a VM is started by ateam, which holds its network. Lima runs the
// command in the folder limactl itself runs in when the VM has it, and in
// the user's home otherwise.
func (l *Driver) Command(name, dir string, argv ...string) (*exec.Cmd, error) {
	path, err := limactlPath()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, shellArgs(name, argv)...)
	cmd.Env = append(os.Environ(), "LIMA_HOME="+l.Home)
	cmd.Dir = dir
	return cmd, nil
}

// shellArgs are limactl's arguments to run argv in a VM.
func shellArgs(name string, argv []string) []string {
	return append([]string{"shell", "--start=false", name, "--"}, argv...)
}

// dir is the folder Lima keeps a VM in.
func (l *Driver) dir(name string) string { return filepath.Join(l.Home, name) }

// PIDFile names Lima's host process for a VM (its "hostagent"), which
// lives as long as the VM runs.
func (l *Driver) PIDFile(name string) string { return filepath.Join(l.dir(name), "ha.pid") }

// LookCommand gets a shell in a running VM.
func (l *Driver) LookCommand(name string) string {
	return "LIMA_HOME=" + l.Home + " limactl shell " + name
}

// Stop stops a running VM.
func (l *Driver) Stop(ctx context.Context, name string) error {
	_, err := l.exec(ctx, l.Out, "stop", name)
	if err == nil {
		return nil
	}
	// A VM whose start failed may not take an orderly stop, and its host
	// process then stays, whatever it is doing (a log of 600 GB in a
	// night, 2026-12-22): it is ended.
	if _, forced := l.exec(ctx, l.Out, "stop", "--force", name); forced != nil {
		return err
	}
	return nil
}

// Delete removes a VM and its disk, running or not.
func (l *Driver) Delete(ctx context.Context, name string) error {
	_, err := l.exec(ctx, l.Out, "delete", "--force", name)
	return err
}

// DockerSocket is where the Docker daemon of a VM is reached on this
// machine: Lima forwards the VM's /var/run/docker.sock there.
func (l *Driver) DockerSocket(name string) string {
	return filepath.Join(l.dir(name), "sock", "docker.sock")
}
