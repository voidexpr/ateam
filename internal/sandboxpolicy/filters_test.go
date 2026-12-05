package sandboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	testRoot = "/work/proj"
	testHome = "/home/u"
)

// testProfiles is a small tree: "open" uses "secrets" and "private", "go"
// stands alone.
func testProfiles() Filters {
	return Filters{
		Named: FilterSet{
			"shared/caches": "version 2\n~/.cache/shared\nexclude ~/.cache/shared/tokens\n",
		},
		Profiles: map[string]ProfileFilters{
			"secrets": {Read: "exclude ~/.ssh\nexclude ~/.config/{gh,gcloud}\nexclude /Volumes\n"},
			"private": {Read: "exclude ~/Documents\n"},
			"open":    {Use: []string{"secrets", "private"}},
			"go":      {Read: "~/Library/go", Write: "~/go/pkg\n~/{Library/Caches,.cache}/go-build\n"},
		},
	}
}

func rulePaths(rules []FilterRule, include bool) []string {
	var out []string
	for _, r := range rules {
		if r.Include == include {
			out = append(out, r.Path)
		}
	}
	slices.Sort(out)
	return out
}

func resolve(t *testing.T, f Filters, profiles []string, extra ...LaunchRule) *ResolvedFilters {
	t.Helper()
	out, err := f.Resolve(Launch{Profiles: profiles, Extra: extra}, testRoot, testHome)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func resolveErr(t *testing.T, f Filters, want string, profiles []string, extra ...LaunchRule) {
	t.Helper()
	_, err := f.Resolve(Launch{Profiles: profiles, Extra: extra}, testRoot, testHome)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("want an error containing %q, got %v", want, err)
	}
}

// A profile that uses another uses its filters, each side apart, and the
// three anchors bind to the granted folder, the home and the filesystem.
func TestFiltersCombineThroughProfiles(t *testing.T) {
	f := testProfiles()
	f.Profiles["mine"] = ProfileFilters{Use: []string{"open", "go"}, Read: "./docs\nexclude ./.env", Write: "exclude ./vendor\n/opt/out"}
	out := resolve(t, f, []string{"mine"})
	if got, want := rulePaths(out.Read, false), []string{"/Volumes", "/home/u/.config/gcloud", "/home/u/.config/gh", "/home/u/.ssh", "/home/u/Documents", "/work/proj/.env"}; !slices.Equal(got, want) {
		t.Errorf("read excludes = %v, want %v", got, want)
	}
	if got, want := rulePaths(out.Read, true), []string{"/home/u/Library/go", "/work/proj/docs"}; !slices.Equal(got, want) {
		t.Errorf("read includes = %v, want %v", got, want)
	}
	if got, want := rulePaths(out.Write, true), []string{"/home/u/.cache/go-build", "/home/u/Library/Caches/go-build", "/home/u/go/pkg", "/opt/out"}; !slices.Equal(got, want) {
		t.Errorf("write includes = %v, want %v", got, want)
	}
	if got, want := rulePaths(out.Write, false), []string{"/work/proj/vendor"}; !slices.Equal(got, want) {
		t.Errorf("write excludes = %v, want %v", got, want)
	}
	// Each rule says where it is written, and as what.
	sources := map[string]string{}
	for _, r := range slices.Concat(out.Read, out.Write) {
		sources[r.Written] = r.Source
	}
	for written, want := range map[string]string{"exclude ~/.ssh": "secrets", "exclude ~/Documents": "private", "include ~/go/pkg": "go", "include ./docs": "mine"} {
		if sources[written] != want {
			t.Errorf("%q comes from %q, want %q (%v)", written, sources[written], want, sources)
		}
	}
	if len(out.Warnings) != 0 {
		t.Errorf("warnings = %v", out.Warnings)
	}

	// Several profiles of one launch are used side by side.
	out = resolve(t, f, []string{"open", "go"})
	if !slices.Contains(rulePaths(out.Read, false), "/home/u/.ssh") || !slices.Contains(rulePaths(out.Write, true), "/home/u/go/pkg") {
		t.Errorf("two profiles: read %v, write %v", out.Read, out.Write)
	}
}

