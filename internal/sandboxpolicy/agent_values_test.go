package sandboxpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func valueFilters() Filters {
	return Filters{Profiles: map[string]ProfileFilters{
		"secrets": {Read: "exclude ~/.claude/.credentials.json\nexclude ~/.codex/auth.json"},
		"agent/claude": {Builtin: true, Read: "# {{not.a.value}} in a comment\n~/.claude",
			Write: "{{agent.config_dir}}\n{{agent.config_file}}\n{{agent.config_file}}.lock\noverride include {{agent.config_dir}}/.credentials.json"},
		"agent/codex": {Builtin: true, Write: "{{agent.config_dir}}\noverride include {{agent.config_dir}}/auth.json"},
	}}
}

func TestAgentConfigDirValue(t *testing.T) {
	f := valueFilters()
	if err := f.Check(); err != nil {
		t.Fatal(err)
	}
	launch := func(agent, dir string, profiles ...string) *ResolvedFilters {
		t.Helper()
		out, err := f.Resolve(Launch{Profiles: profiles, Agent: agent, AddAgent: true, AgentDir: dir}, testRoot, testHome)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := launch("agent/claude", "", "secrets")
	if got, want := rulePaths(out.Write, true), []string{"/home/u/.claude", "/home/u/.claude.json", "/home/u/.claude.json.lock", "/home/u/.claude/.credentials.json"}; !slices.Equal(got, want) {
		t.Errorf("the CLI's own folder: write %v, want %v", got, want)
	}
	if got := rulePaths(out.Read, false); slices.Contains(got, "/home/u/.claude/.credentials.json") {
		t.Errorf("the login is still excluded: %v", got)
	}

	// Another folder: ~/.claude is read, not written, and its login stays
	// closed.
	for dir, at := range map[string]string{"/home/u/my agents/c": "/home/u/my agents/c", "/srv/claude": "/srv/claude"} {
		out = launch("agent/claude", dir, "secrets")
		if got, want := rulePaths(out.Write, true), []string{at, at + "/.claude.json", at + "/.claude.json.lock", at + "/.credentials.json"}; !slices.Equal(got, want) {
			t.Errorf("write %v, want %v", got, want)
		}
		if !slices.Contains(rulePaths(out.Read, true), "/home/u/.claude") || !slices.Contains(rulePaths(out.Read, false), "/home/u/.claude/.credentials.json") {
			t.Errorf("~/.claude is readable without its login: %v", out.Read)
		}
	}

	// The folder is the launch's agent's: another agent's profile in the
	// same launch keeps its own CLI's.
	out = launch("agent/claude", "/srv/claude", "agent/codex")
	if got := rulePaths(out.Write, true); !slices.Contains(got, "/home/u/.codex") || slices.Contains(got, "/srv/claude/auth.json") {
		t.Errorf("write = %v", got)
	}
}

// ~/.claude kept elsewhere through a link, and named by where it is.
func TestAgentConfigDirThroughLink(t *testing.T) {
	home := RealPath(t.TempDir())
	real := filepath.Join(home, "synced", ".claude")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	p, err := Build(Input{Name: "x", Home: home, WorkDir: filepath.Join(home, "work"), Filters: valueFilters(),
		Profiles: []string{"secrets"}, Agent: "agent/claude", AddAgent: true, AgentDir: real})
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(p.Write, real) || !containsPath(p.Write, filepath.Join(real, ".claude.json")) {
		t.Errorf("write = %v", p.Write)
	}
}

func TestAgentValueErrors(t *testing.T) {
	f := valueFilters()
	f.Profiles["mine"] = ProfileFilters{Read: "~/x\n{{agent.config_dir}}"}
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "read_filter of profile mine, line 2: unknown value") {
		t.Errorf("a value outside an agent's profile: %v", err)
	}
	f = valueFilters()
	f.Profiles["agent/codex"] = ProfileFilters{Write: "{{agent.config_file}}"}
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "known here: {{agent.config_dir}}") {
		t.Errorf("a value the agent does not have: %v", err)
	}
	for _, dir := range []string{"/srv/a*", "/srv/{a}", "/srv/a #b", "relative"} {
		_, err := valueFilters().Resolve(Launch{Agent: "agent/claude", AddAgent: true, AgentDir: dir}, testRoot, testHome)
		if err == nil || !strings.Contains(err.Error(), "config dir of agent type claude") {
			t.Errorf("%q: %v", dir, err)
		}
	}
}
