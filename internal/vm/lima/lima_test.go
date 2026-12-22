package lima

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/testenv"
	"github.com/ateam/internal/vm"
)

// fakeLima stands for limactl: it records the command lines and keeps the
// VMs it was asked to make, by name and status.
type fakeLima struct {
	calls  []string
	envs   [][]string
	stdins []string
	// shell answers `limactl shell`; nil: no output, no error.
	shell   func(args []string) ([]byte, error)
	vms     map[string]string
	version string
	// vmType is what the VMs run on; "" for vz.
	vmType string
	// onCreate is given the template file of a create.
	onCreate func(file string)
	// fails makes a call fail, by its command line as calls has it.
	fails func(line string) error
	t     *testing.T
}

func newFakeLima(t *testing.T, vms map[string]string) (*Driver, *fakeLima) {
	t.Helper()
	f := &fakeLima{vms: vms, version: "limactl version 2.2.1\n", t: t}
	return &Driver{Home: testenv.ShortTempDir(t, "atl"), Self: "/opt/ateam/ateam", GOOS: "darwin", run: f.run}, f
}

func (f *fakeLima) run(_ context.Context, home string, c limaCall) ([]byte, error) {
	args := c.args
	line := strings.Join(args, " ")
	if len(c.wrap) > 0 {
		line = "[" + strings.Join(c.wrap, " ") + "] " + line
	}
	f.calls = append(f.calls, line)
	f.envs = append(f.envs, c.env)
	if c.stdin != nil {
		b, _ := io.ReadAll(c.stdin)
		f.stdins = append(f.stdins, string(b))
	}
	if f.shell != nil && args[0] == "shell" {
		return f.shell(args)
	}
	if f.fails != nil {
		if err := f.fails(line); err != nil {
			return nil, err
		}
	}
	switch args[0] {
	case "--version":
		return []byte(f.version), nil
	case "list":
		var out strings.Builder
		for _, name := range slices.Sorted(maps.Keys(f.vms)) {
			vmType := f.vmType
			if vmType == "" {
				vmType = "vz"
			}
			fmt.Fprintf(&out, `{"name":%q,"status":%q,"dir":%q,"vmType":"`+vmType+`","arch":"x86_64","cpus":2,"memory":4294967296,"disk":21474836480,"sshLocalPort":60906,"config":{"images":[{"arch":"aarch64"}]}}`+"\n",
				name, f.vms[name], filepath.Join(home, name))
		}
		return []byte(out.String()), nil
	case "create":
		f.vms[strings.TrimPrefix(args[1], "--name=")] = "Stopped"
		if f.onCreate != nil {
			f.onCreate(args[len(args)-1])
		}
	case "edit":
		// The VM's config, as far as a test reads it: what was set.
		name := args[len(args)-1]
		_ = os.MkdirAll(filepath.Join(home, name), 0o755)
		file, err := os.OpenFile(filepath.Join(home, name, "lima.yaml"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			f.t.Fatal(err)
		}
		_, _ = file.WriteString(line + "\n")
		_ = file.Close()
	case "clone":
		to := args[3]
		f.vms[to] = "Stopped"
		// As Lima leaves it: no permission at all.
		if err := os.MkdirAll(filepath.Join(home, to), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(home, to, "sock"), 0); err != nil {
			f.t.Fatal(err)
		}
	case "start":
		name := args[len(args)-1]
		f.vms[name] = "Running"
		// Lima's host process for the VM, as its pid file names it.
		_ = os.MkdirAll(filepath.Join(home, name), 0o755)
		_ = os.WriteFile(filepath.Join(home, name, "ha.pid"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644)
	case "stop":
		f.vms[args[len(args)-1]] = "Stopped"
	case "delete":
		delete(f.vms, args[len(args)-1])
	}
	return nil, nil
}

func (f *fakeLima) called(prefix string) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) || strings.Contains(c, "] "+prefix) {
			out = append(out, c)
		}
	}
	return out
}