// A literal include and a literal exclude on one path are a
// contradiction, wherever the two are written; a longer path is not.
func TestFiltersContradiction(t *testing.T) {
	f := testProfiles()
	f.Profiles["mine"] = ProfileFilters{Use: []string{"open"}, Read: "~/.ssh/config"}
	out := resolve(t, f, []string{"mine"})
	if !slices.Contains(rulePaths(out.Read, true), "/home/u/.ssh/config") || !slices.Contains(rulePaths(out.Read, false), "/home/u/.ssh") {
		t.Errorf("a longer path is a carve-out: %v", out.Read)
	}

	f.Profiles["mine"] = ProfileFilters{Use: []string{"open"}, Read: "~/.ssh"}
	resolveErr(t, f, "contradiction", []string{"mine"})
	// The error names both rules and where each is written.
	_, err := f.Resolve(Launch{Profiles: []string{"mine"}}, testRoot, testHome)
	for _, want := range []string{"read_filter of profile mine", "exclude ~/.ssh (read_filter of profile secrets, line 1)", "override"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	// Two profiles side by side: the same.
	f.Profiles["other"] = ProfileFilters{Read: "/home/u/.ssh"}
	resolveErr(t, f, "contradiction", []string{"open", "other"})
	// The granted folder under the home: ./x and ~/proj/x are one path.
	f.Profiles["rel"] = ProfileFilters{Read: "./x\nexclude ~/proj/x"}
	if _, err := f.Resolve(Launch{Profiles: []string{"rel"}}, "/home/u/proj", testHome); err == nil || !strings.Contains(err.Error(), "contradiction") {
		t.Errorf("two anchors, one path: got %v", err)
	}
}

// An override replaces the opposite rule on exactly its path, in its own
// filter and in the filters that one uses: it only reaches down.
func TestFiltersOverrideReach(t *testing.T) {
	f := testProfiles()
	f.Profiles["mine"] = ProfileFilters{Use: []string{"open"}, Read: "override include ~/.ssh"}
	out := resolve(t, f, []string{"mine"})
	if slices.Contains(rulePaths(out.Read, false), "/home/u/.ssh") || !slices.Contains(rulePaths(out.Read, true), "/home/u/.ssh") {
		t.Errorf("the override reopens the path: %v", out.Read)
	}
	if !slices.Contains(rulePaths(out.Read, false), "/home/u/.config/gh") {
		t.Errorf("the other excludes stay: %v", out.Read)
	}
	if len(out.Replaced) != 1 || out.Replaced[0].Path != "/home/u/.ssh" || !out.Replaced[0].Exclude {
		t.Errorf("Replaced = %+v", out.Replaced)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("an override that replaces a rule draws no warning: %v", out.Warnings)
	}

	// Same path only: an override of the home leaves a longer exclude.
	f.Profiles["mine"] = ProfileFilters{Use: []string{"open"}, Read: "override include ~/.config"}
	out = resolve(t, f, []string{"mine"})
	if !slices.Contains(rulePaths(out.Read, false), "/home/u/.config/gh") {
		t.Errorf("an override does not reach a longer path: %v", out.Read)
	}

	// Sideways: "side" does not use "secrets", so its override cannot
	// replace the exclude. Both rules stay, as a contradiction.
	f.Profiles["side"] = ProfileFilters{Read: "override include ~/.ssh"}
	resolveErr(t, f, "contradiction", []string{"open", "side"})
	// Upwards: a used profile cannot override the profile that uses it.
	f.Profiles["lower"] = ProfileFilters{Read: "override include ~/secret"}
	f.Profiles["upper"] = ProfileFilters{Use: []string{"lower"}, Read: "exclude ~/secret"}
	resolveErr(t, f, "contradiction", []string{"upper"})
	// The mirror: an override exclude replaces an include below it.
	f.Profiles["closed"] = ProfileFilters{Use: []string{"go"}, Write: "override exclude ~/go/pkg"}
	out = resolve(t, f, []string{"closed"})
	if slices.Contains(rulePaths(out.Write, true), "/home/u/go/pkg") || !slices.Contains(rulePaths(out.Write, false), "/home/u/go/pkg") {
		t.Errorf("override exclude: %v", out.Write)
	}
}

// The check that is ateam's: a path the read filter excludes and the write
// filter includes is an error, unless the write filter says override
// include. The path is then open, for reading too.
func TestReadAgainstWrite(t *testing.T) {
	f := testProfiles()
	f.Profiles["keys"] = ProfileFilters{Write: "~/.ssh"}
	resolveErr(t, f, "the read filter excludes a path that the write filter includes", []string{"open", "keys"})
	_, err := f.Resolve(Launch{Profiles: []string{"open", "keys"}}, testRoot, testHome)
	for _, want := range []string{"exclude ~/.ssh (read_filter of profile secrets, line 1)", "include ~/.ssh (write_filter of profile keys, line 1)", "override include"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}

	// The override of a write filter counts in the read filter of its
	// profile, and follows reach like any other: beside the profile that
	// excludes, it is a contradiction, never a silent win.
	f.Profiles["keys"] = ProfileFilters{Write: "override include ~/.ssh"}
	resolveErr(t, f, "contradiction", []string{"open", "keys"})
	_, err = f.Resolve(Launch{Profiles: []string{"open", "keys"}}, testRoot, testHome)
	for _, want := range []string{"write_filter of profile keys, line 1, which counts in the read filter too", "read_filter of profile secrets, line 1", "doesn't use"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	// A profile above excluding the path against the override below it:
	// the same.
	f.Profiles["top"] = ProfileFilters{Use: []string{"keys"}, Read: "exclude ~/.ssh"}
	resolveErr(t, f, "contradiction", []string{"top"})
	delete(f.Profiles, "top")

	f.Profiles["keys"] = ProfileFilters{Use: []string{"open"}, Write: "override include ~/.ssh"}
	out := resolve(t, f, []string{"keys"})
	if slices.Contains(rulePaths(out.Read, false), "/home/u/.ssh") || !slices.Contains(rulePaths(out.Write, true), "/home/u/.ssh") {
		t.Errorf("the override opens the path: read %v, write %v", out.Read, out.Write)
	}
	if len(out.Replaced) != 1 || out.Replaced[0].Path != "/home/u/.ssh" || !out.Replaced[0].Exclude {
		t.Errorf("Replaced = %+v", out.Replaced)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("the override replaced a rule of the read filter: no warning, got %v", out.Warnings)
	}
	if slices.ContainsFunc(out.Read, func(r FilterRule) bool { return r.Path == "/home/u/.ssh" }) {
		t.Errorf("the write override is a rule of the write filter, not listed as a read: %v", out.Read)
	}
	if r := out.Replaced[0]; r.By != "override include ~/.ssh (write_filter of profile keys, line 1, which counts in the read filter too)" || r.Rule != "exclude ~/.ssh" || r.Where != "read filter, secrets, line 1" {
		t.Errorf("Replaced = %+v", r)
	}
	// It warns once when it replaces nothing in either filter.
	f.Profiles["lonely"] = ProfileFilters{Write: "~/out\noverride include ~/nowhere"}
	out = resolve(t, f, []string{"lonely"})
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "write_filter of profile lonely, line 2: overrides-nothing") {
		t.Errorf("warnings = %v", out.Warnings)
	}
	// A longer path is a carve-out, as inside one filter.
	f.Profiles["keys"] = ProfileFilters{Write: "~/.ssh/known_hosts"}
	out = resolve(t, f, []string{"open", "keys"})
	if !slices.Contains(rulePaths(out.Read, false), "/home/u/.ssh") || !slices.Contains(rulePaths(out.Write, true), "/home/u/.ssh/known_hosts") {
		t.Errorf("a write inside an excluded folder: read %v, write %v", out.Read, out.Write)
	}
	// An exclude of the write filter says nothing about reading.
	f.Profiles["ro"] = ProfileFilters{Read: "./docs", Write: "exclude ./docs"}
	out = resolve(t, f, []string{"ro"})
	if !slices.Contains(rulePaths(out.Read, true), "/work/proj/docs") || !slices.Contains(rulePaths(out.Write, false), "/work/proj/docs") {
		t.Errorf("readable and not writable: read %v, write %v", out.Read, out.Write)
	}
}

// --read and --write are override include lines, --exclude an override
// exclude line of both filters, of the launch's own filters: they reach
// every profile of the launch, say what they replaced, and draw no
// warning when they replace nothing.
func TestFlagsAreOverrides(t *testing.T) {
	f := testProfiles()
	out := resolve(t, f, []string{"open", "go"},
		flag(LaunchRead, "/home/u/.ssh"), flag(LaunchWrite, "/home/u/Documents"), flag(LaunchExclude, "/home/u/go/pkg"), flag(LaunchRead, "/opt/data"))
	if ex := rulePaths(out.Read, false); slices.Contains(ex, "/home/u/.ssh") || slices.Contains(ex, "/home/u/Documents") || !slices.Contains(ex, "/home/u/go/pkg") {
		t.Errorf("read excludes = %v", ex)
	}
	if slices.Contains(rulePaths(out.Write, true), "/home/u/go/pkg") || !slices.Contains(rulePaths(out.Write, true), "/home/u/Documents") {
		t.Errorf("write = %v", out.Write)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("a flag that replaces nothing draws no warning: %v", out.Warnings)
	}
	if len(out.Flags) != 4 {
		t.Fatalf("Flags = %+v", out.Flags)
	}
	for i, want := range []struct {
		replaced        string
		inRead, inWrite bool
	}{
		{"exclude ~/.ssh (read filter, secrets, line 1)", true, false},
		{"exclude ~/Documents (read filter, private, line 1)", false, true},
		{"include ~/go/pkg (write filter, go, line 1)", false, true},
		{"", false, false},
	} {
		got := out.Flags[i]
		if strings.Join(got.Replaced, "; ") != want.replaced || got.InRead != want.inRead || got.InWrite != want.inWrite {
			t.Errorf("flag %s: %+v, want %+v", got.Flag, got, want)
		}
	}
	for _, r := range out.Read {
		if r.Path == "/home/u/.ssh" && r.Source != "command line" {
			t.Errorf("source of a flag's rule = %q", r.Source)
		}
	}

	// Two flags against each other are refused.
	resolveErr(t, f, "contradiction", []string{"open"}, flag(LaunchRead, "/opt/x"), flag(LaunchExclude, "/opt/x"))
	// A relative path is refused: the command line resolves it first.
	for _, path := range []string{"relative/x"} {
		if _, err := f.Resolve(Launch{Profiles: []string{"open"}, Extra: []LaunchRule{flag(LaunchRead, path)}}, testRoot, testHome); err == nil || !strings.Contains(err.Error(), "--read") {
			t.Errorf("--read %q must be refused by name, got %v", path, err)
		}
	}
	// A path with a space inside a name is one path.
	out = resolve(t, f, nil, flag(LaunchRead, "/home/u/Library/Application Support/x"))
	if got := rulePaths(out.Read, true); !slices.Equal(got, []string{"/home/u/Library/Application Support/x"}) {
		t.Errorf("a path with a space: %v", got)
	}
}

// What a sandbox filter may not hold.
func TestFilterRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		filter, want string
	}{
		"a root line":           {"root ~\nexclude ./x", "no root line"},
		"version 1":             {"version 1\nexclude /x", "autoversion filter convert"},
		"a type on a literal":   {"exclude f:./.env", "no f: or d: on a literal path"},
		"** under the home":     {"exclude ~/**/.env", "** directly under ~ or /"},
		"** under /":            {"/**/x", "** directly under ~ or /"},
		"no anchor":             {"exclude x", "no-anchor"},
		"a profile on use":      {"use secrets", "secrets is a profile"},
		"a built-in group":      {"use caches", "unknown-rules"},
		"an unknown name":       {"use nope", "known: old, rooted, shared/caches, unversioned"},
		"a bare override":       {"override ~/.ssh", "bad-override"},
		"include and exclude":   {"./x\nexclude ./x", "contradiction"},
		"override both ways":    {"override include ./x\noverride exclude ./x", "contradiction"},
		"the whole filesystem":  {"exclude /", "whole-root"},
		"a version 1 used file": {"use old", "autoversion filter convert"},
		"a used file, no line":  {"use unversioned", "version 2"},
		"a root line, used":     {"use rooted", "root"},
	} {
		f := testProfiles()
		f.Named["old"] = "version 1\nexclude /x\n"
		f.Named["unversioned"] = "exclude ~/x\n"
		f.Named["rooted"] = "version 2\nroot /\nexclude /x\n"
		for _, side := range []string{"read", "write"} {
			p := ProfileFilters{Read: tc.filter}
			if side == "write" {
				p = ProfileFilters{Write: tc.filter}
			}
			f.Profiles["mine"] = p
			_, err := f.Resolve(Launch{Profiles: []string{"mine"}}, testRoot, testHome)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s, in the %s filter: want an error containing %q, got %v", name, side, tc.want, err)
			}
			if err != nil && strings.Contains(err.Error(), "use profile") {
				t.Errorf("%s: a profile's own filter is not a used one: %v", name, err)
			}
			if err != nil && !strings.Contains(err.Error(), "profile mine") && !strings.Contains(err.Error(), "filter ") {
				t.Errorf("%s: the error does not say where: %v", name, err)
			}
			if f.Check() == nil {
				t.Errorf("%s: Check must report it when the configuration loads", name)
			}
		}
	}
}

