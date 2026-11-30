package cmd

import (
	"testing"

	"github.com/ateam/internal/root"
)

// Docker for the supervisor and for the sub-runs is refused, also when a
// profile is several composed.
func TestCheckDockerInDockerWithComposedProfiles(t *testing.T) {
	orgDir := testHome(t, t.TempDir())
	env := &root.ResolvedEnv{HomeDir: orgDir, Layers: []string{orgDir}}
	if err := checkDockerInDocker(env, "docker", "cheap,docker"); err == nil {
		t.Error("docker with a composed docker profile must be refused")
	}
	if err := checkDockerInDocker(env, "docker", "docker,cheap"); err != nil {
		t.Errorf("the last profile sets no container: %v", err)
	}
}
