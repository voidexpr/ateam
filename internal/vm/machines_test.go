package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ateam/internal/vmproxy/proxy"
)

// fakeProxyInVM is the proxy as a VM of the fake driver names it.
const fakeProxyInVM = "10.0.2.2:3128"

// fakeDriver stands for a VM technology: it records what it was asked and
// keeps the VMs it was asked to make, by name and status.
type fakeDriver struct {
	t      *testing.T
	home   string
	calls  []string
	stdins []string
	holds  []Hold
	vms    map[string]string
	// guest answers Exec; nil: no output, no error.
	guest func(args []string) ([]byte, error)
	// cannotHold and notHeld are what CanHold and CheckHeld answer.
	cannotHold, notHeld error
}

var _ Driver = (*fakeDriver)(nil)

func newFakeDriver(t *testing.T, vms map[string]string) *fakeDriver {
	t.Helper()
	return &fakeDriver{t: t, home: t.TempDir(), vms: vms}
}

func (f *fakeDriver) say(parts ...string) { f.calls = append(f.calls, strings.Join(parts, " ")) }

func mountsText(mounts []Mount) string {
	var out []string
	for _, m := range mounts {
		out = append(out, m.String())
	}
	return strings.Join(out, " ")
}

func (f *fakeDriver) Name() string                        { return "fake" }
func (f *fakeDriver) Check(context.Context, string) error { return nil }
func (f *fakeDriver) CanHold(Instance) error              { return f.cannotHold }
func (f *fakeDriver) CheckHeld(context.Context, string) error {
	return f.notHeld
}
func (f *fakeDriver) PIDFile(name string) string { return filepath.Join(f.home, name, "pid") }
func (f *fakeDriver) DockerSocket(name string) string {
	return filepath.Join(f.home, name, "docker.sock")
}
func (f *fakeDriver) LookCommand(name string) string { return "fake shell " + name }

