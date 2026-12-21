package sandboxpolicy

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// testIn is an Input with the rules of the launch's profile ("mine") as
// path lists: Read and Exclude are the includes and the excludes of its
// read filter, Write the includes of its write filter. The profile is an
// open one, as sandbox/BACKEND/open is: reading is closed by default, it
// reads the home and writes the working folder, and it uses a profile that
// describes a backend ("system": /usr, /bin and /opt readable on its own),
// unless native is set.
type testIn struct {
	Input
	Read    []string
	Write   []string
	Exclude []string
	native  bool
	// closed: as sandbox/BACKEND is, reading closed by default and nothing
	// else of the open profile.
	closed bool
}

func (in testIn) build() (*Policy, error) {
	var read, write []string
	switch {
	case in.closed:
		read = []string{"exclude /"}
	case !in.native:
		read, write = []string{"exclude /", "include ~"}, []string{"include ."}
	}
	for _, path := range in.Read {
		read = append(read, "include "+path)
	}
	for _, path := range in.Exclude {
		read = append(read, "exclude "+path)
	}
	for _, path := range in.Write {
		write = append(write, "include "+path)
	}
	input := in.Input
	mine := ProfileFilters{Read: strings.Join(read, "\n"), Write: strings.Join(write, "\n")}
	profiles := map[string]ProfileFilters{}
	if !in.native || in.closed {
		goos := in.GOOS
		if goos == "" {
			goos = runtime.GOOS
		}
		mine.Use = []string{"system"}
		software := backendSoftware[in.Backend]
		if software == "" {
			software = "test"
		}
		profiles["system"] = ProfileFilters{Backend: software + " 1 " + goos, Read: "/usr\n/bin\n/opt"}
	}
	profiles["mine"] = mine
	for name, p := range in.Filters.Profiles {
		profiles[name] = p
	}
	input.Filters.Profiles = profiles
	input.Profiles = append([]string{"mine"}, in.Profiles...)
	return Build(input)
}

// flag is a command-line path flag as a launch rule.
func flag(kind, path string) LaunchRule {
	return LaunchRule{Kind: kind, Path: path, Source: "command line", Flag: "--" + kind + " " + path}
}

