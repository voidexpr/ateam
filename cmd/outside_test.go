package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
)

// shortHome makes a user directory with a short path and returns it: the
// broker's socket path has a small limit.
func shortHome(t *testing.T) string {
	t.Helper()
	layer, err := os.MkdirTemp("/tmp", "ah")
	if err != nil {
		t.Skipf("no /tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(layer) })
	if layer, err = filepath.EvalSymlinks(layer); err != nil {
		t.Fatal(err)
	}
	t.Setenv(runtime.HomeEnv, layer)
	return layer
}

// outside_commands is a profile list like the others: it adds up across
// `use` and the command line, each entry with its origin, and is shown
// and saved with the profile.
func TestOutsideCommandsOfALaunch(t *testing.T) {
	launchFixture(t)
	layer := shortHome(t)
	if err := os.MkdirAll(filepath.Join(layer, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	hcl := `profile "tests" {
  outside_commands = ["true @ unsandboxed", "notes => cat /etc/hosts @ unsandboxed"]
}
profile "dev" {
  use = ["sandbox/fence", "tests"]
  outside_commands = ["true @ unsandboxed", "env @ unsandboxed"]
}
`
	if err := os.WriteFile(filepath.Join(layer, "profiles", "dev.hcl"), []byte(hcl), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &launchFlags{profiles: []string{"dev"}, ruleFlags: ruleFlags{outside: []string{"cat /etc/hosts @ unsandboxed"}}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.outside.Asked(), []string{"true", "notes", "env", "cat /etc/hosts"}; !slices.Equal(got, want) {
		t.Fatalf("outside commands = %v, want %v", got, want)
	}
	// The launch has a broker, its socket is in the policy, and the
	// sandboxed command is told where it is. Planning creates nothing.
	if plan.broker == nil || len(plan.policy.Sockets) != 1 || plan.policy.Sockets[0].Path != plan.broker.socket {
		t.Fatalf("broker %+v, policy sockets %v", plan.broker, plan.policy.Sockets)
	}
	if !strings.HasPrefix(plan.broker.socket, filepath.Join(layer, "state", "sandbox")+string(filepath.Separator)) {
		t.Errorf("without a project the socket is in the user directory, got %s", plan.broker.socket)
	}
	if _, err := os.Stat(plan.broker.dir); err == nil {
		t.Error("planning a launch created the broker's folder")
	}
	argv, err := plan.wrapped(t.Context(), modeRun, filepath.Join(t.TempDir(), "fence.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(argv, broker.SocketEnv+"="+plan.broker.socket) {
		t.Errorf("the command line does not carry the socket: %v", argv)
	}
	sources := map[string]string{}
	for _, e := range plan.outside {
		sources[e.Text] = e.Source
	}
	if sources["true @ unsandboxed"] != "tests" || sources["env @ unsandboxed"] != "dev" || sources["cat /etc/hosts @ unsandboxed"] != "command line" {
		t.Errorf("origins = %v", sources)
	}

	var out bytes.Buffer
	plan.describe(&out)
	for _, want := range []string{"outside    notes => cat /etc/hosts @ unsandboxed (tests)", "outside    cat /etc/hosts @ unsandboxed (command line)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the launch does not show %q:\n%s", want, out.String())
		}
	}

	if err := saveProfile("saved", f); err != nil {
		t.Fatal(err)
	}
	saved, err := planLaunch(&launchFlags{profiles: []string{"saved"}}, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.outside.Asked(), plan.outside.Asked()) {
		t.Errorf("after save: %v", saved.outside.Asked())
	}

	for name, entry := range map[string]string{
		"a program that does not exist": "no-such-program-here x @ unsandboxed",
		"a wildcard in the middle":      "go * test @ unsandboxed",
		"two commands for one":          "notes => cat /etc/passwd @ unsandboxed",
		"nowhere to run":                "true",
		"a sandbox of its own, not yet": "true @ sandbox/fence",
	} {
		f := &launchFlags{profiles: []string{"dev"}, ruleFlags: ruleFlags{outside: []string{entry}}}
		if _, err := planLaunch(f, modeRun, []string{"true"}); err == nil {
			t.Errorf("%s (%q) must be refused when the launch is planned", name, entry)
		}
	}
}

// A program the sandboxed command can write, outside the working folder,
// could be replaced and then run outside: the launch says so.
func TestReplaceableOutsideProgram(t *testing.T) {
	work := launchFixture(t)
	home := os.Getenv("HOME")
	bin := filepath.Join(home, "bin")
	for _, dir := range []string{bin, filepath.Join(work, "scripts")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(bin, "mytool"), filepath.Join(work, "scripts", "check")} {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Join(work, "scripts")+string(os.PathListSeparator)+os.Getenv("PATH"))
	list, err := broker.ParseList([]string{"mytool run @ unsandboxed", "check @ unsandboxed", "true @ unsandboxed"}, func(string) string { return "p" })
	if err != nil {
		t.Fatal(err)
	}
	policy := &sandboxpolicy.Policy{WorkDir: work, Write: []sandboxpolicy.Rule{{Path: bin, Source: "dev/tools"}}}
	warnings := replaceableWarnings(list, policy)
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"mytool run @ unsandboxed"`) || !strings.Contains(warnings[0], bin) || !strings.Contains(warnings[0], "dev/tools") {
		t.Errorf("warnings = %q", warnings)
	}

	// Any arguments and no sandbox: said before the launch starts.
	open, err := broker.ParseList([]string{"true * @ unsandboxed", "check @ unsandboxed"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	warnings = outsideWarnings(open, &sandboxpolicy.Policy{WorkDir: work})
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"true * @ unsandboxed"`) || !strings.Contains(warnings[0], "any arguments") {
		t.Errorf("warnings for an open entry = %q", warnings)
	}
}

func TestOutsideWithoutABroker(t *testing.T) {
	t.Setenv(broker.SocketEnv, "")
	t.Setenv(sandboxpolicy.InSandboxEnv, "1")
	if err := runOutside([]string{"true"}); err == nil || !strings.Contains(err.Error(), "allows no outside command") {
		t.Errorf("inside a sandbox with no broker: %v", err)
	}
	if err := runOutside(nil); err == nil {
		t.Error("inside a sandbox with no broker, listing must say so")
	}
}
