package sandboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// scratchTree makes files (a name ending in / is a folder) under a fresh
// folder and returns it, resolved.
func scratchTree(t *testing.T, names ...string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		path := filepath.Join(root, name)
		if strings.HasSuffix(name, "/") {
			err = os.MkdirAll(path, 0o755)
		} else if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = os.WriteFile(path, []byte("x"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// wildProfile resolves one profile with these filters, the granted folder
// being root/work and the home root.
func wildProfile(t *testing.T, root, read, write string, l Launch) (*ResolvedFilters, error) {
	t.Helper()
	f := Filters{Profiles: map[string]ProfileFilters{"mine": {Read: read, Write: write}}}
	l.Profiles = []string{"mine"}
	return f.Resolve(l, filepath.Join(root, "work"), root)
}

func under(root string, rels ...string) []string {
	out := make([]string, len(rels))
	for i, rel := range rels {
		out[i] = filepath.Join(root, rel)
	}
	slices.Sort(out)
	return out
}

func expansionOf(t *testing.T, out *ResolvedFilters, rule string) Expansion {
	t.Helper()
	at := slices.IndexFunc(out.Expansions, func(e Expansion) bool { return e.Rule == rule })
	if at < 0 {
		t.Fatalf("no expansion of %q in %+v", rule, out.Expansions)
	}
	return out.Expansions[at]
}

// A wildcard rule becomes the paths it matches at launch, each decided as
// the matcher decides for a backup: the closest match, a literal rule over
// a wildcard on one path.
func TestWildcardExpansion(t *testing.T) {
	root := scratchTree(t, "work/.env", "work/a/.env", "work/a/b/.env", "work/a/b/main.go", "work/node/x.js", "other/.env")
	out, err := wildProfile(t, root, "~\nexclude ./**/.env\ninclude ./a/.env", "", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	// work/a/.env is included by a literal rule: it wins over the match.
	if got, want := rulePaths(out.Read, false), under(root, "work/.env", "work/a/b/.env"); !slices.Equal(got, want) {
		t.Errorf("excludes = %v, want %v", got, want)
	}
	e := expansionOf(t, out, "exclude ./**/.env")
	if !slices.Equal(e.Paths, under(root, "work/.env", "work/a/b/.env")) || e.Include || !e.InRead || e.Where != "read_filter of profile mine, line 2" {
		t.Errorf("expansion = %+v", e)
	}
	for _, r := range out.Read {
		if !r.Include && (!r.Expanded || r.Written != "exclude ./**/.env" || r.Source != "mine") {
			t.Errorf("an expanded rule keeps where it comes from: %+v", r)
		}
	}
	// The walk starts at the folder in front of the wildcard: the entries
	// of work, not of the home around it.
	if out.Walk.Entries != 8 || out.Walk.Rules != 1 || out.Walk.Paths != 2 {
		t.Errorf("walk = %+v, want 8 entries (work alone), 1 rule, 2 paths", out.Walk)
	}

	// A literal folder first narrows the walk further; a name pattern, and
	// a pattern in one folder.
	out, err = wildProfile(t, root, "exclude ./a/**/*.go\nexclude ./*/x.js\nexclude ~/o*", "", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rulePaths(out.Read, false), under(root, "work/a/b/main.go", "work/node/x.js", "other"); !slices.Equal(got, want) {
		t.Errorf("excludes = %v, want %v", got, want)
	}
}

// A folder that is left out is entered only where an include can match
// below it; a link is an entry and is not followed.
func TestWildcardWalkPruningAndLinks(t *testing.T) {
	root := scratchTree(t, "work/vendor/lib/a.pem", "work/vendor/lib/keep.txt", "work/src/b.pem", "outside/.env", "outside/c.pem")
	if err := os.Symlink(filepath.Join(root, "outside"), filepath.Join(root, "work", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside", ".env"), filepath.Join(root, "work", "src", ".env")); err != nil {
		t.Fatal(err)
	}
	out, err := wildProfile(t, root, "exclude ./vendor\nexclude ./**/*.pem\nexclude ./**/.env", "", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	// vendor is excluded as a whole and no include can match in it: not
	// entered. The link to a folder is not followed; the link named .env
	// is an entry.
	if got, want := rulePaths(out.Read, false), under(root, "work/vendor", "work/src/b.pem", "work/src/.env"); !slices.Equal(got, want) {
		t.Errorf("excludes = %v, want %v", got, want)
	}
	if out.Walk.Entries != 5 { // vendor, src, link, src/b.pem, src/.env
		t.Errorf("entries visited = %d, want 5: vendor and the link's target are not entered", out.Walk.Entries)
	}
	// An include that can match below the excluded folder: it is entered,
	// and the match is a path opened inside it.
	out, err = wildProfile(t, root, "exclude ./vendor\ninclude ./**/keep.txt", "", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rulePaths(out.Read, true), under(root, "work/vendor/lib/keep.txt"); !slices.Equal(got, want) {
		t.Errorf("includes = %v, want %v", got, want)
	}
	// The exception form: everything of a folder but one entry.
	out, err = wildProfile(t, root, "exclude ./vendor/lib/!keep.txt", "", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rulePaths(out.Read, false), under(root, "work/vendor/lib/a.pem")) || !slices.Equal(rulePaths(out.Read, true), under(root, "work/vendor/lib/keep.txt")) {
		t.Errorf("read = %+v", out.Read)
	}
}

// f: and d: on a wildcard rule choose files or folders; on a literal path
// they stay refused.
func TestWildcardTypes(t *testing.T) {
	root := scratchTree(t, "work/a/build/", "work/b/build", "work/c/build/out")
	out, err := wildProfile(t, root, "exclude d:./**/build", "exclude f:./**/build", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rulePaths(out.Read, false), under(root, "work/a/build", "work/c/build"); !slices.Equal(got, want) {
		t.Errorf("d: matches folders: %v, want %v", got, want)
	}
	if got, want := rulePaths(out.Write, false), under(root, "work/b/build"); !slices.Equal(got, want) {
		t.Errorf("f: matches files: %v, want %v", got, want)
	}
	if _, err := wildProfile(t, root, "exclude f:./b/build", "", Launch{}); err == nil || !strings.Contains(err.Error(), "no f: or d: on a literal path") {
		t.Errorf("a type on a literal path: %v", err)
	}
}

// A wildcard that matches nothing is not an error: it covers what exists
// at launch. It is listed, and an include still means ateam decides what
// is readable.
func TestWildcardMatchesNothing(t *testing.T) {
	root := scratchTree(t, "work/main.go")
	out, err := wildProfile(t, root, "./**/*.md\nexclude ./**/.env", "", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Read) != 0 || len(out.Expansions) != 2 || len(expansionOf(t, out, "include ./**/*.md").Paths) != 0 || !out.ReadIncludes {
		t.Errorf("read %v, expansions %+v, includes %v", out.Read, out.Expansions, out.ReadIncludes)
	}
	in := testInput(t)
	in.native = true
	in.Read = []string{"./**/*.md"}
	p, err := in.build()
	if err != nil || !p.DecidesRead || len(p.Expansions) != 1 {
		t.Errorf("a pattern that matches nothing must not leave reading to the backend: %+v, %v", p, err)
	}
	if cfg, err := RenderFence(p, "darwin"); err != nil || !cfg.Filesystem.DefaultDenyRead {
		t.Errorf("fence: %+v, %v", cfg, err)
	}
}

// The limits: the paths produced over both filters and the entries the
// walk visits, each with a warning before the error.
func TestWildcardLimits(t *testing.T) {
	root := scratchTree(t, "work/a/.env", "work/b/.env", "work/c/.env", "work/d/x", "work/e/x")
	read, write := "exclude ./**/.env", "exclude ./*/x"
	out, err := wildProfile(t, root, read, write, Launch{})
	if err != nil || len(out.Warnings) != 0 || out.Walk.Paths != 5 {
		t.Fatalf("the defaults: %+v, %v", out, err)
	}
	if _, err = wildProfile(t, root, read, write, Launch{MaxPaths: 4}); err == nil || !strings.Contains(err.Error(), "match 5 paths, more than 4") || !strings.Contains(err.Error(), "wildcard_max_paths") {
		t.Errorf("above the path limit: %v", err)
	}
	out, err = wildProfile(t, root, read, write, Launch{MaxPaths: 20})
	if err != nil || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "match 5 paths, more than 4") {
		t.Errorf("above a fifth of the path limit: %v, %v", out, err)
	}
	// Entries: each filter walks work (5 folders, 5 files).
	if out.Walk.Entries != 20 {
		t.Errorf("entries = %d, want 20", out.Walk.Entries)
	}
	if _, err = wildProfile(t, root, read, write, Launch{MaxEntries: 19}); err == nil || !strings.Contains(err.Error(), "more than 19 entries") || !strings.Contains(err.Error(), "wildcard_max_entries") {
		t.Errorf("above the entry limit: %v", err)
	}
	out, err = wildProfile(t, root, read, write, Launch{MaxEntries: 100})
	if err != nil || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "visit 20 entries, more than 10") {
		t.Errorf("above a tenth of the entry limit: %v, %v", out, err)
	}
	if DefaultMaxPaths/warnPathsPer != 100 || DefaultMaxEntries/warnEntriesPer != 10000 || DefaultMaxPaths != 500 || DefaultMaxEntries != 100000 {
		t.Error("the default limits: a warning above 100 paths and 10,000 entries, an error above 500 and 100,000")
	}
}

// The check that runs when the configuration loads reads no disk; the
// listings of one launch are read once and shared.
func TestWildcardWalkIsSharedAndNotRunAtLoad(t *testing.T) {
	root := scratchTree(t, "work/a/.env", "work/b/.env")
	f := Filters{Walks: NewWalks(), Profiles: map[string]ProfileFilters{
		"mine": {Read: "exclude ./**/.env\nexclude /etc/*.conf\nexclude " + root + "/work/*/.env"},
	}}
	if err := f.Check(); err != nil {
		t.Fatal(err)
	}
	if len(f.Walks.lists) != 0 {
		t.Errorf("the load-time check listed %d folders", len(f.Walks.lists))
	}
	f.Profiles["mine"] = ProfileFilters{Read: "exclude ./**/.env"}
	l := Launch{Profiles: []string{"mine"}}
	first, err := f.Resolve(l, filepath.Join(root, "work"), root)
	if err != nil || first.Walk.Paths != 2 {
		t.Fatalf("%+v, %v", first, err)
	}
	// A file made after the walk: the same launch does not see it (the
	// listings are shared), the next launch does.
	if err := os.WriteFile(filepath.Join(root, "work", ".env"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	again, _ := f.Resolve(l, filepath.Join(root, "work"), root)
	if again.Walk.Paths != 2 {
		t.Errorf("the same launch walked again: %d paths", again.Walk.Paths)
	}
	f.Walks = NewWalks()
	if next, _ := f.Resolve(l, filepath.Join(root, "work"), root); next.Walk.Paths != 3 {
		t.Errorf("the next launch: %d paths, want 3", next.Walk.Paths)
	}
}

// Between the two filters, on one path: a rule written for the path wins
// over what a wildcard matched; of two matches the exclude wins.
func TestWildcardAgainstTheOtherFilter(t *testing.T) {
	root := scratchTree(t, "work/a/.env", "work/b/.env", "work/x/out/", "work/y/out/")
	out, err := wildProfile(t, root, "exclude ./**/.env\nexclude ./x/out", "./a/.env\n./**/out", Launch{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rulePaths(out.Read, false), under(root, "work/b/.env", "work/x/out"); !slices.Equal(got, want) {
		t.Errorf("read excludes = %v, want %v", got, want)
	}
	if got, want := rulePaths(out.Write, true), under(root, "work/a/.env", "work/y/out"); !slices.Equal(got, want) {
		t.Errorf("write includes = %v, want %v", got, want)
	}
	out, err = wildProfile(t, root, "exclude ./**/out", "./*/out", Launch{})
	if err != nil || len(rulePaths(out.Write, true)) != 0 || len(rulePaths(out.Read, false)) != 2 {
		t.Errorf("two matches on one path: the exclude wins: %+v, %v", out, err)
	}
}

// The promise: a literal path always holds, a wildcard covers what exists
// when the policy is built.
func TestWildcardCoversWhatExistsAtLaunch(t *testing.T) {
	in := testInput(t)
	env := filepath.Join(in.WorkDir, "svc", ".env")
	if err := os.MkdirAll(filepath.Dir(env), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"./**/.env", "./later/.env"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	later, cloned := filepath.Join(in.WorkDir, "later", ".env"), filepath.Join(in.WorkDir, "cloned", ".env")
	if !containsPath(p.Exclude, env) || !containsPath(p.Exclude, later) || p.Readable(env) {
		t.Errorf("excludes = %v", paths(p.Exclude))
	}
	if at := slices.IndexFunc(p.Exclude, func(r Rule) bool { return r.Path == env }); p.Exclude[at].Source != "mine, exclude ./**/.env" {
		t.Errorf("source = %q", p.Exclude[at].Source)
	}
	// Created during the session: the literal rule holds, the wildcard
	// does not reach it.
	if err := os.MkdirAll(filepath.Dir(cloned), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cloned, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if containsPath(p.Exclude, cloned) || !p.Readable(cloned) {
		t.Error("a policy does not change after it is built")
	}
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, cloned) {
		t.Errorf("the next launch covers it: %v, %v", paths(p.Exclude), err)
	}
	// Both backends get literal paths.
	cfg, err := RenderFence(p, "linux")
	if err != nil || !slices.Contains(cfg.Filesystem.DenyRead, env) || slices.ContainsFunc(cfg.Filesystem.DenyRead, func(s string) bool { return strings.Contains(s, "*") }) {
		t.Errorf("fence: %v, %v", cfg, err)
	}
	prof, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil || !slices.Contains(prof.Filesystem.Deny, env) {
		t.Errorf("nono: %v, %v", prof, err)
	}
}