func testInput(t *testing.T) testIn {
	t.Helper()
	// Resolved, as a real home is: the temp folder is reached through a link.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(home, "proj")
	if err := os.MkdirAll(filepath.Join(work, ".ateam", "runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"ateam.hcl", "notes.md"} {
		if err := os.WriteFile(filepath.Join(work, ".ateam", f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return testIn{Input: Input{
		Name: "proj", Home: home, WorkDir: work,
		AteamHome: filepath.Join(home, ".ateam"), ProjectDir: filepath.Join(work, ".ateam"),
	}}
}

func paths(rules []Rule) []string {
	var out []string
	for _, r := range rules {
		out = append(out, r.Path)
	}
	return out
}

func TestBuildExpandsAndAddsAteamRules(t *testing.T) {
	in := testInput(t)
	in.Write = []string{"~/go/pkg"}
	in.Exclude = []string{"~/.ssh", "/Volumes"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Write); !slices.Equal(got, []string{in.WorkDir, filepath.Join(in.Home, "go/pkg")}) {
		t.Errorf("write = %v", got)
	}
	ex := paths(p.Exclude)
	for _, want := range []string{
		filepath.Join(in.Home, ".ssh"), "/Volumes", in.AteamHome,
		filepath.Join(in.ProjectDir, "ateam.hcl"),
		filepath.Join(in.ProjectDir, "state.sqlite"), // closed before it exists
		filepath.Join(in.ProjectDir, "notes.md"),     // an entry ateam does not know
	} {
		if !slices.Contains(ex, want) {
			t.Errorf("exclude lacks %s: %v", want, ex)
		}
	}
	for _, open := range ateamOpen {
		if slices.Contains(ex, filepath.Join(in.ProjectDir, open)) {
			t.Errorf(".ateam/%s must stay reachable", open)
		}
	}
}

func TestBuildRefusesWhatItCannotResolve(t *testing.T) {
	in := testInput(t)
	in.Profiles = []string{"nope"}
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("an unknown profile must be refused, got %v", err)
	}
	in = testInput(t)
	in.WorkDir = in.Home
	if _, err := in.build(); err == nil {
		t.Error("running in the home must be refused")
	}
	for _, path := range []string{"~", "/"} {
		in = testInput(t)
		in.Write = []string{path}
		if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "writable") {
			t.Errorf("a write filter that includes %s must be refused, got %v", path, err)
		}
	}
}

// Between the rules of the filters the library decides: a longer path is
// a carve-out, the same path is an error. A grant of exactly a path ateam
// excludes itself still reopens it.
func TestGrantsAgainstExcludes(t *testing.T) {
	in := testInput(t)
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"~/.ssh/config"}
	in.Write = []string{in.ProjectDir + "/state.sqlite"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	ex := paths(p.Exclude)
	if !slices.Contains(ex, filepath.Join(in.Home, ".ssh")) {
		t.Error("a grant inside an excluded folder keeps the folder excluded")
	}
	if slices.Contains(ex, filepath.Join(in.ProjectDir, "state.sqlite")) {
		t.Error("an explicit grant reopens one of ateam's own rules")
	}

	in.Read = []string{"~/.ssh"}
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "contradiction") {
		t.Errorf("a read of exactly an excluded path is a contradiction, got %v", err)
	}
}

func TestRenderNono(t *testing.T) {
	in := testInput(t)
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"~/.ssh/config", "~/.zshrc"}
	in.Write = []string{"~/go/pkg"}
	in.Domains = []string{"proxy.golang.org", "api.anthropic.com"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	info := NonoInfo{Blocked: []string{filepath.Join(in.Home, ".zshrc"), filepath.Join(in.Home, ".aws")}}
	prof, err := RenderNono(p, info, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	fs := prof.Filesystem
	if !slices.Contains(fs.Read, in.Home) {
		t.Errorf("the home is one read grant: %v", fs.Read)
	}
	if !slices.Contains(fs.Deny, filepath.Join(in.Home, ".ssh")) || !slices.Contains(fs.Deny, in.AteamHome) {
		t.Errorf("deny = %v", fs.Deny)
	}
	// What nono blocks and the policy does not exclude is lifted (.aws,
	// .zshrc); a grant inside an excluded folder is reopened (.ssh/config).
	want := []string{filepath.Join(in.Home, ".aws"), filepath.Join(in.Home, ".ssh/config"), filepath.Join(in.Home, ".zshrc")}
	if !slices.Equal(fs.BypassProtection, want) {
		t.Errorf("bypass = %v, want %v", fs.BypassProtection, want)
	}
	p.Exclude = append(p.Exclude, Rule{Path: filepath.Join(in.Home, ".aws")})
	if again, _ := RenderNono(p, info, "darwin"); slices.Contains(again.Filesystem.BypassProtection, filepath.Join(in.Home, ".aws")) {
		t.Error("an excluded path must stay blocked")
	}
	if prof.Network.Block || !slices.Equal(prof.Network.AllowDomain, []string{"api.anthropic.com", "proxy.golang.org"}) {
		t.Errorf("network = %+v", prof.Network)
	}
	if !prof.AllowParentOfProtected || prof.Workdir.Access != "readwrite" {
		t.Errorf("profile = %+v", prof)
	}

	p.Domains = nil
	prof, _ = RenderNono(p, info, "darwin")
	if !prof.Network.Block || len(prof.Network.OpenPort) != 0 {
		t.Errorf("no domain must close the network, got %+v", prof.Network)
	}
	if _, err := RenderNono(p, info, "linux"); err == nil {
		t.Error("Linux must be refused until the listing walk is ported")
	}
}

// The rendered profile must be one the installed nono accepts.
func TestNonoAcceptsRenderedProfile(t *testing.T) {
	nono, err := exec.LookPath("nono")
	if err != nil {
		t.Skip("nono not installed")
	}
	in := testInput(t)
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"~/.ssh/config"}
	in.Write = []string{"~/go/pkg"}
	in.Domains = []string{"api.anthropic.com", "*.github.com"}
	// A socket rule too: nono wants the socket to exist.
	sock := filepath.Join(in.ProjectDir, "state", "broker.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("cannot serve a socket here: %v", err)
	}
	defer listener.Close()
	in.Sockets = []string{sock}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	info, err := QueryNono(ctx, nono)
	if err != nil {
		t.Skipf("nono cannot be queried here: %v", err)
	}
	if len(info.Blocked) == 0 {
		t.Error("nono reports no required deny")
	}
	for _, domains := range [][]string{in.Domains, nil} {
		p.Domains = domains
		prof, err := RenderNono(p, info, "darwin")
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "profile.json")
		if err := WriteNonoProfile(ctx, nono, prof, dest); err != nil {
			t.Errorf("domains %v: %v", domains, err)
		}
	}
}

