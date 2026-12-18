// Package testenv isolates package tests from the developer's machine.
// It depends only on the standard library so any package's TestMain can
// use it without an import cycle.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// LaunchEnv are the variables an ateam launch sets for the command it runs
// (`ateam chat`, `run`, an outside command): its sandbox and container
// markers, its mode, its command broker and the agent's configuration
// folder. FENCE_SANDBOX is set by the fence command ateam-fence starts.
var LaunchEnv = []string{
	"ATEAM_IN_SANDBOX", "ATEAM_IN_CONTAINER", "ATEAM_MODE", "ATEAM_BROKER", "ATEAM_OUTSIDE_COMMAND",
	"FENCE_SANDBOX", "CLAUDE_CONFIG_DIR", "CODEX_HOME",
}

// ClearLaunchEnv removes LaunchEnv, so tests run from a launch do not
// plan as if inside a sandbox, resolve every agent as attended, reach the
// launch's broker or read the session's agent configuration. A test that
// needs one sets it with t.Setenv.
func ClearLaunchEnv() {
	for _, name := range LaunchEnv {
		_ = os.Unsetenv(name)
	}
}

// RunWithTempHome runs m with HOME pointed at a fresh empty directory, so
// tests never read the developer's real ~/.ateam, agent config or auth, and
// temp paths are not displayed as ~/... when $TMPDIR lives under the real
// home. It also clears LaunchEnv. Use from TestMain:
// os.Exit(testenv.RunWithTempHome(m)).
func RunWithTempHome(m *testing.M) int {
	ClearLaunchEnv()
	home, err := os.MkdirTemp("", "ateam-test-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "testenv: create temp HOME: %v\n", err)
		return 1
	}
	defer os.RemoveAll(home)
	if err := os.Setenv("HOME", home); err != nil {
		fmt.Fprintf(os.Stderr, "testenv: set HOME: %v\n", err)
		return 1
	}
	return m.Run()
}

// ShortTempDir makes a folder with a short path, resolved, and removes it
// after the test: a Unix socket path holds about 100 bytes, less than a
// test's own temporary folder may take. /tmp first; where that cannot be
// written (an agent's sandbox), the temporary folder of the process.
func ShortTempDir(t testing.TB, prefix string) string {
	t.Helper()
	var dir string
	var err error
	for _, base := range []string{"/tmp", os.TempDir()} {
		if dir, err = os.MkdirTemp(base, prefix); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("no short temporary folder: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}