// A named filter is for a use line inside a block. None has the name of a
// profile.
func TestNamedFilters(t *testing.T) {
	f := testProfiles()
	f.Profiles["mine"] = ProfileFilters{Read: "use shared/caches\n./x"}
	out := resolve(t, f, []string{"mine"})
	if got := rulePaths(out.Read, true); !slices.Equal(got, []string{"/home/u/.cache/shared", "/work/proj/x"}) {
		t.Errorf("read includes = %v", got)
	}
	for _, r := range out.Read {
		if r.Path == "/home/u/.cache/shared" && r.Source != "filter shared/caches" {
			t.Errorf("source = %q", r.Source)
		}
	}
	rules, err := f.NamedRules("shared/caches", testRoot, testHome)
	if err != nil || len(rules) != 2 {
		t.Errorf("NamedRules = %v, %v", rules, err)
	}
	if _, err := f.NamedRules("nope", testRoot, testHome); err == nil {
		t.Error("an unknown filter must be an error")
	}
	if err := f.Check(); err != nil {
		t.Errorf("Check: %v", err)
	}

	f.Named["secrets"] = "version 2\nexclude ~/x\n"
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "name of a profile") {
		t.Errorf("a filter named like a profile must be refused, got %v", err)
	}
	delete(f.Named, "secrets")
	f.Named["loop-a"], f.Named["loop-b"] = "version 2\nuse loop-b\n", "version 2\nuse loop-a\n"
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "use-cycle") {
		t.Errorf("a cycle must be refused, got %v", err)
	}
}

