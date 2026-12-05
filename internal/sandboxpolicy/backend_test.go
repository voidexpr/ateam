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
		in.Filters.Profiles = describing("darwin")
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
