package sandboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func warned(warnings []string, parts ...string) bool {
	return slices.ContainsFunc(warnings, func(w string) bool {
		return !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(w, part) })
	})
}

// A wildcard include never grants through a link: a command that can
// write the matched folder would plant one for the next launch. The link
// is skipped and named. An exclude on a link closes link and target.
func TestWildcardIncludeSkipsLinks(t *testing.T) {
	in := testInput(t)
	ssh := filepath.Join(in.Home, ".ssh")
	if err := os.MkdirAll(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ssh, "id_rsa"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, wl := filepath.Join(in.WorkDir, "cfg"), filepath.Join(in.WorkDir, "wl")
	mustSymlink(t, filepath.Join(ssh, "id_rsa"), filepath.Join(cfg, "key.txt"))
	if err := os.WriteFile(filepath.Join(cfg, "plain.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, in.Home, filepath.Join(wl, "h"))
	if err := os.MkdirAll(filepath.Join(wl, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"~/.ssh"}
	in.Read = []string{"./cfg/*"}
	in.Write = []string{"./wl/*"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range slices.Concat(p.Read, p.Write) {
		if Within(g.Path, ssh) || g.Path == in.Home && g.Source != "mine" {
			t.Errorf("a grant through a link: %+v", g)
		}
	}
	if !containsPath(p.Read, filepath.Join(cfg, "plain.txt")) || !containsPath(p.Write, filepath.Join(wl, "real")) || containsPath(p.Write, in.Home) {
		t.Errorf("read %v, write %v", paths(p.Read), paths(p.Write))
	}
	if !warned(p.Warnings, "include ./cfg/*", "1 link skipped", filepath.Join(cfg, "key.txt")) || !warned(p.Warnings, "include ./wl/*", filepath.Join(wl, "h")) {
		t.Errorf("warnings = %v", p.Warnings)
	}
	for _, goos := range []string{"darwin", "linux"} {
		fence, err := RenderFence(p, goos)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(fence.Filesystem.AllowRead, func(s string) bool { return Within(s, ssh) }) || slices.Contains(fence.Filesystem.AllowWrite, in.Home) {
			t.Errorf("fence on %s: %+v", goos, fence.Filesystem)
		}
	}
	nono, err := RenderNono(p, NonoInfo{Blocked: []string{filepath.Join(ssh, "id_rsa")}}, "darwin")
	if err != nil || slices.ContainsFunc(slices.Concat(nono.Filesystem.Read, nono.Filesystem.BypassProtection, nono.Filesystem.Allow), func(s string) bool { return Within(s, ssh) }) {
		t.Errorf("nono: %+v, %v", nono, err)
	}

	// An exclude that matches a link closes the link and where it leads.
	other := filepath.Join(in.Home, "other", "token")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, other, filepath.Join(in.WorkDir, "links", "token.env"))
	in.Read, in.Write, in.Exclude = nil, nil, []string{"./links/*.env"}
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, filepath.Join(in.WorkDir, "links", "token.env")) || !containsPath(p.Exclude, other) {
		t.Errorf("exclude = %v, %v", paths(p.Exclude), err)
	}
}

// A literal include that leads through a link to the home, to / or into a
// path a filter excludes is refused, with the path written and the one it
// leads to.
func TestLiteralIncludeThroughALink(t *testing.T) {
	in := testInput(t)
	ssh := filepath.Join(in.Home, ".ssh")
	if err := os.MkdirAll(filepath.Join(ssh, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, in.Home, filepath.Join(in.WorkDir, "h"))
	mustSymlink(t, "/", filepath.Join(in.WorkDir, "slash"))
	mustSymlink(t, ssh, filepath.Join(in.WorkDir, "s"))
	mustSymlink(t, filepath.Join(ssh, "keys"), filepath.Join(in.WorkDir, "k"))
	if err := os.MkdirAll(filepath.Join(in.Home, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, filepath.Join(in.Home, "plain"), filepath.Join(in.WorkDir, "p"))
	in.Exclude = []string{"~/.ssh"}
	for name, tc := range map[string]struct {
		read, write []string
		want        []string
	}{
		"write, to the home":           {nil, []string{"./h"}, []string{"refusing to make " + in.Home + " writable", filepath.Join(in.WorkDir, "h") + " leads there through a link"}},
		"write, to /":                  {nil, []string{"./slash"}, []string{"refusing to make / writable", "through a link"}},
		"write, to an excluded path":   {nil, []string{"./s"}, []string{filepath.Join(in.WorkDir, "s"), "leads through a link to " + ssh, "excludes"}},
		"write, into an excluded path": {nil, []string{"./k"}, []string{"leads through a link to " + filepath.Join(ssh, "keys")}},
		"read, into an excluded path":  {[]string{"./k"}, nil, []string{filepath.Join(in.WorkDir, "k"), "leads through a link to " + filepath.Join(ssh, "keys")}},
	} {
		in.Read, in.Write = tc.read, tc.write
		_, err := in.build()
		for _, want := range tc.want {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: want an error containing %q, got %v", name, want, err)
			}
		}
	}
	// A link to a path nothing closes is a grant of where it leads; a path
	// written inside the excluded folder is opened on purpose.
	in.Read, in.Write = []string{"~/.ssh/keys"}, []string{"./p"}
	p, err := in.build()
	if err != nil || !containsPath(p.Write, filepath.Join(in.Home, "plain")) || !containsPath(p.Read, filepath.Join(ssh, "keys")) {
		t.Errorf("write %v, read %v, %v", paths(p.Write), paths(p.Read), err)
	}
}

// A folder the walk cannot read refuses the launch: what a rule matches
// inside it would be left uncovered.
func TestWildcardUnreadableFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	root := scratchTree(t, "work/nr/inner/.env", "work/ok/.env", "work/nr/a.txt")
	closed := filepath.Join(root, "work", "nr")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	for _, filters := range [][2]string{{"exclude ./**/.env", ""}, {"", "include ./**/*.txt"}} {
		_, err := wildProfile(t, root, filters[0], filters[1], Launch{})
		if err == nil || !strings.Contains(err.Error(), closed) || !strings.Contains(err.Error(), "cannot be read") || !strings.Contains(err.Error(), "of profile mine, line 1") {
			t.Errorf("%v: want an error naming the folder and the rule, got %v", filters, err)
		}
	}
	// A folder no rule looks into is not read.
	if _, err := wildProfile(t, root, "exclude ./ok/*", "", Launch{}); err != nil {
		t.Errorf("a rule that does not look into the closed folder: %v", err)
	}
	// A folder that does not exist is nothing to cover.
	if _, err := wildProfile(t, root, "exclude ./gone/**/.env", "", Launch{}); err != nil {
		t.Errorf("a missing folder: %v", err)
	}
}

// What a wildcard include of the write filter matches at or under a path
// the read filter excludes is skipped and said: a pattern does not reopen
// a closed folder.
func TestWriteWildcardInsideReadExclude(t *testing.T) {
	root := scratchTree(t, "work/c/secretdir/keep.txt", "work/c/open.txt", "work/c/pub/in.txt", "work/d/x.txt")
	out, err := wildProfile(t, root, "exclude ./c/secretdir\nexclude ./**/in.txt\nexclude ./d", "include ./**/*.txt", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rulePaths(out.Write, true), under(root, "work/c/open.txt"); !slices.Equal(got, want) {
		t.Errorf("write includes = %v, want %v", got, want)
	}
	e := expansionOf(t, out, "include ./**/*.txt")
	if len(e.Paths) != 1 || len(e.Closed) != 3 || !warned(out.Warnings, "include ./**/*.txt", "3 matches skipped", "the read filter excludes", filepath.Join(root, "work/c/pub/in.txt")) {
		t.Errorf("expansion %+v, warnings %v", e, out.Warnings)
	}
	// The walk does not enter the folder the read filter of the other
	// side closes, but what it matched there before is the same: counted
	// as paths the backend gets.
	if out.Walk.Paths != 2 { // c/pub/in.txt (exclude), c/open.txt (include)
		t.Errorf("paths = %d, want 2", out.Walk.Paths)
	}
	// A literal write include inside the excluded folder is opened on
	// purpose; on exactly the excluded path it is an error.
	out, err = wildProfile(t, root, "exclude ./c/secretdir", "include ./c/secretdir/keep.txt", Launch{})
	if err != nil || len(rulePaths(out.Write, true)) != 1 {
		t.Errorf("a literal write inside: %+v, %v", out, err)
	}
	if _, err = wildProfile(t, root, "exclude ./c/secretdir", "include ./c/secretdir", Launch{}); err == nil {
		t.Error("a literal write on the excluded path must be an error")
	}
}

// A rule written for a path wins over what a wildcard of the other filter
// matched there: the match is listed as replaced, and the count is right.
func TestLiteralOverWildcardIsListed(t *testing.T) {
	root := scratchTree(t, "work/a/.env", "work/b/.env")
	out, err := wildProfile(t, root, "exclude ./**/.env", "include ./a/.env", Launch{Extra: []LaunchRule{flag(LaunchWrite, filepath.Join(root, "work/b/.env"))}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rulePaths(out.Read, false)) != 0 || out.Walk.Paths != 0 || len(expansionOf(t, out, "exclude ./**/.env").Paths) != 0 {
		t.Errorf("read %v, walk %+v", out.Read, out.Walk)
	}
	var lines []string
	for _, r := range out.Replaced {
		lines = append(lines, r.By+" -> "+r.Rule+" ("+r.Where+")")
	}
	for _, want := range []string{
		"include ./a/.env (write_filter of profile mine, line 1) -> exclude ./**/.env on " + filepath.Join(root, "work/a/.env") + " (read filter, mine, line 1)",
		"--write " + filepath.Join(root, "work/b/.env") + " -> exclude ./**/.env on " + filepath.Join(root, "work/b/.env"),
	} {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, want) }) {
			t.Errorf("no replacement %q in:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	if len(out.Flags) != 1 || len(out.Flags[0].Replaced) != 1 {
		t.Errorf("the flag line says what it replaced: %+v", out.Flags)
	}
}

// What a wildcard include matches never opens one of ateam's own files.
func TestWildcardIncludeAndAteamFiles(t *testing.T) {
	in := testInput(t)
	in.Read = []string{"./.ateam/*", "./*"}
	in.Write = []string{"./**/ateam.hcl"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	hcl := filepath.Join(in.ProjectDir, "ateam.hcl")
	if !containsPath(p.Exclude, hcl) || containsPath(p.Write, hcl) || containsPath(p.Read, hcl) || containsPath(p.Read, in.ProjectDir) || p.Readable(hcl) {
		t.Errorf("exclude %v, read %v, write %v", paths(p.Exclude), paths(p.Read), paths(p.Write))
	}
	if !warned(p.Warnings, "of wildcard includes skipped", "ateam closes itself", hcl) {
		t.Errorf("warnings = %v", p.Warnings)
	}
	// A rule written for the path still opens it.
	in.Read, in.Write = []string{"./.ateam/ateam.hcl"}, nil
	if p, err = in.build(); err != nil || containsPath(p.Exclude, hcl) {
		t.Errorf("a literal read of ateam.hcl: %v, %v", paths(p.Exclude), err)
	}
}

// A path a backend's file cannot name as it is, or a summary cannot list,
// is refused.
func TestUnrenderablePaths(t *testing.T) {
	in := testInput(t)
	bad := filepath.Join(in.WorkDir, "bad\xff\xfename")
	in.Extra = []LaunchRule{flag(LaunchExclude, bad)}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RenderFence(p, "darwin"); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Errorf("fence: %v", err)
	}
	if _, err := RenderNono(p, NonoInfo{}, "darwin"); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Errorf("nono: %v", err)
	}
	root := scratchTree(t, "work/ok/.env")
	if err := os.MkdirAll(filepath.Join(root, "work", "line\nbreak"), 0o755); err != nil {
		t.Skipf("this file system takes no newline in a name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "work", "line\nbreak", "x.pem"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Walked through, not matched: nothing to list.
	if _, err := wildProfile(t, root, "exclude ./**/.env", "", Launch{}); err != nil {
		t.Errorf("a name with a newline that no rule matches: %v", err)
	}
	if _, err := wildProfile(t, root, "exclude ./*", "", Launch{}); err == nil || !strings.Contains(err.Error(), "control character") || strings.Contains(err.Error(), "line\nbreak") {
		t.Errorf("a matched name with a newline: %v", err)
	}
}

// Who decides what is readable is read from the rules as written, before
// the overrides: an override that replaces the only include does not hand
// reading back to the backend.
func TestDecidesReadBeforeOverrides(t *testing.T) {
	in := testInput(t)
	in.Backend = backendFence
	in.Extra = []LaunchRule{flag(LaunchExclude, in.Home)}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if !p.DecidesRead || containsPath(p.Read, in.Home) || !containsPath(p.Exclude, in.Home) || p.Readable(filepath.Join(in.Home, "x")) {
		t.Errorf("--exclude ~ on an open profile: decides %v, read %v", p.DecidesRead, paths(p.Read))
	}
	for _, goos := range []string{"darwin", "linux"} {
		if cfg, err := RenderFence(p, goos); err != nil || !cfg.Filesystem.DefaultDenyRead || !slices.Contains(cfg.Filesystem.DenyRead, in.Home) {
			t.Errorf("fence on %s keeps its default deny: %+v, %v", goos, cfg, err)
		}
	}
	if len(p.Warnings) != 0 {
		t.Errorf("warnings = %v", p.Warnings)
	}
	// The folder of the launch: an --exclude of it closes it with a deny
	// and does not change what the profile asked of nono.
	in.Extra = []LaunchRule{flag(LaunchExclude, in.WorkDir)}
	in.Backend = backendNono
	if p, err = in.build(); err != nil || p.WorkDirAccess() != "readwrite" || !containsPath(p.Exclude, in.WorkDir) || containsPath(p.Write, in.WorkDir) {
		t.Errorf("--exclude . : access %q, exclude %v, %v", p.WorkDirAccess(), paths(p.Exclude), err)
	}
	// An override exclude of a profile above the open one.
	f := Filters{Profiles: map[string]ProfileFilters{
		"open":   {Read: "~", Write: "."},
		"closed": {Use: []string{"open"}, Read: "override exclude ~"},
	}}
	out, err := f.Resolve(Launch{Profiles: []string{"closed"}}, testRoot, testHome)
	if err != nil || !out.ReadIncludes || len(rulePaths(out.Read, true)) != 0 || !out.RootWritten {
		t.Errorf("an override in a profile: %+v, %v", out, err)
	}
	// native: an exclude leaves reading to the backend (native minus X); a
	// read flag makes ateam decide (only X); a write is not a read include.
	native := Filters{Profiles: map[string]ProfileFilters{"native": {}}}
	for name, tc := range map[string]struct {
		rule    LaunchRule
		decides bool
	}{"--exclude": {flag(LaunchExclude, "/home/u/x"), false}, "--read": {flag(LaunchRead, "/home/u/x"), true}, "--write": {flag(LaunchWrite, "/home/u/x"), false}} {
		out, err := native.Resolve(Launch{Profiles: []string{"native"}, Extra: []LaunchRule{tc.rule}}, testRoot, testHome)
		if err != nil || out.ReadIncludes != tc.decides {
			t.Errorf("native %s: ReadIncludes = %v, want %v (%v)", name, out.ReadIncludes, tc.decides, err)
		}
	}
}

// A launch that leaves reading to fence says so, and on Linux says when
// the control sockets are not closed.
func TestWarnsWhenReadingIsLeftToFence(t *testing.T) {
	in := testInput(t)
	in.native = true
	for _, tc := range []struct {
		backend, goos string
		exclude       []string
		open, sockets bool
	}{
		{backendFence, "darwin", nil, true, false},
		{backendFence, "linux", nil, true, true},
		{backendFence, "linux", []string{"/run/user", "/{run,var/run}/docker.sock"}, true, false},
		{backendNono, "darwin", nil, false, false},
		{"", "linux", nil, false, false},
	} {
		in.Backend, in.GOOS, in.Exclude = tc.backend, tc.goos, tc.exclude
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		if got := warned(p.Warnings, "no read rule: fence leaves every file readable"); got != tc.open {
			t.Errorf("%+v: open-reading warning = %v: %v", tc, got, p.Warnings)
		}
		if got := warned(p.Warnings, "control sockets are not closed", "sandbox/secrets"); got != tc.sockets {
			t.Errorf("%+v: sockets warning = %v: %v", tc, got, p.Warnings)
		}
	}
	// With a read include ateam decides: nothing to say.
	in.Backend, in.GOOS, in.Exclude, in.Read = backendFence, "linux", nil, []string{"."}
	if p, err := in.build(); err != nil || len(p.Warnings) != 0 {
		t.Errorf("a read include: %v, %v", p.Warnings, err)
	}
}

// nono closes a path by its name: the folders above an excluded path
// inside a writable folder are pinned, so renaming one cannot give the
// path a name no rule closes. Each folder once, whatever the number of
// paths below it; nothing outside a writable folder; fence is unchanged.
func TestNonoPinsFoldersAboveExcludes(t *testing.T) {
	in := testInput(t)
	for i := 0; i < 30; i++ {
		path := filepath.Join(in.WorkDir, "wild", "top", "mid", "f"+string(rune('a'+i%26))+string(rune('a'+i/26)), "secret.env")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in.Exclude = []string{"./wild/**/secret.env", "./lit/a/b/secret.txt", "~/.ssh/deep/key", "./top-level"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	pinned := p.PinnedAboveExcludes()
	for _, want := range []string{"wild", "wild/top", "wild/top/mid", "wild/top/mid/faa", "lit", "lit/a", "lit/a/b", ".ateam"} {
		if n := len(slices.DeleteFunc(slices.Clone(pinned), func(d string) bool { return d != filepath.Join(in.WorkDir, want) })); n != 1 {
			t.Errorf("%s is pinned %d times in %v", want, n, pinned)
		}
	}
	// 30 matched files, 3 folders above them all, one folder each: 33
	// pins for the wildcard, not 30 times the path.
	if n := len(slices.DeleteFunc(slices.Clone(pinned), func(d string) bool { return !Within(d, filepath.Join(in.WorkDir, "wild")) })); n != 33 {
		t.Errorf("%d pins under wild, want 33", n)
	}
	for _, dir := range pinned {
		if dir == in.WorkDir || !Within(dir, in.WorkDir) || Within(dir, filepath.Join(in.Home, ".ssh")) {
			t.Errorf("a pin on the writable folder itself, or outside one: %s", dir)
		}
	}
	prof, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range pinned {
		if rule := `(deny file-write* (literal "` + dir + `"))`; !slices.Contains(prof.UnsafeSeatbelt, rule) {
			t.Errorf("nono lacks %s", rule)
		}
	}
	if len(prof.UnsafeSeatbelt) != len(pinned) {
		t.Errorf("%d Seatbelt rules for %d pins: %v", len(prof.UnsafeSeatbelt), len(pinned), prof.UnsafeSeatbelt)
	}
	// fence refuses the rename itself (macOS) or follows the file with its
	// mount (Linux): no pin there.
	fence, err := RenderFence(p, "linux")
	if err != nil || slices.Contains(fence.Filesystem.AllowWrite, filepath.Join(in.WorkDir, "wild", "top")) {
		t.Errorf("fence on Linux: %v, %v", fence, err)
	}
	// No exclude inside a writable folder, no pin.
	bare := testInput(t)
	bare.ProjectDir, bare.AteamHome = "", ""
	bare.Exclude = []string{"~/.ssh"}
	if p, err = bare.build(); err != nil || len(p.PinnedAboveExcludes()) != 0 {
		t.Errorf("pins without an exclude in a writable folder: %v, %v", p.PinnedAboveExcludes(), err)
	}
	if prof, err = RenderNono(p, NonoInfo{}, "darwin"); err != nil || len(prof.UnsafeSeatbelt) != 0 {
		t.Errorf("Seatbelt rules: %v, %v", prof.UnsafeSeatbelt, err)
	}
	// Above the count nono was run with, the launch says what was seen.
	in.Backend = backendNono
	if p, _ = in.build(); warned(p.Warnings, "nono on macOS was seen") {
		t.Errorf("30 paths: %v", p.Warnings)
	}
}
