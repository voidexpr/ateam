package sandboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// gitInput is a closed launch that reads the global git configuration, as
// sandbox/BACKEND/project does.
func gitInput(t *testing.T, files map[string]string) testIn {
	in := testInput(t)
	writeFiles(t, in.Home, files)
	in.closed, in.GOOS = true, "darwin"
	in.Read = []string{".", "~/.gitconfig", "~/.config/git"}
	in.Write = []string{"."}
	return in
}

func TestParseGitIncludes(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"c": `
[user]
	name = x
	path = ~/not-an-include
[include]
	path = ~/a ; a comment
	PATH = "b c" # another
[includeIf "gitdir:~/work/"] path = sub/d
[IncludeIf "hasconfig:remote.*.url:git@host:**/**"]
	path = /abs/e
	other = ~/f
[core]
	path = ~/g
[include
	path = ~/h
`})
	got, err := parseGitIncludes(filepath.Join(dir, "c"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, inc := range got {
		paths = append(paths, inc.path)
	}
	if want := []string{"~/a", "b c", "sub/d", "/abs/e"}; !slices.Equal(paths, want) || got[0].line != 6 {
		t.Errorf("includes = %+v, want %v", got, want)
	}
}

// The files the global git configuration includes are readable when the
// launch reads that configuration: exact paths, reading only, whatever
// the condition of an includeIf, ~/ and relative paths as git reads them.
func TestGitIncludesAreReadable(t *testing.T) {
	in := gitInput(t, map[string]string{
		".gitconfig": "[include]\n\tpath = ~/.gitconfig-a\n[includeIf \"gitdir:/nowhere/\"]\n\tpath = conf/b\n" +
			"[include]\n\tpath = ~/missing\n\tpath = $(touch ~/ran)\n\tpath = !touch ~/ran\n\tpath = ~other/x\n\tpath = ~/conf\n",
		".gitconfig-a":       "[user]\n\tname = a\n",
		"conf/b":             "",
		"conf/other":         "",
		".config/git/config": "[include]\n\tpath = extra\n",
		".config/git/extra":  "",
		"proj/.git/config":   "[include]\n\tpath = ~/repo-only\n",
		"repo-only":          "",
		"env-only":           "",
		"env.gitconfig":      "[include]\n\tpath = ~/env-only\n",
	})
	at := func(name string) string { return filepath.Join(in.Home, name) }
	t.Setenv("GIT_CONFIG_GLOBAL", at("env.gitconfig"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "include.path")
	t.Setenv("GIT_CONFIG_VALUE_0", at("env-only"))
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{at(".gitconfig-a"), at("conf/b")}
	if got := paths(p.GitIncludes); !slices.Equal(got, want) {
		t.Fatalf("git includes = %v, want %v", got, want)
	}
	for _, r := range p.GitIncludes {
		if !containsPath(p.Read, r.Path) || containsPath(p.Write, r.Path) {
			t.Errorf("%s: a read, never a write", r.Path)
		}
	}
	if src := p.GitIncludes[1].Source; src != "git: included by ~/.gitconfig, line 4" {
		t.Errorf("source = %q", src)
	}
	// ~/.config/git is read as a folder: its include is inside it already.
	// The folder of an included file is not opened, nor a folder named by
	// an include, nor what a repository's configuration or the
	// environment names.
	for path, readable := range map[string]bool{
		at("conf/b"): true, at(".config/git/extra"): true,
		at("conf/other"): false, at("conf"): false, at("repo-only"): false, at("env-only"): false, at("missing"): false,
	} {
		if p.Readable(path) != readable {
			t.Errorf("Readable(%s) = %v", path, !readable)
		}
	}
	if _, err := os.Stat(at("ran")); err == nil {
		t.Error("a value was run")
	}
	if len(p.Warnings) != 0 {
		t.Errorf("warnings = %v", p.Warnings)
	}

	// The launch does not read the global configuration: nothing follows.
	in.Read = []string{"."}
	if p, err = in.build(); err != nil || len(p.GitIncludes) != 0 || p.Readable(at(".gitconfig-a")) {
		t.Errorf("without the configuration: %v, %v", paths(p.GitIncludes), err)
	}
	// An open home: the files are inside a wider include, nothing is added.
	in.closed, in.Read = false, nil
	if p, err = in.build(); err != nil || len(p.GitIncludes) != 0 || !slices.Equal(paths(p.Read), []string{in.Home}) {
		t.Errorf("an open home: %v, read %v, %v", paths(p.GitIncludes), paths(p.Read), err)
	}
}

// Nested includes are followed to a fixed depth, and a cycle ends.
func TestGitIncludesNestedAndCycle(t *testing.T) {
	in := gitInput(t, map[string]string{
		".gitconfig": "[include]\n\tpath = ~/g1\n",
		"g1":         "[include]\n\tpath = g2\n\tpath = ~/.gitconfig\n",
		"g2":         "[include]\n\tpath = ~/g3\n\tpath = ~/g1\n",
		"g3":         "[include]\n\tpath = ~/g4\n",
		"g4":         "[include]\n\tpath = ~/g5\n",
		"g5":         "",
	})
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(in.Home, name) }
	if got, want := paths(p.GitIncludes), []string{at("g1"), at("g2"), at("g3")}; !slices.Equal(got, want) {
		t.Errorf("git includes = %v, want %v", got, want)
	}
}

// An included file an exclude covers stays closed, with a warning that
// names the file and the line; so does one the backend blocks on its own.
// A link is followed as for any literal grant: the entry is readable, the
// folder is not; a link into an excluded folder opens nothing.
func TestGitIncludesExcludedAndLinked(t *testing.T) {
	in := gitInput(t, map[string]string{
		".gitconfig":      "[include]\n\tpath = ~/.ssh/gitconfig\n\tpath = ~/.gitconfig-work\n\tpath = ~/.gitconfig-key\n\tpath = ~/.zshrc\n",
		".ssh/gitconfig":  "",
		".ssh/key":        "",
		"dot/gitconfig-w": "",
		"dot/other":       "",
		".zshrc":          "",
	})
	at := func(name string) string { return filepath.Join(in.Home, name) }
	if err := os.Symlink(at("dot/gitconfig-w"), at(".gitconfig-work")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(at(".ssh/key"), at(".gitconfig-key")); err != nil {
		t.Fatal(err)
	}
	in.Exclude = []string{"~/.ssh"}
	in.Backend = backendNono
	in.Filters.Profiles = map[string]ProfileFilters{"blocks": {Backend: "nono 1 darwin", Read: "exclude ~/.zshrc"}}
	in.Profiles = []string{"blocks"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.GitIncludes); !slices.Equal(got, []string{at("dot/gitconfig-w")}) || p.GitIncludes[0].Given != at(".gitconfig-work") {
		t.Fatalf("git includes = %+v", p.GitIncludes)
	}
	if !containsPath(p.Links, at(".gitconfig-work")) || containsPath(p.Links, at(".gitconfig-key")) {
		t.Errorf("links = %v", paths(p.Links))
	}
	for _, closed := range []string{at(".ssh/gitconfig"), at(".ssh/key"), at("dot/other"), at("dot"), at(".zshrc")} {
		if p.Readable(closed) {
			t.Errorf("%s is readable", closed)
		}
	}
	for _, want := range []string{
		"~/.gitconfig, line 2 includes ~/.ssh/gitconfig, which mine excludes (~/.ssh): it stays closed",
		"~/.gitconfig, line 4 includes ~/.gitconfig-key, which mine excludes (~/.ssh)",
		"~/.gitconfig, line 5 includes ~/.zshrc, which blocks excludes",
	} {
		if !warned(p.Warnings, want) {
			t.Errorf("no warning %q in %v", want, p.Warnings)
		}
	}
	prof, err := RenderNono(p, NonoInfo{Blocked: []string{at(".zshrc")}}, "darwin")
	if err != nil || len(prof.Filesystem.BypassProtection) != 0 || !slices.Contains(prof.Filesystem.Read, at("dot/gitconfig-w")) {
		t.Errorf("nono: %+v, %v", prof.Filesystem, err)
	}
}

// A configuration file the launch makes writable is not followed: a
// command could have written its include lines.
func TestGitIncludesOfAWritableConfiguration(t *testing.T) {
	in := gitInput(t, map[string]string{
		".gitconfig":                "[include]\n\tpath = ~/secret-notes\n\tpath = ~/proj/gitconfig-in-project\n",
		"secret-notes":              "",
		"elsewhere":                 "",
		"proj/gitconfig-in-project": "[include]\n\tpath = ~/elsewhere\n",
	})
	at := func(name string) string { return filepath.Join(in.Home, name) }
	// The included file inside the writable project is not followed.
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.GitIncludes); !slices.Equal(got, []string{at("secret-notes")}) || p.Readable(at("elsewhere")) {
		t.Errorf("git includes = %v", got)
	}
	if !warned(p.Warnings, "~/proj/gitconfig-in-project is writable in this launch") {
		t.Errorf("warnings = %v", p.Warnings)
	}
	// The global configuration itself writable: nothing is followed.
	in.Extra = []LaunchRule{flag(LaunchWrite, at(".gitconfig"))}
	if p, err = in.build(); err != nil || len(p.GitIncludes) != 0 || p.Readable(at("secret-notes")) {
		t.Errorf("a writable ~/.gitconfig: %v, %v", paths(p.GitIncludes), err)
	}
	if !warned(p.Warnings, "~/.gitconfig is writable in this launch", "not made readable") || strings.Count(strings.Join(p.Warnings, "\n"), "writable in this launch") != 1 {
		t.Errorf("warnings = %v", p.Warnings)
	}
}