func TestExcludeCoversLinkTarget(t *testing.T) {
	in := testInput(t)
	real := filepath.Join(in.Home, "synced", ".ssh")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(in.Home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"~/.ssh"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(real)
	if ex := paths(p.Exclude); !slices.Contains(ex, filepath.Join(in.Home, ".ssh")) || !slices.Contains(ex, resolved) {
		t.Errorf("exclude must hold the link and its target: %v", ex)
	}
}

func TestGitGuard(t *testing.T) {
	dir := t.TempDir()
	if _, ok := SnapshotGit(dir); ok {
		t.Error("no .git folder: nothing to guard")
	}
	hooks := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(".git/config", "[core]\n")
	write(".git/hooks/pre-commit.sample", "#!/bin/sh\n")
	g, ok := SnapshotGit(dir)
	if !ok {
		t.Fatal("a .git folder must be guarded")
	}
	if changed := g.Changed(); len(changed) != 0 {
		t.Errorf("nothing changed yet: %v", changed)
	}
	backup := t.TempDir()
	if err := g.Backup(backup); err != nil {
		t.Fatal(err)
	}
	write(".git/config", "[core]\n\tpager = evil\n")
	write(".git/hooks/post-checkout", "#!/bin/sh\nevil\n")
	if err := os.Remove(filepath.Join(hooks, "pre-commit.sample")); err != nil {
		t.Fatal(err)
	}
	want := []string{".git/config (modified)", ".git/hooks/post-checkout (added)", ".git/hooks/pre-commit.sample (removed)"}
	if got := g.Changed(); !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
	if data, err := os.ReadFile(filepath.Join(backup, ".git", "config")); err != nil || string(data) != "[core]\n" {
		t.Errorf("backup of .git/config = %q, %v", data, err)
	}
}

// A grant written through a link reopens a rule on the real path: the
// working folder is often reached through one (~/projects -> elsewhere).
func TestGrantThroughLinkReopensExclude(t *testing.T) {
	in := testInput(t)
	link := filepath.Join(in.Home, "link")
	if err := os.Symlink(in.WorkDir, link); err != nil {
		t.Fatal(err)
	}
	in.Read = []string{filepath.Join(link, ".ateam", "ateam.hcl")}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(filepath.Join(in.WorkDir, ".ateam", "ateam.hcl"))
	for _, ex := range paths(p.Exclude) {
		if resolved, _ := filepath.EvalSymlinks(ex); resolved == real {
			t.Errorf("%s is still excluded after a read through a link", ex)
		}
	}
	if !slices.Contains(paths(p.Read), real) {
		t.Errorf("read = %v, want the real path %s", paths(p.Read), real)
	}
}

// A read that reopens an excluded path inside a writable folder stays
// read-only, and so do the repository's hooks and config: Seatbelt rules,
// with the folders above pinned so the path cannot be moved away.
func TestNonoKeepsReadOnlyInsideWritableFolder(t *testing.T) {
	in := testInput(t)
	if err := os.MkdirAll(filepath.Join(in.WorkDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hcl := filepath.Join(in.ProjectDir, "ateam.hcl")
	in.Read = []string{hcl, in.AteamHome}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	prof, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`(deny file-write* (subpath "` + hcl + `"))`,
		`(deny file-write* (literal "` + in.ProjectDir + `"))`, // .ateam cannot be renamed away
		`(deny file-write* (subpath "` + filepath.Join(in.WorkDir, ".git", "hooks") + `"))`,
		`(deny file-write* (subpath "` + filepath.Join(in.WorkDir, ".git", "config") + `"))`,
		`(deny file-write* (literal "` + filepath.Join(in.WorkDir, ".git") + `"))`,
	} {
		if !slices.Contains(prof.UnsafeSeatbelt, want) {
			t.Errorf("missing rule %s in %v", want, prof.UnsafeSeatbelt)
		}
	}
	for _, rule := range prof.UnsafeSeatbelt {
		if strings.Contains(rule, `"`+in.AteamHome+`"`) || strings.Contains(rule, `(literal "`+in.WorkDir+`")`) {
			t.Errorf("no rule on a path outside a writable folder, or on the folder itself: %s", rule)
		}
	}

	in.Read, in.Write = nil, []string{hcl} // opened fully, on purpose
	p, _ = in.build()
	prof, _ = RenderNono(p, NonoInfo{}, "darwin")
	for _, rule := range prof.UnsafeSeatbelt {
		if strings.Contains(rule, "ateam.hcl") {
			t.Errorf("an explicit write is not read-only: %s", rule)
		}
	}
	if got := seatbeltString(`a"b\c`); got != `"a\"b\\c"` {
		t.Errorf("seatbeltString = %s", got)
	}
}

func TestAteamFilesOpen(t *testing.T) {
	in := testInput(t)
	in.OpenAteam = true
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	for _, ex := range paths(p.Exclude) {
		if Within(ex, in.AteamHome) || Within(ex, in.ProjectDir) {
			t.Errorf("ateam's files must be open: %s is excluded", ex)
		}
	}
	if w := paths(p.Write); !slices.Contains(w, in.AteamHome) || !slices.Contains(w, in.ProjectDir) {
		t.Errorf("ateam's directories must be writable: %v", w)
	}
}

// A grant that names the project's .ateam opens ateam's own rules below
// it; a grant of the whole project does not.
func TestGrantOfAteamDirOpensItsEntries(t *testing.T) {
	in := testInput(t)
	in.Write = []string{in.ProjectDir}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	ex := paths(p.Exclude)
	if slices.Contains(ex, filepath.Join(in.ProjectDir, "ateam.hcl")) {
		t.Errorf("write of .ateam opens ateam.hcl: %v", ex)
	}
	if !slices.Contains(ex, in.AteamHome) {
		t.Error("the user's ateam directory stays closed")
	}

	in.Write = []string{in.WorkDir + "/sub", in.Home + "/elsewhere"}
	p, _ = in.build()
	if !slices.Contains(paths(p.Exclude), filepath.Join(in.ProjectDir, "ateam.hcl")) {
		t.Error("a grant outside .ateam opens nothing of ateam's")
	}
}

// A grant inside the user's ateam directory (an unattended run's output)
// leaves the directory excluded as a whole: the grant is a path opened
// inside an excluded folder, which nono and fence both express.
func TestGrantInsideAteamHome(t *testing.T) {
	in := testInput(t)
	runtime := filepath.Join(in.AteamHome, "state", "runtime")
	if err := os.MkdirAll(runtime, 0o755); err != nil {
		t.Fatal(err)
	}
	in.Write = []string{runtime}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if ex := paths(p.Exclude); !slices.Contains(ex, in.AteamHome) {
		t.Fatalf("the directory stays excluded as a whole: %v", ex)
	}
	for _, goos := range []string{"darwin", "linux"} {
		cfg, err := RenderFence(p, goos)
		if err != nil {
			t.Fatalf("fence on %s: %v", goos, err)
		}
		fs := cfg.Filesystem
		if !slices.Contains(fs.DenyRead, in.AteamHome) || !slices.Contains(fs.DenyWrite, in.AteamHome) || !slices.Contains(fs.AllowWrite, runtime) || !slices.Contains(fs.AllowRead, runtime) {
			t.Errorf("fence on %s: the folder denied, the grant allowed inside it: %+v", goos, fs)
		}
	}
	prof, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil || !slices.Contains(prof.Filesystem.BypassProtection, runtime) {
		t.Errorf("nono lifts the grant inside the denied folder: %+v, %v", prof, err)
	}
}

// A socket of the launch is opened alone inside ateam's closed state
// folder: readable and connectable, the folder still excluded, and each
// backend gets its own socket rule.
func TestLaunchSocket(t *testing.T) {
	in := testInput(t)
	state := filepath.Join(in.ProjectDir, "state")
	sock := filepath.Join(state, "123.1", "broker.sock")
	in.Sockets, in.SocketWhy = []string{sock}, "the command broker"
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Sockets); !slices.Equal(got, []string{sock}) {
		t.Fatalf("Sockets = %v", got)
	}
	if !slices.Contains(paths(p.Read), sock) {
		t.Errorf("the socket is not readable: %v", paths(p.Read))
	}
	// The state folder is closed although it does not exist yet, and the
	// socket does not reopen it.
	if !slices.Contains(paths(p.Exclude), state) {
		t.Errorf("%s is not excluded: %v", state, paths(p.Exclude))
	}
	if slices.Contains(paths(p.Write), sock) {
		t.Errorf("the socket must not be writable")
	}

	nono, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(nono.Filesystem.UnixSocket, []string{sock}) || !slices.Contains(nono.Filesystem.BypassProtection, sock) {
		t.Errorf("nono: unix_socket %v, bypass %v", nono.Filesystem.UnixSocket, nono.Filesystem.BypassProtection)
	}
	for _, goos := range []string{"darwin", "linux"} {
		fence, err := RenderFence(p, goos)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(fence.Network.AllowUnixSockets, []string{sock}) || !slices.Contains(fence.Filesystem.AllowRead, sock) || !slices.Contains(fence.Filesystem.DenyRead, state) {
			t.Errorf("fence on %s: sockets %v, the socket readable %v, the folder denied %v", goos, fence.Network.AllowUnixSockets,
				slices.Contains(fence.Filesystem.AllowRead, sock), slices.Contains(fence.Filesystem.DenyRead, state))
		}
	}

	in.Sockets = []string{"relative.sock"}
	if _, err := in.build(); err == nil {
		t.Error("a relative socket path must be refused")
	}
}

// The `env` entries of the profiles: the last of a name wins, a value
// under ~ is under the home, and an entry without a name is refused.
func TestProfileEnv(t *testing.T) {
	in := testInput(t)
	in.Env = []EnvEntry{
		{Entry: "DOCKER_CONFIG=~/a", Source: "one"},
		{Entry: "B=x=y", Source: "one"},
		{Entry: "DOCKER_CONFIG=~/b", Source: "two"},
	}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	want := []EnvVar{{"B", "x=y", "one"}, {"DOCKER_CONFIG", filepath.Join(in.Home, "b"), "two"}}
	if !slices.Equal(p.SetEnv, want) {
		t.Errorf("SetEnv = %+v", p.SetEnv)
	}
	for _, bad := range []string{"NOVALUE", "=x", "A B=x"} {
		in.Env = []EnvEntry{{Entry: bad, Source: "one"}}
		if _, err := in.build(); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

// A `sockets` entry of a profile is readable and connectable under both
// backends, and names the profile it comes from.
func TestProfileSocket(t *testing.T) {
	in := testInput(t)
	sock := filepath.Join(in.Home, ".colima", "default", "docker.sock")
	in.Connect = []SocketEntry{{Path: "~/.colima/default/docker.sock", Source: "tools/docker"}}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Sockets) != 1 || p.Sockets[0].Path != sock || p.Sockets[0].Source != "tools/docker" {
		t.Fatalf("Sockets = %+v", p.Sockets)
	}
	if !p.Readable(sock) || slices.Contains(paths(p.Write), sock) {
		t.Errorf("the socket: readable %v, write rules %v", p.Readable(sock), paths(p.Write))
	}
	nono, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(nono.Filesystem.UnixSocket, []string{sock}) {
		t.Errorf("nono: unix_socket %v", nono.Filesystem.UnixSocket)
	}
	fence, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fence.Network.AllowUnixSockets, []string{sock}) {
		t.Errorf("fence: sockets %v", fence.Network.AllowUnixSockets)
	}

	in.Connect = []SocketEntry{{Path: "docker.sock", Source: "tools/docker"}}
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "tools/docker") {
		t.Errorf("a relative sockets entry must be refused, naming its profile: %v", err)
	}
}

