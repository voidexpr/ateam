package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ateam/internal/sandboxpolicy"
)

// dockerConfigDir is the Docker config folder ateam keeps for sandboxed
// commands, under the home: the built-in profile capability/docker-host-danger points
// DOCKER_CONFIG at it.
const dockerConfigDir = ".cache/ateam/docker-config"

// prepareDockerConfig makes ateam's Docker config folder when the launch
// points DOCKER_CONFIG at it. The user's own ~/.docker/config.json is not
// for a sandbox: it may hold registry logins, and it may name a credential
// helper that cannot run there, on which a build with buildx stops. The
// folder holds the current context alone, and links to the contexts and to
// the plugins (buildx), which the profile makes readable.
func prepareDockerConfig(policy *sandboxpolicy.Policy) error {
	dir := filepath.Join(policy.Home, dockerConfigDir)
	wanted := false
	for _, v := range policy.SetEnv {
		wanted = wanted || v.Name == "DOCKER_CONFIG" && v.Value == dir
	}
	if !wanted {
		return nil
	}
	own := filepath.Join(policy.Home, ".docker")
	if err := os.MkdirAll(filepath.Join(dir, "buildx"), 0o755); err != nil {
		return fmt.Errorf("docker config for the sandbox: %w", err)
	}
	var theirs struct {
		CurrentContext string `json:"currentContext,omitempty"`
	}
	if data, err := os.ReadFile(filepath.Join(own, "config.json")); err == nil {
		// A file that does not parse gives no context: docker then uses
		// DOCKER_HOST or its default socket.
		_ = json.Unmarshal(data, &theirs)
	}
	data, err := json.Marshal(theirs)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf("config.json.%d", os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("docker config for the sandbox: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "config.json")); err != nil {
		return fmt.Errorf("docker config for the sandbox: %w", err)
	}
	for _, name := range []string{"contexts", "cli-plugins"} {
		link, target := filepath.Join(dir, name), filepath.Join(own, name)
		if got, err := os.Readlink(link); err == nil && got == target {
			continue
		}
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			return fmt.Errorf("docker config for the sandbox: %w", err)
		}
	}
	return nil
}
