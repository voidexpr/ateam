package sandboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A profile that grants nothing (sandbox/BACKEND/native): ateam adds no
// file rule but its own protections, and each backend setting follows
// from the absence of a rule.
func TestNativeGrantsNothing(t *testing.T) {
	in := testInput(t)
	in.native = true
	if err := os.MkdirAll(filepath.Join(in.WorkDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(in.ProjectDir, "state", "1", "broker.sock")
	in.Sockets, in.SocketWhy = []string{sock}, "the command broker"
	for _, backend := range []string{backendFence, backendNono, ""} {
		in.Backend = backend
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Write) != 0 || p.DecidesRead || !slices.Equal(paths(p.Read), []string{sock}) {
			t.Errorf("%s: read %v, write %v, decides %v", backend, paths(p.Read), paths(p.Write), p.DecidesRead)
		}
		// ateam's own protections stay, also for what a layer loads that
		// does not exist yet (filters/).
		for _, want := range []string{in.AteamHome, filepath.Join(in.ProjectDir, "ateam.hcl"), filepath.Join(in.ProjectDir, "secrets.env"), filepath.Join(in.ProjectDir, "filters")} {
			if !containsPath(p.Exclude, want) {
				t.Errorf("%s: %s is not excluded", backend, want)
			}
		}
		// Nothing is writable: no folder to seal, no path to keep
		// read-only, none to pin.
		if len(p.Sealed)+len(p.ReadOnly)+len(p.PinnedDirs()) != 0 || p.WritableRoot(filepath.Join(in.WorkDir, "x")) != "" || p.WorkDirAccess() != "none" {
			t.Errorf("%s: sealed %v, read-only %v, pinned %v", backend, p.Sealed, p.ReadOnly, p.PinnedDirs())
		}
		// A path no rule covers gets the backend's own: fence reads
		// everything, nono nothing of the home. An exclude decides.
		homeReadable := backend != backendNono
		for path, want := range map[string]bool{
			filepath.Join(in.Home, "notes.txt"):       homeReadable,
			filepath.Join(in.WorkDir, "main.go"):      homeReadable,
			filepath.Join(in.AteamHome, "ateam.hcl"):  false,
			filepath.Join(in.ProjectDir, "ateam.hcl"): false,
			sock:            true,
			"/usr/bin/true": true,
		} {
			if got := p.Readable(path); got != want {
				t.Errorf("%s: Readable(%s) = %v, want %v", backend, path, got, want)
			}
		}
		if p.Granted(filepath.Join(in.Home, "notes.txt")) || p.Granted("/usr/bin/true") || !p.Granted(sock) {
			t.Errorf("%s: Granted says a rule where there is none", backend)
		}
	}
	p, _ := in.build()
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	fs := cfg.Filesystem
	if fs.DefaultDenyRead || len(fs.AllowWrite) != 0 || !slices.Equal(fs.AllowRead, []string{sock}) || !slices.Contains(fs.DenyRead, in.AteamHome) {
		t.Errorf("fence: reading is left to fence, nothing is writable: %+v", fs)
	}
	if linux, err := RenderFence(p, "linux"); err != nil || linux.Filesystem.DefaultDenyRead || len(linux.Filesystem.AllowWrite) != 0 {
		t.Errorf("fence on Linux: %+v, %v", linux, err)
	}
	blocked := NonoInfo{Blocked: []string{filepath.Join(in.Home, ".zshrc"), filepath.Join(in.Home, ".aws")}}
	prof, err := RenderNono(p, blocked, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if prof.Workdir.Access != "none" || prof.AllowParentOfProtected || len(prof.Filesystem.Allow) != 0 || !slices.Equal(prof.Filesystem.Read, []string{sock}) {
		t.Errorf("nono: %+v", prof)
	}
	if !slices.Equal(prof.Filesystem.BypassProtection, []string{sock}) {
		t.Errorf("nono lifts nothing of its own blocks without a rule: %v", prof.Filesystem.BypassProtection)
	}
	if args := NonoPrefix("nono", "p.json", in.WorkDir, true, p.WorkDirAccess() != "none"); slices.Contains(args, "--allow-cwd") || !slices.Contains(args, "--workdir") {
		t.Errorf("nono is not told to share the working folder: %v", args)
	}

	// The working-folder check holds whatever the profile grants.
	in.WorkDir = in.Home
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "refusing to run") {
		t.Errorf("the home as working folder under native: %v", err)
	}
}

// A profile that grants only the working folder over the closed starting
// point: the rest of the home is closed under both backends.
func TestGrantsOnlyTheWorkingFolder(t *testing.T) {
	in := testInput(t)
	in.closed = true
	if err := os.MkdirAll(filepath.Join(in.WorkDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.Read, in.Write = []string{"."}, []string{"."}
	for _, backend := range []string{backendFence, backendNono} {
		in.Backend = backend
		p, err := in.build()
		if err != nil {
			t.Fatal(err)
		}
		if !p.DecidesRead || p.WorkDirAccess() != "readwrite" || !slices.Equal(paths(p.Write), []string{in.WorkDir}) {
			t.Errorf("%s: %+v", backend, p)
		}
		for path, want := range map[string]bool{
			filepath.Join(in.WorkDir, "main.go"):      true,
			filepath.Join(in.Home, "notes.txt"):       false,
			in.Home:                                   false,
			filepath.Join(in.ProjectDir, "ateam.hcl"): false,
			"/usr/bin/true":                           true,
		} {
			if got := p.Readable(path); got != want {
				t.Errorf("%s: Readable(%s) = %v, want %v", backend, path, got, want)
			}
		}
		// The folder is writable: its .ateam is sealed, the repository's
		// config and hooks are read-only, .git is pinned.
		if len(p.Sealed) != 1 || !containsPath(p.ReadOnly, filepath.Join(in.WorkDir, ".git", "hooks")) || !slices.Contains(p.PinnedDirs(), filepath.Join(in.WorkDir, ".git")) {
			t.Errorf("%s: sealed %v, read-only %v, pinned %v", backend, p.Sealed, paths(p.ReadOnly), p.PinnedDirs())
		}
	}
	p, _ := in.build()
	cfg, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if fs := cfg.Filesystem; !fs.DefaultDenyRead || !slices.Equal(fs.AllowRead, []string{in.WorkDir}) || !slices.Equal(fs.AllowWrite, []string{in.WorkDir}) {
		t.Errorf("fence: %+v", fs)
	}
	prof, err := RenderNono(p, NonoInfo{Blocked: []string{filepath.Join(in.Home, ".zshrc")}}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if prof.Workdir.Access != "readwrite" || prof.AllowParentOfProtected || len(prof.Filesystem.Read)+len(prof.Filesystem.Allow)+len(prof.Filesystem.BypassProtection) != 0 {
		t.Errorf("nono: the working folder through workdir.access alone: %+v", prof)
	}
	if args := NonoPrefix("nono", "p.json", in.WorkDir, false, p.WorkDirAccess() != "none"); !slices.Contains(args, "--allow-cwd") {
		t.Errorf("nono shares the working folder without asking: %v", args)
	}

	// Readable and not writable: nothing to keep read-only.
	in.Write = nil
	if p, err = in.build(); err != nil || p.WorkDirAccess() != "read" || len(p.ReadOnly)+len(p.Sealed) != 0 {
		t.Errorf("read only: %+v, %v", p, err)
	}
	if prof, err = RenderNono(p, NonoInfo{}, "darwin"); err != nil || prof.Workdir.Access != "read" {
		t.Errorf("nono, read only: %+v, %v", prof, err)
	}
	if cfg, err = RenderFence(p, "darwin"); err != nil || len(cfg.Filesystem.AllowWrite) != 0 || !cfg.Filesystem.DefaultDenyRead {
		t.Errorf("fence, read only: %+v, %v", cfg, err)
	}
	// Writable with no "exclude /": reading stays the backend's.
	in.closed, in.native = false, true
	in.Read, in.Write = nil, []string{"."}
	if p, err = in.build(); err != nil || p.DecidesRead || !p.Readable(filepath.Join(in.WorkDir, "x")) {
		t.Errorf("write only: %+v, %v", p, err)
	}
	if cfg, err = RenderFence(p, "linux"); err != nil || cfg.Filesystem.DefaultDenyRead || !slices.Contains(cfg.Filesystem.AllowWrite, in.WorkDir) {
		t.Errorf("fence, write only: %+v, %v", cfg, err)
	}
}

// nono: a grant that contains nono's own state needs
// allow_parent_of_protected, and what nono blocks inside it is lifted path
// by path; a narrower grant around a blocked path is lifted as a whole.
func TestNonoSettingsFollowTheGrants(t *testing.T) {
	in := testInput(t)
	in.native = true
	in.Backend = backendNono
	local := filepath.Join(in.Home, ".local")
	tools := filepath.Join(in.Home, "tools")
	in.Read = []string{"~/.local", "~/tools"}
	in.Exclude = []string{"~/.local/share/keyrings"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	info := NonoInfo{Blocked: []string{
		filepath.Join(local, "share", "fish_history"), filepath.Join(local, "share", "keyrings"),
		filepath.Join(tools, ".npmrc"), filepath.Join(in.Home, ".zshrc"),
	}}
	prof, err := RenderNono(p, info, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if !prof.AllowParentOfProtected {
		t.Error("a grant of ~/.local contains nono's state")
	}
	want := []string{filepath.Join(local, "share", "fish_history"), tools}
	if !slices.Equal(prof.Filesystem.BypassProtection, want) {
		t.Errorf("bypass = %v, want %v", prof.Filesystem.BypassProtection, want)
	}
	// The state elsewhere: ~/.local is then a grant like another.
	info.Protected = []string{filepath.Join(in.Home, ".nono"), "/var/state/nono"}
	if prof, err = RenderNono(p, info, "darwin"); err != nil || prof.AllowParentOfProtected {
		t.Errorf("no grant contains the state: %+v, %v", prof, err)
	}
}