func (f *fakeDriver) List(context.Context) ([]Instance, error) {
	var list []Instance
	for name, status := range f.vms {
		list = append(list, Instance{Name: name, Status: status, Dir: filepath.Join(f.home, name)})
	}
	slices.SortFunc(list, func(a, b Instance) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

func (f *fakeDriver) CreateBase(_ context.Context, name string, def BaseDefinition) error {
	f.say("create", name, def.Template)
	f.vms[name] = "Stopped"
	return nil
}

func (f *fakeDriver) Clone(_ context.Context, from, to string, mounts []Mount) error {
	f.say("clone", from, to, mountsText(mounts))
	f.vms[to] = "Stopped"
	return nil
}

func (f *fakeDriver) SetMounts(_ context.Context, name string, mounts []Mount) error {
	f.say("mounts", name, mountsText(mounts))
	return nil
}

func (f *fakeDriver) Start(_ context.Context, inst Instance, hold *Hold) (Facts, error) {
	f.vms[inst.Name] = "Running"
	// The VM's host process, as its pid file names it.
	if err := os.MkdirAll(filepath.Dir(f.PIDFile(inst.Name)), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.PIDFile(inst.Name), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if hold == nil {
		f.say("start", inst.Name, "open")
		return Facts{}, nil
	}
	f.say("start", inst.Name, "held")
	f.holds = append(f.holds, *hold)
	return Facts{ProxyInVM: fakeProxyInVM}, nil
}

func (f *fakeDriver) Exec(_ context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error) {
	f.say(append([]string{"exec", name}, argv...)...)
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		f.stdins = append(f.stdins, string(b))
	}
	if f.guest != nil {
		return f.guest(argv)
	}
	return nil, nil
}

func (f *fakeDriver) Command(name, dir string, argv ...string) (*exec.Cmd, error) {
	f.say(append([]string{"command", name, dir}, argv...)...)
	return exec.Command("true"), nil
}

func (f *fakeDriver) Stop(_ context.Context, name string) error {
	f.say("stop", name)
	f.vms[name] = "Stopped"
	return nil
}

func (f *fakeDriver) Delete(_ context.Context, name string) error {
	f.say("delete", name)
	delete(f.vms, name)
	return nil
}

func (f *fakeDriver) called(verb string) []string {
	var out []string
	for _, c := range f.calls {
		if c == verb || strings.HasPrefix(c, verb+" ") {
			out = append(out, c)
		}
	}
	return out
}

// open is the VMs of a driver with ateam's state in a folder of the
// test's.
func open(t *testing.T, d *fakeDriver) *Machines {
	t.Helper()
	return &Machines{Driver: d, State: filepath.Join(d.home, "_state")}
}

// confined is the VMs of a driver, with a stand-in for the proxy's start
// that records the config it was given.
func confined(t *testing.T, d *fakeDriver) (*Machines, *[]string) {
	t.Helper()
	var configs []string
	m := open(t, d)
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
	case strings.Contains(line, "echo REACHED"):
		return []byte("held\n"), nil
	case strings.Contains(line, SelfCheckHost):
		// Through the proxy it was told, and with no proxy told
		// (transparent mode): refused by the proxy either way.
		return []byte("403"), nil
	}
	return nil, nil
}

// A VM that does not exist is cloned from a stopped one, with its mounts,
// then started.
func TestUpClonesAndStarts(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
	run, err := open(t, d).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build", From: "ref",
		Mounts: []Mount{{Path: "/Users/x/tools"}, {Path: "/Users/x/proj", Writable: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !run.Created || !run.Running() || run.Name != "build" || run.Confined || run.DockerConfig != "" || run.DockerHost != "unix://"+d.DockerSocket("build") {
		t.Errorf("%+v", run)
	}
	if got := strings.Join(d.calls, "\n"); got != "clone ref build /Users/x/tools /Users/x/proj:w\nstart build open" {
		t.Errorf("calls:\n%s", got)
	}

	// Again: it exists and runs, nothing is made or started.
	d.calls = nil
	if again, err := open(t, d).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build", From: "ref"}}); err != nil || again.Created {
		t.Errorf("a second up: %+v, %v", again, err)
	}
	if len(d.calls) != 0 {
		t.Errorf("a running VM was cloned or started again: %v", d.calls)
	}

	// Stopped: started, not cloned.
	if err := open(t, d).Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	d.calls = nil
	if again, err := open(t, d).Up(t.Context(), RunSpec{Open: true, UpSpec: UpSpec{Name: "build"}}); err != nil || again.Created || !again.Running() {
		t.Errorf("up of a stopped VM: %+v, %v", again, err)
	}
	if len(d.called("clone")) != 0 || len(d.called("start")) != 1 {
		t.Errorf("calls: %v", d.calls)
	}

	if err := open(t, d).Remove(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := open(t, d).Find(t.Context(), "build"); found {
		t.Error("the VM is still there after its removal")
	}
}

// Whether a VM has a Docker is asked of the VM: the socket on this machine
// is there without one too.
func TestHasDocker(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"build": "Running"})
	for answer, want := range map[string]bool{"has-docker\n": true, "": false} {
		d.guest = func([]string) ([]byte, error) { return []byte(answer), nil }
		if has, err := open(t, d).HasDocker(t.Context(), "build"); err != nil || has != want {
			t.Errorf("the VM answers %q: %v, %v", answer, has, err)
		}
	}
	d.guest = func([]string) ([]byte, error) { return nil, errors.New("no shell") }
	if _, err := open(t, d).HasDocker(t.Context(), "build"); err == nil {
		t.Error("a VM that does not answer is said to have no Docker")
	}
}

func TestUpRefuses(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Running"})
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
		if _, err := open(t, d).Up(t.Context(), RunSpec{Open: true, UpSpec: c.spec}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.spec, err)
		}
	}
	if len(d.called("clone")) != 0 {
		t.Errorf("a refused up cloned: %v", d.calls)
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

// A confined start: the proxy first, the driver's start with what the VM
// is held to, transparent mode and Docker told the proxy, then the check.
func TestUpConfined(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
	d.guest = goodGuest
	m, configs := confined(t, d)
	run, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}, Allow: []string{"example.com"}, SetHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.State, "build")
	if !run.Confined || run.NoRelay || !run.Running() || run.DockerConfig != filepath.Join(dir, "docker") || run.DockerHost != "unix://"+d.DockerSocket("build") {
		t.Errorf("%+v", run)
	}
	if len(*configs) != 1 || (*configs)[0] != filepath.Join(dir, "proxy.json") {
		t.Fatalf("the proxy's starts: %v", *configs)
	}
	cfg, err := proxy.ReadConfig((*configs)[0])
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Lifeline != d.PIDFile("build") || cfg.Log == "" {
		t.Errorf("the proxy's config: %+v", cfg)
	}
	// What the driver was given to hold the VM to: the proxy that was
	// started, and ateam's folder for the VM.
	if len(d.holds) != 1 || d.holds[0].Listen != cfg.Listen || d.holds[0].StateDir != dir ||
		d.holds[0].URL != "http://ateam:"+cfg.Password.Reveal()+"@"+cfg.Listen {
		t.Errorf("the hold: %+v", d.holds)
	}
	guest := "http://ateam:" + cfg.Password.Reveal() + "@" + fakeProxyInVM

	// The order: the clone, the start, then in the guest transparent mode
	// (its script, its setup), the relay as the tools' proxy, the
	// writable mounts, Docker's proxy, and the four checks.
	var order []string
	for _, c := range d.calls {
		order = append(order, strings.Fields(c)[0])
	}
	if got := strings.Join(order, " "); got != "clone start exec exec exec exec exec exec exec exec exec" {
		t.Errorf("order of the driver's calls: %s\n%s", got, strings.Join(d.calls, "\n"))
	}
	if got := d.called("exec"); len(got) < 4 || !strings.Contains(got[3], "remount,rw") {
		t.Errorf("the writable mounts are not seen to after transparent mode:\n%s", strings.Join(got, "\n"))
	}
	// The proxy's password is on no command line: other processes read
	// those.
	for _, c := range d.calls {
		if strings.Contains(c, cfg.Password.Reveal()) {
			t.Errorf("the proxy's password is on a command line: %s", c)
		}
	}
	// Transparent mode: DevVM's script put in the VM, then set up with
	// the proxy's URL on its input.
	if len(d.stdins) < 4 || !strings.Contains(d.stdins[0], "devvm-transparent") || d.stdins[1] != guest+"\n" ||
		!strings.Contains(d.stdins[3], "Environment=HTTP_PROXY="+guest+" ") {
		t.Errorf("what the guest was given: %d inputs", len(d.stdins))
	}
	if setup := d.called("exec")[1]; !strings.Contains(setup, "transparent.sh setup 198.18.0.1 transparent.devvm.proxy relay.devvm.proxy") {
		t.Errorf("transparent mode's setup: %s", setup)
	}
	// The relay: the tools' variables name it, in a login shell and in
	// /etc/environment, with no user and no password, for HTTP and SOCKS.
	relay := d.called("exec")[2]
	for _, want := range []string{"=http://127.0.0.1:61078#", "=socks5h://127.0.0.1:61078#", "/etc/environment", "/etc/profile.d/ateam-proxy.sh", "/run/ateam/relay"} {
		if !strings.Contains(relay, want) {
			t.Errorf("the relay's setup lacks %q: %s", want, relay)
		}
	}
	for _, want := range []string{"HTTPS_PROXY=http://127.0.0.1:61078 ", "https_proxy=http://127.0.0.1:61078\n", "ALL_PROXY=socks5h://127.0.0.1:61078 ", "[ -e /run/ateam/relay ]"} {
		if !strings.Contains(d.stdins[2], want) {
			t.Errorf("the profile of a login shell lacks %q:\n%s", want, d.stdins[2])
		}
	}
	if strings.Contains(d.stdins[2], "@") {
		t.Errorf("the profile of a login shell names a user:\n%s", d.stdins[2])
	}
	if checks := d.called("exec"); !strings.Contains(checks[len(checks)-1], "-x http://127.0.0.1:61078 http://"+SelfCheckHost) {
		t.Errorf("the relay is not checked last: %s", checks[len(checks)-1])
	}
	// With it, the Docker client's config holds no proxy and no password.
	docker, err := os.ReadFile(filepath.Join(dir, "docker", "config.json"))
	if err != nil || strings.Contains(string(docker), "roxy") || strings.Contains(string(docker), cfg.Password.Reveal()) {
		t.Errorf("the Docker client config: %s, %v", docker, err)
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.com\n") {
		t.Errorf("policy: %s", policy)
	}

	// Running, again, with other hosts: nothing restarts, the policy
	// file is rewritten for the proxy to read.
	d.calls = nil
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}, Allow: []string{"example.org"}, SetHosts: true}); err != nil {
		t.Fatal(err)
	}
	if len(d.calls) != 0 || len(*configs) != 1 {
		t.Errorf("a running VM was touched: %v, proxy starts %d", d.calls, len(*configs))
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.org\n") || strings.Contains(string(policy), "example.com\n") {
		t.Errorf("policy after new hosts: %s", policy)
	}
	// This machine is behind a proxy since: the VM's proxy, which reads its
	// upstream at its start, keeps none, and the call says so.
	m.Upstream = &proxy.Upstream{HTTPS: "http://127.0.0.1:8080"}
	if again, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}, Allow: []string{"example.org"}, SetHosts: true}); err != nil || !again.OtherUpstream {
		t.Errorf("another upstream than the running proxy's: %+v, %v", again, err)
	}
	if cfg, err := proxy.ReadConfig((*configs)[0]); err != nil || cfg.Upstream != nil {
		t.Errorf("the running proxy's config was given an upstream it does not use: %+v, %v", cfg.Upstream, err)
	}
	m.Upstream = nil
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
	m.Upstream = &proxy.Upstream{HTTPS: "http://user:s3cret@proxy.corp:3128"}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := proxy.ReadConfig((*configs)[0]); err != nil || cfg.Upstream == nil || *cfg.Upstream != *m.Upstream {
		t.Errorf("the upstream of a start: %+v, %v", cfg.Upstream, err)
	}
	if policy, _ := os.ReadFile(filepath.Join(dir, "policy")); !strings.Contains(string(policy), "example.org\n") {
		t.Errorf("the list was lost over a stop: %s", policy)
	}
	// The upstream's URL, password included, goes with the proxy; the
	// proxy's own password stays.
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if after, err := proxy.ReadConfig((*configs)[0]); err != nil || after.Upstream != nil || after.Password.Reveal() != cfg.Password.Reveal() {
		t.Errorf("the config of a stopped VM's proxy: %+v, %v", after.Upstream, err)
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
	answer := func(marker, out string) func([]string) ([]byte, error) {
		return func(args []string) ([]byte, error) {
			if strings.Contains(strings.Join(args, " "), marker) {
				return []byte(out), nil
			}
			return goodGuest(args)
		}
	}
	for name, c := range map[string]struct {
		guest   func([]string) ([]byte, error)
		notHeld error
	}{
		"reaches the internet directly":                 {guest: answer("echo REACHED", "REACHED\n")},
		"the proxy lets an unlisted host through":       {guest: answer(`-x "$HTTP_PROXY"`, "200")},
		"a tool told no proxy does not reach the proxy": {guest: answer("getent ahostsv4", "names resolve to ''\n")},
		"the driver does not show it held":              {guest: goodGuest, notHeld: errors.New("not restricted")},
	} {
		d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
		d.guest, d.notHeld = c.guest, c.notHeld
		m, _ := confined(t, d)
		if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}}); err == nil {
			t.Errorf("%s: the VM was handed over", name)
		}
		if d.vms["build"] != "Stopped" {
			t.Errorf("%s: the VM is %s after a failed check", name, d.vms["build"])
		}
	}
}