// instance is a VM as limactl lists it.
func instance(t *testing.T, lima *Driver, name string) vm.Instance {
	t.Helper()
	list, err := lima.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, inst := range list {
		if inst.Name == name {
			return inst
		}
	}
	t.Fatalf("no VM %s in %v", name, list)
	return vm.Instance{}
}

// A clone: its mounts and no other folder, its socket folder made usable
// and a fixed ssh port.
func TestClone(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	err := lima.Clone(t.Context(), "ref", "build", []vm.Mount{{Path: "/Users/x/tools"}, {Path: "/Users/x/proj", Writable: true}})
	if err != nil {
		t.Fatal(err)
	}
	clone := fake.called("clone")
	if len(clone) != 1 || clone[0] != "clone --tty=false ref build --mount-only /Users/x/tools --mount-only /Users/x/proj:w" {
		t.Errorf("clone: %v", clone)
	}
	if edit := fake.called("edit"); len(edit) != 1 || !strings.HasPrefix(edit[0], "edit --tty=false --set .ssh.localPort = ") || !strings.HasSuffix(edit[0], " build") {
		t.Errorf("edit: %v", edit)
	}
	if fi, err := os.Stat(filepath.Join(lima.Home, "build", "sock")); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("the clone's socket folder: %v, %v", fi, err)
	}
	if got, want := lima.DockerSocket("build"), filepath.Join(lima.Home, "build", "sock", "docker.sock"); got != want {
		t.Errorf("DockerSocket = %s", got)
	}
	if inst := instance(t, lima, "build"); inst.Status != "Stopped" || inst.SSHLocalPort != 60906 || inst.Dir != filepath.Join(lima.Home, "build") {
		t.Errorf("the clone, as listed: %+v", inst)
	}

	// A clone with no mount is told so: Lima's templates mount the home.
	fake.calls = nil
	if err := lima.Clone(t.Context(), "ref", "other", nil); err != nil {
		t.Fatal(err)
	}
	if clone := fake.called("clone"); len(clone) != 1 || clone[0] != "clone --tty=false ref other --mount-none" {
		t.Errorf("clone: %v", clone)
	}
}

// A base VM: from a template given as text, with no folder, no container
// engine of Lima's, a fixed ssh port and the Docker socket's forward.
func TestCreateBase(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{})
	const template = "base: [template:_images/ubuntu-lts]\ncpus: 2\n"
	fake.onCreate = func(file string) {
		if got, err := os.ReadFile(file); err != nil || string(got) != template || !strings.HasSuffix(file, ".yaml") {
			t.Errorf("the template limactl was given: %q, %v (%s)", got, err, file)
		}
	}
	if err := lima.CreateBase(t.Context(), "img-base", vm.BaseDefinition{Template: template}); err != nil {
		t.Fatal(err)
	}
	create := fake.called("create")
	if len(create) != 1 || !strings.HasPrefix(create[0], "create --name=img-base --tty=false --mount-none --containerd=none "+lima.Home+"/") {
		t.Errorf("create: %v", create)
	}
	if edit := fake.called("edit"); len(edit) != 1 || !strings.Contains(edit[0], ".ssh.localPort = ") ||
		!strings.Contains(edit[0], `select(.guestSocket != "/var/run/docker.sock")] + [{"guestSocket":"/var/run/docker.sock"`) {
		t.Errorf("edit: %v", edit)
	}
	// The template's file does not outlive the call.
	if left, _ := filepath.Glob(filepath.Join(lima.Home, ".template-*")); len(left) != 0 {
		t.Errorf("template files left: %v", left)
	}
}

func TestSetMounts(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"build": "Stopped"})
	if err := lima.SetMounts(t.Context(), "build", []vm.Mount{{Path: "/w/a", Writable: true}, {Path: "/w/tools"}}); err != nil {
		t.Fatal(err)
	}
	if err := lima.SetMounts(t.Context(), "build", nil); err != nil {
		t.Fatal(err)
	}
	if edit := fake.called("edit"); len(edit) != 2 || edit[0] != "edit --tty=false --mount-only /w/a:w --mount-only /w/tools build" || edit[1] != "edit --tty=false --mount-none build" {
		t.Errorf("edit: %v", edit)
	}
}

