package cmd

import (
	"bytes"
	"os"
	"path/filepath"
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
  use          = ["sandbox/fence/open"]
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
  use = ["sandbox/fence/open", "dev/go"]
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
	warnFilters(&warned, p)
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
	if len(filters.Flags) != 1 || len(filters.Flags[0].Replaced) != 1 {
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
	f := &launchFlags{profiles: []string{"sandbox/fence/open", "dev/go"}, ruleFlags: ruleFlags{
		write: []string{"~/dotfiles", "~/Documents/specs", "~/.ssh"}, read: []string{"~/Pictures", "/opt/data"}, exclude: []string{"~/go/pkg", "~/private"}}}
	if err := saveProfile("mine", f); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv(runtime.HomeEnv), "profiles", "mine.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	want := `  use     = ["sandbox/fence/open", "dev/go"]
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
	if len(p.Warnings) != 0 {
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
	bad := &launchFlags{profiles: []string{"sandbox/fence/open"}, ruleFlags: ruleFlags{read: []string{"~/x"}, exclude: []string{"~/x"}}}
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
	for _, backend := range []string{"sandbox/nono/open", "sandbox/fence/open"} {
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
  use         = ["sandbox/fence/open"]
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
	for _, profiles := range [][]string{{"sandbox/nono/open"}, {"sandbox/nono/open", "agent/claude"}, {"agent/claude", "sandbox/fence/open"}} {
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
		if n := strings.Count(out.String(), "override   "); n != 1 {
			t.Errorf("%v: %d override lines, want 1", profiles, n)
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
	composed, err := cfg.ComposeProfiles([]string{"sandbox/fence/open"}, runtime.ProfileConfig{})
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
	warnFilters(&stderr, policy)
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
	if !strings.Contains(summary.String(), "profile agent/claude") || strings.Contains(stderr.String(), "agent/claude") {
		t.Errorf("the agent's override is in the summary, not said at every run:\n%s\n%s", summary.String(), stderr.String())
	}
	if strings.Contains(summary.String(), "never-excluded") || len(policy.Warnings) != 0 {
		t.Errorf("a path that replaces nothing draws no line and no warning:\n%s%v", summary.String(), policy.Warnings)
	}

	// A path the filter syntax cannot hold is refused by name.
	ac.RWPaths = []string{"~/odd{a,b}"}
	unattended = unattendedProfile(env, cfg, prof, ac)
	if _, err := buildSandboxPolicy(cfg, &unattended, work, "", env.HomeDir, nil, nil); err == nil || !strings.Contains(err.Error(), "rw_paths") {
		t.Errorf("a path with braces: %v", err)
	}
}