func TestAccess(t *testing.T) {
	in := testInput(t)
	for _, dir := range []string{filepath.Join(in.WorkDir, ".git", "hooks"), filepath.Join(in.Home, ".ssh")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(in.Home, ".ssh"), filepath.Join(in.WorkDir, "keys")); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"~/docs"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, want, rule string }{
		{filepath.Join(in.WorkDir, "main.go"), AccessWrite, in.WorkDir},
		{filepath.Join(in.WorkDir, "new", "file"), AccessWrite, in.WorkDir},
		{filepath.Join(in.Home, "docs", "a.md"), AccessRead, filepath.Join(in.Home, "docs")},
		{filepath.Join(in.Home, ".ssh", "id"), AccessDenied, filepath.Join(in.Home, ".ssh")},
		// Through a link of a writable folder: where it leads decides.
		{filepath.Join(in.WorkDir, "keys", "id"), AccessDenied, filepath.Join(in.Home, ".ssh")},
		// Read-only inside the writable folder.
		{filepath.Join(in.WorkDir, ".git", "hooks", "pre-commit"), AccessRead, filepath.Join(in.WorkDir, ".git", "hooks")},
		// Sealed: what is there keeps its rule, nothing new is created.
		{filepath.Join(in.ProjectDir, "new.md"), AccessRead, in.ProjectDir},
	} {
		got, rule := p.Access(c.path)
		if got != c.want || rule.Path != c.rule {
			t.Errorf("Access(%s) = %s by %q, want %s by %q", c.path, got, rule.Path, c.want, c.rule)
		}
	}

	p.BackendWrite = []Rule{{Path: "/tmp"}}
	p.BackendExclude = []Rule{{Path: "/tmp/closed"}}
	p.BackendRead = []Rule{{Path: "/usr"}}
	for path, want := range map[string]string{"/tmp/x": AccessWrite, "/tmp/closed/x": AccessDenied, "/usr/bin/git": AccessRead} {
		if got, rule := p.Access(path); got != want || rule.Path == "" {
			t.Errorf("Access(%s) = %s by %q, want %s by a rule of the backend", path, got, rule.Path, want)
		}
	}
}

