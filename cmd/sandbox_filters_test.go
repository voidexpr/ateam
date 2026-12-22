package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/config"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
)

func rulePaths(rules []sandboxpolicy.Rule) []string {
	return pathsOfRules(rules)
}

func writeProfileFile(t *testing.T, hcl string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "profiles.hcl")
	if err := os.WriteFile(file, []byte(hcl), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// On the command line a relative path is under the current folder, as in
// a shell; in a profile's filter ./x is under the folder granted to the
// launch, which is the project root and not the current folder.
func TestRelativePathsOfFlagsAndProfiles(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	sub := filepath.Join(work, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	for flag, want := range map[string]string{
		"docs": filepath.Join(sub, "docs"), "./docs": filepath.Join(sub, "docs"), "../x": filepath.Join(work, "x"),
		"~": home, "~/x": filepath.Join(home, "x"), "/opt/x": "/opt/x",
	} {
		if got := flagPath(flag); got != want {
			t.Errorf("flagPath(%q) = %q, want %q", flag, got, want)
		}
	}

	file := writeProfileFile(t, `
profile "rel" {
  use          = ["sandbox/ateam-fence/open"]
  read_filter  = "exclude ./secret"
  write_filter = "exclude ./vendor"
}
`)
	f := &launchFlags{profiles: []string{file}, ruleFlags: ruleFlags{read: []string{"docs"}, write: []string{"out"}, exclude: []string{"../private"}}}
	cfg, composed, files, err := composeLaunch(f, []string{runtime.HomeDir()})
	if err != nil {
		t.Fatal(err)
	}
	prof, _, _, err := cfg.ResolveComposed(composed)
	if err != nil {
		t.Fatal(err)
	}
	// The granted folder is the project root, the current folder a
	// subfolder of it.
	policy, err := buildSandboxPolicy(cfg, prof, work, "", runtime.HomeDir(), files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ex := rulePaths(policy.Exclude); !slices.Contains(ex, filepath.Join(work, "secret")) || !slices.Contains(ex, filepath.Join(work, "private")) || slices.Contains(ex, filepath.Join(sub, "secret")) {
		t.Errorf("exclude = %v", ex)
	}
	if !slices.Contains(rulePaths(policy.Read), filepath.Join(sub, "docs")) || !slices.Contains(rulePaths(policy.Write), filepath.Join(sub, "out")) {
		t.Errorf("read %v, write %v", rulePaths(policy.Read), rulePaths(policy.Write))
	}
	if ro := rulePaths(policy.ReadOnly); !slices.Contains(ro, filepath.Join(work, "vendor")) {
		t.Errorf("an exclude of the write filter is read-only: %v", ro)
	}
	var flags []string
	for _, flag := range policy.Flags {
		flags = append(flags, flag.Flag+" = "+flag.Path)
	}
	want := []string{"--read docs = " + filepath.Join(sub, "docs"), "--write out = " + filepath.Join(sub, "out"), "--exclude ../private = " + filepath.Join(work, "private")}
	if !slices.Equal(flags, want) {
		t.Errorf("flags = %v, want %v", flags, want)
	}
}

// The launch summary lists each path flag with the absolute path it
// resolved to and what it replaced, and the warnings of the filters.
func TestLaunchSummaryFlagsAndWarnings(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	file := writeProfileFile(t, `
profile "noisy" {
  use = ["sandbox/ateam-fence/open", "dev/go"]
  read_filter = <<-EOF
    max-file-size 10M
    types decay
    exclude marker:CACHEDIR.TAG
    exclude xattr:com.apple.metadata:com_apple_backup_excludeItem
    override include ~/never-excluded
  EOF
}
`)
	f := &launchFlags{profiles: []string{file}, ruleFlags: ruleFlags{read: []string{"~/Documents", "notes"}, write: []string{"~/.ssh"}, exclude: []string{"~/go/pkg"}}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.describe(&out)
	for _, want := range []string{
		"flag       --read ~/Documents = " + filepath.Join(home, "Documents") + ": replaces exclude ~/Documents (read filter, sandbox/private-files, line ",
		"flag       --read notes = " + filepath.Join(work, "notes") + ": replaces no rule",
		"flag       --write ~/.ssh = " + filepath.Join(home, ".ssh") + ": replaces exclude ~/.ssh (read filter, sandbox/secrets, line ",
		"flag       --exclude ~/go/pkg = " + filepath.Join(home, "go/pkg") + ": replaces include ~/go/pkg (write filter, dev/go, line 1)",
		"WARNING    read_filter of profile noisy: max-file-size 10M: ignored",
		"WARNING    read_filter of profile noisy: types decay: ignored",
		"WARNING    read_filter of profile noisy, line 3: exclude marker:CACHEDIR.TAG: ignored: a marker rule has no path",
		"WARNING    read_filter of profile noisy, line 4: exclude xattr:com.apple.metadata:com_apple_backup_excludeItem: ignored: an attribute rule needs a walk",
		"WARNING    read_filter of profile noisy, line 5: overrides-nothing: override include ~/never-excluded",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, out.String())
		}
	}
	if n := strings.Count(out.String(), "WARNING"); n != 5 {
		t.Errorf("%d warnings, want 5 (a flag that replaces nothing draws none):\n%s", n, out.String())
	}
	p := plan.policy
	if ex := rulePaths(p.Exclude); slices.Contains(ex, filepath.Join(home, "Documents")) || slices.Contains(ex, filepath.Join(home, ".ssh")) || !slices.Contains(ex, filepath.Join(home, "go/pkg")) {
		t.Errorf("exclude = %v", ex)
	}
	if w := rulePaths(p.Write); !slices.Contains(w, filepath.Join(home, ".ssh")) || slices.Contains(w, filepath.Join(home, "go/pkg")) {
		t.Errorf("write = %v", w)
	}
	var warned bytes.Buffer
	warnFilters(&warned, p, false)
	if strings.Count(warned.String(), "ateam: warning: ") != 5 {
		t.Errorf("a launch says its warnings: %s", warned.String())
	}
}

// profile show prints the combined filters: each rule as written, with
// the profile it is written in, also for a profile no sandbox runs.
func TestProfileShowCombinedFilters(t *testing.T) {
	work := launchFixture(t)
	f := &launchFlags{profiles: []string{"sandbox/nono/open", "dev/go"}, ruleFlags: ruleFlags{read: []string{"~/.ssh"}}}
	cfg, composed, _, err := composeLaunch(f, []string{runtime.HomeDir()})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	filters := printCombinedFilters(&out, cfg, &composed, work)
	if filters == nil {
		t.Fatalf("no filters:\n%s", out.String())
	}
	text := out.String()
	for _, want := range []string{
		"read_filter, combined (./ is " + work + ")",
		"override include " + filepath.Join(os.Getenv("HOME"), ".ssh"),
		"# command line",
		"exclude ~/.aws ", "# sandbox/secrets",
		"exclude ~/Documents ", "# sandbox/private-files",
		"include ~/Library/Application Support/go ", "# dev/go",
		"write_filter, combined",
		"include ~/go/pkg ",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "exclude ~/.ssh ") {
		t.Errorf("the replaced rule is still listed:\n%s", text)
	}
	// The rule of sandbox/secrets, and nono's own block of the same path.
	if len(filters.Flags) != 1 || len(filters.Flags[0].Replaced) != 2 {
		t.Errorf("Flags = %+v", filters.Flags)
	}

	// dev/go alone has no sandbox: its filters are still shown.
	_, composed, _, err = composeLaunch(&launchFlags{profiles: []string{"dev/go"}}, []string{runtime.HomeDir()})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if printCombinedFilters(&out, cfg, &composed, work) == nil || !strings.Contains(out.String(), "include ~/go/pkg") {
		t.Errorf("dev/go alone:\n%s", out.String())
	}
}

// A saved profile holds the path flags as filter lines: an override line
// where the flag replaced a rule, a plain rule otherwise, so launching it
// draws no warning.
func TestSaveProfileWritesFilters(t *testing.T) {
	launchFixture(t)
	home := os.Getenv("HOME")
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/open", "dev/go"}, ruleFlags: ruleFlags{
		write: []string{"~/dotfiles", "~/Documents/specs", "~/.ssh"}, read: []string{"~/Pictures", "/opt/data"}, exclude: []string{"~/go/pkg", "~/private"}}}
	if err := saveProfile("mine", f); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv(runtime.HomeEnv), "profiles", "mine.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	want := `  use     = ["sandbox/ateam-fence/open", "dev/go"]
  read_filter = <<-EOF
    override include ~/Pictures
    include /opt/data
    exclude ~/go/pkg
    exclude ~/private
  EOF
  write_filter = <<-EOF
    include ~/dotfiles
    include ~/Documents/specs
    override include ~/.ssh
    override exclude ~/go/pkg
  EOF
`
	if !strings.Contains(string(data), want) {
		t.Errorf("saved profile:\n%s\nwant it to hold:\n%s", data, want)
	}
	plan, err := planLaunch(&launchFlags{profiles: []string{"mine"}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.policy
	// /opt is readable under ateam-fence on its own: the rule is the user's.
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "read_filter of profile mine, line 2: changes-nothing: include /opt/data") {
		t.Errorf("the saved profile draws warnings: %v", p.Warnings)
	}
	ex, w := rulePaths(p.Exclude), rulePaths(p.Write)
	for _, path := range []string{"Pictures", ".ssh"} {
		if slices.Contains(ex, filepath.Join(home, path)) {
			t.Errorf("~/%s is still excluded", path)
		}
	}
	for _, path := range []string{"go/pkg", "private", "Documents"} {
		if !slices.Contains(ex, filepath.Join(home, path)) {
			t.Errorf("~/%s is not excluded: %v", path, ex)
		}
	}
	if !slices.Contains(w, filepath.Join(home, "Documents/specs")) || !slices.Contains(w, filepath.Join(home, ".ssh")) || slices.Contains(w, filepath.Join(home, "go/pkg")) {
		t.Errorf("write = %v", w)
	}

	// Flags that contradict each other save nothing.
	bad := &launchFlags{profiles: []string{"sandbox/ateam-fence/open"}, ruleFlags: ruleFlags{read: []string{"~/x"}, exclude: []string{"~/x"}}}
	if err := saveProfile("bad", bad); err == nil || !strings.Contains(err.Error(), "contradiction") {
		t.Errorf("contradicting flags: %v", err)
	}
}

// The one exact reopening of the built-in profiles: Claude's write filter
// overrides the exclude of the keychain folder that sandbox/secrets
// holds. Without Claude's profile the folder stays closed.
func TestClaudeReopensKeychains(t *testing.T) {
	launchFixture(t)
	keychains := filepath.Join(os.Getenv("HOME"), "Library", "Keychains")
	for _, backend := range []string{"sandbox/nono/open", "sandbox/ateam-fence/open"} {
		f := &launchFlags{profiles: []string{backend}}
		run, err := planLaunch(f, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(rulePaths(run.policy.Exclude), keychains) || len(run.policy.Warnings) != 0 {
			t.Errorf("%s, run: the keychains are excluded; exclude %v, warnings %v", backend, rulePaths(run.policy.Exclude), run.policy.Warnings)
		}
		chat, err := planLaunch(f, modeChat, nil)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(rulePaths(chat.policy.Exclude), keychains) || !slices.Contains(rulePaths(chat.policy.Write), keychains) || !chat.policy.Readable(keychains) {
			t.Errorf("%s, chat: the keychains are open; exclude %v, write %v", backend, rulePaths(chat.policy.Exclude), rulePaths(chat.policy.Write))
		}
		if len(chat.policy.Warnings) != 0 {
			t.Errorf("%s, chat: warnings %v", backend, chat.policy.Warnings)
		}
	}
}

// A user's profile replaces sandbox/private-files as a whole, and an
// override line of a profile that uses the sandbox profile reopens one
// path.
func TestUserProfilesOverBuiltins(t *testing.T) {
	launchFixture(t)
	home := os.Getenv("HOME")
	file := writeProfileFile(t, `
profile "sandbox/private-files" {
  read_filter = "exclude ~/Private"
}
profile "specs" {
  use         = ["sandbox/ateam-fence/open"]
  read_filter = "override include ~/.config/gh"
}
`)
	plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	ex := rulePaths(plan.policy.Exclude)
	if !slices.Contains(ex, filepath.Join(home, "Private")) || slices.Contains(ex, filepath.Join(home, "Documents")) {
		t.Errorf("the user's private files replace the built-in list: %v", ex)
	}
	if slices.Contains(ex, filepath.Join(home, ".config/gh")) || !slices.Contains(ex, filepath.Join(home, ".config/gcloud")) || !slices.Contains(rulePaths(plan.policy.Read), filepath.Join(home, ".config/gh")) {
		t.Errorf("the override reopens one path: %v", ex)
	}
	if len(plan.policy.Warnings) != 0 {
		t.Errorf("warnings = %v", plan.policy.Warnings)
	}
}

// The agent's own profile is used above the profiles selected: its
// override is listed in the summary with the rule it replaced, and
// --exclude, above it, closes the path again.
func TestChatSummaryListsTheAgentsOverride(t *testing.T) {
	launchFixture(t)
	keychains := filepath.Join(os.Getenv("HOME"), "Library", "Keychains")
	for _, profiles := range [][]string{{"sandbox/nono/open"}, {"sandbox/nono/open", "agent/claude"}, {"agent/claude", "sandbox/ateam-fence/open"}} {
		chat, err := planLaunch(&launchFlags{profiles: profiles}, modeChat, nil)
		if err != nil {
			t.Fatalf("%v: %v", profiles, err)
		}
		var out bytes.Buffer
		chat.describe(&out)
		if !strings.Contains(out.String(), "override   override include ~/Library/Keychains (write_filter of profile agent/claude, line ") ||
			!strings.Contains(out.String(), "replaces exclude ~/Library/Keychains (read filter, sandbox/secrets, line ") {
			t.Errorf("%v: the summary does not list the override:\n%s", profiles, out.String())
		}
		// One line per rule replaced: the rule of sandbox/secrets, and
		// under nono on macOS its own block of the keychains.
		want := 1
		if chat.container.Type == "nono" && goruntime.GOOS == "darwin" {
			want = 2
		}
		if n := strings.Count(out.String(), "override   override include ~/Library/Keychains"); n != want {
			t.Errorf("%v: %d override lines, want %d", profiles, n, want)
		}
		if slices.Contains(rulePaths(chat.policy.Exclude), keychains) || len(chat.policy.Warnings) != 0 {
			t.Errorf("%v: exclude %v, warnings %v", profiles, rulePaths(chat.policy.Exclude), chat.policy.Warnings)
		}

		closed, err := planLaunch(&launchFlags{profiles: profiles, ruleFlags: ruleFlags{exclude: []string{"~/Library/Keychains"}}}, modeChat, nil)
		if err != nil {
			t.Fatalf("%v, --exclude: %v", profiles, err)
		}
		if !slices.Contains(rulePaths(closed.policy.Exclude), keychains) || slices.Contains(rulePaths(closed.policy.Write), keychains) || closed.policy.Readable(keychains) {
			t.Errorf("%v: --exclude must close the keychains: exclude %v, write %v", profiles, rulePaths(closed.policy.Exclude), rulePaths(closed.policy.Write))
		}
		out.Reset()
		closed.describe(&out)
		if !strings.Contains(out.String(), "flag       --exclude ~/Library/Keychains = "+keychains+": replaces override include ~/Library/Keychains (write filter, agent/claude, line ") {
			t.Errorf("%v: the summary does not say what --exclude replaced:\n%s", profiles, out.String())
		}
	}
	// A shell names the agent's profile itself: the same level, the
	// documented `ateam shell --profile sandbox/nono/open,agent/claude`.
	shell, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/open", "agent/ateam", "agent/claude", "dev/go"}}, modeShell, nil)
	if err != nil || slices.Contains(rulePaths(shell.policy.Exclude), keychains) {
		t.Errorf("a shell with agent/claude listed: %v", err)
	}
	// A profile that is not the launch's agent stays beside the others:
	// its write override cannot open what another profile excludes.
	file := writeProfileFile(t, `profile "t/side-write" { write_filter = "override include ~/.ssh" }`)
	if _, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/open", file}}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "contradiction") {
		t.Errorf("a sibling's write override over ~/.ssh must be refused, got %v", err)
	}
}

// The paths ateam's configuration gives an unattended run (rw_paths,
// ro_paths, sandbox_extra) are override lines: an excluded path is opened,
// and the rule replaced is listed, in the summary and on stderr.
func TestUnattendedConfigurationPathsAreListed(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	cfg, err := runtime.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	composed, err := cfg.ComposeProfiles([]string{"sandbox/ateam-fence/open"}, runtime.ProfileConfig{})
	if err != nil {
		t.Fatal(err)
	}
	prof, ac, _, err := cfg.ResolveComposed(composed)
	if err != nil {
		t.Fatal(err)
	}
	ac.RWPaths, ac.ROPaths = []string{"~/.gnupg"}, []string{"~/Documents"}
	env := &root.ResolvedEnv{HomeDir: os.Getenv(runtime.HomeEnv), WorkDir: work, Config: &config.Config{}}
	env.Config.SandboxExtra.AllowRead = []string{"~/.aws", "/opt/never-excluded"}
	env.Config.SandboxExtra.AllowWrite = []string{"~/Pictures"}
	unattended := unattendedProfile(env, cfg, prof, ac)
	policy, err := buildSandboxPolicy(cfg, &unattended, work, "", env.HomeDir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ex := rulePaths(policy.Exclude)
	for _, opened := range []string{".gnupg", "Documents", ".aws", "Pictures", "Library/Keychains"} {
		if slices.Contains(ex, filepath.Join(home, opened)) {
			t.Errorf("~/%s is still excluded", opened)
		}
	}
	var summary, stderr bytes.Buffer
	printFilterNotes(&summary, policy.Flags, policy.Replaced, policy.Warnings)
	warnFilters(&stderr, policy, true)
	for _, want := range []string{
		"write " + filepath.Join(home, ".gnupg") + " (agent claude, rw_paths): replaces exclude ~/.gnupg (read filter, sandbox/secrets, line ",
		"read " + filepath.Join(home, "Documents") + " (agent claude, ro_paths): replaces exclude ~/Documents (read filter, sandbox/private-files, line ",
		"read " + filepath.Join(home, ".aws") + " (sandbox_extra allow_read): replaces exclude ~/.aws (read filter, sandbox/secrets, line ",
		"write " + filepath.Join(home, "Pictures") + " (sandbox_extra allow_write): replaces exclude ~/Pictures (read filter, sandbox/private-files, line ",
	} {
		if !strings.Contains(summary.String(), "override   "+want) {
			t.Errorf("the summary lacks %q:\n%s", want, summary.String())
		}
		if !strings.Contains(stderr.String(), "ateam: "+strings.Replace(want, ": replaces", " replaces", 1)) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
	// The whole list, the agent profile's override too.
	if !strings.Contains(summary.String(), "profile agent/claude") || !strings.Contains(stderr.String(), "ateam: override include ~/Library/Keychains (write_filter of profile agent/claude, line ") {
		t.Errorf("the agent's override is in the summary and on stderr:\n%s\n%s", summary.String(), stderr.String())
	}
	if strings.Contains(summary.String(), "never-excluded") || len(policy.Warnings) != 0 {
		t.Errorf("a path that replaces nothing draws no line and no warning:\n%s%v", summary.String(), policy.Warnings)
	}

	// A configuration path is an exact path: every character is taken as
	// written.
	odd := "~/odd{a,b}*[c]?$d!e\\f"
	ac.RWPaths = []string{odd}
	unattended = unattendedProfile(env, cfg, prof, ac)
	policy, err = buildSandboxPolicy(cfg, &unattended, work, "", env.HomeDir, nil, nil)
	if err != nil || !slices.Contains(rulePaths(policy.Write), filepath.Join(home, odd[2:])) {
		t.Errorf("a path with the characters of the filter syntax: %v, write %v", err, rulePaths(policy.Write))
	}
}

// native is the sandbox as it comes: ateam adds no file rule of its own
// but its protections. open is today's behaviour written as rules, and a
// tuned profile starts from native.
func TestNativeAndOpenProfiles(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	for _, backend := range []string{"nono", "ateam-fence"} {
		native, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend + "/native"}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		p := native.policy
		// What the backend does by default is a rule of its native profile:
		// nono is closed, ateam-fence open.
		reading := map[string]string{"nono": "closed", "ateam-fence": "open"}[backend]
		if len(p.Write)+len(p.Read) != 0 || p.ReadRoot != reading || p.Backend != backend || p.WorkDirAccess() != "none" {
			t.Errorf("%s native: read %v, write %v, root %q", backend, rulePaths(p.Read), rulePaths(p.Write), p.ReadRoot)
		}
		if !slices.Contains(rulePaths(p.Exclude), os.Getenv(runtime.HomeEnv)) || slices.Contains(rulePaths(p.Exclude), filepath.Join(home, ".ssh")) {
			t.Errorf("%s native: ateam's own excludes and no other: %v", backend, rulePaths(p.Exclude))
		}
		var out bytes.Buffer
		native.describe(&out)
		if !strings.Contains(out.String(), "reading    "+reading+" by default: ") || !strings.Contains(out.String(), "(sandbox/"+backend+"/native/"+goruntime.GOOS+")") || strings.Contains(out.String(), "writable  ") {
			t.Errorf("%s native summary:\n%s", backend, out.String())
		}

		open, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend + "/open"}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		p = open.policy
		if !slices.Equal(rulePaths(p.Write), []string{work}) || !slices.Equal(rulePaths(p.Read), []string{home}) || !p.DecidesRead || p.WorkDirAccess() != "readwrite" {
			t.Errorf("%s open: read %v, write %v", backend, rulePaths(p.Read), rulePaths(p.Write))
		}
		if !p.Readable(filepath.Join(home, "notes")) || p.Readable(filepath.Join(home, ".ssh", "id")) {
			t.Errorf("%s open: the home is readable but for the secrets", backend)
		}
	}
	// A tuned profile: the closed starting point, the working folder, one
	// tool folder.
	file := writeProfileFile(t, `
profile "tuned" {
  use          = ["sandbox/ateam-fence", "sandbox/secrets"]
  read_filter  = <<-EOF
    .
    ~/tools
  EOF
  write_filter = "./out"
}
`)
	plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.policy
	if !p.DecidesRead || p.WorkDirAccess() != "read" || !slices.Equal(rulePaths(p.Write), []string{filepath.Join(work, "out")}) {
		t.Errorf("tuned: read %v, write %v", rulePaths(p.Read), rulePaths(p.Write))
	}
	for path, want := range map[string]bool{filepath.Join(work, "main.go"): true, filepath.Join(home, "tools", "bin"): true, "/Users/nobody/notes": false, "/usr/bin/true": true, filepath.Join(home, ".ssh"): false} {
		if p.Readable(path) != want {
			t.Errorf("tuned: Readable(%s) = %v", path, !want)
		}
	}
	// The home or / as working folder is refused under native too.
	t.Chdir(home)
	if _, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/native"}}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "refusing to run") {
		t.Errorf("native in the home: %v", err)
	}
}

// Wildcard rules are expanded once at launch: the summary says what each
// became and what the walk cost, profile show lists the paths, an export
// says its file holds the expansion of that moment, and two profile
// attributes set the limits.
func TestWildcardRulesOfALaunch(t *testing.T) {
	work := launchFixture(t)
	for _, name := range []string{"a/.env", "b/c/.env", "b/notes.md"} {
		path := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hcl := `
profile "wild" {
  use = ["sandbox/ateam-fence/open"]
  read_filter = <<-EOF
    exclude ./**/.env
    exclude ./**/*.pem
  EOF
  write_filter = "exclude f:./**/*.md"
  %s
}
`
	file := writeProfileFile(t, strings.Replace(hcl, "%s", "", 1))
	plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.policy
	if ex := rulePaths(p.Exclude); !slices.Contains(ex, filepath.Join(work, "a/.env")) || !slices.Contains(ex, filepath.Join(work, "b/c/.env")) {
		t.Errorf("exclude = %v", ex)
	}
	if ro := rulePaths(p.ReadOnly); !slices.Contains(ro, filepath.Join(work, "b/notes.md")) {
		t.Errorf("read-only = %v", ro)
	}
	var out bytes.Buffer
	plan.describe(&out)
	for _, want := range []string{
		"wildcard   exclude ./**/.env (read_filter of profile wild, line 1): 2 paths",
		"wildcard   exclude ./**/*.pem (read_filter of profile wild, line 2): matches nothing now",
		"wildcard   exclude f:./**/*.md (write_filter of profile wild, line 1): 1 path",
		"entries visited in ", "for 3 wildcard rules, 3 paths; a wildcard covers what exists now, not what is created later",
		"excluded   " + filepath.Join(work, "a/.env") + " (wild, exclude ./**/.env)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "             "+filepath.Join(work, "a/.env")) {
		t.Error("a launch summary counts the paths; profile show lists them")
	}
	out.Reset()
	plan.showPaths = true
	plan.describe(&out)
	if !strings.Contains(out.String(), "             "+filepath.Join(work, "a/.env")+"\n") {
		t.Errorf("profile show lists what each wildcard became:\n%s", out.String())
	}
	out.Reset()
	cfg, composed, _, err := composeLaunch(&launchFlags{profiles: []string{file}}, []string{runtime.HomeDir()})
	if err != nil {
		t.Fatal(err)
	}
	if printCombinedFilters(&out, cfg, &composed, work) == nil || !strings.Contains(out.String(), "exclude ./**/.env") || !strings.Contains(out.String(), "expanded at launch: 2 paths now") || strings.Count(out.String(), "exclude ./**/.env") != 1 {
		t.Errorf("the combined filters show the rule once, as written:\n%s", out.String())
	}

	// The limits are profile attributes; the nearest profile wins.
	lowered := writeProfileFile(t, strings.Replace(hcl, "%s", "wildcard_max_paths = 2", 1))
	if _, err := planLaunch(&launchFlags{profiles: []string{lowered}}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "match 3 paths, more than 2") {
		t.Errorf("wildcard_max_paths = 2: %v", err)
	}
	lowered = writeProfileFile(t, strings.Replace(hcl, "%s", "wildcard_max_entries = 3", 1)+`
profile "raised" {
  use                  = ["wild"]
  wildcard_max_entries = 1000
}
`)
	if _, err := planLaunch(&launchFlags{profiles: []string{lowered}}, modeRun, []string{"true"}); err == nil {
		t.Error("two profiles of one file: the launch composes both, the later one wins")
	}
	cfg, err = runtime.LoadWithFiles([]string{runtime.HomeDir()}, []string{lowered})
	if err != nil {
		t.Fatal(err)
	}
	if raised := cfg.Profiles["raised"]; raised.WildcardMaxEntries != 1000 || raised.Origin("wildcard_max_entries") != "raised" || cfg.Profiles["wild"].WildcardMaxEntries != 3 {
		t.Errorf("limits: %+v", raised)
	}

	// An export holds the expansion of that moment, and says so. It
	// renders the launch, which needs a fence that starts here.
	needFence(t)
	dir := filepath.Join(t.TempDir(), "export")
	if err := exportProfile(&launchFlags{profiles: []string{file}}, dir); err != nil {
		t.Fatal(err)
	}
	rules, _ := os.ReadFile(filepath.Join(dir, "RULES.md"))
	config, _ := os.ReadFile(filepath.Join(dir, "fence.json"))
	if !strings.Contains(string(rules), "holds what they matched when it was exported") || !strings.Contains(string(config), filepath.Join(work, "a/.env")) || strings.Contains(string(config), "**") {
		t.Errorf("export:\n%s", rules)
	}
}

// --exclude ~ on an open profile replaces its only read include and does
// not hand reading back to the backend: fence keeps its default deny,
// with the home closed.
func TestExcludeHomeOnOpenKeepsTheDefaultDeny(t *testing.T) {
	launchFixture(t)
	home := os.Getenv("HOME")
	for _, backend := range []string{"nono", "ateam-fence"} {
		plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend + "/open"}, ruleFlags: ruleFlags{exclude: []string{"~"}}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		p := plan.policy
		if !p.DecidesRead || slices.Contains(rulePaths(p.Read), home) || !slices.Contains(rulePaths(p.Exclude), home) || len(p.Warnings) != 0 {
			t.Errorf("%s: decides %v, read %v, warnings %v", backend, p.DecidesRead, rulePaths(p.Read), p.Warnings)
		}
		// The working folder is a longer path: it stays open inside.
		if p.Readable(filepath.Join(home, "notes")) || !p.Readable(filepath.Join(home, "work", "x")) {
			t.Errorf("%s: the home is closed around the working folder", backend)
		}
		cfg, err := sandboxpolicy.RenderFence(p, goruntime.GOOS)
		if err != nil || !cfg.Filesystem.DefaultDenyRead {
			t.Errorf("%s: fence's default deny: %+v, %v", backend, cfg, err)
		}
	}
}

// A launch that leaves reading to fence says so in its summary and on
// stderr; an open profile has nothing to say.
func TestNativeUnderFenceIsNotQuiet(t *testing.T) {
	launchFixture(t)
	native, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/native"}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	native.describe(&out)
	warnFilters(&stderr, native.policy, false)
	const want = "reading is open: ateam-fence leaves every file readable, except what the profile and ateam close"
	if !strings.Contains(out.String(), "WARNING    "+want) || !strings.Contains(stderr.String(), "ateam: warning: "+want) {
		t.Errorf("summary:\n%s\nstderr:\n%s", out.String(), stderr.String())
	}
	for _, profile := range []string{"sandbox/ateam-fence", "sandbox/ateam-fence/open", "sandbox/nono/native", "sandbox/nono", "sandbox/nono/open"} {
		plan, err := planLaunch(&launchFlags{profiles: []string{profile}}, modeRun, []string{"true"})
		if err != nil || len(plan.policy.Warnings) != 0 {
			t.Errorf("%s: warnings %v, %v", profile, plan.policy.Warnings, err)
		}
	}
	// A read include does not close reading: it is still open, and said.
	// On Linux the open control sockets are a warning of their own.
	wantWarnings := 1
	if goruntime.GOOS == "linux" {
		wantWarnings = 2
	}
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/native"}, ruleFlags: ruleFlags{read: []string{"."}}}, modeRun, []string{"true"})
	if err != nil || plan.policy.DecidesRead || len(plan.policy.Warnings) != wantWarnings {
		t.Errorf("native with --read: %+v, %v", plan.policy.Warnings, err)
	}
	// --exclude / closes it, as the rule of sandbox/ateam-fence does, and
	// is listed as the override it is.
	plan, err = planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/native"}, ruleFlags: ruleFlags{exclude: []string{"/"}, read: []string{"."}}}, modeRun, []string{"true"})
	if err != nil || !plan.policy.DecidesRead || len(plan.policy.Warnings) != 0 {
		t.Fatalf("native with --exclude /: %+v, %v", plan.policy.Warnings, err)
	}
	out.Reset()
	plan.describe(&out)
	if !strings.Contains(out.String(), "reading    closed by default: exclude / (command line)") || !strings.Contains(out.String(), "flag       --exclude /: replaces include / (read filter, sandbox/ateam-fence/native/") {
		t.Errorf("--exclude / in the summary:\n%s", out.String())
	}
	if cfg, err := sandboxpolicy.RenderFence(plan.policy, goruntime.GOOS); err != nil || !cfg.Filesystem.DefaultDenyRead {
		t.Errorf("--exclude /: fence is told to deny reading by default: %+v, %v", cfg, err)
	}
	// A write is not a read include.
	plan, err = planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/native"}, ruleFlags: ruleFlags{write: []string{"."}}}, modeRun, []string{"true"})
	if err != nil || plan.policy.DecidesRead || len(plan.policy.Warnings) == 0 {
		t.Errorf("native with --write: decides %v, %v", plan.policy.DecidesRead, err)
	}
}

// --socket opens a Unix socket for connecting, also one sandbox/secrets
// closes: the exclude on that path is replaced, and no other socket opens.
func TestSocketFlag(t *testing.T) {
	launchFixture(t)
	for _, backend := range []string{"nono", "ateam-fence"} {
		project := "sandbox/" + backend + "/project"
		closed, err := planLaunch(&launchFlags{profiles: []string{project}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		if _, excluded := closed.policy.Excluded("/var/run/docker.sock"); !excluded || len(closed.policy.Sockets) != 0 {
			t.Errorf("%s: without the flag: excluded %v, sockets %v", backend, excluded, closed.policy.Sockets)
		}
		flags := &launchFlags{profiles: []string{project}}
		flags.sockets = []string{"/var/run/docker.sock"}
		plan, err := planLaunch(flags, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		sockets := plan.policy.Sockets
		if len(sockets) != 1 || sockets[0].Path != sandboxpolicy.RealPath("/var/run/docker.sock") {
			t.Fatalf("%s: sockets %+v", backend, sockets)
		}
		if _, excluded := plan.policy.Excluded(sockets[0].Path); excluded || !plan.policy.Readable(sockets[0].Path) {
			t.Errorf("%s: the socket is excluded %v, readable %v", backend, excluded, plan.policy.Readable(sockets[0].Path))
		}
		if _, excluded := plan.policy.Excluded("/var/run/containerd"); !excluded {
			t.Errorf("%s: another control socket was reopened", backend)
		}
		var out bytes.Buffer
		plan.describe(&out)
		if !strings.Contains(out.String(), "socket     "+sockets[0].Path) {
			t.Errorf("%s: the summary does not name the socket:\n%s", backend, out.String())
		}
	}
}

// capability/docker-host-danger opens the Docker sockets of the usual installs, the one
// sandbox/secrets closes included, and gives docker a config folder of the
// sandbox's own: the user's config.json stays closed, and of its content
// only the current context is carried over.
func TestDockerProfile(t *testing.T) {
	launchFixture(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(home, ".docker")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	theirs := `{"auths":{"ghcr.io":{"auth":"c2VjcmV0"}},"credsStore":"desktop","currentContext":"colima"}`
	if err := os.WriteFile(filepath.Join(own, "config.json"), []byte(theirs), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, dockerConfigDir)
	for _, backend := range []string{"nono", "ateam-fence"} {
		plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend + "/project", "capability/docker-host-danger"}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		for _, sock := range []string{filepath.Join(home, ".colima/default/docker.sock"), "/var/run/docker.sock"} {
			real := sandboxpolicy.RealPath(sock)
			if _, excluded := plan.policy.Excluded(real); excluded || !slices.ContainsFunc(plan.policy.Sockets, func(r sandboxpolicy.Rule) bool { return r.Path == real && r.Source == "capability/docker-host-danger" }) {
				t.Errorf("%s: %s: excluded %v, sockets %+v", backend, real, excluded, plan.policy.Sockets)
			}
		}
		if plan.policy.Granted(filepath.Join(own, "config.json")) || !plan.policy.Granted(filepath.Join(own, "contexts")) || !plan.policy.Granted(filepath.Join(dir, "config.json")) {
			t.Errorf("%s: the user's config.json must stay closed, its contexts and the sandbox's own config folder readable", backend)
		}
		want := sandboxpolicy.EnvVar{Name: "DOCKER_CONFIG", Value: dir, Source: "capability/docker-host-danger"}
		if !slices.Equal(plan.policy.SetEnv, []sandboxpolicy.EnvVar{want}) {
			t.Errorf("%s: SetEnv = %+v", backend, plan.policy.SetEnv)
		}
		var out bytes.Buffer
		plan.describe(&out)
		if !strings.Contains(out.String(), "env        DOCKER_CONFIG="+dir+" (capability/docker-host-danger)\n") {
			t.Errorf("%s: the summary does not name the variable:\n%s", backend, out.String())
		}
		if err := prepareDockerConfig(plan.policy); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "config.json"))
		if err != nil || string(data) != `{"currentContext":"colima"}` {
			t.Errorf("%s: config.json = %s, %v", backend, data, err)
		}
		for _, name := range []string{"contexts", "cli-plugins"} {
			if target, err := os.Readlink(filepath.Join(dir, name)); err != nil || target != filepath.Join(own, name) {
				t.Errorf("%s: %s -> %q, %v", backend, name, target, err)
			}
		}
	}

	// A launch that does not ask for it makes no folder.
	other := filepath.Join(home, "elsewhere")
	t.Setenv("HOME", other)
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/project"}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareDockerConfig(plan.policy); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, dockerConfigDir)); err == nil {
		t.Error("a launch without capability/docker-host-danger made the docker config folder")
	}
}

// The clipboard is a system service an attended agent gets and nothing
// else does: `chat` adds capability/clipboard, `run` and `shell` do not.
func TestChatGetsTheClipboard(t *testing.T) {
	launchFixture(t)
	for _, backend := range []string{"nono", "ateam-fence"} {
		open := "sandbox/" + backend + "/open"
		chat, err := planLaunch(&launchFlags{profiles: []string{open}}, modeChat, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(chat.policy.Services, []string{"clipboard"}) || chat.prof.EntryOrigin("mac_services", "clipboard") != runtime.ChatProfile {
			t.Errorf("%s chat: services %v from %q", backend, chat.policy.Services, chat.prof.EntryOrigin("mac_services", "clipboard"))
		}
		run, err := planLaunch(&launchFlags{profiles: []string{open}}, modeRun, []string{"true"})
		if err != nil || len(run.policy.Services) != 0 {
			t.Errorf("%s run: services %v, %v", backend, run.policy.Services, err)
		}
		info, err := planLaunch(&launchFlags{profiles: []string{open, "desktop/system-info"}}, modeRun, []string{"true"})
		if err != nil || !slices.Equal(info.policy.Services, []string{"authorization", "disks"}) {
			t.Errorf("%s with desktop/system-info: %v, %v", backend, info.policy.Services, err)
		}
		if goruntime.GOOS != "darwin" {
			continue
		}
		var out bytes.Buffer
		chat.describe(&out)
		if !strings.Contains(out.String(), "mac_services clipboard\n") {
			t.Errorf("%s chat: the summary does not name the services:\n%s", backend, out.String())
		}
	}
	if goruntime.GOOS != "darwin" {
		return
	}
	// fence loads what ateam writes for it.
	chat, err := planLaunch(&launchFlags{profiles: []string{"sandbox/ateam-fence/open"}}, modeChat, nil)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := sandboxpolicy.RenderFence(chat.policy, goruntime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(t.TempDir(), "fence.json")
	if err := sandboxpolicy.WriteFenceConfig(rendered, configFile, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadFenceConfig(configFile)
	if err != nil || !slices.Equal(cfg.MacOS.Mach.Lookup, []string{"com.apple.pasteboard.1"}) {
		t.Errorf("fence reads the services: %v, %v", cfg, err)
	}
}

// mac_sysctls of a profile reaches fence, which reads its own list of
// system values and no other; the summary names the entries.
func TestProfileSysctls(t *testing.T) {
	launchFixture(t)
	file := writeProfileFile(t, `
profile "sys" {
  use         = ["sandbox/ateam-fence/open"]
  mac_sysctls = ["net.inet.*", "kern.hostid"]
}
`)
	plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"kern.hostid", "net.inet.*"}
	if !slices.Equal(plan.policy.Sysctls, want) {
		t.Fatalf("sysctls = %v", plan.policy.Sysctls)
	}
	if goruntime.GOOS != "darwin" {
		return
	}
	var out bytes.Buffer
	plan.describe(&out)
	if !strings.Contains(out.String(), "mac_sysctls kern.hostid, net.inet.*\n") {
		t.Errorf("the summary does not name the system values:\n%s", out.String())
	}
	rendered, err := sandboxpolicy.RenderFence(plan.policy, goruntime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(t.TempDir(), "fence.json")
	if err := sandboxpolicy.WriteFenceConfig(rendered, configFile, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadFenceConfig(configFile)
	if err != nil || !slices.Equal(cfg.MacOS.Sysctl.Read, want) {
		t.Errorf("fence reads the system values: %v, %v", cfg, err)
	}

	bad := writeProfileFile(t, `
profile "sysbad" {
  use         = ["sandbox/ateam-fence/open"]
  mac_sysctls = ["net.*.tcp"]
}
`)
	if _, err := planLaunch(&launchFlags{profiles: []string{bad}}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "mac_sysctls") {
		t.Errorf("a wildcard inside a name must be refused: %v", err)
	}
}

func TestFilterAccess(t *testing.T) {
	work := launchFixture(t)
	t.Chdir(work)
	file := writeProfileFile(t, `
profile "acc" {
  use          = ["sandbox/ateam-fence/open"]
  read_filter  = "exclude ./secret"
  write_filter = "exclude ./vendor"
}
`)
	run := func(mode string, paths ...string) (string, int) {
		t.Helper()
		var out bytes.Buffer
		o := &filterAccessOptions{launch: launchFlags{profiles: []string{file}}, mode: mode}
		err := runFilterAccess(&out, o, paths)
		var exit *ExitError
		switch {
		case err == nil:
			return out.String(), 0
		case errors.As(err, &exit):
			return out.String(), exit.Code
		}
		t.Fatal(err)
		return "", 0
	}
	if out, code := run("read", "main.go", "vendor/x"); out != "main.go: write\nvendor/x: read\n" || code != 0 {
		t.Errorf("read: %q, exit %d", out, code)
	}
	if out, code := run("read", "main.go", "./secret/key"); out != "main.go: write\n./secret/key: denied\n" || code != 1 {
		t.Errorf("a denied path: %q, exit %d", out, code)
	}
	if _, code := run("write", "main.go"); code != 0 {
		t.Errorf("--mode write on a writable path: exit %d", code)
	}
	if _, code := run("write", "vendor/x"); code != 1 {
		t.Errorf("--mode write on a read-only path: exit %d", code)
	}
	o := &filterAccessOptions{launch: launchFlags{profiles: []string{file}}, mode: "read", why: true}
	var out bytes.Buffer
	if err := runFilterAccess(&out, o, []string{"vendor/x"}); err != nil || !strings.Contains(out.String(), filepath.Join(work, "vendor")) {
		t.Errorf("--why: %q, %v", out.String(), err)
	}
	if err := runFilterAccess(&out, &filterAccessOptions{mode: "execute"}, []string{"x"}); err == nil {
		t.Error("an unknown --mode is refused")
	}
}

// mac_system_info of a profile reaches fence, which refuses every kind of
// system information otherwise; the summary names the entries.
func TestProfileSystemInfo(t *testing.T) {
	launchFixture(t)
	file := writeProfileFile(t, `
profile "info" {
  use             = ["sandbox/ateam-fence/open"]
  mac_system_info = ["vfs.disk-space"]
}
`)
	plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.policy.SystemInfo, []string{"vfs.disk-space"}) {
		t.Fatalf("system info = %v", plan.policy.SystemInfo)
	}
	if goruntime.GOOS != "darwin" {
		return
	}
	var out bytes.Buffer
	plan.describe(&out)
	if !strings.Contains(out.String(), "mac_system_info vfs.disk-space\n") {
		t.Errorf("the summary does not name the system information:\n%s", out.String())
	}
	rendered, err := sandboxpolicy.RenderFence(plan.policy, goruntime.GOOS)
	if err != nil || rendered.MacOS == nil || !slices.Equal(rendered.MacOS.SystemInfo, []string{"vfs.disk-space"}) {
		t.Fatalf("fence config: %+v, %v", rendered.MacOS, err)
	}
	configFile := filepath.Join(t.TempDir(), "fence.json")
	if err := sandboxpolicy.WriteFenceConfig(rendered, configFile, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if cfg, err := loadFenceConfig(configFile); err != nil || !slices.Equal(cfg.MacOS.SystemInfo, []string{"vfs.disk-space"}) {
		t.Errorf("fence reads the system information: %v, %v", cfg, err)
	}

	bad := writeProfileFile(t, `
profile "infobad" {
  use             = ["sandbox/ateam-fence/open"]
  mac_system_info = ["vfs.*"]
}
`)
	if _, err := planLaunch(&launchFlags{profiles: []string{bad}}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "mac_system_info") {
		t.Errorf("a kind with a wildcard: %v", err)
	}
}

// --report-allowed is a debugging launch under ateam-fence on macOS: fence
// is told to open every Mach service, system value and kind of system
// information and to have the system log each one used, whatever the
// profile lists; the launch says so. No profile can ask for it, and
// another backend refuses the flag.
func TestReportAllowed(t *testing.T) {
	launchFixture(t)
	file := writeProfileFile(t, `
profile "narrow" {
  use          = ["sandbox/ateam-fence/open"]
  mac_services = ["clipboard"]
  mac_sysctls  = ["kern.hostid"]
}
`)
	plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.policy.ReportAllowed || slices.Contains(plan.policy.Warnings, reportAllowedWarning) {
		t.Fatal("a launch without the flag reports what it allows")
	}
	plan, err = planLaunch(&launchFlags{profiles: []string{file}, reportAllowed: true}, modeRun, []string{"true"})
	if goruntime.GOOS != "darwin" {
		if err == nil || !strings.Contains(err.Error(), "--report-allowed") {
			t.Errorf("the flag off macOS: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !plan.policy.ReportAllowed || !slices.Contains(plan.policy.Warnings, reportAllowedWarning) {
		t.Errorf("the launch does not say that it is wider than its profile: %v", plan.policy.Warnings)
	}
	var out bytes.Buffer
	plan.describe(&out)
	if !strings.Contains(out.String(), "report_allowed ") {
		t.Errorf("the summary does not name the flag:\n%s", out.String())
	}
	rendered, err := sandboxpolicy.RenderFence(plan.policy, goruntime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(t.TempDir(), "fence.json")
	if err := sandboxpolicy.WriteFenceConfig(rendered, configFile, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadFenceConfig(configFile)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{"*"}
	if m := cfg.MacOS; !m.ReportAllowed || !slices.Equal(m.Mach.Lookup, all) || !slices.Equal(m.Sysctl.Read, all) || !slices.Equal(m.SystemInfo, all) {
		t.Errorf("fence reads %+v", m)
	}

	if _, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/open"}, reportAllowed: true}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "--report-allowed") {
		t.Errorf("the flag under nono: %v", err)
	}
	asked := writeProfileFile(t, `
profile "asked" {
  use            = ["sandbox/ateam-fence/open"]
  report_allowed = true
}
`)
	if _, err := planLaunch(&launchFlags{profiles: []string{asked}}, modeRun, []string{"true"}); err == nil {
		t.Error("a profile asks for the report")
	}
}
