package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/vm"
)

func TestLaunchVMName(t *testing.T) {
	a := launchVMName("/Users/x/projects/My Project_2", "docker")
	if !strings.HasPrefix(a, "my-project-2-") || !strings.HasSuffix(a, "-docker") {
		t.Errorf("name: %s", a)
	}
	if b := launchVMName("/Users/y/projects/My Project_2", "docker"); a == b {
		t.Errorf("two folders of one name share a VM: %s", a)
	}
	long := launchVMName("/x/a-very-long-project-folder-name-indeed", "a-sixteen-ch-vm1")
	if len(long) > 40 {
		t.Errorf("%s: %d characters", long, len(long))
	}
	if n := launchVMName("/", "docker"); !strings.HasPrefix(n, "vm-") {
		t.Errorf("a folder with no name: %s", n)
	}
}

// A launch whose profile names a VM: planned without a side effect, its
// Docker reached through the launch's rules, its VM shown, and the
// command that starts it again among the outside commands.
func TestLaunchWithAVM(t *testing.T) {
	needFence(t)
	work := launchFixture(t)
	home := shortHome(t)
	vmTestProfile(t, home)
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/project", "vmtest"}, ruleFlags: ruleFlags{
		read:    readOwnBinary(t),
		domains: []string{"localhost:8080", "example.com"},
	}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	v := plan.vm
	if v == nil || v.block != "docker" || !v.docker || v.cloneImage != "" || !strings.Contains(v.image.Template, "docker-ce") || !strings.HasSuffix(v.name, "-docker") {
		t.Fatalf("vm: %+v", v)
	}
	if len(v.mounts) != 1 || v.mounts[0].Path != work || !v.mounts[0].Writable {
		t.Errorf("mounts: %+v", v.mounts)
	}
	// The hosts of its definition, of the profile's block and of the
	// launch's profile (domain_profiles = ["current"]), not its localhost.
	for host, from := range map[string]string{"registry-1.docker.io": `vm "docker"`, "ghcr.io": "profile", "example.com": "current"} {
		if !slices.Contains(v.allow, host) || v.from[host] != from {
			t.Errorf("%s comes from %q, want %q: %v", host, v.from[host], from, v.allow)
		}
	}
	if slices.Contains(v.allow, "localhost:8080") {
		t.Errorf("the VM got this machine's localhost: %v", v.allow)
	}
	// Nor the hosts of the agent ateam adds to a chat.
	chat, err := planLaunch(f, modeChat, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(chat.policy.Domains, "api.anthropic.com") || !slices.Equal(chat.vm.allow, v.allow) {
		t.Errorf("the VM of a chat reaches %v, of a run %v", chat.vm.allow, v.allow)
	}
	if !v.idleEver || v.idle.Minutes() != 30 {
		t.Errorf("idle stop: %v %v", v.idle, v.idleEver)
	}
	// Its ports, in the launch's line and in the skill; a VM with none
	// says so, and its skill has no section for them.
	if !slices.Equal(v.ports, []vm.Port{{Host: 8080, Guest: 3000}, {Host: 39496, Guest: 39496}}) ||
		!strings.Contains(v.describe(), "ports published on 127.0.0.1: 8080:3000,39496") ||
		!strings.Contains(v.portsSkill(), "`localhost:8080` on this machine reaches port 3000 of the VM") {
		t.Errorf("ports %v:\n%s\n%s", v.ports, v.describe(), v.portsSkill())
	}
	none := &launchVM{}
	if none.portsSkill() != "" || !strings.Contains(none.describe(), "no port published on this machine") {
		t.Errorf("a VM with no port: %q, %s", none.portsSkill(), none.describe())
	}
	socket := filepath.Join(home, "lima", v.name, "sock", "docker.sock")
	config := filepath.Join(home, "state", "vm", v.name, "docker")
	if goruntime.GOOS == "linux" {
		if !slices.Contains(pathsOfRules(plan.policy.Read), filepath.Dir(socket)) {
			t.Errorf("the folder of the VM's Docker socket is not readable: %v", pathsOfRules(plan.policy.Read))
		}
	} else if !slices.ContainsFunc(plan.policy.Sockets, func(r sandboxpolicy.Rule) bool { return r.Path == socket }) {
		t.Errorf("the VM's Docker socket is not the launch's: %v", pathsOfRules(plan.policy.Sockets))
	}
	// On Linux the folder of the socket, never the socket's file.
	v.os = "linux"
	connect, _, extra := v.grant(nil, nil, nil)
	if len(connect) != 0 || !slices.ContainsFunc(extra, func(r sandboxpolicy.LaunchRule) bool {
		return r.Kind == sandboxpolicy.LaunchRead && r.Path == filepath.Dir(socket)
	}) {
		t.Errorf("on Linux: sockets %v, rules %v", connect, extra)
	}
	v.os = ""
	env := map[string]string{}
	for _, e := range plan.policy.SetEnv {
		env[e.Name] = e.Value
	}
	if env["DOCKER_HOST"] != "unix://"+socket || env["DOCKER_CONFIG"] != config {
		t.Errorf("env: %v", env)
	}
	if !slices.Contains(pathsOfRules(plan.policy.Write), filepath.Join(config, "buildx")) {
		t.Errorf("buildx's folder is not writable: %v", pathsOfRules(plan.policy.Write))
	}
	entry, ok := plan.outside.Match([]string{vmUpCommand})
	if !ok || entry.Where != broker.Unsandboxed || !slices.Equal(entry.Run[1:], []string{"vm", "up", v.name}) {
		t.Errorf("the command that starts the VM again: %+v", entry)
	}
	// The ones that stop and describe it: the launch's VM, and no argument.
	// The stop names this launch, which is not one of the others that
	// lose the VM.
	for asked, run := range map[string][]string{
		vmStopCommand: {"vm", "stop", "--launch", strconv.Itoa(os.Getpid()), v.name},
		vmLsCommand:   {"vm", "ls", v.name},
	} {
		entry, ok := plan.outside.Match([]string{asked})
		if !ok || entry.Where != broker.Unsandboxed || entry.Open || !slices.Equal(entry.Run[1:], run) {
			t.Errorf("%s: %+v", asked, entry)
		}
		if _, ok := plan.outside.Match([]string{asked, "other-ffffff-docker"}); ok {
			t.Errorf("%s takes a name: another VM than the launch's", asked)
		}
	}
	// The command that runs a command in the VM: any arguments follow.
	in, ok := plan.outside.Match([]string{vmExecCommand, "sudo", "apt-get", "install", "-y", "jq"})
	if !ok || in.Where != broker.Unsandboxed || !in.Open || !slices.Equal(in.Run[1:], []string{"vm", "exec", v.name, "--", "sudo", "apt-get", "install", "-y", "jq"}) {
		t.Errorf("the command that runs a command in the VM: %+v", in)
	}
	var out bytes.Buffer
	plan.describe(&out)
	if !strings.Contains(out.String(), "vm         "+v.name+` (vm "docker"); its Docker given to the command; mounted: `+work+":w; network held to ") || !strings.Contains(out.String(), "stopped after 30m0s unused") {
		t.Errorf("the launch does not show its VM:\n%s", out.String())
	}
	if dirExists(filepath.Join(home, "lima")) || dirExists(filepath.Join(home, "state", "vm")) {
		t.Error("planning a launch made something of its VM")
	}
}