// What a sandbox cannot apply is ignored with a warning that says why, so
// a filter shared with a backup still loads. The library's own warnings
// are passed through.
func TestFilterWarnings(t *testing.T) {
	f := testProfiles()
	f.Named["backup"] = "version 2\nmax-file-size 10M\nmax-file-size none ./big\nexclude marker:CACHEDIR.TAG\nexclude xattr:com.apple.metadata:com_apple_backup_excludeItem\nexclude ~/.cache/x\n"
	f.Profiles["mine"] = ProfileFilters{Use: []string{"open"},
		Read:  "types decay\nuse backup\nexclude marker:.nobackup\noverride include ~/nothing-here",
		Write: "override max-file-size 1G\noverride exclude ./never-included"}
	out := resolve(t, f, []string{"mine"})
	if got := rulePaths(out.Read, false); !slices.Contains(got, "/home/u/.cache/x") {
		t.Errorf("the path rules of the filter still apply: %v", got)
	}
	for _, want := range []string{
		"filter backup: max-file-size 10M: ignored",
		"filter backup: max-file-size none ./big: ignored",
		"filter backup, line 4: exclude marker:CACHEDIR.TAG: ignored: a marker rule has no path",
		"a command can delete a marker in a folder it can write",
		"filter backup, line 5: exclude xattr:com.apple.metadata:com_apple_backup_excludeItem: ignored: an attribute rule needs a walk",
		"not backed up",
		"read_filter of profile mine: types decay: ignored",
		"read_filter of profile mine, line 3: exclude marker:.nobackup: ignored",
		"write_filter of profile mine: max-file-size 1G: ignored",
		"read_filter of profile mine, line 4: overrides-nothing: override include ~/nothing-here",
		"write_filter of profile mine, line 2: overrides-nothing: override exclude ./never-included",
	} {
		if !slices.ContainsFunc(out.Warnings, func(w string) bool { return strings.Contains(w, want) }) {
			t.Errorf("no warning containing %q in:\n%s", want, strings.Join(out.Warnings, "\n"))
		}
	}
	if n := len(out.Warnings); n != 9 {
		t.Errorf("%d warnings, want 9, each once:\n%s", n, strings.Join(out.Warnings, "\n"))
	}
	// Warnings are not errors: the configuration loads.
	if err := f.Check(); err != nil {
		t.Errorf("Check: %v", err)
	}
}

