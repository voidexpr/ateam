package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ateam/internal/config"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runtime"
)

func loadRuntimeWithOrg(t *testing.T, hcl string) (*runtime.Config, string) {
	t.Helper()
	orgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(orgDir, root.ConfigFile), []byte(hcl), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := runtime.Load([]string{orgDir})
	if err != nil {
		t.Fatal(err)
	}
	return cfg, orgDir
}

func TestResolveLoginTargetPicksAgentLikeARun(t *testing.T) {
	rtCfg, orgDir := loadRuntimeWithOrg(t, `
agent "shared" {
  base = "claude"
  unattended { config_dir = "agents/claude" }
}

agent "codex-home" {
  base = "codex"
  unattended { config_dir = "~/codex-unattended" }
}

profile "shared" {
  agent     = "shared"
  container = "none"
}
`)
	env := &root.ResolvedEnv{HomeDir: orgDir, Layers: []string{orgDir}, Config: &config.Config{
		Project: config.ProjectConfig{DefaultProfile: "shared"},
	}}

	// Default: the project's default profile, config_dir anchored at the state dir.
	got, err := resolveLoginTarget(env, rtCfg, "", "", runtime.ModeUnattended)
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "shared" || got.Type != "claude" || got.ConfigDir != filepath.Join(orgDir, "state", "agents", "claude") {
		t.Errorf("default: got %+v", got)
	}
	if !strings.Contains(got.Source, "project.default_profile") {
		t.Errorf("default source: %q", got.Source)
	}

	// --agent wins and ~ expands.
	got, err = resolveLoginTarget(env, rtCfg, "", "codex-home", runtime.ModeUnattended)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if got.Type != "codex" || got.ConfigDir != filepath.Join(home, "codex-unattended") || got.Source != config.ProfileSourceAgent {
		t.Errorf("--agent: got %+v", got)
	}

	// --profile naming an agent shorthand still resolves.
	got, err = resolveLoginTarget(env, rtCfg, "codex-home", "", runtime.ModeUnattended)
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent.Name != "codex-home" {
		t.Errorf("--profile shorthand: got %+v", got)
	}

	// No config_dir: the CLI's own default.
	got, err = resolveLoginTarget(nil, rtCfg, "default", "", runtime.ModeUnattended)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfigDir != "" || got.Agent.Name != "claude" {
		t.Errorf("built-in default: got %+v", got)
	}

	if _, err := resolveLoginTarget(env, rtCfg, "", "nope", runtime.ModeUnattended); err == nil {
		t.Error("unknown agent must error")
	}
	// --agent on top of --profile, and profiles composed, as for a run.
	got, err = resolveLoginTarget(env, rtCfg, "shared", "codex-home", runtime.ModeUnattended)
	if err != nil || got.Agent.Name != "codex-home" {
		t.Errorf("--profile with --agent: got %+v, %v", got.Agent, err)
	}
	if _, err := resolveLoginTarget(env, rtCfg, "codex-home", "shared", runtime.ModeUnattended); err == nil {
		t.Error("--agent on top of a profile that is an agent name must be refused")
	}
	got, err = resolveLoginTarget(env, rtCfg, "default,shared", "", runtime.ModeUnattended)
	if err != nil || got.Agent.Name != "shared" {
		t.Errorf("composed profiles: got %+v, %v", got.Agent, err)
	}
}

// Each mode has its own config dir; login logs into each distinct one, and
// leaves the CLI's own directory alone once a mode names one.
func TestLoginTargetsPerMode(t *testing.T) {
	rtCfg, orgDir := loadRuntimeWithOrg(t, `
agent "two" {
  base = "claude"
  attended   { config_dir = "agents/interactive" }
  unattended { config_dir = "agents/unattended" }
}
agent "one" {
  base = "claude"
  attended   { config_dir = "agents/shared" }
  unattended { config_dir = "agents/shared" }
}
agent "half" {
  base = "claude"
  unattended { config_dir = "agents/unattended" }
}
`)
	env := &root.ResolvedEnv{HomeDir: orgDir, Layers: []string{orgDir}}
	state := filepath.Join(orgDir, "state", "agents")
	for _, tc := range []struct {
		agent string
		want  []string
	}{
		{"two", []string{"interactive", "unattended"}},
		{"one", []string{"shared"}},
		{"half", []string{"unattended"}},
		{"claude", []string{""}},
	} {
		targets, err := loginTargets(env, rtCfg, "", tc.agent)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, target := range targets {
			got = append(got, strings.TrimPrefix(strings.TrimPrefix(target.ConfigDir, state), string(filepath.Separator)))
		}
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: config dirs %v, want %v", tc.agent, got, tc.want)
		}
	}
	targets, _ := loginTargets(env, rtCfg, "", "one")
	if len(targets) != 1 || strings.Join(targets[0].Modes, ",") != "attended,unattended" {
		t.Errorf("one dir for both modes: %+v", targets)
	}
}

func TestAgentConfigDirPathErrors(t *testing.T) {
	ac := &runtime.AgentConfig{Name: "a", ConfigDir: "rel"}
	if _, err := agentConfigDirPath(ac, ""); err == nil || !strings.Contains(err.Error(), "relative config_dir") {
		t.Errorf("relative dir without state dir: %v", err)
	}
	ac.ConfigDir = ".claude-{{role}}"
	if _, err := agentConfigDirPath(ac, "/state"); err == nil || !strings.Contains(err.Error(), "template") {
		t.Errorf("templated dir: %v", err)
	}
}

func TestAgentCLIEnvStripsCredentialsAndSetsConfigDir(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
	t.Setenv("OPENAI_API_KEY", "oa")
	t.Setenv("CLAUDECODE", "1")

	target := loginTarget{
		Agent:     &runtime.AgentConfig{Name: "claude", Env: map[string]string{"CLAUDECODE": "", "KEEP": "yes"}},
		Type:      "claude",
		ConfigDir: "/tmp/cfg",
	}
	env, unset := agentCLIEnv(target)
	got := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		got[k] = v
	}
	if _, ok := got["ANTHROPIC_API_KEY"]; ok {
		t.Error("ANTHROPIC_API_KEY must be removed for a claude login")
	}
	if _, ok := got["CLAUDE_CODE_OAUTH_TOKEN"]; ok {
		t.Error("CLAUDE_CODE_OAUTH_TOKEN must be removed for a claude login")
	}
	if got["OPENAI_API_KEY"] != "oa" {
		t.Error("OPENAI_API_KEY is not a claude credential and must stay")
	}
	if _, ok := got["CLAUDECODE"]; ok {
		t.Error("agent env with an empty value must unset the var")
	}
	if got["KEEP"] != "yes" || got["CLAUDE_CONFIG_DIR"] != "/tmp/cfg" {
		t.Errorf("agent env and config dir not applied: %v", got)
	}
	if len(unset) != 2 {
		t.Errorf("unset = %v, want the two claude credential vars", unset)
	}
}