// An open start is limactl's own; stop and delete are too.
func TestStartOpenStopDelete(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"build": "Stopped"})
	facts, err := lima.Start(t.Context(), instance(t, lima, "build"), nil)
	if err != nil || facts.ProxyInVM != "" {
		t.Fatalf("%+v, %v", facts, err)
	}
	if start := fake.called("start"); len(start) != 1 || start[0] != "start --tty=false --timeout 5m build" || len(fake.called("edit")) != 0 {
		t.Errorf("calls: %v", fake.calls)
	}
	if !instance(t, lima, "build").Running() {
		t.Error("the VM does not run after its start")
	}
	if _, err := lima.Exec(t.Context(), "build", strings.NewReader("in"), "sh", "-c", "true"); err != nil {
		t.Fatal(err)
	}
	if shell := fake.called("shell"); len(shell) != 1 || shell[0] != "shell --start=false build -- sh -c true" || fake.stdins[0] != "in" {
		t.Errorf("shell: %v, %q", shell, fake.stdins)
	}
	if err := lima.Stop(t.Context(), "build"); err != nil || fake.vms["build"] != "Stopped" {
		t.Errorf("stop: %v, %s", err, fake.vms["build"])
	}
	if err := lima.Delete(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, there := fake.vms["build"]; there || fake.calls[len(fake.calls)-1] != "delete --force build" {
		t.Errorf("delete: %v", fake.calls)
	}
	if got := strings.Join(shellArgs("build", []string{"sudo", "ls", "-l"}), " "); got != "shell --start=false build -- sudo ls -l" {
		t.Errorf("shellArgs = %s", got)
	}
	if got := lima.LookCommand("build"); got != "LIMA_HOME="+lima.Home+" limactl shell build" {
		t.Errorf("LookCommand = %s", got)
	}
}

func TestCheck(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{})
	if err := lima.Check(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	fake.version = "limactl version 1.0.7\n"
	if err := lima.Check(t.Context(), "build"); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("an old limactl: %v", err)
	}
	fake.version = "limactl version 2.3.1\n"
	deep := &Driver{Home: filepath.Join(lima.Home, strings.Repeat("d", 60)), run: fake.run}
	if err := deep.Check(t.Context(), "build"); err == nil || !strings.Contains(err.Error(), "too deep") {
		t.Errorf("a deep Lima home: %v", err)
	}
	for _, c := range []struct {
		got, want string
		ok        bool
	}{{"2.2.1", "2.2", true}, {"2.2", "2.2", true}, {"2.10.0", "2.2", true}, {"3.0", "2.2", true}, {"2.1.9", "2.2", false}, {"1.9", "2.2", false}, {"v2.3.1", "2.2", true}} {
		if versionAtLeast(c.got, c.want) != c.ok {
			t.Errorf("versionAtLeast(%s, %s) != %v", c.got, c.want, c.ok)
		}
	}
}

// testHold is a hold to a proxy on a port of the loopback, with ateam's
// folder for the VM in the test's.
func testHold(t *testing.T) vm.Hold {
	t.Helper()
	return vm.Hold{Listen: "127.0.0.1:54321", URL: "http://ateam:s3cret@127.0.0.1:54321", StateDir: t.TempDir()}
}