// Build takes the rules from the filters: a write exclude is a read-only
// path inside a writable folder, and the warnings and flags reach the
// policy.
func TestBuildFromFilters(t *testing.T) {
	in := testInput(t)
	in.Filters = testProfiles()
	in.Filters.Profiles["extra"] = ProfileFilters{Read: "exclude marker:x", Write: "~/out\nexclude ~/out/keep\nexclude ./vendor\nexclude ~/elsewhere\nexclude ~/.ssh"}
	in.Profiles = []string{"open", "go", "extra"}
	in.Extra = []LaunchRule{flag(LaunchRead, filepath.Join(in.Home, "Documents"))}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if w := paths(p.Write); !slices.Contains(w, filepath.Join(in.Home, "go/pkg")) || !slices.Contains(w, filepath.Join(in.Home, "out")) {
		t.Errorf("write = %v", w)
	}
	if ex := paths(p.Exclude); !slices.Contains(ex, filepath.Join(in.Home, ".ssh")) || slices.Contains(ex, filepath.Join(in.Home, "Documents")) {
		t.Errorf("exclude = %v", ex)
	}
	// Read-only: inside a writable folder only. Elsewhere nothing is
	// writable, and an excluded path is closed already.
	want := []string{filepath.Join(in.Home, "out/keep"), filepath.Join(in.WorkDir, "vendor")}
	if got := paths(p.ReadOnly); !slices.Equal(got, want) {
		t.Errorf("ReadOnly = %v, want %v", got, want)
	}
	if ex := paths(p.Exclude); slices.Contains(ex, filepath.Join(in.Home, "out/keep")) || slices.Contains(ex, filepath.Join(in.WorkDir, "vendor")) {
		t.Errorf("an exclude of the write filter does not close reading: %v", ex)
	}
	if !p.Readable(filepath.Join(in.Home, "out/keep/file")) {
		t.Error("a path the write filter excludes stays readable")
	}
	// The home is readable: an include inside it changes nothing.
	if len(p.Warnings) != 2 || !strings.Contains(p.Warnings[0], "marker:x") || !strings.Contains(p.Warnings[1], "changes-nothing: include ~/Library/go") {
		t.Errorf("Warnings = %v", p.Warnings)
	}
	if len(p.Flags) != 1 || p.Flags[0].Path != filepath.Join(in.Home, "Documents") || len(p.Flags[0].Replaced) != 1 {
		t.Errorf("Flags = %+v", p.Flags)
	}
	if at := slices.IndexFunc(p.Write, func(r Rule) bool { return r.Path == filepath.Join(in.Home, "go/pkg") }); at < 0 || p.Write[at].Source != "go" {
		t.Errorf("write = %+v", p.Write)
	}
	// Both backends render it; fence denies the write and not the read.
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(in.Home, "out/keep")
	if fs := cfg.Filesystem; !slices.Contains(fs.DenyWrite, keep) || slices.Contains(fs.DenyRead, keep) {
		t.Errorf("fence: %+v", fs)
	}
	nono, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil || !slices.Contains(nono.UnsafeSeatbelt, `(deny file-write* (subpath "`+keep+`"))`) {
		t.Errorf("nono: %v, %v", nono, err)
	}

	// An exclude of the working folder against the include of an open
	// profile is a contradiction like any other.
	in.Filters.Profiles["extra"] = ProfileFilters{Write: "exclude ."}
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "contradiction") {
		t.Errorf("a write exclude of the working folder against its include, got %v", err)
	}
	// A write inside a path the write filter excludes: fence takes the
	// deeper path, nono has no checked rule for it.
	in.Filters.Profiles["extra"] = ProfileFilters{Write: "~/out\nexclude ~/out/keep\n~/out/keep/open"}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderFence(p, "darwin"); err != nil {
		t.Errorf("fence: %v", err)
	}
	if _, err := RenderNono(p, NonoInfo{}, "darwin"); err == nil || !strings.Contains(err.Error(), "write filter excludes") {
		t.Errorf("nono must refuse it by name, got %v", err)
	}
}

// Two rules of the filters that name one place through a link are not
// seen by the library: refused, never one silently dropped.
func TestGrantAndExcludeThroughLink(t *testing.T) {
	in := testInput(t)
	real := filepath.Join(in.Home, "real")
	if err := mkdirAndLink(real, filepath.Join(in.Home, "link")); err != nil {
		t.Fatal(err)
	}
	in.Read = []string{"~/link"}
	in.Exclude = []string{"~/real"}
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "through a link") {
		t.Errorf("want an error about the link, got %v", err)
	}
}

