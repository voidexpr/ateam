package vm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Lima drives the VMs through the limactl command line, in a Lima home of
// ateam's own: apart from the user's Lima and Colima VMs, whose config
// would otherwise be merged into ours.
type Lima struct {
	// Home is the Lima home (LIMA_HOME).
	Home string
	// Out gets what limactl prints while it works (a start takes seconds
	// and says what it waits for); nil discards it.
	Out io.Writer
	// run runs limactl: tests replace it.
	run func(ctx context.Context, home string, c limaCall) ([]byte, error)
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

// Instance is a Lima VM as `limactl list` shows it.
type Instance struct {
	Name         string `json:"name"`
	Status       string `json:"status"` // Running, Stopped, Broken...
	Dir          string `json:"dir"`
	VMType       string `json:"vmType"`
	Arch         string `json:"arch"`
	CPUs         int    `json:"cpus"`
	Memory       int64  `json:"memory"` // bytes
	Disk         int64  `json:"disk"`   // bytes, the ceiling
	SSHLocalPort int    `json:"sshLocalPort"`
}

// Running reports whether the VM runs.
func (i Instance) Running() bool { return i.Status == "Running" }

// Mount is a folder of the host a VM sees, at the same path.
type Mount struct {
	Path     string // absolute
	Writable bool
}

// ParseMount reads "PATH" or "PATH:w". The path must be absolute: the
// caller resolves "./" and "~".
func ParseMount(s string) (Mount, error) {
	path, writable := strings.CutSuffix(s, ":w")
	if !filepath.IsAbs(path) || strings.ContainsAny(path, ",\n") {
		return Mount{}, fmt.Errorf("mount %q: want an absolute path, with :w for writable", s)
	}
	clean := filepath.Clean(path)
	if clean == "/" {
		return Mount{}, fmt.Errorf("mount %q: the whole disk is not mounted in a VM", s)
	}
	return Mount{Path: clean, Writable: writable}, nil
}

func (m Mount) flag() string {
	if m.Writable {
		return m.Path + ":w"
	}
	return m.Path
}

func (l *Lima) exec(ctx context.Context, out io.Writer, args ...string) ([]byte, error) {
	return l.call(ctx, limaCall{args: args, out: out})
}

func (l *Lima) call(ctx context.Context, c limaCall) ([]byte, error) {
	if l.run != nil {
		return l.run(ctx, l.Home, c)
	}
	return runLimactl(ctx, l.Home, c)
}

// runLimactl runs limactl with home as its Lima home and returns what it
// wrote to its output. What it writes to its error output (its progress)
// goes to out, and to the error when it fails.
func runLimactl(ctx context.Context, home string, c limaCall) ([]byte, error) {
	args, out := c.args, c.out
	path, err := exec.LookPath("limactl")
	if err != nil {
		return nil, errors.New("limactl is not installed: the VMs of ateam run on Lima (https://lima-vm.io, `brew install lima`)")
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
func (l *Lima) Check(ctx context.Context, name string) error {
	if got := len(filepath.Join(l.Home, name, longestSocket)); got >= socketPathMax {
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
func (l *Lima) List(ctx context.Context) ([]Instance, error) {
	out, err := l.exec(ctx, nil, "list", "--json")
	if err != nil {
		return nil, err
	}
	var list []Instance
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 4<<20) // a line holds the VM's whole config
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var inst Instance
		if err := json.Unmarshal(line, &inst); err != nil {
			return nil, fmt.Errorf("limactl list: %w", err)
		}
		list = append(list, inst)
	}
	return list, sc.Err()
}

// Find returns the VM of that name, and whether there is one.
func (l *Lima) Find(ctx context.Context, name string) (Instance, bool, error) {
	list, err := l.List(ctx)
	if err != nil {
		return Instance{}, false, err
	}
	for _, inst := range list {
		if inst.Name == name {
			return inst, true, nil
		}
	}
	return Instance{}, false, nil
}

// Clone makes the VM `to` as a copy of the stopped VM `from`, seeing the
// folders of mounts and no other, with sshPort as its fixed ssh port on
// this machine: by itself Lima takes another port at each start, and what
// confines the VM names the port.
func (l *Lima) Clone(ctx context.Context, from, to string, mounts []Mount, sshPort int) error {
	args := []string{"clone", "--tty=false", from, to}
	if len(mounts) == 0 {
		args = append(args, "--mount-none")
	}
	for _, m := range mounts {
		args = append(args, "--mount-only", m.flag())
	}
	if _, err := l.exec(ctx, l.Out, args...); err != nil {
		return err
	}
	// Lima (2.2.1, 2.3.1) leaves a clone's socket folder with no
	// permission at all, and its Docker socket forward then fails.
	if err := os.Chmod(filepath.Join(l.Home, to, "sock"), 0o750); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return l.Edit(ctx, to, fmt.Sprintf(".ssh.localPort = %d", sshPort))
}

// dockerSocketForward is the Lima port-forward rule that puts a VM's
// Docker socket where DockerSocket says. A VM with no Docker has no such
// socket, and the rule forwards nothing.
const dockerSocketForward = `{"guestSocket":"/var/run/docker.sock","hostSocket":"{{.Dir}}/sock/docker.sock"}`

// Create makes the stopped VM name from a Lima template, with the sizes
// of layer, no folder of this machine, no container engine of Lima's own
// (its archive would be fetched at the first start, by a host process
// that is confined then), a fixed ssh port and the Docker socket's
// forward.
func (l *Lima) Create(ctx context.Context, name string, layer ImageLayer, sshPort int) error {
	_, err := l.exec(ctx, l.Out, "create", "--name="+name, "--tty=false", "--mount-none", "--containerd=none",
		fmt.Sprintf("--cpus=%d", layer.CPUs), fmt.Sprintf("--memory=%d", layer.Memory), fmt.Sprintf("--disk=%d", layer.Disk),
		"template:"+layer.Template)
	if err != nil {
		return err
	}
	return l.Edit(ctx, name, fmt.Sprintf(".ssh.localPort = %d", sshPort), ".portForwards = ["+dockerSocketForward+"]")
}

// Start starts a stopped VM and returns once it is ready.
func (l *Lima) Start(ctx context.Context, name string) error {
	return l.startUnder(ctx, name, nil, nil)
}

// startUnder starts a stopped VM with limactl run under wrap, a sandbox's
// command: Lima's host process for the VM, which limactl starts and
// leaves running, is then inside that sandbox too. env is added to the
// environment of both.
func (l *Lima) startUnder(ctx context.Context, name string, wrap, env []string) error {
	_, err := l.call(ctx, limaCall{args: []string{"start", "--tty=false", "--timeout", "5m", name}, out: l.Out, wrap: wrap, env: env})
	return err
}

// Edit changes the config of a stopped VM, by yq expressions.
func (l *Lima) Edit(ctx context.Context, name string, exprs ...string) error {
	args := []string{"edit", "--tty=false"}
	for _, e := range exprs {
		args = append(args, "--set", e)
	}
	_, err := l.exec(ctx, l.Out, append(args, name)...)
	return err
}

// SetMounts replaces the mounts of a stopped VM.
func (l *Lima) SetMounts(ctx context.Context, name string, mounts []Mount) error {
	args := []string{"edit", "--tty=false"}
	if len(mounts) == 0 {
		args = append(args, "--mount-none")
	}
	for _, m := range mounts {
		args = append(args, "--mount-only", m.flag())
	}
	_, err := l.exec(ctx, l.Out, append(args, name)...)
	return err
}

// replaceInConfig replaces old by new in the config file of a stopped
// VM, which must hold it: for a value that must not be written on a
// command line.
func (l *Lima) replaceInConfig(name, old, new string) error {
	path := filepath.Join(l.Dir(name), "lima.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Contains(data, []byte(old)) {
		return fmt.Errorf("%s does not hold what limactl was told to write in it", path)
	}
	tmp := path + ".ateam"
	if err := os.WriteFile(tmp, bytes.ReplaceAll(data, []byte(old), []byte(new)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Shell runs a command in a running VM, as its user, with stdin as its
// input, and returns its output; what it writes to its error output goes
// to Out. A command that fails is an error.
func (l *Lima) Shell(ctx context.Context, name string, stdin io.Reader, command ...string) ([]byte, error) {
	args := append([]string{"shell", "--start=false", name, "--"}, command...)
	return l.call(ctx, limaCall{args: args, stdin: stdin, out: l.Out})
}

// Dir is the folder Lima keeps a VM in.
func (l *Lima) Dir(name string) string { return filepath.Join(l.Home, name) }

// Stop stops a running VM.
func (l *Lima) Stop(ctx context.Context, name string) error {
	_, err := l.exec(ctx, l.Out, "stop", name)
	return err
}

// Delete removes a VM and its disk, running or not.
func (l *Lima) Delete(ctx context.Context, name string) error {
	_, err := l.exec(ctx, l.Out, "delete", "--force", name)
	return err
}

// DockerSocket is where the Docker daemon of a VM is reached on this
// machine: Lima forwards the VM's /var/run/docker.sock there.
func (l *Lima) DockerSocket(name string) string {
	return filepath.Join(l.Home, name, "sock", "docker.sock")
}
