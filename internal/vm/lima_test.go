package vm

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/vmproxy/proxy"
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
	t       *testing.T
}

func newFakeLima(t *testing.T, vms map[string]string) (*Lima, *fakeLima) {
	t.Helper()
	// A short home: the test's own temporary folder is too deep for the
	// socket paths Lima needs.
	home, err := os.MkdirTemp("/tmp", "atl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	f := &fakeLima{vms: vms, version: "limactl version 2.2.1\n", t: t}
	return &Lima{Home: home, run: f.run}, f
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
	switch args[0] {
	case "--version":
		return []byte(f.version), nil
	case "list":
		var out strings.Builder
		for _, name := range slices.Sorted(func(yield func(string) bool) {
			for n := range f.vms {
				if !yield(n) {
					return
				}
			}
		}) {
			fmt.Fprintf(&out, `{"name":%q,"status":%q,"dir":%q,"vmType":"vz","cpus":2,"memory":4294967296,"disk":21474836480,"sshLocalPort":60906,"config":{"images":[{"arch":"aarch64"}]}}`+"\n",
				name, f.vms[name], filepath.Join(home, name))
		}
		return []byte(out.String()), nil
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

// open is the VMs of lima with ateam's state in a folder of the test's.
func open(t *testing.T, lima *Lima) *Machines {
	t.Helper()
	return &Machines{Lima: lima, State: filepath.Join(lima.Home, "_state")}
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

// A VM that does not exist is cloned from a stopped one, with its mounts,
// its socket folder made usable and a fixed ssh port, then started.
func TestUpClonesAndStarts(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	run, err := open(t, lima).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build", From: "ref",
		Mounts: []Mount{{Path: "/Users/x/tools"}, {Path: "/Users/x/proj", Writable: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !run.Created || !run.Running() || run.Name != "build" || run.Confined || run.DockerConfig != "" {
		t.Errorf("%+v", run)
	}
	clone := fake.called("clone")
	if len(clone) != 1 || clone[0] != "clone --tty=false ref build --mount-only /Users/x/tools --mount-only /Users/x/proj:w" {
		t.Errorf("clone: %v", clone)
	}
	if edit := fake.called("edit"); len(edit) != 1 || !strings.HasPrefix(edit[0], "edit --tty=false --set .ssh.localPort = ") || !strings.HasSuffix(edit[0], " build") {
		t.Errorf("edit: %v", edit)
	}
	if start := fake.called("start"); len(start) != 1 || start[0] != "start --tty=false --timeout 5m build" {
		t.Errorf("start: %v", start)
	}
	if fi, err := os.Stat(filepath.Join(lima.Home, "build", "sock")); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("the clone's socket folder: %v, %v", fi, err)
	}
	if got, want := lima.DockerSocket("build"), filepath.Join(lima.Home, "build", "sock", "docker.sock"); got != want {
		t.Errorf("DockerSocket = %s", got)
	}

	// Again: it exists and runs, nothing is made or started.
	fake.calls = nil
	if again, err := open(t, lima).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build", From: "ref"}}); err != nil || again.Created {
		t.Errorf("a second up: %+v, %v", again, err)
	}
	if n := len(fake.called("clone")) + len(fake.called("start")); n != 0 {
		t.Errorf("a running VM was cloned or started again: %v", fake.calls)
	}

	// Stopped: started, not cloned.
	if err := lima.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	fake.calls = nil
	if again, err := open(t, lima).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build"}}); err != nil || again.Created || !again.Running() {
		t.Errorf("up of a stopped VM: %+v, %v", again, err)
	}
	if len(fake.called("clone")) != 0 || len(fake.called("start")) != 1 {
		t.Errorf("calls: %v", fake.calls)
	}

	if err := lima.Delete(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := lima.Find(t.Context(), "build"); found {
		t.Error("the VM is still there after its removal")
	}
}

// A clone with no mount is told so: Lima's templates mount the home.
func TestCloneWithoutMounts(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	if _, err := open(t, lima).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build", From: "ref"}}); err != nil {
		t.Fatal(err)
	}
	if clone := fake.called("clone"); len(clone) != 1 || clone[0] != "clone --tty=false ref build --mount-none" {
		t.Errorf("clone: %v", clone)
	}
}

func TestUpRefuses(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Running"})
	for _, c := range []struct {
		spec UpSpec
		want string
	}{
		{UpSpec{Name: "Build"}, "lowercase"},
		{UpSpec{Name: "-x"}, "lowercase"},
		{UpSpec{Name: "build"}, "--from"},
		{UpSpec{Name: "build", From: "none"}, `no VM named "none"`},
		{UpSpec{Name: "build", From: "ref"}, "while it is stopped"},
	} {
		if _, err := open(t, lima).Up(t.Context(), RunSpec{Open: true, UpSpec: c.spec}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.spec, err)
		}
	}
	if len(fake.called("clone")) != 0 {
		t.Errorf("a refused up cloned: %v", fake.calls)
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
	deep := &Lima{Home: filepath.Join(lima.Home, strings.Repeat("d", 60)), run: fake.run}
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

func TestParseMount(t *testing.T) {
	for in, want := range map[string]Mount{
		"/a/b":    {Path: "/a/b"},
		"/a/b/:w": {Path: "/a/b", Writable: true},
		"/a/../c": {Path: "/c"},
	} {
		if got, err := ParseMount(in); err != nil || got != want {
			t.Errorf("ParseMount(%q) = %+v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a/b", "./x:w", "/", "/..", "/a,b"} {
		if _, err := ParseMount(bad); err == nil {
			t.Errorf("ParseMount(%q) was taken", bad)
		}
	}
}

func TestDiskUsed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "disk"), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := DiskUsed(dir); got < 64<<10 || got > 1<<20 {
		t.Errorf("DiskUsed = %d for a 64 KiB file", got)
	}
	if got := DiskUsed(filepath.Join(dir, "missing")); got != 0 {
		t.Errorf("DiskUsed of a missing folder = %d", got)
	}
}

// confined is the VMs of lima on macOS, with a stand-in for the proxy's
// start that records the config it was given.
func confined(t *testing.T, lima *Lima) (*Machines, *[]string) {
	t.Helper()
	var configs []string
	m := open(t, lima)
	m.GOOS = "darwin"
	m.Self = "/opt/ateam/ateam"
	m.startProxy = func(config string, _ *os.File) (int, error) {
		configs = append(configs, config)
		// A process of its own, which a stop of the VM may signal.
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
		return cmd.Process.Pid, nil
	}
	m.waitListen = func(context.Context, string) error { return nil }
	return m, &configs
}

// goodGuest answers the commands ateam runs in a VM as a confined VM
// does: a direct connection fails, the proxy refuses a host on no list.
func goodGuest(args []string) ([]byte, error) {
	line := strings.Join(args, " ")
	switch {
	case strings.Contains(line, "--noproxy"):
		return []byte("held\n"), nil
	case strings.Contains(line, selfCheckHost):
		return []byte("403"), nil
	}
	return nil, nil
}

// A confined start: the proxy first, the VM told its proxy in its config,
// limactl under the sandbox, Docker told the proxy, then the check.
func TestUpConfined(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	fake.shell = goodGuest
	m, configs := confined(t, lima)
	run, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}, Allow: []string{"example.com"}, SetHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.State, "build")
	if !run.Confined || !run.Running() || run.DockerConfig != filepath.Join(dir, "docker") || run.DockerHost != "unix://"+lima.DockerSocket("build") {
		t.Errorf("%+v", run)
	}
	if len(*configs) != 1 || (*configs)[0] != filepath.Join(dir, "proxy.json") {
		t.Fatalf("the proxy's starts: %v", *configs)
	}
	cfg, err := proxy.ReadConfig((*configs)[0])
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Lifeline != filepath.Join(lima.Home, "build", "ha.pid") || cfg.Log == "" {
		t.Errorf("the proxy's config: %+v", cfg)
	}
	_, port, _ := net.SplitHostPort(cfg.Listen)
	guest := "http://devvm:" + cfg.Password.Reveal() + "@192.168.5.2:" + port

	// The order: the config edited while stopped, then the start under
	// the sandbox, then the guest.
	var order []string
	for _, c := range fake.calls {
		for _, verb := range []string{"edit", "start", "shell"} {
			if strings.HasPrefix(c, verb+" ") || strings.Contains(c, "] "+verb+" ") {
				order = append(order, verb)
			}
		}
	}
	if got := strings.Join(order, " "); got != "edit edit start shell shell shell" {
		t.Errorf("order of limactl calls: %s\n%s", got, strings.Join(fake.calls, "\n"))
	}
	edit := fake.called("edit")[1]
	if !strings.Contains(edit, ".propagateProxyEnv = false") || !strings.Contains(edit, `"HTTPS_PROXY":"`+guest+`"`) {
		t.Errorf("the VM is not told its proxy: %s", edit)
	}
	profile := filepath.Join(dir, "sandbox.sb")
	if start := fake.called("start"); len(start) != 1 || start[0] != "[/usr/bin/sandbox-exec -f "+profile+"] start --tty=false --timeout 5m build" {
		t.Errorf("start: %v", start)
	}
	text, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"(deny network-outbound)",
		`(allow network-outbound (remote ip "localhost:` + port + `"))`,
		`(allow network-outbound (remote ip "localhost:60906"))`,
		`(allow network-outbound (remote unix-socket (subpath "` + physical(filepath.Join(lima.Home, "build")) + `")))`,
		"(deny network-bind)",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("the profile lacks %s:\n%s", want, text)
		}
	}
	if len(fake.stdins) == 0 || !strings.Contains(fake.stdins[0], "Environment=HTTP_PROXY="+guest+" ") {
		t.Errorf("Docker's drop-in: %q", fake.stdins)
	}
	docker, err := os.ReadFile(filepath.Join(dir, "docker", "config.json"))
	if err != nil || !strings.Contains(string(docker), `"httpsProxy": "`+guest+`"`) {
		t.Errorf("the Docker client config: %s, %v", docker, err)
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.com\n") {
		t.Errorf("policy: %s", policy)
	}

	// Running, again, with other hosts: nothing restarts, the policy
	// file is rewritten for the proxy to read.
	fake.calls = nil
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}, Allow: []string{"example.org"}, SetHosts: true}); err != nil {
		t.Fatal(err)
	}
	if len(fake.called("start"))+len(fake.called("edit")) != 0 || len(*configs) != 1 {
		t.Errorf("a running VM was touched: %v, proxy starts %d", fake.calls, len(*configs))
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.org\n") || strings.Contains(string(policy), "example.com\n") {
		t.Errorf("policy after new hosts: %s", policy)
	}
	// With no hosts given, the list stays.
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err != nil {
		t.Fatal(err)
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.org\n") {
		t.Errorf("the list was emptied by an up without hosts: %s", policy)
	}
	// A confined VM is not handed over as an open one.
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}, Open: true}); err == nil || !strings.Contains(err.Error(), "runs confined") {
		t.Errorf("--open on a confined VM: %v", err)
	}

	// Stopped and started again with no hosts: the list of before.
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err != nil {
		t.Fatal(err)
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.org\n") {
		t.Errorf("the list was lost over a stop: %s", policy)
	}
	if err := m.Remove(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("ateam's files for the VM are still there after its removal")
	}
}

