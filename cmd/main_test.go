package cmd

import (
	"os"
	"slices"
	"testing"

	"github.com/ateam/internal/agent"
	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/container"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/testenv"
)

// TestMain disables both toggleable detection layers during cmd tests.
// macOS test runners are often themselves under Seatbelt (e.g. invoked
// inside Claude Code's sandbox), which is a true positive but flips
// buildRunner into the in-container code path and breaks tests that
// assume host execution. The same flip happens under nested Docker
// (make test-docker) where /.dockerenv is present. Disable both
// toggled layers; the always-on env-var overrides (ATEAM_IN_CONTAINER=1,
// ATEAM_IN_SANDBOX=1) still trigger for tests that set them; the ones
// inherited from an ateam launch the tests run in are removed by
// testenv.RunWithTempHome.
//
// It also isolates the run from the developer's home: discovery stops at
// the temp root and HOME points at an empty directory.
func TestMain(m *testing.M) {
	container.SetSandboxDetection(false)
	container.SetDockerDetection(false)
	root.SetDiscoveryCeiling(os.TempDir())
	os.Exit(testenv.RunWithTempHome(m))
}

// testenv, which imports nothing of ateam, names the variables of a
// launch itself: they must be the ones ateam sets.
func TestLaunchEnvNamesTheLaunchVariables(t *testing.T) {
	for _, name := range []string{sandboxpolicy.InSandboxEnv, runtime.ModeEnv, broker.SocketEnv, broker.OutsideEnv,
		agent.ConfigDirEnv(agent.NameClaude), agent.ConfigDirEnv(agent.NameCodex)} {
		if !slices.Contains(testenv.LaunchEnv, name) {
			t.Errorf("testenv.LaunchEnv lacks %s", name)
		}
	}
}
