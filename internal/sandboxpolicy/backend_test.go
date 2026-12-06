package sandboxpolicy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// describing is a set of profiles as the built-in ones are: a profile
// that describes an open backend ("open-native": reads everything, keeps
// /usr readable when reading is closed, blocks ~/.zshrc) and one that
// describes a closed backend ("closed-native").
func describing(goos string) map[string]ProfileFilters {
	return map[string]ProfileFilters{
		"open-native":   {Backend: "fence v1 " + goos, Read: "/\n/usr\nexclude ~/.zshrc", Write: "exclude /\n/tmp/own\nexclude ./**/.vscode"},
		"closed-native": {Backend: "nono 1.0 " + goos, Read: "exclude /\n/usr\nexclude ~/.zshrc\nexclude ~/.ssh", Write: "exclude /\n/tmp"},
	}
}

// describingAs is describing with both profiles taken from one backend:
// a launch takes the rules that describe its own backend only.
func describingAs(goos, backend string) map[string]ProfileFilters {
	profiles := describing(goos)
	for name, p := range profiles {
		p.Backend = backendSoftware[backend] + " 1 " + goos
		profiles[name] = p
	}
	return profiles
}

func rendered(t *testing.T, p *Policy) string {
	t.Helper()
	fence, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	nono, err := RenderNono(p, NonoInfo{Blocked: []string{filepath.Join(p.Home, ".zshrc")}}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]any{fence, nono, p.WorkDirAccess()})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// "Closed by default" is the rule "exclude /" of the read filter, and
// nothing else: present, absent, replaced from above, added by a flag.
func TestReadingIsClosedByARule(t *testing.T) {
	for name, tc := range map[string]struct {
		use     []string
		read    string
		extra   []LaunchRule
		root    string
		decides bool
	}{
		"no rule on /, an include":       {nil, "~/x", nil, "", false},
		"exclude / and an include":       {nil, "exclude /\n~/x", nil, "closed", true},
		"include /":                      {nil, "/\nexclude ~/x", nil, "open", false},
		"the backend's include /":        {[]string{"open-native"}, "~/x", nil, "open", false},
		"override exclude / above it":    {[]string{"open-native"}, "override exclude /\n~/x", nil, "closed", true},
		"--exclude / above it":           {[]string{"open-native"}, "~/x", []LaunchRule{flag(LaunchExclude, "/")}, "closed", true},
		"the backend's exclude /":        {[]string{"closed-native"}, "~/x", nil, "closed", false},
		"override include / above it":    {[]string{"closed-native"}, "override include /", nil, "open", false},
		"--read / above it":              {[]string{"closed-native"}, "~/x", []LaunchRule{flag(LaunchRead, "/")}, "open", false},
		"exclude / written twice":        {[]string{"closed-native"}, "exclude /\n~/x", nil, "closed", true},
		"a write override is not a read": {[]string{"open-native"}, "", []LaunchRule{flag(LaunchWrite, "/home/u/x")}, "open", false},
	} {
		in := testInput(t)
		in.native, in.GOOS, in.Backend = true, "darwin", backendFence
		in.Filters.Profiles = describingAs("darwin", backendFence)
		in.Filters.Profiles["tuned"] = ProfileFilters{Use: tc.use, Read: tc.read}
		in.Profiles, in.Extra = []string{"tuned"}, tc.extra
		p, err := in.build()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p.ReadRoot != tc.root || p.DecidesRead != tc.decides {
			t.Errorf("%s: root %q, decides %v", name, p.ReadRoot, p.DecidesRead)
		}
		cfg, err := RenderFence(p, "darwin")
		if err != nil || cfg.Filesystem.DefaultDenyRead != tc.decides {
			t.Errorf("%s: fence is told to deny reading by default = %v, want %v (%v)", name, cfg.Filesystem.DefaultDenyRead, tc.decides, err)
		}
		// The rule on "/" is never a path sent to fence.
		if slices.Contains(cfg.Filesystem.AllowRead, "/") || slices.Contains(cfg.Filesystem.DenyRead, "/") {
			t.Errorf("%s: / among the paths of fence: %+v", name, cfg.Filesystem)
		}
	}

	// An override of the rule on "/" is listed with the rule it replaced.
	in := testInput(t)
	in.native, in.GOOS, in.Backend = true, "darwin", backendFence
	in.Filters.Profiles = describing("darwin")
	in.Filters.Profiles["tuned"] = ProfileFilters{Use: []string{"open-native"}, Read: "override exclude /\n~/x"}
	in.Profiles = []string{"tuned"}
	p, err := in.build()
	if err != nil || len(p.Replaced) != 1 || p.Replaced[0].Rule != "include /" || p.ReadRootBy != "tuned" {
		t.Errorf("replaced %+v, by %q, %v", p.Replaced, p.ReadRootBy, err)
	}

	// Under nono a rule of the launch that opens "/" is a grant like
	// another; nono's own default, described by its profile, is not.
	in.Backend = backendNono
	in.Filters.Profiles = describingAs("darwin", backendNono)
	in.Filters.Profiles["tuned"] = ProfileFilters{Use: []string{"closed-native"}, Read: "override include /"}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	if prof, err := RenderNono(p, NonoInfo{}, "darwin"); err != nil || !slices.Contains(prof.Filesystem.Read, "/") {
		t.Errorf("override include / under nono: %+v, %v", prof, err)
	}
	in.Filters.Profiles["tuned"] = ProfileFilters{Use: []string{"open-native"}}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	if prof, err := RenderNono(p, NonoInfo{}, "darwin"); err != nil || len(prof.Filesystem.Read) != 0 {
		t.Errorf("a profile that describes an open backend grants nothing: %+v, %v", prof, err)
	}
}