// A held start on macOS: the VM told its proxy in its config and closed
// to this machine while stopped, then limactl under the sandbox.
func TestStartHeld(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"build": "Stopped"})
	hold := testHold(t)
	facts, err := lima.Start(t.Context(), instance(t, lima, "build"), &hold)
	if err != nil {
		t.Fatal(err)
	}
	if facts.ProxyInVM != "192.168.5.2:54321" {
		t.Errorf("the proxy in the VM: %s", facts.ProxyInVM)
	}
	edit := fake.called("edit")
	if len(edit) != 1 || fake.calls[len(fake.calls)-2] != edit[0] {
		t.Fatalf("the config is edited once, before the start: %v", fake.calls)
	}
	for _, want := range []string{".propagateProxyEnv = false", ".hostResolver.enabled = false", ".ssh.overVsock = false", `.dns = ["127.0.0.1"]`, `"ignore":true`, "select(.guestSocket != null)"} {
		if !strings.Contains(edit[0], want) {
			t.Errorf("the edit lacks %s: %s", want, edit[0])
		}
	}
	told, _ := os.ReadFile(filepath.Join(lima.Home, "build", "lima.yaml"))
	if !strings.Contains(string(told), `"HTTPS_PROXY":"http://ateam:s3cret@192.168.5.2:54321"`) ||
		!strings.Contains(string(told), `"ALL_PROXY":"socks5h://ateam:s3cret@192.168.5.2:54321"`) || strings.Contains(string(told), "stand-in") {
		t.Errorf("the VM's config does not hold its proxy:\n%s", told)
	}
	// The proxy's password is on no command line: other processes read
	// those.
	for _, c := range fake.calls {
		if strings.Contains(c, "s3cret") {
			t.Errorf("the proxy's password is on a command line: %s", c)
		}
	}
	profile := filepath.Join(hold.StateDir, "sandbox.sb")
	if start := fake.called("start"); len(start) != 1 || start[0] != "[/usr/bin/sandbox-exec -f "+profile+"] start --tty=false --timeout 5m build" {
		t.Errorf("start: %v", start)
	}
	// The start an image is built by waits for what the template installs.
	build := hold
	build.Build = true
	if err := lima.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := lima.Start(t.Context(), instance(t, lima, "build"), &build); err != nil {
		t.Fatal(err)
	}
	if start := fake.called("start"); len(start) != 2 || !strings.HasSuffix(start[1], "start --tty=false --timeout 30m build") {
		t.Errorf("the start of a build: %v", start)
	}
	text, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"(deny network-outbound)",
		`(allow network-outbound (remote ip "localhost:54321"))`,
		`(allow network-outbound (remote ip "localhost:60906"))`,
		`(allow network-outbound (remote unix-socket (subpath "` + vm.Physical(filepath.Join(lima.Home, "build")) + `")))`,
		"(deny network-bind)",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("the profile lacks %s:\n%s", want, text)
		}
	}
	if err := lima.CheckHeld(t.Context(), "build"); err != nil {
		t.Errorf("CheckHeld on macOS: %v", err)
	}
	if got := lima.PIDFile("build"); got != filepath.Join(lima.Home, "build", "ha.pid") {
		t.Errorf("PIDFile = %s", got)
	}

	// A VM with no fixed ssh port was not made by ateam: not started.
	fake.calls = nil
	if _, err := lima.Start(t.Context(), vm.Instance{Name: "build"}, &hold); err == nil || !strings.Contains(err.Error(), "no fixed ssh port") || len(fake.calls) != 0 {
		t.Errorf("a VM with no ssh port: %v, %v", err, fake.calls)
	}
}

// What this driver cannot hold: another system, and on Linux a VM that is
// not QEMU's.
func TestCanHold(t *testing.T) {
	lima, _ := newFakeLima(t, nil)
	vz, qemu := vm.Instance{Name: "build", VMType: "vz"}, vm.Instance{Name: "build", VMType: "qemu"}
	if err := lima.CanHold(vz); err != nil {
		t.Errorf("macOS: %v", err)
	}
	lima.GOOS = "linux"
	if err := lima.CanHold(qemu); err != nil {
		t.Errorf("Linux, QEMU: %v", err)
	}
	if err := lima.CanHold(vz); err == nil || !strings.Contains(err.Error(), "--open") {
		t.Errorf("Linux, not QEMU: %v", err)
	}
	lima.GOOS = "freebsd"
	if err := lima.CanHold(qemu); err == nil || !strings.Contains(err.Error(), "--open") {
		t.Errorf("another system: %v", err)
	}
}

