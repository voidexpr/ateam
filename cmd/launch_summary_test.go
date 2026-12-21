package cmd

import (
	"bytes"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/sandboxpolicy"
)

// sectionOf is the text of one section of a summary.
func sectionOf(t *testing.T, text, name string) string {
	t.Helper()
	i := strings.Index(text, name)
	if i < 0 || i > 0 && text[i-1] != '\n' {
		t.Fatalf("no section %s in:\n%s", name, text)
	}
	section, _, _ := strings.Cut(text[i:], "\n\n")
	return section
}

// The summary has every section, in one order, whatever the launch gets:
// an empty one says so.
func TestLaunchSummarySections(t *testing.T) {
	needFence(t)
	launchFixture(t)
	vmTestProfile(t, shortHome(t))
	want := []string{"PROFILE", "FILES", "NETWORK", "VM", "OUTSIDE COMMANDS", "IPC", "ENVIRONMENT", "BY LAUNCH", "WARNINGS"}
	texts := map[string]string{}
	for _, profiles := range []string{"sandbox", "sandbox,vmtest,dev/go"} {
		plan, err := planLaunch(&launchFlags{profiles: strings.Split(profiles, ","), ruleFlags: ruleFlags{read: readOwnBinary(t)}}, modeRun, []string{"true"})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		plan.summarize(&out)
		plan.summarizeByLaunch(&out, []string{"extra.example.com"})
		plan.summarizeWarnings(&out)
		var got []string
		for _, line := range strings.Split(out.String(), "\n") {
			for _, name := range want {
				if strings.HasPrefix(line, name) {
					got = append(got, name)
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: sections %v\n%s", profiles, got, out.String())
		}
		texts[profiles] = out.String()
	}
	bare, full := texts["sandbox"], texts["sandbox,vmtest,dev/go"]
	for section, says := range map[string]string{"VM": "none", "NETWORK": "  reach           nothing"} {
		if text := sectionOf(t, bare, section); !strings.Contains(text, says) {
			t.Errorf("an empty %s:\n%s", section, text)
		}
	}
	for section, says := range map[string][]string{
		"PROFILE":          {"\n                  sandbox\n                    sandbox/ateam-fence/project\n", "vmtest\n                    capability/docker-no-mounts\n"},
		"FILES":            {"paths  ", "sandbox/secrets"},
		"VM":               {". (read and write)", "ghcr.io", "after 30m0s unused", "given to the command", "127.0.0.1:8080 to its port 3000"},
		"OUTSIDE COMMANDS": {"ateam-vm-exec *"},
		"BY LAUNCH":        {"run, shell      nothing", "api.anthropic.com", "extra.example.com"},
	} {
		for _, s := range says {
			if text := sectionOf(t, full, section); !strings.Contains(text, s) {
				t.Errorf("%s lacks %q:\n%s", section, s, text)
			}
		}
	}
	// What runs in the VM does not run with the user's access.
	if text := sectionOf(t, full, "WARNINGS"); strings.Contains(text, vmExecCommand) {
		t.Errorf("a warning for ateam's own command:\n%s", text)
	}
}

// A launch with no sandbox says that, and no section that would suggest
// rules.
func TestLaunchSummaryWithoutSandbox(t *testing.T) {
	launchFixture(t)
	plan, err := planLaunch(&launchFlags{}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.print(&out, false)
	if !strings.Contains(out.String(), "SANDBOX           none: the command runs with your own access") || strings.Contains(out.String(), "FILES") {
		t.Errorf("no sandbox:\n%s", out.String())
	}
}

// --no-clipboard closes what a chat opens, and what a profile opens.
func TestNoClipboard(t *testing.T) {
	launchFixture(t)
	for _, profiles := range [][]string{{"sandbox"}, {"sandbox", "capability/clipboard"}} {
		plan, err := planLaunch(&launchFlags{profiles: profiles, noClipboard: true}, modeChat, nil)
		if goruntime.GOOS != "darwin" {
			if err == nil || !strings.Contains(err.Error(), "--no-clipboard") {
				t.Errorf("--no-clipboard where there is nothing to close: %v", err)
			}
			continue
		}
		if err != nil || slices.Contains(plan.policy.Services, "clipboard") {
			t.Errorf("%v: %v, %v", profiles, plan, err)
			continue
		}
		var out bytes.Buffer
		plan.print(&out, false)
		if !strings.Contains(sectionOf(t, out.String(), "IPC"), "clipboard       closed") {
			t.Errorf("%v:\n%s", profiles, out.String())
		}
	}
	if _, err := planLaunch(&launchFlags{noClipboard: true}, modeChat, nil); err == nil {
		t.Error("--no-clipboard without a sandbox was taken")
	}
}

// --launch: each kind of launch has what it adds in the sections. exec is
// planned by the steps of an unattended run.
func TestPlanPerLaunch(t *testing.T) {
	launchFixture(t)
	for name, mode := range launchModes {
		var args []string
		if mode == modeRun {
			args = []string{"true"}
		}
		plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox"}}, mode, args)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		withAgent := mode == modeChat || mode == modeExec
		if got := slices.Contains(plan.policy.Domains, "api.anthropic.com"); got != withAgent {
			t.Errorf("%s: the agent's hosts: %v", name, got)
		}
		if got := slices.Contains(plan.policy.Services, "clipboard"); got != (mode == modeChat) {
			t.Errorf("%s: the clipboard: %v", name, got)
		}
		output := slices.ContainsFunc(plan.policy.Write, func(r sandboxpolicy.Rule) bool { return r.Source == "the run's output folder" })
		if output != (mode == modeExec) {
			t.Errorf("%s: the run's output folder: %v", name, output)
		}
		var out bytes.Buffer
		plan.print(&out, false)
		if strings.Contains(out.String(), "attended launch") == (mode == modeExec) {
			t.Errorf("%s: the environment:\n%s", name, out.String())
		}
	}
}