// A running VM ateam did not start confined is refused, and so is a VM
// whose network the driver cannot hold; that one starts open.
func TestUpConfinedRefuses(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"build": "Running"})
	d.guest = goodGuest
	m, _ := confined(t, d)
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err == nil || !strings.Contains(err.Error(), "not as ateam started it") {
		t.Errorf("a VM started by hand: %v", err)
	}
	d.cannotHold = errors.New("not held here: --open")
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err == nil || !strings.Contains(err.Error(), "--open") {
		t.Errorf("a VM that cannot be held: %v", err)
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}, Open: true}); err != nil {
		t.Errorf("--open: %v", err)
	}
}

// A VM with Docker is handed over once its Docker answers on this
// machine; one whose Docker never does is stopped.
func TestUpWaitsForDocker(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
	d.guest = func(args []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "systemctl restart docker") {
			return []byte("has-docker\n"), nil
		}
		return goodGuest(args)
	}
	m, _ := confined(t, d)
	var waited []string
	m.waitDocker = func(_ context.Context, socket string) error {
		waited = append(waited, socket)
		return nil
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}}); err != nil {
		t.Fatal(err)
	}
	if len(waited) != 1 || waited[0] != d.DockerSocket("build") {
		t.Errorf("waited for: %v", waited)
	}
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	m.waitDocker = func(context.Context, string) error { return fmt.Errorf("no such file") }
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Errorf("a Docker that never answers: %v", err)
	}
	if d.vms["build"] != "Stopped" {
		t.Errorf("the VM is %s", d.vms["build"])
	}
}