// Readable: the nearest rule decides, and a path of the home that no rule
// covers is readable only through the home grant.
func TestPolicyReadable(t *testing.T) {
	in := testInput(t)
	in.Exclude = []string{"~/.ssh", "~/Library/App", "/Volumes"}
	in.Read = []string{"~/.ssh/config", "~/Library/App/go", "/opt/data"}
	in.Write = []string{"~/go/pkg", "~/Library/App/out"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	home := in.Home
	for path, want := range map[string]bool{
		filepath.Join(home, "notes.txt"):          true,  // the home
		filepath.Join(home, ".ssh"):               false, // excluded
		filepath.Join(home, ".ssh/id_rsa"):        false, // below an exclude
		filepath.Join(home, ".ssh/config"):        true,  // a read inside the exclude
		filepath.Join(home, "Library/App/go/env"): true,
		filepath.Join(home, "Library/App/x"):      false,
		filepath.Join(home, "Library/App/out/f"):  true, // a writable path is readable
		filepath.Join(home, "go/pkg/mod"):         true,
		in.WorkDir:                                true,
		filepath.Join(in.ProjectDir, "ateam.hcl"): false, // ateam's own exclude
		in.AteamHome:    false,
		"/Volumes/disk": false,
		"/opt/data/x":   true,
		"/usr/bin/true": true, // no rule: the backend's own, outside the home
	} {
		if got := p.Readable(path); got != want {
			t.Errorf("Readable(%s) = %v, want %v", path, got, want)
		}
		_, excluded := p.Excluded(path)
		if excluded == want {
			t.Errorf("Excluded(%s) = %v", path, excluded)
		}
	}
}

func mkdirAndLink(dir, link string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Symlink(dir, link)
}

// agentProfiles is testProfiles with an agent's own profile, whose write
// filter overrides an exclude of "secrets" on the same path.
func agentProfiles() Filters {
	f := testProfiles()
	f.Profiles["secrets"] = ProfileFilters{Read: "exclude ~/.ssh\nexclude ~/Keys\n"}
	f.Profiles["agent/x"] = ProfileFilters{Write: "~/.agent\noverride include ~/Keys"}
	return f
}

func excluded(out *ResolvedFilters, path string) bool {
	return slices.Contains(rulePaths(out.Read, false), path)
}

// The order of use: the launch's rules, then the agent's profile, then the
// profiles selected. The agent's override reaches the selected profiles by
// the ordinary rule, also when a profile names the agent's profile itself.
func TestAgentProfileIsUsedAboveTheSelectedOnes(t *testing.T) {
	f := agentProfiles()
	f.Profiles["mine"] = ProfileFilters{Use: []string{"agent/x", "go"}}
	for name, l := range map[string]Launch{
		"added by ateam":           {Profiles: []string{"open"}, Agent: "agent/x", AddAgent: true},
		"added, and listed too":    {Profiles: []string{"open", "agent/x"}, Agent: "agent/x", AddAgent: true},
		"listed on the launch":     {Profiles: []string{"agent/x", "open"}, Agent: "agent/x"},
		"used by a profile":        {Profiles: []string{"open", "mine"}, Agent: "agent/x"},
		"used by a profile, added": {Profiles: []string{"mine", "open"}, Agent: "agent/x", AddAgent: true},
	} {
		out, err := f.Resolve(l, testRoot, testHome)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if excluded(out, "/home/u/Keys") || !slices.Contains(rulePaths(out.Write, true), "/home/u/Keys") || !excluded(out, "/home/u/.ssh") {
			t.Errorf("%s: read %v, write %v", name, out.Read, out.Write)
		}
		if n := len(rulePaths(out.Write, true)); n != len(slices.Compact(rulePaths(out.Write, true))) {
			t.Errorf("%s: the agent's rules are there twice: %v", name, out.Write)
		}
		if len(out.Replaced) != 1 || !strings.Contains(out.Replaced[0].By, "write_filter of profile agent/x, line 2") || out.Replaced[0].Where != "read filter, secrets, line 2" || out.Replaced[0].Flag {
			t.Errorf("%s: Replaced = %+v", name, out.Replaced)
		}
		if len(out.Warnings) != 0 {
			t.Errorf("%s: warnings %v", name, out.Warnings)
		}
		// The agent's rules come first among the profiles'.
		if out.Write[0].Source != "agent/x" {
			t.Errorf("%s: the first rule is of %s", name, out.Write[0].Source)
		}
	}
	// Not the agent of the launch: a profile like another, beside the one
	// that excludes. Its override cannot reach it.
	for name, l := range map[string]Launch{
		"no agent":      {Profiles: []string{"open", "agent/x"}},
		"another agent": {Profiles: []string{"open", "agent/x"}, Agent: "agent/y", AddAgent: true},
		"not listed":    {Profiles: []string{"open"}, Agent: "agent/x"},
	} {
		out, err := f.Resolve(l, testRoot, testHome)
		if name == "not listed" {
			if err != nil || !excluded(out, "/home/u/Keys") || len(out.Write) != 0 {
				t.Errorf("%s: an agent's profile nobody adds is not used: %+v, %v", name, out, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "contradiction") {
			t.Errorf("%s: want a contradiction, got %v", name, err)
		}
	}

	// A profile that uses the agent's profile and excludes the path the
	// agent overrides: an error when the configuration loads, never a
	// path left open silently.
	f.Profiles["top"] = ProfileFilters{Use: []string{"open", "agent/x"}, Read: "exclude ~/Keys"}
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), `profile "top"`) || !strings.Contains(err.Error(), "contradiction") {
		t.Errorf("Check: %v", err)
	}
	delete(f.Profiles, "top")
	// Above the selected profiles, the agent's override also replaces an
	// exclude a selected profile wrote itself: it is listed.
	f.Profiles["closed"] = ProfileFilters{Use: []string{"open"}, Read: "exclude ~/Keys"}
	out, err := f.Resolve(Launch{Profiles: []string{"closed"}, Agent: "agent/x", AddAgent: true}, testRoot, testHome)
	if err != nil || excluded(out, "/home/u/Keys") || len(out.Replaced) != 2 {
		t.Errorf("the agent's override over two excludes: %+v, %v", out, err)
	}
}

// --exclude over an override of a profile closes the path: the flag is
// above every profile, the agent's included.
func TestExcludeFlagOverAProfileOverride(t *testing.T) {
	f := agentProfiles()
	out, err := f.Resolve(Launch{Profiles: []string{"open"}, Agent: "agent/x", AddAgent: true, Extra: []LaunchRule{flag(LaunchExclude, "/home/u/Keys")}}, testRoot, testHome)
	if err != nil {
		t.Fatal(err)
	}
	if !excluded(out, "/home/u/Keys") || slices.Contains(rulePaths(out.Write, true), "/home/u/Keys") {
		t.Errorf("read %v, write %v", out.Read, out.Write)
	}
	var lines []string
	for _, r := range out.Replaced {
		lines = append(lines, r.By+" -> "+r.Rule+" ("+r.Where+")")
	}
	for _, want := range []string{
		"--exclude /home/u/Keys -> override include ~/Keys (write filter, agent/x, line 2)",
		"which counts in the read filter too) -> exclude ~/Keys (read filter, secrets, line 2)",
	} {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, want) }) {
			t.Errorf("no replacement %q in:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	if len(out.Flags) != 1 || !out.Flags[0].InWrite || len(out.Flags[0].Replaced) == 0 {
		t.Errorf("Flags = %+v", out.Flags)
	}
	// The same over an override a selected profile wrote in its read filter.
	f.Profiles["opener"] = ProfileFilters{Use: []string{"open"}, Read: "override include ~/.ssh"}
	out = resolve(t, f, []string{"opener"}, flag(LaunchExclude, "/home/u/.ssh"))
	if !excluded(out, "/home/u/.ssh") || !out.Flags[0].InRead {
		t.Errorf("read %v, flags %+v", out.Read, out.Flags)
	}
}