// qemuStandIn puts a qemu-system-x86_64 on the PATH and returns its path.
func qemuStandIn(t *testing.T) string {
	t.Helper()
	bin := testenv.ShortTempDir(t, "atq")
	qemu := filepath.Join(bin, "qemu-system-x86_64")
	if err := os.WriteFile(qemu, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("QEMU_SYSTEM_X86_64", "")
	return qemu
}

// A held start on Linux: no sandbox around limactl, QEMU started through
// ateam's program, the VM told the address QEMU carries to its proxy, and
// QEMU's command line checked.
func TestStartHeldLinux(t *testing.T) {
	qemu := qemuStandIn(t)
	lima, fake := newFakeLima(t, map[string]string{"build": "Stopped"})
	lima.GOOS, fake.vmType = "linux", "qemu"
	hold := testHold(t)
	facts, err := lima.Start(t.Context(), instance(t, lima, "build"), &hold)
	if err != nil {
		t.Fatal(err)
	}
	if facts.ProxyInVM != "192.168.5.4:3128" {
		t.Errorf("the proxy in the VM: %s", facts.ProxyInVM)
	}
	if told, _ := os.ReadFile(filepath.Join(lima.Home, "build", "lima.yaml")); !strings.Contains(string(told), `"HTTPS_PROXY":"http://ateam:s3cret@192.168.5.4:3128"`) {
		t.Errorf("the VM's config does not hold its proxy:\n%s", told)
	}
	wrapper := filepath.Join(hold.StateDir, "qemu")
	if start := fake.called("start"); len(start) != 1 || start[0] != "start --tty=false --timeout 5m build" {
		t.Errorf("start: %v", start)
	}
	var startEnv []string
	for i, c := range fake.calls {
		if strings.HasPrefix(c, "start ") {
			startEnv = fake.envs[i]
		}
	}
	if len(startEnv) != 1 || startEnv[0] != "QEMU_SYSTEM_X86_64="+wrapper {
		t.Errorf("the start's environment: %v", startEnv)
	}
	script, err := os.ReadFile(wrapper)
	if fi, serr := os.Stat(wrapper); err != nil || serr != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the QEMU program: %v, %v, %v", fi, err, serr)
	}
	if want := "exec /opt/ateam/ateam _vm-qemu " + qemu + ` 127.0.0.1:54321 "$@"` + "\n"; !strings.HasSuffix(string(script), want) {
		t.Errorf("the QEMU program:\n%s\nwant its end:\n%s", script, want)
	}
	if _, err := os.Stat(filepath.Join(hold.StateDir, "sandbox.sb")); err == nil {
		t.Error("a macOS sandbox profile was written on Linux")
	}

	// QEMU's command line, as the system has it: restricted, or not.
	if err := os.WriteFile(filepath.Join(lima.Home, "build", "qemu.pid"), []byte("4242\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	qemuArgs := []string{"qemu", "-netdev", "user,id=net0,net=192.168.5.0/24,restrict=on,guestfwd=tcp:192.168.5.4:3128-cmd:x"}
	lima.processArgs = func(pid int) ([]string, error) {
		if pid != 4242 {
			t.Errorf("QEMU's pid: %d", pid)
		}
		return qemuArgs, nil
	}
	if err := lima.CheckHeld(t.Context(), "build"); err != nil {
		t.Errorf("a restricted QEMU: %v", err)
	}
	qemuArgs = []string{"qemu", "-netdev", "user,id=net0,net=192.168.5.0/24"}
	if err := lima.CheckHeld(t.Context(), "build"); err == nil || !strings.Contains(err.Error(), "restricted") {
		t.Errorf("an unrestricted QEMU: %v", err)
	}
}

func TestRestrictQEMUArgs(t *testing.T) {
	const pipe = "/opt/ateam _vm-pipe 127.0.0.1:4000"
	const added = ",restrict=on,guestfwd=tcp:192.168.5.4:3128-cmd:/opt/ateam _vm-pipe 127.0.0.1:4000"
	lima := "user,id=net0,net=192.168.5.0/24,dhcpstart=192.168.5.15,hostfwd=tcp:127.0.0.1:60022-:22"
	for _, tc := range []struct {
		name string
		in   []string
		want []string // nil: refused
	}{
		{"a VM as Lima starts it", []string{"-m", "4096", "-netdev", lima, "-device", "virtio-net-pci,netdev=net0", "-drive", "file=d"},
			[]string{"-m", "4096", "-netdev", lima + added, "-device", "virtio-net-pci,netdev=net0", "-drive", "file=d"}},
		{"what QEMU is", []string{"--version"}, []string{"--version"}},
		{"what networks QEMU has", []string{"-M", "none", "-netdev", "help"}, []string{"-M", "none", "-netdev", "help"}},
		{"what machines QEMU has", []string{"-machine", "help"}, []string{"-machine", "help"}},
		{"what devices QEMU has", []string{"-M", "q35", "-device", "help"}, []string{"-M", "q35", "-device", "help"}},
		{"a list asked for beside Lima's network", []string{"-netdev", lima, "-device", "help"}, []string{"-netdev", lima + added, "-device", "help"}},
		{"a list asked for beside another network", []string{"-netdev", "tap,id=net0", "-device", "help"}, nil},
		{"a machine with no network argument", []string{"-m", "4096", "-drive", "file=d"}, nil},
		{"a second network", []string{"-netdev", lima, "-netdev", "user,id=net1"}, nil},
		{"two of Lima's", []string{"-netdev", lima, "-netdev", lima}, nil},
		{"a tap network", []string{"-netdev", "tap,id=net0"}, nil},
		{"-nic", []string{"-netdev", lima, "-nic", "user"}, nil},
		{"-net", []string{"-net", "user"}, nil},
		{"another id", []string{"-netdev", "user,id=net00,net=192.168.5.0/24"}, nil},
		{"already told otherwise", []string{"-netdev", lima + ",restrict=off"}, nil},
		{"no value", []string{"-m", "1", "-netdev"}, nil},
	} {
		got, err := RestrictQEMUArgs(tc.in, pipe)
		if tc.want == nil {
			if err == nil {
				t.Errorf("%s: not refused: %v", tc.name, got)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, %v\nwant %v", tc.name, got, err, tc.want)
		}
	}
	// A comma of the carrying command is doubled, as QEMU reads options.
	got, err := RestrictQEMUArgs([]string{"-netdev", lima}, "/a,b pipe")
	if err != nil || !strings.HasSuffix(got[1], "-cmd:/a,,b pipe") {
		t.Errorf("%v, %v", got, err)
	}
}

func TestQEMUExec(t *testing.T) {
	for _, addr := range []string{"192.168.1.10:3128", "example.com:3128", "127.0.0.1", "127.0.0.1:0"} {
		if _, err := QEMUExec("/opt/ateam", addr, []string{"--version"}); err == nil {
			t.Errorf("%s: not refused", addr)
		}
	}
	if _, err := QEMUExec("/opt/ateam", "127.0.0.1:4000", []string{"--version"}); err != nil {
		t.Error(err)
	}
}

// The carrying command gives the proxy what the VM sends, and the VM
// what the proxy answers.
func TestPipe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener here:", err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		got, _ := io.ReadAll(c)
		_, _ = c.Write([]byte("answer to " + string(got)))
	}()
	var out strings.Builder
	if err := Pipe(t.Context(), ln.Addr().String(), strings.NewReader("hello"), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "answer to hello" {
		t.Errorf("got %q", out.String())
	}
	if err := Pipe(t.Context(), "192.168.1.10:80", strings.NewReader(""), &out); err == nil {
		t.Error("an address that is not the loopback's was dialed")
	}
}

func TestHostagentProfile(t *testing.T) {
	p := hostagentProfile("/x/lima/vm", 60906, 54321, nil)
	if strings.Count(p, "allow network-outbound") != 3 || !strings.Contains(p, `(deny mach-lookup (global-name "com.apple.dnssd.service"))`) {
		t.Errorf("profile:\n%s", p)
	}
	// A published port is one more bind of localhost, and nothing else.
	if strings.Count(p, "allow network-bind (local tcp") != 1 {
		t.Errorf("binds of a VM with no port:\n%s", p)
	}
	with := hostagentProfile("/x/lima/vm", 60906, 54321, []vm.Port{{Host: 8080, Guest: 3000}, {Host: 39496, Guest: 39496}})
	want := p + `(allow network-bind (local tcp "localhost:8080"))` + "\n" + `(allow network-bind (local tcp "localhost:39496"))` + "\n"
	if with != want {
		t.Errorf("profile with ports:\n%s", with)
	}
}

// The ports of a hold are Lima rules of their own, before the rules that
// forward nothing: Lima takes the first rule that matches.
func TestStartHeldPorts(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"build": "Stopped"})
	hold := testHold(t)
	hold.Ports = []vm.Port{{Host: 8080, Guest: 3000}}
	if _, err := lima.Start(t.Context(), instance(t, lima, "build"), &hold); err != nil {
		t.Fatal(err)
	}
	edit := fake.called("edit")[0]
	rule, ignore := strings.Index(edit, `{"guestPort":3000,"hostIP":"127.0.0.1","hostPort":8080,"proto":"tcp"}`), strings.Index(edit, `"ignore":true`)
	if rule < 0 || ignore < rule {
		t.Errorf("the port's rule, before the ignore rules: %s", edit)
	}
	profile, _ := os.ReadFile(filepath.Join(hold.StateDir, "sandbox.sb"))
	if !strings.Contains(string(profile), `(allow network-bind (local tcp "localhost:8080"))`) {
		t.Errorf("the host process may not listen on the port:\n%s", profile)
	}
	if got := portRules(nil); got != "[]" {
		t.Errorf("no port: %s", got)
	}
}