// An image without the programs of transparent mode: the VM starts all
// the same, and its containers are told the proxy by the Docker client's
// config, as before.
func TestUpWithoutTransparentMode(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
	d.guest = func(args []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "transparent.sh setup") {
			return []byte("no-programs\n"), nil
		}
		return goodGuest(args)
	}
	m, configs := confined(t, d)
	run, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}})
	if err != nil {
		t.Fatal(err)
	}
	if !run.NoRelay {
		t.Error("the VM is not said to have no relay")
	}
	cfg, err := proxy.ReadConfig((*configs)[0])
	if err != nil {
		t.Fatal(err)
	}
	docker, _ := os.ReadFile(filepath.Join(m.State, "build", "docker", "config.json"))
	if !strings.Contains(string(docker), `"httpsProxy": "http://ateam:`+cfg.Password.Reveal()+`@`+fakeProxyInVM) {
		t.Errorf("the Docker client config: %s", docker)
	}
	// No relay: the tools keep the proxy with its password. The checks for
	// a tool that is told no proxy and for the relay are not made.
	if strings.Contains(strings.Join(d.calls, "\n"), "ateam-proxy.sh") {
		t.Errorf("a VM without socat was told a relay:\n%s", strings.Join(d.calls, "\n"))
	}
	if n := len(d.called("exec")); n != 6 {
		t.Errorf("%d commands in the guest:\n%s", n, strings.Join(d.called("exec"), "\n"))
	}
}

