package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
)

// The tests do not ask the nono of the machine for its version: no drift,
// unless a test says which version is installed.
func init() {
	installedBackend = func(string) sandboxpolicy.Installed { return sandboxpolicy.Installed{} }
}

func installed(t *testing.T, in sandboxpolicy.Installed) {
	t.Helper()
	old := installedBackend
	installedBackend = func(string) sandboxpolicy.Installed { return in }
	t.Cleanup(func() { installedBackend = old })
}

// A backend that is not the version its native profile describes draws
// one warning in the summary of a launch and of `profile show`, and the
// launch is planned all the same.
func TestBackendDriftIsAWarning(t *testing.T) {
	launchFixture(t)
	installed(t, sandboxpolicy.Installed{Software: sandboxpolicy.SoftwareNono, Version: "0.99.0"})
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/open"}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.describe(&out)
	want := "WARNING    the installed nono is 0.99.0, and profile sandbox/nono/native/" + goruntime.GOOS + " describes nono 0.82.0"
	if n := strings.Count(out.String(), "the installed nono is"); n != 1 || !strings.Contains(out.String(), want) {
		t.Errorf("%d drift warnings, want one:\n%s", n, out.String())
	}

	// The version of the profile, a backend that is not installed, and the
	// other backend's version: nothing to say.
	for name, in := range map[string]sandboxpolicy.Installed{
		"same":    {Software: sandboxpolicy.SoftwareNono, Version: "0.82.0"},
		"missing": {Software: sandboxpolicy.SoftwareNono},
		"other":   {Software: sandboxpolicy.SoftwareFence, Version: "v9"},
	} {
		installed(t, in)
		plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/open"}}, modeRun, []string{"true"})
		if err != nil || len(plan.policy.Warnings) != 0 {
			t.Errorf("%s: warnings %v, %v", name, plan.policy.Warnings, err)
		}
	}
}

func renderedBackend(t *testing.T, plan *launchPlan) string {
	t.Helper()
	var out any
	var err error
	if plan.container.Type == runtime.ContainerTypeFence {
		out, err = sandboxpolicy.RenderFence(plan.policy, goruntime.GOOS)
	} else {
		// nono is rendered for macOS, the one system ateam starts it on.
		out, err = sandboxpolicy.RenderNono(plan.policy, sandboxpolicy.NonoInfo{Blocked: []string{filepath.Join(os.Getenv("HOME"), ".zshrc"), "/Library/Keychains"}}, "darwin")
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]any{out, plan.policy.WorkDirAccess()})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The built-in native profiles describe their backend with rules that
// change nothing: the backend gets the same profile as from a profile that
// only names the container.
func TestBuiltinNativeRulesAreInert(t *testing.T) {
	launchFixture(t)
	for _, backend := range []string{"nono", "ateam-fence"} {
		var got []string
		for _, body := range []string{`use = ["sandbox/` + backend + `/native"]`, `container = "` + backend + `"`} {
			file := writeProfileFile(t, `profile "bare" { `+body+` }`)
			plan, err := planLaunch(&launchFlags{profiles: []string{file}}, modeRun, []string{"true"})
			if err != nil {
				t.Fatal(err)
			}
			// The profile file is closed by ateam: its folder is the test's.
			dir := filepath.Dir(file)
			got = append(got, strings.ReplaceAll(strings.ReplaceAll(renderedBackend(t, plan), dir, "DIR"), strings.TrimPrefix(dir, "/private"), "DIR"))
		}
		if got[0] != got[1] {
			t.Errorf("%s: native is not the bare container:\n%s\n%s", backend, got[0], got[1])
		}
	}
}

// Three profiles per backend: native (as it comes), sandbox/BACKEND (the
// same closed starting point under both) and open, built on it.
func TestThreeProfilesPerBackend(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	for _, backend := range []string{"nono", "ateam-fence"} {
		closed, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		p := closed.policy
		if !p.DecidesRead || p.ReadRootBy != "sandbox/"+backend || len(p.Read)+len(p.Write) != 0 || p.WorkDirAccess() != "none" || len(p.Warnings) != 0 {
			t.Errorf("%s: decides %v by %q, read %v, write %v, warnings %v", backend, p.DecidesRead, p.ReadRootBy, rulePaths(p.Read), rulePaths(p.Write), p.Warnings)
		}
		// (The test's home is under /tmp, which both backends read.)
		for path, want := range map[string]bool{"/usr/bin/true": true, "/Users/nobody/notes": false, "/srv/data": false} {
			if p.Readable(path) != want {
				t.Errorf("%s: Readable(%s) = %v", backend, path, !want)
			}
		}
		if backend == "ateam-fence" {
			cfg, err := sandboxpolicy.RenderFence(p, goruntime.GOOS)
			if err != nil || !cfg.Filesystem.DefaultDenyRead || len(cfg.Filesystem.AllowRead)+len(cfg.Filesystem.AllowWrite) != 0 {
				t.Errorf("ateam-fence, closed: %+v, %v", cfg, err)
			}
		}
		// A rule opens the working folder.
		opened, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend}, ruleFlags: ruleFlags{read: []string{"."}}}, modeRun, []string{"true"})
		if err != nil || !opened.policy.Readable(filepath.Join(work, "main.go")) || opened.policy.WorkDirAccess() != "read" || len(opened.policy.Warnings) != 0 {
			t.Errorf("%s with --read .: %v", backend, err)
		}

		open, err := planLaunch(&launchFlags{profiles: []string{"sandbox/" + backend + "/open"}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		p = open.policy
		if !p.DecidesRead || !slices.Equal(rulePaths(p.Read), []string{home}) || !slices.Equal(rulePaths(p.Write), []string{work}) || !slices.Contains(rulePaths(p.Exclude), filepath.Join(home, ".ssh")) {
			t.Errorf("%s open: read %v, write %v", backend, rulePaths(p.Read), rulePaths(p.Write))
		}
	}
	// The old names are gone.
	for _, old := range []string{"sandbox/fence/open", "sandbox/fence/native"} {
		if _, err := planLaunch(&launchFlags{profiles: []string{old}}, modeRun, []string{"true"}); err == nil {
			t.Errorf("profile %s still resolves", old)
		}
	}
	if _, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/open"}, backend: "fence"}, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "want nono or ateam-fence") {
		t.Errorf("--backend fence: %v", err)
	}
}

// The native profiles of ateam-fence are stamped with the fence ateam is
// built with: an update of the fork without a new look at its lists fails
// here. nono's are stamped with the version its lists were read from.
func TestNativeStamps(t *testing.T) {
	gomod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	var built string
	for _, line := range strings.Split(string(gomod), "\n") {
		if rest, ok := strings.CutPrefix(line, "replace github.com/fencesandbox/fence => "); ok {
			built = strings.Fields(rest)[1]
		}
	}
	cfg, err := runtime.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	for profile, want := range map[string]string{
		"sandbox/ateam-fence/native/darwin": "fence " + built + " darwin",
		"sandbox/ateam-fence/native/linux":  "fence " + built + " linux",
		"sandbox/nono/native/darwin":        "nono 0.82.0 darwin",
		"sandbox/nono/native/linux":         "nono 0.82.0 linux",
	} {
		if got := cfg.Profiles[profile].BackendDefaults; got != want || built == "" {
			t.Errorf("%s: backend_defaults = %q, want %q", profile, got, want)
		}
	}
	// What the binary says of itself is that version, where it says it.
	if in := sandboxpolicy.InstalledBackend(runtime.ContainerTypeFence, ""); in.Version != "" && in.Version != built {
		t.Errorf("built with fence %s, go.mod says %s", in.Version, built)
	}
}