// vmTestProfile writes, as the user's config, a profile that gives the
// built-in Docker VM the working folder, a host and an idle stop.
func vmTestProfile(t *testing.T, home string) {
	t.Helper()
	text := `vm "docker" {
  idle_stop = "30m"
}
profile "vmtest" {
  use = ["capability/docker-no-mounts"]
  vm "docker" {
    mounts  = ["./:w"]
    domains = ["ghcr.io"]
    ports   = ["8080:3000", "39496"]
  }
}
`
	if err := os.WriteFile(filepath.Join(home, "ateam.hcl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The built-in capability/docker-project: the VM's Docker, with the
// working folder, writable. capability/docker, which said nothing of the
// folder, is refused with the two names.
func TestLaunchWithDockerProject(t *testing.T) {
	needFence(t)
	work := launchFixture(t)
	shortHome(t)
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/project", "capability/docker-project"}, ruleFlags: ruleFlags{read: readOwnBinary(t)}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	v := plan.vm
	if v == nil || !v.docker || !slices.Equal(v.mounts, []vm.Mount{{Path: work, Writable: true}}) || !v.seesWorkDir() {
		t.Fatalf("vm: %+v", v)
	}
	_, err = planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/project", "capability/docker"}}, modeRun, []string{"true"})
	if err == nil || !strings.Contains(err.Error(), `"capability/docker-project"`) || !strings.Contains(err.Error(), `"capability/docker-no-mounts"`) {
		t.Errorf("capability/docker: %v", err)
	}
}

// A working folder reached through a link is mounted under both paths:
// the one the shell names ($PWD) and the one it resolves to. A launch
// started later from the resolved path keeps the VM's mounts as they are.
func TestMountsOfALinkedFolder(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(root, "real", "proj"), filepath.Join(root, "link")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	typed := filepath.Join(link, "proj")
	t.Chdir(filepath.Join(typed, "sub"))
	if got := typedDir(real); got != typed {
		t.Errorf("typedDir from a folder under it: %q, want %q", got, typed)
	}
	if got := typedDir(filepath.Join(root, "other")); got != "" {
		t.Errorf("typedDir of a folder that is not above: %q", got)
	}
	mounts := withTypedPaths([]vm.Mount{{Path: real, Writable: true}, {Path: filepath.Join(real, "sub")}, {Path: "/opt/data"}}, real, typed)
	want := []vm.Mount{{Path: real, Writable: true}, {Path: filepath.Join(real, "sub")}, {Path: "/opt/data"},
		{Path: typed, Writable: true}, {Path: filepath.Join(typed, "sub")}}
	if !slices.Equal(mounts, want) {
		t.Errorf("mounts: %+v", mounts)
	}
	t.Chdir(real)
	if got := typedDir(real); got != "" {
		t.Errorf("typedDir from the resolved path: %q", got)
	}

	state := t.TempDir()
	v := &launchVM{machines: &vm.Machines{State: state}, name: "proj-000000-docker", workDir: real, mounts: mounts[:1]}
	if err := os.MkdirAll(v.dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	had := typed + ":w\n" + real + ":w\n"
	if err := os.WriteFile(v.mountsFile(), []byte(had), 0o600); err != nil {
		t.Fatal(err)
	}
	if stopped, err := v.syncMounts(t.Context()); err != nil || stopped || v.mountsText() != had {
		t.Errorf("a launch from the resolved path: stopped %v, %v, mounts %q", stopped, err, v.mountsText())
	}
}

func TestSeesWorkDir(t *testing.T) {
	for _, c := range []struct {
		mount string
		want  bool
	}{{"/a/b", true}, {"/a", true}, {"/a/b/c", false}, {"/a/bc", false}, {"/x", false}} {
		v := &launchVM{workDir: "/a/b", mounts: []vm.Mount{{Path: c.mount}}}
		if got := v.seesWorkDir(); got != c.want {
			t.Errorf("mount %s: sees /a/b = %v", c.mount, got)
		}
	}
	if got := describeMounts("/a:w\n/b\n"); got != "mounted: /a:w, /b" {
		t.Errorf("describeMounts: %q", got)
	}
	if got := describeMounts("\n"); got != "nothing of this machine mounted" {
		t.Errorf("describeMounts of none: %q", got)
	}
}

// The built-in capability/docker-no-mounts: the VM's Docker, no folder of this
// machine, never stopped for being unused.
func TestLaunchWithCapabilityDocker(t *testing.T) {
	needFence(t)
	launchFixture(t)
	shortHome(t)
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/project", "capability/docker-no-mounts"}, ruleFlags: ruleFlags{read: readOwnBinary(t)}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	v := plan.vm
	if v == nil || !v.docker || len(v.mounts) != 0 || v.seesWorkDir() || v.idleEver || !slices.Contains(v.allow, "cdn.alpinelinux.org") {
		t.Fatalf("vm: %+v", v)
	}
	// buildx asks for the token of a pull from inside the sandbox.
	if !slices.Equal(plan.policy.Domains, []string{"auth.docker.io"}) {
		t.Errorf("the command reaches %v", plan.policy.Domains)
	}
	// A VM whose block exports no Docker socket gives the launch none.
	v.docker = false
	if connect, env, extra := v.grant(nil, nil, nil); len(connect)+len(env)+len(extra) != 0 {
		t.Errorf("a VM with no Docker socket to give: %v %v %v", connect, env, extra)
	}
}

// A place with a VM: the place's own, not the session's.
func TestPlaceWithAVM(t *testing.T) {
	needFence(t)
	launchFixture(t)
	vmTestProfile(t, shortHome(t))
	where := "sandbox/ateam-fence/project,vmtest"
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/open"}, ruleFlags: ruleFlags{
		read:    readOwnBinary(t),
		outside: []string{"make test-docker @ " + where},
	}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	place := plan.broker.places[where]
	if plan.vm != nil || place == nil || place.vm == nil || place.vm.block != "docker" {
		t.Fatalf("launch vm %v, place %+v", plan.vm, place)
	}
	if _, ok := plan.outside.Match([]string{vmUpCommand}); ok {
		t.Error("a session with no VM of its own got the command that starts one")
	}
	if !slices.ContainsFunc(place.policy.SetEnv, func(e sandboxpolicy.EnvVar) bool { return e.Name == "DOCKER_HOST" }) ||
		slices.ContainsFunc(plan.policy.SetEnv, func(e sandboxpolicy.EnvVar) bool { return e.Name == "DOCKER_HOST" }) {
		t.Errorf("DOCKER_HOST: place %v, session %v", place.policy.SetEnv, plan.policy.SetEnv)
	}
	var out bytes.Buffer
	plan.describe(&out)
	if !strings.Contains(out.String(), "outside in "+where+": vm "+place.vm.name) {
		t.Errorf("the launch does not show the place's VM:\n%s", out.String())
	}
}

// `ateam vm up BLOCK --from VM`: a vm block's name is this folder's VM of
// that block, planned as a launch would, with a profile's additions when
// one is named. Another name keeps its meaning, a VM named so.
func TestFolderVMOfBlock(t *testing.T) {
	work := launchFixture(t)
	vmTestProfile(t, shortHome(t))
	t.Cleanup(func() { vmUpProfile = nil })

	v, err := folderVMOfBlock("docker")
	if err != nil || v == nil {
		t.Fatalf("a vm block: %+v, %v", v, err)
	}
	if v.name != launchVMName(work, "docker") || len(v.mounts) != 0 || len(v.ports) != 0 || !v.idleEver || slices.Contains(v.allow, "ghcr.io") {
		t.Errorf("the block's own lists: %s, mounts %v, ports %v, hosts %v", v.name, v.mounts, v.ports, v.allow)
	}
	if other, err := folderVMOfBlock("my-clone"); err != nil || other != nil {
		t.Errorf("a name that is no vm block: %+v, %v", other, err)
	}

	vmUpProfile = []string{"vmtest"}
	v, err = folderVMOfBlock("docker")
	if err != nil || v == nil {
		t.Fatalf("with a profile: %+v, %v", v, err)
	}
	if !slices.Equal(v.mounts, []vm.Mount{{Path: work, Writable: true}}) || !slices.Equal(v.ports, []vm.Port{{Host: 8080, Guest: 3000}, {Host: 39496, Guest: 39496}}) || !slices.Contains(v.allow, "ghcr.io") {
		t.Errorf("the profile's additions: mounts %v, ports %v, hosts %v", v.mounts, v.ports, v.allow)
	}
	vmUpProfile = []string{"dev/go"}
	if _, err := folderVMOfBlock("docker"); err == nil || !strings.Contains(err.Error(), `no vm "docker" block`) {
		t.Errorf("a profile with no vm block: %v", err)
	}
}

// A VM made from another VM on purpose is not said to be from another
// image than its block's.
func TestSayStaleNotOfAVMMadeFromAnother(t *testing.T) {
	launchFixture(t)
	shortHome(t)
	v, err := folderVMOfBlock("docker")
	if err != nil || v == nil {
		t.Fatalf("%+v, %v", v, err)
	}
	if err := os.MkdirAll(v.dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{v.imageFile(): "other-folder-docker\n", v.madeFromFile(): "other-folder-docker\n"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v.sayStale()
	if fileExists(v.staleFile()) {
		t.Error("a VM made from another on purpose was said to be from another image")
	}
	if err := os.Remove(v.madeFromFile()); err != nil {
		t.Fatal(err)
	}
	v.sayStale()
	if !fileExists(v.staleFile()) {
		t.Error("a VM from another image than its block's was not said so")
	}
}

// A port of this machine left to ateam ("0:GUEST_PORT"): the launch is
// told its number, with every published port, in a variable.
func TestLaunchWithAPortLeftToAteam(t *testing.T) {
	needFence(t)
	launchFixture(t)
	home := shortHome(t)
	text := `profile "vmtest" {
  use = ["capability/docker-no-mounts"]
  vm "docker" { ports = ["0:3000", "8080:80"] }
}
`
	if err := os.WriteFile(filepath.Join(home, "ateam.hcl"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/project", "vmtest"}, ruleFlags: ruleFlags{read: readOwnBinary(t)}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	v := plan.vm
	want := vm.AutoPorts(v.name, []vm.Port{{Guest: 3000}, {Host: 8080, Guest: 80}})
	if !slices.Equal(v.ports, want) || v.ports[0].Host == 0 {
		t.Fatalf("ports %v, want %v", v.ports, want)
	}
	env := map[string]string{}
	for _, e := range plan.policy.SetEnv {
		env[e.Name] = e.Value
	}
	if env["ATEAM_VM_PORT_3000"] != strconv.Itoa(want[0].Host) || env["ATEAM_VM_PORT_80"] != "8080" {
		t.Errorf("env: %v", env)
	}
	if !strings.Contains(v.portsSkill(), "`$ATEAM_VM_PORT_3000` is "+strconv.Itoa(want[0].Host)) {
		t.Errorf("the skill: %s", v.portsSkill())
	}
	// The command reaches its own VM's ports with no line in domains,
	// and the launch says so.
	for _, p := range want {
		if !slices.Contains(plan.policy.HostPorts, p.Host) {
			t.Errorf("port %d of this machine is not open to the command: %v", p.Host, plan.policy.HostPorts)
		}
	}
	if !slices.ContainsFunc(plan.policy.Warnings, func(w string) bool {
		return strings.Contains(w, "localhost:"+strconv.Itoa(want[0].Host)) && strings.Contains(w, "localhost:8080") && strings.Contains(w, v.name)
	}) {
		t.Errorf("no warning for the VM's ports: %v", plan.policy.Warnings)
	}
}