// "exclude /" alone: the library refuses a filter that leaves out
// everything, and the message says what to add.
func TestExcludeRootAlone(t *testing.T) {
	in := testInput(t)
	in.native = true
	in.Filters.Profiles = map[string]ProfileFilters{"shut": {Read: "exclude /"}}
	in.Profiles = []string{"shut"}
	_, err := in.build()
	if err == nil || !strings.Contains(err.Error(), "whole-root") || !strings.Contains(err.Error(), "Add what it may read or write, or use sandbox/nono or sandbox/ateam-fence") {
		t.Errorf("exclude / alone: %v", err)
	}
	// With what a backend keeps readable it is a filter like another.
	in.Filters.Profiles = describing(runtime.GOOS)
	in.Filters.Profiles["shut"] = ProfileFilters{Use: []string{"closed-native"}, Read: "exclude /"}
	if p, err := in.build(); err != nil || !p.DecidesRead || len(p.Read) != 0 {
		t.Errorf("exclude / over a described backend: %v", err)
	}
}

// The rules that describe a backend change nothing of what is rendered:
// with them and with no rule at all, each backend gets the same profile.
// They answer what a path gets, and a rule of the launch wins over them.
func TestBackendRulesAreInert(t *testing.T) {
	for _, native := range []string{"open-native", "closed-native"} {
		in := testInput(t)
		in.native, in.GOOS = true, "darwin"
		in.Filters.Profiles = describing("darwin")
		in.Filters.Profiles["with"] = ProfileFilters{Use: []string{native}}
		in.Filters.Profiles["without"] = ProfileFilters{}
		var got []string
		var with *Policy
		for _, profile := range []string{"with", "without"} {
			in.Profiles = []string{profile}
			p, err := in.build()
			if err != nil {
				t.Fatal(err)
			}
			if profile == "with" {
				with = p
			}
			got = append(got, rendered(t, p))
		}
		if got[0] != got[1] {
			t.Errorf("%s: the rendering differs:\n%s\n%s", native, got[0], got[1])
		}
		if len(with.Read)+len(with.Write) != 0 || len(with.BackendRead) == 0 || len(with.Stamps) != 1 || with.Stamps[0].Profile != native {
			t.Errorf("%s: read %v, backend %v, stamps %+v", native, paths(with.Read), paths(with.BackendRead), with.Stamps)
		}
		if !with.Readable("/usr/bin/true") || with.Readable(filepath.Join(in.Home, ".zshrc")) {
			t.Errorf("%s: what the backend does on its own is not answered", native)
		}
		if got := with.Readable("/srv/data"); got != (native == "open-native") {
			t.Errorf("%s: Readable(/srv/data) = %v", native, got)
		}
	}

	// The rules of another system are not this launch's.
	in := testInput(t)
	in.native, in.GOOS = true, "linux"
	in.Filters.Profiles = describing("darwin")
	in.Profiles = []string{"open-native"}
	if p, err := in.build(); err != nil || p.ReadRoot != "" || len(p.BackendRead)+len(p.Stamps) != 0 {
		t.Errorf("a profile of another system: %+v, %v", p, err)
	}

	// A rule a profile of the user writes too is the user's: it is sent.
	// A grant of the launch over a blocked path is lifted under nono, as
	// before.
	in = testInput(t)
	in.native, in.GOOS, in.Backend = true, "darwin", backendNono
	in.Filters.Profiles = describing("darwin")
	in.Filters.Profiles["mine2"] = ProfileFilters{Use: []string{"closed-native", "secrets"}, Read: "~"}
	in.Filters.Profiles["secrets"] = ProfileFilters{Read: "exclude ~/.ssh"}
	in.Profiles = []string{"mine2"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	ssh, zshrc := filepath.Join(in.Home, ".ssh"), filepath.Join(in.Home, ".zshrc")
	if !containsPath(p.Exclude, ssh) || containsPath(p.Exclude, zshrc) || !containsPath(p.BackendExclude, zshrc) || containsPath(p.BackendExclude, ssh) {
		t.Errorf("exclude %v, backend %v", paths(p.Exclude), paths(p.BackendExclude))
	}
	if src := p.Exclude[slices.IndexFunc(p.Exclude, func(r Rule) bool { return r.Path == ssh })].Source; src != "secrets" {
		t.Errorf("~/.ssh is excluded by %q, want the user's profile", src)
	}
	prof, err := RenderNono(p, NonoInfo{Blocked: []string{zshrc, ssh}}, "darwin")
	if err != nil || !slices.Contains(prof.Filesystem.Deny, ssh) || !reflect.DeepEqual(prof.Filesystem.BypassProtection, []string{zshrc}) {
		t.Errorf("nono: %+v, %v", prof.Filesystem, err)
	}
	if !p.Readable(zshrc) || p.Readable(ssh) {
		t.Error("a path the launch grants is readable whatever the backend blocks; one it excludes is not")
	}
}

// An include that changes nothing draws the library's warning when a user
// wrote it: not a rule that describes a backend, not a built-in profile's,
// and not where no rule on "/" says what the default is.
func TestIncludeThatChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		profile ProfileFilters
		want    string
	}{
		"inside an open backend":        {ProfileFilters{Use: []string{"open-native"}, Read: "~/x"}, "read_filter of profile tuned, line 1: changes-nothing: include ~/x"},
		"inside what the backend reads": {ProfileFilters{Use: []string{"closed-native"}, Read: "/usr/lib"}, "changes-nothing: include /usr/lib"},
		"a built-in profile":            {ProfileFilters{Use: []string{"open-native"}, Read: "~/x", Builtin: true}, ""},
		"closed by default":             {ProfileFilters{Use: []string{"closed-native"}, Read: "~/x"}, ""},
		"no rule on /":                  {ProfileFilters{Read: "~/x"}, ""},
	} {
		in := testInput(t)
		in.native, in.GOOS = true, "darwin"
		in.Filters.Profiles = describing("darwin")
		in.Filters.Profiles["tuned"] = tc.profile
		in.Profiles = []string{"tuned"}
		p, err := in.build()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if tc.want == "" && len(p.Warnings) != 0 || tc.want != "" && (len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], tc.want)) {
			t.Errorf("%s: warnings %v", name, p.Warnings)
		}
	}
}