// A VM that is not shown to be confined does not stay up.
func TestUpConfinedFailsClosed(t *testing.T) {
	for name, guest := range map[string]func([]string) ([]byte, error){
		"reaches the internet directly": func(args []string) ([]byte, error) {
			if strings.Contains(strings.Join(args, " "), "--noproxy") {
				return []byte("REACHED\n"), nil
			}
			return goodGuest(args)
		},
		"the proxy lets an unlisted host through": func(args []string) ([]byte, error) {
			if strings.Contains(strings.Join(args, " "), selfCheckHost) {
				return []byte("200"), nil
			}
			return goodGuest(args)
		},
	} {
		lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
		fake.shell = guest
		m, _ := confined(t, lima)
		if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}}); err == nil {
			t.Errorf("%s: the VM was handed over", name)
		}
		if fake.vms["build"] != "Stopped" {
			t.Errorf("%s: the VM is %s after a failed check", name, fake.vms["build"])
		}
	}
}

// A running VM ateam did not start confined is refused, and so is the
// confined start where it is not built.
func TestUpConfinedRefuses(t *testing.T) {
	lima, fake := newFakeLima(t, map[string]string{"build": "Running"})
	fake.shell = goodGuest
	m, _ := confined(t, lima)
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err == nil || !strings.Contains(err.Error(), "not as ateam started it") {
		t.Errorf("a VM started by hand: %v", err)
	}
	m.GOOS = "linux"
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err == nil || !strings.Contains(err.Error(), "--open") {
		t.Errorf("on Linux: %v", err)
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}, Open: true}); err != nil {
		t.Errorf("--open on Linux: %v", err)
	}
}

func TestHostagentProfile(t *testing.T) {
	p := hostagentProfile("/x/lima/vm", 60906, 54321)
	if strings.Count(p, "allow network-outbound") != 3 || !strings.Contains(p, `(deny mach-lookup (global-name "com.apple.dnssd.service"))`) {
		t.Errorf("profile:\n%s", p)
	}
}