// A stop that fails is tried again with --force: a VM whose start failed
// may not take an orderly stop, and must not stay.
func TestStopForcesWhenTheOrderlyStopFails(t *testing.T) {
	lima, f := newFakeLima(t, map[string]string{"build": "Running"})
	f.fails = func(line string) error {
		if line == "stop build" {
			return errors.New("the VM does not answer")
		}
		return nil
	}
	if err := lima.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if got := f.called("stop"); len(got) != 2 || got[1] != "stop --force build" {
		t.Errorf("calls: %v", got)
	}
	f.fails = func(string) error { return errors.New("no") }
	if err := lima.Stop(t.Context(), "build"); err == nil {
		t.Error("both stops failed and Stop returned no error")
	}
}

// A failed start names a log of Lima's host process that is far larger
// than a start writes.
func TestFailedStartNamesAHugeLog(t *testing.T) {
	lima, f := newFakeLima(t, map[string]string{"build": "Stopped"})
	f.fails = func(line string) error {
		if strings.HasPrefix(line, "start") {
			return errors.New("timeout")
		}
		return nil
	}
	dir := filepath.Join(lima.Home, "build")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "ha.stderr.log")
	if err := os.WriteFile(log, []byte("a start's own lines\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := lima.startUnder(t.Context(), "build", nil, nil, startTimeout)
	if err == nil || strings.Contains(err.Error(), "loop") {
		t.Errorf("a small log: %v", err)
	}
	if err := os.Truncate(log, bigLogBytes+1); err != nil {
		t.Fatal(err)
	}
	err = lima.startUnder(t.Context(), "build", nil, nil, startTimeout)
	if err == nil || !strings.Contains(err.Error(), "writing in a loop") || !strings.Contains(err.Error(), log) {
		t.Errorf("a huge log: %v", err)
	}
}