// An include the user wrote over a path a built-in profile excludes: the
// exclude, nearer, still closes the path, and the launch says so with the
// line that opens it. An override of that path says nothing more.
func TestIncludeOverABuiltinExclude(t *testing.T) {
	in := testInput(t)
	in.closed = true
	app := filepath.Join(in.Home, "Library", "Sublime")
	in.Read = []string{app}
	in.Filters.Profiles = map[string]ProfileFilters{"builtin/private": {Read: "exclude " + filepath.Join(app, "Local"), Builtin: true}}
	in.Profiles = []string{"builtin/private"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	want := "holds 1 path that a built-in profile excludes, and they stay closed: ~/Library/Sublime/Local (builtin/private); to open one, write `override include PATH` in that read filter"
	if !slices.ContainsFunc(p.Warnings, func(w string) bool { return strings.HasPrefix(w, "include "+app+" (") && strings.Contains(w, want) }) {
		t.Errorf("warnings: %q", p.Warnings)
	}
	in.Extra = []LaunchRule{flag(LaunchRead, filepath.Join(app, "Local"))}
	if p, err = in.build(); err != nil || slices.ContainsFunc(p.Warnings, func(w string) bool { return strings.Contains(w, "built-in profile excludes") }) {
		t.Errorf("with the override: %q, %v", p.Warnings, err)
	}
}

// A link in a folder the user included, to a path the launch does not
// open, reads as missing: the launch names it. One to a path it opens does
// not draw a note.
func TestLinkOutOfAnIncludedFolder(t *testing.T) {
	in := testInput(t)
	in.closed = true
	app := filepath.Join(in.Home, "Sublime")
	elsewhere := filepath.Join(in.Home, "Dropbox", "Packages")
	for _, dir := range []string{filepath.Join(app, "User"), elsewhere} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"Packages": elsewhere, "Mine": filepath.Join(app, "User")} {
		if err := os.Symlink(target, filepath.Join(app, link)); err != nil {
			t.Fatal(err)
		}
	}
	in.Read = []string{app}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	want := "~/Sublime (mine) holds 1 link to a path this launch does not open, which read as missing: Packages -> ~/Dropbox/Packages; include the path it leads to if it is meant"
	if !slices.Contains(p.Warnings, want) {
		t.Errorf("warnings: %q", p.Warnings)
	}
}
