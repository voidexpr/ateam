package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/config"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/testenv"
	"github.com/fencesandbox/fence/pkg/fence"
)

// shortHome makes a user directory with a short path and returns it: the
// broker's socket path has a small limit.
func shortHome(t *testing.T) string {
	t.Helper()
	layer := testenv.ShortTempDir(t, "ah")
	t.Setenv(runtime.HomeEnv, layer)
	return layer
}

// outside_commands is a profile list like the others: it adds up across
// `use` and the command line, each entry with its origin, and is shown
// and saved with the profile.
func TestOutsideCommandsOfALaunch(t *testing.T) {
	needFence(t)
	launchFixture(t)
	layer := shortHome(t)
	if err := os.MkdirAll(filepath.Join(layer, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	hcl := `profile "tests" {
  outside_commands = ["true @ unsandboxed", "notes => cat /etc/hosts @ unsandboxed"]
}
profile "dev" {
  use = ["sandbox/ateam-fence/open", "tests"]
  outside_commands = ["true @ unsandboxed", "env @ unsandboxed"]
}
`
	if err := os.WriteFile(filepath.Join(layer, "profiles", "dev.hcl"), []byte(hcl), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &launchFlags{profiles: []string{"dev"}, ruleFlags: ruleFlags{read: readOwnBinary(t), outside: []string{"cat /etc/hosts @ unsandboxed"}}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.outside.Asked(), []string{"true", "notes", "env", "cat /etc/hosts"}; !slices.Equal(got, want) {
		t.Fatalf("outside commands = %v, want %v", got, want)
	}
	// The launch has a broker, its socket is in the policy, and the
	// sandboxed command is told where it is. Planning creates nothing.
	if plan.broker == nil || len(plan.policy.Sockets) != 1 || plan.policy.Sockets[0].Path != plan.broker.socket {
		t.Fatalf("broker %+v, policy sockets %v", plan.broker, plan.policy.Sockets)
	}
	if !strings.HasPrefix(plan.broker.socket, filepath.Join(layer, "state", "sandbox")+string(filepath.Separator)) {
		t.Errorf("without a project the socket is in the user directory, got %s", plan.broker.socket)
	}
	if _, err := os.Stat(plan.broker.dir); err == nil {
		t.Error("planning a launch created the broker's folder")
	}
	argv, err := plan.wrapped(t.Context(), filepath.Join(t.TempDir(), "fence.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(argv, broker.SocketEnv+"="+plan.broker.socket) {
		t.Errorf("the command line does not carry the socket: %v", argv)
	}
	sources := map[string]string{}
	for _, e := range plan.outside {
		sources[e.Text] = e.Source
	}
	if sources["true @ unsandboxed"] != "tests" || sources["env @ unsandboxed"] != "dev" || sources["cat /etc/hosts @ unsandboxed"] != "command line" {
		t.Errorf("origins = %v", sources)
	}

	var out bytes.Buffer
	plan.describe(&out)
	for _, want := range []string{"outside    notes => cat /etc/hosts @ unsandboxed (tests)", "outside    cat /etc/hosts @ unsandboxed (command line)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the launch does not show %q:\n%s", want, out.String())
		}
	}

	if err := saveProfile("saved", f); err != nil {
		t.Fatal(err)
	}
	saved, err := planLaunch(&launchFlags{profiles: []string{"saved"}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.outside.Asked(), plan.outside.Asked()) {
		t.Errorf("after save: %v", saved.outside.Asked())
	}

	for name, entry := range map[string]string{
		"a program that does not exist": "no-such-program-here x @ unsandboxed",
		"a wildcard in the middle":      "go * test @ unsandboxed",
		"two commands for one":          "notes => cat /etc/passwd @ unsandboxed",
		"nowhere to run":                "true",
		"a profile with no sandbox":     "true @ default",
		"a profile that does not exist": "true @ no/such",
	} {
		f := &launchFlags{profiles: []string{"dev"}, ruleFlags: ruleFlags{read: readOwnBinary(t), outside: []string{entry}}}
		if _, err := planLaunch(f, modeRun, []string{"true"}); err == nil {
			t.Errorf("%s (%q) must be refused when the launch is planned", name, entry)
		}
	}
}

// A program the sandboxed command can write, outside the working folder,
// could be replaced and then run outside: the launch says so.
func TestReplaceableOutsideProgram(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	bin := filepath.Join(home, "bin")
	for _, dir := range []string{bin, filepath.Join(work, "scripts")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(bin, "mytool"), filepath.Join(work, "scripts", "check")} {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Join(work, "scripts")+string(os.PathListSeparator)+os.Getenv("PATH"))
	list, err := broker.ParseList([]string{"mytool run @ unsandboxed", "check @ unsandboxed", "true @ unsandboxed"}, func(string) string { return "p" })
	if err != nil {
		t.Fatal(err)
	}
	policy := &sandboxpolicy.Policy{WorkDir: work, Write: []sandboxpolicy.Rule{{Path: bin, Source: "dev/tools"}}}
	warnings := replaceableWarnings(list, policy)
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"mytool run @ unsandboxed"`) || !strings.Contains(warnings[0], bin) || !strings.Contains(warnings[0], "dev/tools") {
		t.Errorf("warnings = %q", warnings)
	}

	// Any arguments and no sandbox: said before the launch starts.
	open, err := broker.ParseList([]string{"true * @ unsandboxed", "check @ unsandboxed"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	warnings = outsideWarnings(open, &sandboxpolicy.Policy{WorkDir: work})
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"true * @ unsandboxed"`) || !strings.Contains(warnings[0], "any arguments") {
		t.Errorf("warnings for an open entry = %q", warnings)
	}
}

func TestOutsideWithoutABroker(t *testing.T) {
	t.Setenv(broker.SocketEnv, "")
	t.Setenv(sandboxpolicy.InSandboxEnv, "1")
	if err := runOutside([]string{"true"}); err == nil || !strings.Contains(err.Error(), "allows no outside command") {
		t.Errorf("inside a sandbox with no broker: %v", err)
	}
	if err := runOutside(nil); err == nil {
		t.Error("inside a sandbox with no broker, listing must say so")
	}
}

// An entry with a profile runs in a sandbox of its own: planned with the
// launch, its backend profile written when the broker starts, and the
// command started through the backend from the folder it was asked from.
func TestOutsideCommandInItsOwnSandbox(t *testing.T) {
	needFence(t)
	work := launchFixture(t)
	shortHome(t)
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/open"}, ruleFlags: ruleFlags{
		read:    readOwnBinary(t),
		exclude: []string{"/etc/hosts"},
		outside: []string{"hosts => cat /etc/hosts @ sandbox/ateam-fence/open,dev/go", "env * @ sandbox/ateam-fence/open,dev/go", "true @ unsandboxed"},
	}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	place := plan.broker.places["sandbox/ateam-fence/open,dev/go"]
	if len(plan.broker.places) != 1 || place == nil {
		t.Fatalf("places = %v", plan.broker.places)
	}
	// Its own rules: not the session's exclude, and no broker of its own.
	if _, excluded := place.policy.Excluded("/etc/hosts"); excluded || len(place.policy.Sockets) != 0 {
		t.Errorf("the place has the session's rules: excludes %v, sockets %v", place.policy.Exclude, place.policy.Sockets)
	}
	if _, err := os.Stat(place.file); err == nil {
		t.Error("planning wrote the backend profile of the place")
	}
	var out bytes.Buffer
	plan.describe(&out)
	if !strings.Contains(out.String(), "outside in sandbox/ateam-fence/open,dev/go: its own ateam-fence sandbox") {
		t.Errorf("the launch does not show the place:\n%s", out.String())
	}

	if err := plan.broker.begin(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(place.file); err != nil {
		t.Errorf("the backend profile of the place: %v", err)
	}
	entry, _ := plan.outside.Match([]string{"hosts"})
	sub := filepath.Join(work, "sub")
	cmd, err := plan.broker.command(entry, sub)
	if err != nil || cmd == nil || cmd.Dir != work || !slices.Contains(cmd.Args, "fence-exec") || !slices.Contains(cmd.Args, place.file) {
		t.Fatalf("command = %+v", cmd)
	}
	if n := len(cmd.Args); !slices.Equal(cmd.Args[n-6:], []string{"/bin/sh", "-c", `cd "$0" && exec "$@"`, sub, "cat", "/etc/hosts"}) {
		t.Errorf("command line ends with %v", cmd.Args[n-6:])
	}
	plain, _ := plan.outside.Match([]string{"true"})
	if cmd, err := plan.broker.command(plain, work); plain.Where != broker.Unsandboxed || cmd != nil || err != nil {
		t.Errorf("an unsandboxed entry got a place: %+v", plain)
	}
	plan.broker.end(nil)
	if _, err := os.Stat(place.file); err == nil {
		t.Error("the backend profile of the place outlives the broker")
	}
}

// An entry with a Docker profile runs in a container built as for an
// unattended run, without what is an agent's, from the folder in the
// container that is the folder it was asked from.
func TestOutsideCommandInADockerContainer(t *testing.T) {
	launchFixture(t)
	base := testenv.ShortTempDir(t, "dk")
	home := testHome(t, base)
	proj := filepath.Join(base, "proj")
	if err := os.MkdirAll(filepath.Join(proj, ".ateam"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := &root.ResolvedEnv{HomeDir: home, Layers: []string{home}, ProjectDir: filepath.Join(proj, ".ateam"), WorkDir: proj, SourceDir: proj, Config: &config.Config{}}
	cfg, err := runtime.Load(env.Layers)
	if err != nil {
		t.Fatal(err)
	}
	list, err := broker.ParseList([]string{"lint * => npm run lint @ docker"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := planOutsideBroker(cfg, nil, list, home, "", proj, "p", currentLaunch{}); err == nil || !strings.Contains(err.Error(), "needs a project") {
		t.Errorf("a Docker place without a project: %v", err)
	}
	o, _, err := planOutsideBroker(cfg, env, list, home, env.ProjectDir, proj, "p", currentLaunch{})
	if err != nil {
		t.Fatal(err)
	}
	place := o.places["docker"]
	if place == nil || place.docker == nil {
		t.Fatalf("places = %+v", o.places)
	}
	entry, _ := list.Match([]string{"lint", "--fix"})
	cmd, err := o.command(entry, filepath.Join(proj, "web"))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(cmd.Args, " ")
	if !strings.HasPrefix(line, "docker run --rm -i ") || !strings.Contains(line, "-v "+proj+":/workspace:ro") {
		t.Errorf("command line = %s", line)
	}
	for _, agents := range []string{"ATEAM_HOME", ".credentials.json", "/usr/local/bin/ateam", home} {
		if strings.Contains(line, agents) {
			t.Errorf("the container has what is an agent's (%s): %s", agents, line)
		}
	}
	if n := len(cmd.Args); !slices.Equal(cmd.Args[n-8:], []string{"/bin/sh", "-c", `cd "$0" && exec "$@"`, "/workspace/web", "npm", "run", "lint", "--fix"}) {
		t.Errorf("command line ends with %v", cmd.Args[n-8:])
	}
	if _, err := o.command(entry, base); err == nil {
		t.Error("a folder outside the project must be refused")
	}

	// A launch started below the project root: the container's working
	// folder is the launch's, the root, not where ateam was started.
	below := *env
	below.WorkDir = filepath.Join(proj, "web")
	if o, _, err = planOutsideBroker(cfg, &below, list, home, env.ProjectDir, proj, "p", currentLaunch{}); err != nil {
		t.Fatal(err)
	}
	if cmd, err = o.command(entry, filepath.Join(proj, "web")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Args, "/workspace/web") || !strings.Contains(strings.Join(cmd.Args, " "), "-v "+proj+":/workspace:ro") {
		t.Errorf("started below the root: %v", cmd.Args)
	}

	// A container enforces no file or network rule: a profile that has
	// some is refused, not run without them.
	ruled, err := broker.ParseList([]string{"lint @ docker,dev/go"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := planOutsideBroker(cfg, env, ruled, home, env.ProjectDir, proj, "p", currentLaunch{}); err == nil {
		t.Error("a Docker place with file rules must be refused")
	}
}

// The built-in tools/ps sends ps outside the sandbox on macOS only, and
// draws no warning for its open entry: the broker guards its arguments.
func TestBuiltinPsProfile(t *testing.T) {
	needFence(t)
	launchFixture(t)
	shortHome(t)
	// sandbox/BACKEND/open uses tools/ps.
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/open"}, ruleFlags: ruleFlags{read: readOwnBinary(t)}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil || len(plan.outside) != 0 || plan.broker != nil {
		t.Fatalf("where ps runs in the sandbox (Linux) the entry is left out: %v, %v", plan.outside.Asked(), err)
	}
	if goruntime.GOOS != "darwin" {
		return
	}
	runtime.HostOS = "macos"
	if plan, err = planLaunch(f, modeRun, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	if got := plan.outside.Asked(); !slices.Equal(got, []string{"ps *"}) || plan.outside[0].Run[0] != "/bin/ps" || plan.broker == nil {
		t.Fatalf("outside commands = %v, broker %v", got, plan.broker)
	}
	for _, warning := range outsideWarnings(plan.outside, plan.policy) {
		if strings.Contains(warning, "any arguments") {
			t.Errorf("the built-in ps entry draws a warning: %s", warning)
		}
	}
	// The same entry written by a user is warned about.
	own, err := broker.ParseList([]string{"ps * @ unsandboxed"}, func(string) string { return "mine" })
	if err != nil || len(outsideWarnings(own, plan.policy)) == 0 {
		t.Errorf("an open unsandboxed entry of a user's profile is said: %v", err)
	}
	// `ateam run -- ps aux` reaches the shim: the command keeps its name.
	f.read = readOwnBinary(t)
	direct, err := planLaunch(f, modeRun, []string{"ps", "aux"})
	if err != nil {
		t.Fatal(err)
	}
	argv, err := direct.wrapped(t.Context(), filepath.Join(t.TempDir(), "fence.json"))
	if err != nil || !slices.Equal(argv[len(argv)-2:], []string{"ps", "aux"}) {
		t.Errorf("the command line ends with %v, want ps aux: %v", argv[max(0, len(argv)-2):], err)
	}
	// A socket path too long for the system: the launch goes on without ps.
	t.Setenv(runtime.HomeEnv, filepath.Join(os.Getenv("HOME"), strings.Repeat("deep/", 20)))
	if plan, err = planLaunch(f, modeRun, []string{"true"}); err != nil || plan.broker != nil || len(plan.outside) != 0 {
		t.Errorf("a long socket path drops ps and nothing else: %v, %v", plan, err)
	}
}

// dev/ios sends Xcode's builds, the simulators and the devices outside
// the sandbox, with the folders of the home Xcode writes readable, and
// SwiftPM to a sandbox of its own with --disable-sandbox added. On Linux
// there is no xcodebuild: the launch is refused, not planned without it.
func TestBuiltinXcodeProfiles(t *testing.T) {
	needFence(t)
	launchFixture(t)
	shortHome(t)
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/project", "dev/ios"}, ruleFlags: ruleFlags{read: readOwnBinary(t)}}
	plan, err := planLaunch(f, modeChat, nil)
	if goruntime.GOOS != "darwin" {
		if err == nil || !strings.Contains(err.Error(), "xcodebuild is not a program in PATH") {
			t.Errorf("dev/ios without xcodebuild: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"xcodebuild *", "swift build *", "swift test *", "swift run *", "swift package *", "xcrun simctl *", "xcrun devicectl *", "open -a Simulator"}
	if got := plan.outside.Asked(); !slices.Equal(got, want) || plan.broker == nil {
		t.Fatalf("outside commands = %v, broker %v", got, plan.broker)
	}
	if got := plan.outside.Names(); !slices.Equal(got, []string{"xcodebuild", "swift", "xcrun", "open"}) {
		t.Errorf("shims = %v", got)
	}
	has := func(rules []sandboxpolicy.Rule, path string) bool {
		return slices.ContainsFunc(rules, func(r sandboxpolicy.Rule) bool { return r.Path == path })
	}
	home := os.Getenv("HOME")
	for _, dir := range []string{"Library/Developer/Xcode/DerivedData", "Library/Developer/CoreSimulator/Devices", "Library/Logs/DiagnosticReports"} {
		if path := filepath.Join(home, dir); !has(plan.policy.Read, path) {
			t.Errorf("%s is not readable: %v", path, plan.policy.Read)
		}
	}
	// Each open unsandboxed entry is said at the launch: what it runs is
	// the project's code, with the user's access. SwiftPM's are sandboxed.
	var open int
	for _, warning := range outsideWarnings(plan.outside, plan.policy) {
		if strings.Contains(warning, "any arguments") {
			open++
		}
	}
	if open != 3 {
		t.Errorf("%d warnings for the open entries, want 3", open)
	}
	// xcrun with another tool, swift with another subcommand: the real
	// program, in the session's sandbox.
	for _, argv := range [][]string{{"xcrun", "swiftc", "-v"}, {"swift", "--version"}} {
		if _, ok := plan.outside.Match(argv); ok {
			t.Errorf("%v must not run outside the sandbox", argv)
		}
	}

	// SwiftPM: --disable-sandbox before the caller's arguments, in a
	// sandbox of its own that writes SwiftPM's folders; the session does not.
	entry, ok := plan.outside.Match([]string{"swift", "build", "-c", "release"})
	if !ok || !slices.Equal(entry.Run, []string{"swift", "build", "--disable-sandbox", "-c", "release"}) {
		t.Fatalf("swift build runs %v", entry.Run)
	}
	place := plan.broker.places[entry.Where]
	if place == nil || place.policy == nil {
		t.Fatalf("no sandbox for %s: %v", entry.Where, plan.broker.places)
	}
	cache := filepath.Join(home, "Library/Caches/org.swift.swiftpm")
	if !has(place.policy.Write, cache) || has(plan.policy.Write, cache) {
		t.Errorf("SwiftPM's cache: written by its place %v, by the session %v", has(place.policy.Write, cache), has(plan.policy.Write, cache))
	}
}

// `current` is the profile of the launch with its flags, and without what
// ateam adds for the agent; the flags after it add to that place alone.
func TestOutsideCommandWithTheCurrentProfile(t *testing.T) {
	needFence(t)
	work := launchFixture(t)
	shortHome(t)
	home := os.Getenv("HOME")
	at := func(path string) string { return filepath.Join(home, path) }
	const plain = "true one @ current"
	const more = "true two @ current,dev/go --domain api.example.com --read ~/.config/gh --write ./out --read ~/closed"
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/project"}, ruleFlags: ruleFlags{
		read: append(readOwnBinary(t), "~/notes"), exclude: []string{"~/closed"}, denied: []string{"bad.example.com"},
		domains: []string{"one.example.com"}, outside: []string{plain, more, "true three @ sandbox/ateam-fence/project --domain two.example.com"}}}
	plan, err := planLaunch(f, modeChat, nil)
	if err != nil {
		t.Fatal(err)
	}
	place := func(asked string) *outsidePlace {
		t.Helper()
		entry, ok := plan.outside.Match([]string{"true", asked})
		if !ok || plan.broker.places[entry.Where] == nil {
			t.Fatalf("no place for %q: %v", asked, plan.broker.places)
		}
		return plan.broker.places[entry.Where]
	}

	same := place("one").policy
	if !slices.Equal(same.Domains, []string{"one.example.com"}) || !slices.Contains(rulePaths(same.Read), at("notes")) || !slices.Contains(rulePaths(same.Exclude), at("closed")) {
		t.Errorf("current has the launch's flags: domains %v, read %v, exclude %v", same.Domains, same.Read, same.Exclude)
	}
	if !slices.Contains(same.DeniedDomains, "bad.example.com") {
		t.Errorf("denied = %v", same.DeniedDomains)
	}
	if slices.Contains(rulePaths(same.Write), at(".claude")) || len(same.Services) != 0 || len(same.Sockets) != 0 {
		t.Errorf("current is without the agent's files, the clipboard and a broker: write %v, services %v, sockets %v", same.Write, same.Services, same.Sockets)
	}

	extra := place("two")
	for _, path := range []string{at("notes"), at(".config/gh"), at("closed")} {
		if !slices.Contains(rulePaths(extra.policy.Read), path) || slices.Contains(rulePaths(extra.policy.Exclude), path) {
			t.Errorf("%s is not open in the place", path)
		}
	}
	for _, path := range []string{filepath.Join(work, "out"), at("go/pkg")} {
		if !slices.Contains(rulePaths(extra.policy.Write), path) {
			t.Errorf("%s is not writable in the place: %v", path, extra.policy.Write)
		}
	}
	if !slices.Contains(extra.policy.Domains, "api.example.com") || !slices.Contains(extra.policy.Domains, "one.example.com") {
		t.Errorf("domains = %v", extra.policy.Domains)
	}
	if lines := extra.replacing(); len(lines) != 1 || !strings.HasPrefix(lines[0], "--read ~/.config/gh replaces exclude ") {
		t.Errorf("what the flags replaced: %q", lines)
	}
	// The session has none of it.
	if slices.Contains(plan.policy.Domains, "api.example.com") || slices.Contains(rulePaths(plan.policy.Read), at(".config/gh")) {
		t.Error("the flags of a place reached the session")
	}
	if got := place("three").policy.Domains; !slices.Equal(got, []string{"two.example.com"}) {
		t.Errorf("flags without current: domains %v", got)
	}

	for _, bad := range []string{
		"true @ current --no-such-flag x", "true @ current --domain", "true @ current --domain a.com b.com",
		"true @ current --outside-command x", "true @ current,no-such-profile",
	} {
		f.outside = []string{bad}
		if _, err := planLaunch(f, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "outside command") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// sandbox-refusals (capability/dev-logs) shows the refusals of its own
// launch under ateam-fence: the entry runs this ateam with the tag of this
// process, which the ateam that holds the sandbox is given too. Under
// nono, which does not tag its refusals, it shows every sandbox's.
func TestSandboxRefusalsOfOneLaunch(t *testing.T) {
	if goruntime.GOOS != "darwin" {
		t.Skip("capability/dev-logs is macOS's")
	}
	needFence(t)
	launchFixture(t)
	shortHome(t)
	runtime.HostOS = "macos"
	self, err := ownExecutable()
	if err != nil {
		t.Fatal(err)
	}
	asked := []string{"sandbox-refusals"}
	tag := func(backend string) string {
		t.Helper()
		plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend + "/open", "capability/dev-logs"}}, modeRun, asked)
		if err != nil {
			t.Fatal(err)
		}
		entry, ok := plan.outside.Match(asked)
		if !ok || entry.Open || len(entry.Run) != 4 || !slices.Equal(entry.Run[:3], []string{self, sandboxRefusalsCommand, "--tag"}) {
			t.Fatalf("%s: sandbox-refusals runs %q", backend, entry.Run)
		}
		if backend == runtime.ContainerTypeFence {
			argv, err := plan.wrapped(t.Context(), filepath.Join(t.TempDir(), "fence.json"))
			if i := slices.Index(argv, "--refusal-tag"); err != nil || i < 0 || argv[i+1] != fence.SessionSuffix() {
				t.Errorf("the sandbox is not given this process's tag: %q, %v", argv, err)
			}
		}
		return entry.Run[3]
	}
	if got := tag(runtime.ContainerTypeFence); got != fence.SessionSuffix() || got == "" {
		t.Errorf("ateam-fence: tag %q, want %q", got, fence.SessionSuffix())
	}
	if got := tag(runtime.ContainerTypeNono); got != "" {
		t.Errorf("nono: tag %q", got)
	}
}

// `ateam` as the program of an unsandboxed entry is the ateam of the
// launch, whatever PATH holds; in a place of its own it is the place's.
func TestOutsideCommandAteamIsThisAteam(t *testing.T) {
	self, err := ownExecutable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	list, err := outsideCommands(&runtime.ProfileConfig{OutsideCommands: []string{"refusals => ateam _sandbox-refusals --tag '' @ unsandboxed"}}, runner.TemplateVars{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{self, "_sandbox-refusals", "--tag", ""}; !slices.Equal(list[0].Run, want) {
		t.Errorf("runs %q, want %q", list[0].Run, want)
	}
	if _, err := outsideCommands(&runtime.ProfileConfig{OutsideCommands: []string{"ateam version @ tools/gh"}}, runner.TemplateVars{}); err == nil {
		t.Error("ateam in a place of its own was not looked up in PATH")
	}
}