// An override reaches a rule through two use paths: replaced once.
func TestOverrideThroughADiamond(t *testing.T) {
	f := Filters{Profiles: map[string]ProfileFilters{
		"base":  {Read: "exclude ~/x"},
		"left":  {Use: []string{"base"}},
		"right": {Use: []string{"base"}},
		"top":   {Use: []string{"left", "right"}, Read: "override include ~/x"},
	}}
	out := resolve(t, f, []string{"top"})
	if excluded(out, "/home/u/x") || len(out.Replaced) != 1 || len(out.Warnings) != 0 {
		t.Errorf("read %v, replaced %+v, warnings %v", out.Read, out.Replaced, out.Warnings)
	}
	if err := f.Check(); err != nil {
		t.Error(err)
	}
	// An override on one branch does not reach the other branch's rule.
	f.Profiles["left"] = ProfileFilters{Read: "override include ~/y"}
	f.Profiles["right"] = ProfileFilters{Read: "exclude ~/y"}
	resolveErr(t, f, "contradiction", []string{"top"})
}

// A path of ateam's configuration (rw_paths, sandbox_extra) is an override
// of the launch like a flag: what it replaces is listed with what set it,
// and it draws no warning when it replaces nothing.
func TestConfigurationPathsAreListedOverrides(t *testing.T) {
	f := testProfiles()
	rw := LaunchRule{Kind: LaunchWrite, Path: "/home/u/.ssh", Source: "agent claude, rw_paths"}
	ro := LaunchRule{Kind: LaunchRead, Path: "/home/u/Documents", Source: "agent claude, ro_paths"}
	extra := LaunchRule{Kind: LaunchWrite, Path: "/opt/never-excluded", Source: "sandbox_extra allow_write"}
	out := resolve(t, f, []string{"open"}, rw, ro, extra)
	if excluded(out, "/home/u/.ssh") || excluded(out, "/home/u/Documents") || len(out.Warnings) != 0 || len(out.Flags) != 0 {
		t.Errorf("read %v, warnings %v, flags %v", out.Read, out.Warnings, out.Flags)
	}
	var lines []string
	for _, r := range out.Replaced {
		if r.Flag {
			t.Errorf("not a flag: %+v", r)
		}
		lines = append(lines, r.By+" -> "+r.Rule+" ("+r.Where+")")
	}
	want := []string{
		"write /home/u/.ssh (agent claude, rw_paths) -> exclude ~/.ssh (read filter, secrets, line 1)",
		"read /home/u/Documents (agent claude, ro_paths) -> exclude ~/Documents (read filter, private, line 1)",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("replaced:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// A path of a flag or of ateam's configuration is an exact path: every
// character is taken as written, never as a pattern or as several paths.
func TestLaunchPathsWithSpecialCharacters(t *testing.T) {
	f := testProfiles()
	for _, char := range []string{"*", "?", "[", "]", "{", "}", "\\", "$", "!", " #", "{b,c}", "[z]", "**"} {
		path := "/opt/a" + char + "b/c" + char
		for _, rule := range []LaunchRule{flag(LaunchWrite, path), {Kind: LaunchRead, Path: path, Source: "sandbox_extra allow_read"}, flag(LaunchExclude, path)} {
			out, err := f.Resolve(Launch{Extra: []LaunchRule{rule}}, testRoot, testHome)
			if err != nil {
				t.Errorf("%s: %v", rule.by(), err)
				continue
			}
			got := rulePaths(slices.Concat(out.Read, out.Write), rule.Kind != LaunchExclude)
			if len(slices.Compact(got)) != 1 || got[0] != path {
				t.Errorf("%s: one rule on that path, got %v", rule.by(), got)
			}
		}
	}
	// The same path as a rule written in a profile: the flag replaces it.
	f.Profiles["odd"] = ProfileFilters{Read: "exclude ~/My Files/a b"}
	out := resolve(t, f, []string{"odd"}, flag(LaunchRead, "/home/u/My Files/a b"))
	if excluded(out, "/home/u/My Files/a b") || len(out.Replaced) != 1 {
		t.Errorf("read %v, replaced %+v", out.Read, out.Replaced)
	}
	// A wildcard rule with the same text is another rule: the flag names
	// the entry called "a*", it does not replace the pattern.
	if _, err := f.Resolve(Launch{Extra: []LaunchRule{flag(LaunchRead, "relative/dir")}}, testRoot, testHome); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Errorf("a relative path: %v", err)
	}
	// The whole filesystem and the home, as bare forms.
	out = resolve(t, f, nil, flag(LaunchRead, "/"), flag(LaunchExclude, "/home/u"))
	if out.ReadRoot == nil || !out.ReadRoot.Include || len(rulePaths(out.Read, true)) != 0 || !excluded(out, "/home/u") {
		t.Errorf("root %+v, read %v", out.ReadRoot, out.Read)
	}
}

// A message about a profile's own filter names the attribute, the profile
// and the line, never a used filter, and never the placeholder folders
// the load-time check binds to.
func TestFilterErrorWording(t *testing.T) {
	f := testProfiles()
	f.Profiles["t/x"] = ProfileFilters{Use: []string{"open"}, Read: "# mine\n~/.ssh\nexclude x"}
	err := f.Check()
	if err == nil || !strings.Contains(err.Error(), `read_filter of profile t/x, line 3: no-anchor: "x"`) || !strings.Contains(err.Error(), "./ (the folder granted to the launch)") {
		t.Errorf("Check: %v", err)
	}
	f.Profiles["t/x"] = ProfileFilters{Use: []string{"open"}, Read: "# mine\n~/.ssh", Write: "~/Documents"}
	err = f.Check()
	for _, bad := range []string{"use profile", "/ateam-check", "the root"} {
		if err == nil || strings.Contains(err.Error(), bad) {
			t.Errorf("the error holds %q: %v", bad, err)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "include ~/.ssh (read_filter of profile t/x, line 2) against exclude ~/.ssh (read_filter of profile secrets, line 1)") {
		t.Errorf("Check: %v", err)
	}
	f.Profiles["t/x"] = ProfileFilters{Use: []string{"open"}, Write: "~/Documents"}
	if err = f.Check(); err == nil || strings.Contains(err.Error(), "/ateam-check") || !strings.Contains(err.Error(), "exclude ~/Documents (read_filter of profile private, line 1) against include ~/Documents (write_filter of profile t/x, line 1)") {
		t.Errorf("Check: %v", err)
	}
	// A cause is kept.
	f.Profiles["t/x"] = ProfileFilters{Use: []string{"gone"}}
	if _, err = f.Resolve(Launch{Profiles: []string{"t/x"}}, testRoot, testHome); err == nil || !strings.Contains(err.Error(), `profile t/x uses profile "gone"`) || !strings.Contains(err.Error(), "unknown-rules") {
		t.Errorf("an unknown used profile: %v", err)
	}
	if _, err = f.Resolve(Launch{Profiles: []string{"gone"}}, testRoot, testHome); err == nil || !strings.Contains(err.Error(), "unknown-rules") {
		t.Errorf("an unknown profile: %v", err)
	}
}

// A user's profile named "ateam" is a profile like another: its rules are
// not taken for the ones ateam adds itself.
func TestProfileNamedAteamIsNotAteam(t *testing.T) {
	in := testInput(t)
	in.Filters = Filters{Profiles: map[string]ProfileFilters{"ateam": {Read: "exclude ~/mine\nexclude " + in.AteamHome + "/extra"}}}
	in.Profiles = []string{"ateam"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range p.Exclude {
		own := r.Path != filepath.Join(in.Home, "mine") && r.Path != filepath.Join(in.AteamHome, "extra")
		if r.Own != own {
			t.Errorf("%s (%s): Own = %v", r.Path, r.Source, r.Own)
		}
	}
	// A grant inside ateam's folder opens ateam's own excludes below it,
	// not the profile's.
	in.Write = []string{in.AteamHome + "/extra/sub"}
	in.Read = []string{in.ProjectDir}
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, filepath.Join(in.AteamHome, "extra")) || containsPath(p.Exclude, filepath.Join(in.ProjectDir, "ateam.hcl")) {
		t.Errorf("excludes %v, %v", paths(p.Exclude), err)
	}
}
