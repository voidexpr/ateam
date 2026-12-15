package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/sandboxpolicy"
)

func TestShimNames(t *testing.T) {
	list, err := broker.ParseList([]string{"make test-sandbox @ unsandboxed", "make * @ unsandboxed", "./run.sh @ unsandboxed", "ateam env @ unsandboxed", "notes => cat /etc/hosts @ unsandboxed"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := shimNames(list), []string{"make", "notes"}; !slices.Equal(got, want) {
		t.Errorf("shimNames = %v, want %v", got, want)
	}
}

// readOwnBinary returns a read rule for this test binary, which the shims
// of a launch link to: go test builds it in the temporary folder ($TMPDIR,
// /var/folders/... on macOS), which the sandbox profiles do not make
// readable.
func readOwnBinary(t *testing.T) []string {
	t.Helper()
	own, err := ownExecutable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{own}
}

// A launch with outside commands plans a shim folder beside its socket,
// readable by the sandbox and first in the command's PATH; the folder and
// its links are made when the broker starts, and removed with it.
func TestShimsOfALaunch(t *testing.T) {
	launchFixture(t)
	layer := shortHome(t)
	f := &launchFlags{profiles: []string{"sandbox/ateam-fence/open"}, ruleFlags: ruleFlags{read: readOwnBinary(t), outside: []string{"true @ unsandboxed", "notes => cat /etc/hosts @ unsandboxed", "./run.sh @ unsandboxed"}}}
	plan, err := planLaunch(f, modeRun, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	shims := plan.broker.shimDir()
	if shims != filepath.Join(filepath.Dir(plan.broker.socket), shimFolder) || !slices.Equal(plan.broker.names, []string{"true", "notes"}) {
		t.Fatalf("shims %q, names %v", shims, plan.broker.names)
	}
	if !slices.ContainsFunc(plan.policy.Read, func(r sandboxpolicy.Rule) bool { return r.Path == shims }) {
		t.Errorf("the shim folder is not readable in the policy: %v", plan.policy.Read)
	}
	if slices.ContainsFunc(plan.policy.Write, func(r sandboxpolicy.Rule) bool { return r.Path == shims }) {
		t.Error("the shim folder is writable in the policy")
	}
	if entries, _ := os.ReadDir(filepath.Join(layer, "state")); len(entries) != 0 {
		t.Fatalf("planning created %v", entries)
	}

	if err := plan.broker.begin(); err != nil {
		t.Fatal(err)
	}
	own, err := ownExecutable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"true", "notes"} {
		if target, err := os.Readlink(filepath.Join(shims, name)); err != nil || target != own {
			t.Errorf("shim %s -> %q, %v; want %s", name, target, err, own)
		}
	}
	plan.broker.end(nil)
	if _, err := os.Stat(shims); err == nil {
		t.Error("the shim folder outlives its broker")
	}

	// ateam in a folder the profile excludes: its shims could not start,
	// and the launch is refused. Reading ateam itself reopens it.
	excluded := &launchFlags{profiles: f.profiles, ruleFlags: ruleFlags{outside: f.outside, exclude: []string{filepath.Dir(own)}}}
	if _, err := planLaunch(excluded, modeRun, []string{"true"}); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Errorf("ateam in an excluded folder: %v", err)
	}
	excluded.read = []string{own}
	if _, err := planLaunch(excluded, modeRun, []string{"true"}); err != nil {
		t.Errorf("ateam reopened by a read: %v", err)
	}
	excluded.read, excluded.outside = nil, []string{"./run.sh @ unsandboxed"}
	if _, err := planLaunch(excluded, modeRun, []string{"true"}); err != nil {
		t.Errorf("no shim, nothing to read: %v", err)
	}

	// A launch whose entries name no command has no shim folder.
	f.outside = []string{"./run.sh @ unsandboxed"}
	if plan, err = planLaunch(f, modeRun, []string{"true"}); err != nil || plan.broker.shimDir() != "" {
		t.Errorf("no name: shims %q, %v", plan.broker.shimDir(), err)
	}
}

// ateam is a shim only under a name of the launch's shim folder; the
// real program is the next of that name in PATH that is not a shim.
func TestShimDispatch(t *testing.T) {
	base := t.TempDir()
	own, err := ownExecutable()
	if err != nil {
		t.Fatal(err)
	}
	shims, other, bin := filepath.Join(base, "inst", shimFolder), filepath.Join(base, "other"), filepath.Join(base, "bin")
	for _, dir := range []string{shims, other, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// "tool" is a shim here and in another launch's folder; the real one
	// is last in PATH.
	for _, dir := range []string{shims, other} {
		if err := os.Symlink(own, filepath.Join(dir, "tool")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shims+string(os.PathListSeparator)+other+string(os.PathListSeparator)+bin)
	if got := realProgram("tool", shims); got != filepath.Join(bin, "tool") {
		t.Errorf("realProgram = %q", got)
	}
	if got := realProgram("nope", shims); got != "" {
		t.Errorf("realProgram of a name that is no program = %q", got)
	}

	t.Setenv(broker.SocketEnv, filepath.Join(base, "inst", "broker.sock"))
	if _, handled := RunShim([]string{"ateam", "env"}); handled {
		t.Error("ateam under its own name was taken for a shim")
	}
	t.Setenv(broker.SocketEnv, "")
	if _, handled := RunShim([]string{"tool"}); handled {
		t.Error("outside a launch nothing is a shim")
	}
}

// The shims of a launch are links to the ateam binary, which the sandbox
// must read. Wherever the binary sits (the per-user temporary folder, the
// home, /tmp), a launch with outside commands plans: the one file is
// granted where no rule of the profile reads it, and nothing is added
// where one does. The result does not depend on where the test binary is.
//
// Two plans per case: under -short (make test) the four places are tried
// under the default profile only, and under every backend and level
// otherwise (make test-race).
func TestShimTargetWhereverAteamIs(t *testing.T) {
	launchFixture(t)
	shortHome(t)
	home := os.Getenv("HOME")
	real := ownExecutable
	t.Cleanup(func() { ownExecutable = real })
	backends, levels := []string{"nono", "ateam-fence"}, []string{"", "/project", "/open"}
	if testing.Short() {
		backends, levels = []string{"ateam-fence"}, []string{"/project"}
	}
	for _, backend := range backends {
		for _, level := range levels {
			for name, ateam := range map[string]string{
				"the per-user temporary folder": "/private/var/folders/zz/ateam-test/T/go-build1/b001/cmd.test",
				"the home":                      filepath.Join(home, "bin", "ateam"),
				"/tmp":                          "/private/tmp/ateam-test/ateam",
				"a system folder":               "/usr/local/bin/ateam",
			} {
				ownExecutable = func() (string, error) { return ateam, nil }
				profile := "sandbox/" + backend + level
				f := &launchFlags{profiles: []string{profile}, ruleFlags: ruleFlags{outside: []string{"true @ unsandboxed"}}}
				plan, err := planLaunch(f, modeRun, []string{"true"})
				if err != nil {
					t.Errorf("%s, ateam in %s: %v", profile, name, err)
					continue
				}
				if !plan.policy.Readable(ateam) {
					t.Errorf("%s, ateam in %s: not readable", profile, name)
				}
				granted := slices.ContainsFunc(plan.policy.Read, func(r sandboxpolicy.Rule) bool { return r.Path == ateam && r.Own })
				// Granted exactly where nothing else reads it.
				bare, err := planLaunch(&launchFlags{profiles: []string{profile}}, modeRun, []string{"true"})
				if err != nil {
					t.Fatal(err)
				}
				if granted == bare.policy.Readable(ateam) {
					t.Errorf("%s, ateam in %s: granted = %v, readable without it = %v", profile, name, granted, !granted)
				}
				if slices.ContainsFunc(plan.policy.Read, func(r sandboxpolicy.Rule) bool { return r.Path == filepath.Dir(ateam) }) || plan.policy.Readable(filepath.Join(filepath.Dir(ateam), "other")) != bare.policy.Readable(filepath.Join(filepath.Dir(ateam), "other")) {
					t.Errorf("%s, ateam in %s: more than the one file is opened", profile, name)
				}
			}
		}
	}
	// A launch without outside commands gets nothing.
	elsewhere := "/Users/nobody/bin/ateam"
	ownExecutable = func() (string, error) { return elsewhere, nil }
	plan, err := planLaunch(&launchFlags{profiles: []string{"sandbox/nono/project"}}, modeRun, []string{"true"})
	if err != nil || plan.policy.Readable(elsewhere) {
		t.Errorf("no outside command: %v", err)
	}
}