func TestParseBackendStamp(t *testing.T) {
	if s, err := ParseBackendStamp("p", "nono 0.82.0 darwin"); err != nil || s != (BackendStamp{Profile: "p", Software: "nono", Version: "0.82.0", System: "darwin"}) {
		t.Errorf("%+v, %v", s, err)
	}
	for _, bad := range []string{"nono", "nono 0.82.0", "nono 0.82.0 macos", "nono 0.82.0 darwin x"} {
		if _, err := ParseBackendStamp("p", bad); err == nil || !strings.Contains(err.Error(), "SOFTWARE VERSION SYSTEM") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	in := testInput(t)
	in.native = true
	in.Filters.Profiles = map[string]ProfileFilters{"bad": {Backend: "nono"}}
	in.Profiles = []string{"bad"}
	if _, err := in.build(); err == nil || !strings.Contains(err.Error(), "backend_defaults") {
		t.Errorf("a profile with a bad stamp: %v", err)
	}
}

// fakeNono is a nono that answers the questions ateam asks without
// starting a sandbox: its version, its default profile and its groups.
func fakeNono(t *testing.T, version, home string, read, write, blocked []string) string {
	t.Helper()
	list := func(paths []string) string {
		var out []string
		for _, p := range paths {
			out = append(out, `{"raw": "`+p+`", "expanded": "`+strings.Replace(strings.Replace(p, "~", home, 1), "$TMPDIR", "/var/t", 1)+`"}`)
		}
		return "[" + strings.Join(out, ", ") + "]"
	}
	script := `#!/bin/sh
case "$*" in
--version) echo "nono ` + version + `" ;;
"profile show default --json") echo '{"groups": {"include": ["sys", "deny", "elsewhere"]}}' ;;
"profile groups --json") echo '[{"name": "sys", "required": false}, {"name": "deny", "required": true}]' ;;
"profile groups sys --json") echo '{"allow": {"read": ` + list(read) + `, "write": ` + list(write) + `}}' ;;
"profile groups deny --json") echo '{"deny": {"access": ` + list(blocked) + `}}' ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	file := filepath.Join(t.TempDir(), "nono")
	if err := os.WriteFile(file, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

// The drift check: a warning when the installed backend is not the
// version the native rules were taken from, with the first differences of
// the lists where the backend prints them. Never an error.
func TestBackendDrift(t *testing.T) {
	in := testInput(t)
	in.native, in.GOOS, in.Backend = true, "darwin", backendNono
	in.Filters.Profiles = describing("darwin")
	// The launch replaces a rule of the profile: the lists are compared
	// with the profile's own.
	in.Filters.Profiles["tuned"] = ProfileFilters{Use: []string{"closed-native"}, Read: "override include ~/.zshrc"}
	in.Profiles = []string{"tuned"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	f := in.Filters
	f.Profiles["mine"] = ProfileFilters{}
	same := fakeNono(t, "1.0", in.Home, []string{"/usr"}, []string{"/tmp", "$TMPDIR"}, []string{"~/.zshrc", "~/.ssh"})
	if got := p.Drift(InstalledBackend(backendNono, same), f, "darwin"); got != "" {
		t.Errorf("the version of the profile: %q", got)
	}
	newer := fakeNono(t, "1.1", in.Home, []string{"/usr"}, []string{"/tmp", "$TMPDIR"}, []string{"~/.zshrc", "~/.ssh"})
	got := p.Drift(InstalledBackend(backendNono, newer), f, "darwin")
	if !strings.Contains(got, "the installed nono is 1.1, and profile closed-native describes nono 1.0") || !strings.HasSuffix(got, "Its lists are the same as the profile's") {
		t.Errorf("another version, the same lists: %q", got)
	}
	changed := fakeNono(t, "1.1", in.Home, []string{"/usr", "/opt"}, []string{"$TMPDIR"}, []string{"~/.zshrc"})
	got = p.Drift(InstalledBackend(backendNono, changed), f, "darwin")
	for _, want := range []string{"the installed nono is 1.1", "Differences: /opt readable, not in the profile", "/tmp no longer writable", filepath.Join(in.Home, ".ssh") + " no longer blocked"} {
		if !strings.Contains(got, want) {
			t.Errorf("other lists: %q lacks %q", got, want)
		}
	}
	many := fakeNono(t, "1.1", in.Home, []string{"/a", "/b", "/c", "/d", "/e"}, nil, nil)
	if got = p.Drift(InstalledBackend(backendNono, many), f, "darwin"); !strings.Contains(got, "9 differences, the first: /a readable") || strings.Contains(got, "/e readable") {
		t.Errorf("many differences: %q", got)
	}
	// A nono that is not there, one that does not answer, and a backend
	// whose version the binary does not say: nothing to compare.
	for name, installed := range map[string]Installed{
		"missing":   InstalledBackend(backendNono, ""),
		"broken":    InstalledBackend(backendNono, filepath.Join(t.TempDir(), "absent")),
		"unknown":   {Software: SoftwareFence},
		"the other": {Software: SoftwareFence, Version: "v2"},
		"none":      InstalledBackend("", ""),
	} {
		if got := p.Drift(installed, f, "darwin"); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	// A backend that prints no list: the versions only.
	in.Backend = backendFence
	in.Filters.Profiles["tuned"] = ProfileFilters{Use: []string{"open-native"}}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	if got := p.Drift(Installed{Software: SoftwareFence, Version: "v2"}, f, "darwin"); !strings.HasPrefix(got, "the installed fence is v2, and profile open-native describes fence v1") || strings.Contains(got, "ifferences") {
		t.Errorf("fence: %q", got)
	}
	// Lists that cannot be read do not hide the warning.
	silent := filepath.Join(t.TempDir(), "nono")
	if err := os.WriteFile(silent, []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo nono 3 && exit 0\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.Backend = backendNono
	in.Filters.Profiles["tuned"] = ProfileFilters{Use: []string{"closed-native"}, Read: "~/x"}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	if got := p.Drift(InstalledBackend(backendNono, silent), f, "darwin"); !strings.Contains(got, "the installed nono is 3") || !strings.Contains(got, "its lists could not be read") {
		t.Errorf("unreadable lists: %q", got)
	}
}

// An override that replaces nothing draws a warning when a user wrote it,
// not when a built-in profile did: agent/claude reopens a path that
// sandbox/secrets closes, and has nothing to replace over a native profile.
func TestOverridesNothingOfABuiltinProfile(t *testing.T) {
	for name, tc := range map[string]struct {
		builtin bool
		want    int
	}{"a user's profile": {false, 1}, "a built-in profile": {true, 0}} {
		in := testInput(t)
		in.native = true
		in.Filters.Profiles = map[string]ProfileFilters{
			"agent": {Read: "override include ~/x", Write: "override include ~/Library/Keychains", Builtin: tc.builtin},
		}
		in.Profiles = []string{"agent"}
		p, err := in.build()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n := 0
		for _, w := range p.Warnings {
			if strings.Contains(w, "overrides-nothing") {
				n++
			}
		}
		if (n > 0) != (tc.want > 0) {
			t.Errorf("%s: warnings %v", name, p.Warnings)
		}
	}
}

// A grant written through a symbolic link is held where it really is. With
// the folder of the link closed, the link entries on the way are readable
// as entries, so the name can be followed: a linked folder, a linked file,
// and a link whose target goes through another link.
func TestLinkedGrantsUnderAClosedHome(t *testing.T) {
	in := testInput(t)
	home := in.Home
	for _, dir := range []string{"real/claude", "dot"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"real/claude/.claude.json", "dot/gitconfig"} {
		if err := os.WriteFile(filepath.Join(home, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		".claude":      filepath.Join(home, "real/claude"),
		".claude.json": ".claude/.claude.json",
		"dotfiles":     filepath.Join(home, "dot"),
		".gitconfig":   filepath.Join(home, "dotfiles/gitconfig"),
	} {
		if err := os.Symlink(target, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	in.closed, in.GOOS = true, "darwin"
	in.Read = []string{"~/.gitconfig"}
	in.Write = []string{"~/.claude", "~/.claude.json"}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(home, name) }
	want := []string{at(".claude"), at(".claude.json"), at(".gitconfig"), at("dotfiles")}
	if got := sortedPaths(p.Links); !slices.Equal(got, want) {
		t.Fatalf("links = %v, want %v", got, want)
	}
	if !containsPath(p.Write, at("real/claude")) || !containsPath(p.Write, at("real/claude/.claude.json")) || !containsPath(p.Read, at("dot/gitconfig")) {
		t.Errorf("the grants are where the paths really are: read %v, write %v", paths(p.Read), paths(p.Write))
	}
	// nono: each entry alone, by a rule on exactly its name.
	prof, err := RenderNono(p, NonoInfo{}, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range want {
		if rule := `(allow file-read* (literal "` + link + `"))`; !slices.Contains(prof.UnsafeSeatbelt, rule) {
			t.Errorf("nono lacks %s: %v", rule, prof.UnsafeSeatbelt)
		}
	}
	if slices.Contains(prof.Filesystem.Read, home) || slices.Contains(prof.Filesystem.Read, at("dotfiles")) {
		t.Errorf("nono reads more than the entries: %v", prof.Filesystem.Read)
	}
	// fence on macOS: the entries are readable.
	mac, err := RenderFence(p, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range want {
		if !slices.Contains(mac.Filesystem.AllowRead, link) || slices.Contains(mac.Filesystem.AllowWrite, link) {
			t.Errorf("fence on macOS, %s: %+v", link, mac.Filesystem)
		}
	}
	// fence on Linux mounts a path where it really is: no entry, and the
	// launch says which paths hold by their real name only.
	in.GOOS, in.Backend = "linux", backendFence
	lp, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	linux, err := RenderFence(lp, "linux")
	if err != nil || len(lp.Links) != 0 || slices.Contains(linux.Filesystem.AllowRead, at(".gitconfig")) || !slices.Contains(linux.Filesystem.AllowRead, at("dot/gitconfig")) {
		t.Errorf("fence on Linux: links %v, %+v, %v", paths(lp.Links), linux, err)
	}
	if n := len(lp.Warnings); n != 3 || !warned(lp.Warnings, "ateam-fence on Linux cannot make the link lead there", at("real/claude")) {
		t.Errorf("fence on Linux: warnings %v", lp.Warnings)
	}
	in.GOOS, in.Backend = "darwin", ""

	// A home that is readable: the entries are readable already, and the
	// backends get what they got before.
	in.closed = false
	if p, err = in.build(); err != nil || len(p.Links) != 0 {
		t.Fatalf("an open home: links %v, %v", paths(p.Links), err)
	}
	if prof, err = RenderNono(p, NonoInfo{}, "darwin"); err != nil || slices.ContainsFunc(prof.UnsafeSeatbelt, func(r string) bool { return strings.Contains(r, "allow file-read") }) {
		t.Errorf("nono, open home: %v, %v", prof.UnsafeSeatbelt, err)
	}
	// An exclude that covers the link keeps covering it.
	in.closed = true
	in.Read, in.Write, in.Exclude = nil, []string{"~/.claude"}, []string{"~/dotfiles"}
	in.Extra = []LaunchRule{flag(LaunchRead, at("dotfiles/gitconfig"))}
	if p, err = in.build(); err != nil {
		t.Fatal(err)
	}
	if containsPath(p.Links, at("dotfiles")) || !containsPath(p.Links, at(".claude")) {
		t.Errorf("an excluded link stays closed: %v", paths(p.Links))
	}
}

// An include of a built-in profile inside a wider include of the launch
// changes nothing: it is listed and not sent to the backend. One that only
// repeats what the backend reads on its own is sent, and so is a user's.
func TestBuiltinIncludeInsideAWiderOne(t *testing.T) {
	for name, tc := range map[string]struct {
		read    string
		builtin bool
		sent    bool
	}{
		"built-in, inside the home":         {"exclude /\n~", true, false},
		"a user's, inside the home":         {"exclude /\n~", false, true},
		"built-in, the home closed":         {"exclude /", true, true},
		"built-in, an exclude in between":   {"exclude /\n~\nexclude ~/.local", true, true},
		"built-in, only the backend covers": {"exclude /\n/usr/bin", true, true},
	} {
		in := testInput(t)
		in.native, in.GOOS = true, "darwin"
		in.Filters.Profiles = describing("darwin")
		in.Filters.Profiles["base"] = ProfileFilters{Use: []string{"closed-native"}, Read: tc.read}
		path := "~/.local/share/claude"
		if name == "built-in, only the backend covers" {
			path = "/usr/lib/x"
		}
		in.Filters.Profiles["agent"] = ProfileFilters{Read: path, Builtin: tc.builtin}
		in.Profiles = []string{"agent", "base"}
		p, err := in.build()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		full := strings.Replace(path, "~", in.Home, 1)
		if got := containsPath(p.Read, full); got != tc.sent {
			t.Errorf("%s: sent = %v, want %v (read %v)", name, got, tc.sent, paths(p.Read))
		}
		if !p.Readable(filepath.Join(full, "x")) && name != "built-in, an exclude in between" {
			t.Errorf("%s: the path is not readable", name)
		}
	}
}

// A profile that describes one backend is refused under the other: its
// "exclude /" would be read as what the sandbox does already, and
// ateam-fence, which reads everything on its own, would be left open
// while ateam says reading is closed.
func TestNativeRulesOfAnotherBackendAreRefused(t *testing.T) {
	for backend, profile := range map[string]string{backendFence: "closed-native", backendNono: "open-native"} {
		in := testInput(t)
		in.native, in.GOOS, in.Backend = true, "darwin", backend
		in.Filters.Profiles = describing("darwin")
		in.Profiles = []string{profile}
		p, err := in.build()
		if err == nil {
			cfg, _ := RenderFence(p, "darwin")
			t.Errorf("%s under %s is accepted: reading %q by default, a file of the home readable: %v, ateam-fence told to deny reading: %v",
				profile, backend, p.ReadRoot, p.Readable(filepath.Join(in.Home, "notes")), cfg != nil && cfg.Filesystem.DefaultDenyRead)
			continue
		}
		if !strings.Contains(err.Error(), "profile "+profile+" describes") || !strings.Contains(err.Error(), backend) {
			t.Errorf("%s under %s: %v", profile, backend, err)
		}
	}
	// Its own backend, and no backend chosen (`ateam profile show`).
	for backend, profile := range map[string]string{backendNono: "closed-native", backendFence: "open-native", "": "closed-native"} {
		in := testInput(t)
		in.native, in.GOOS, in.Backend = true, "darwin", backend
		in.Filters.Profiles = describing("darwin")
		in.Profiles = []string{profile}
		if _, err := in.build(); err != nil {
			t.Errorf("%s under %q: %v", profile, backend, err)
		}
	}
}