// The relay asks no password: its port is never published on this
// machine, where anything could then use the VM's hosts.
func TestUpRefusesToPublishTheRelay(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
	d.guest = goodGuest
	m, configs := confined(t, d)
	_, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}, Ports: []Port{{Host: 39000, Guest: RelayPort}}, SetPorts: true})
	if err == nil || !strings.Contains(err.Error(), "its relay") {
		t.Errorf("the relay's port, published: %v", err)
	}
	if len(d.called("start")) != 0 || len(*configs) != 0 {
		t.Errorf("something was started:\n%s", strings.Join(d.calls, "\n"))
	}
}

// start, checked from this machine, and refused when a port is taken or
// when they change under a VM that runs.
func TestUpWithPorts(t *testing.T) {
	d := newFakeDriver(t, map[string]string{"ref": "Stopped"})
	d.guest = func(args []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "TCP-LISTEN") {
			return []byte("listening\n"), nil
		}
		return goodGuest(args)
	}
	m, _ := confined(t, d)
	free, err := unlistedPort(nil)
	if err != nil {
		t.Fatal(err)
	}
	ports := []Port{{Host: free, Guest: 3000}}
	portCheckWait = 0
	t.Cleanup(func() { portCheckWait = 6 * time.Second })
	var asked []int
	m.readPort = func(_ context.Context, port int) (string, error) {
		asked = append(asked, port)
		return "", errors.New("connection refused")
	}
	spec := RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}, Ports: ports, SetPorts: true}
	if _, err := m.Up(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if len(d.holds) != 1 || !slices.Equal(d.holds[0].Ports, ports) || !slices.Equal(m.Ports("build"), ports) {
		t.Errorf("the hold %+v, the record %v", d.holds, m.Ports("build"))
	}
	// One port is asked for from this machine, which is not a listed one:
	// a listed port is the VM's own server's.
	if len(asked) != 1 || asked[0] == free || asked[0] == 3000 || len(d.called("exec build sudo sh -c "+portCheckScript+" sh "+strconv.Itoa(asked[0]))) != 1 {
		t.Errorf("the port asked from this machine: %v\n%s", asked, strings.Join(d.calls, "\n"))
	}
	// Other ports under a VM that runs.
	other := spec
	other.Ports = nil
	if _, err := m.Up(t.Context(), other); err == nil || !strings.Contains(err.Error(), "publishes other ports") {
		t.Errorf("other ports under a running VM: %v", err)
	}
	// A start that names no ports keeps them.
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err != nil {
		t.Fatal(err)
	}
	if len(d.holds) != 2 || !slices.Equal(d.holds[1].Ports, ports) {
		t.Errorf("the ports of a start that names none: %+v", d.holds)
	}
	// A port that is not listed answers: the VM is stopped.
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	m.readPort = func(context.Context, int) (string, error) { return portCheckSays, nil }
	if _, err := m.Up(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "NOT held") || d.vms["build"] != "Stopped" {
		t.Errorf("an unlisted port that answers: %v, the VM %s", err, d.vms["build"])
	}
	// A port of this machine that is taken: nothing is started.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	taken := l.Addr().(*net.TCPAddr).Port
	starts := len(d.called("start"))
	spec.Ports = []Port{{Host: taken, Guest: 3000}}
	if _, err := m.Up(t.Context(), spec); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("the port %d of this machine", taken)) || len(d.called("start")) != starts {
		t.Errorf("a taken port: %v", err)
	}
	if got := PortsText([]Port{{Host: 8080, Guest: 3000}, {Host: 5432, Guest: 5432}}); got != "8080:3000,5432" {
		t.Errorf("PortsText: %s", got)
	}
}
