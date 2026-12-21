package runner

import (
	"testing"
	"time"

	"github.com/ateam/defaults"
	"github.com/ateam/internal/agent"
	"github.com/ateam/internal/container"
)

// --- ResolveTemplateArgs ---

func TestResolveTemplateArgsAllVars(t *testing.T) {
	vars := TemplateVars{
		ProjectName:     "myproject",
		ProjectFullPath: "/home/user/projects/myproject",
		ProjectDir:      "myproject",
		Role:            "security",
		Action:          "report",
		Batch:           "code-2026-03-31_06-09-39",
		Timestamp:       "2026-03-31_06-09-39",
		Profile:         "docker",
		ExecID:          42,
		Agent:           "claude-docker",
		Model:           "sonnet",
		ContainerType:   "docker",
		ContainerName:   "ateam-myproject-security",
	}

	tests := []struct {
		input string
		want  string
	}{
		{"{{PROJECT_NAME}}", "myproject"},
		{"{{PROJECT_FULL_PATH}}", "/home/user/projects/myproject"},
		{"{{PROJECT_DIR}}", "myproject"},
		{"{{ROLE}}", "security"},
		{"{{ACTION}}", "report"},
		{"{{BATCH}}", "code-2026-03-31_06-09-39"},
		{"{{TIMESTAMP}}", "2026-03-31_06-09-39"},
		{"{{PROFILE}}", "docker"},
		{"{{EXEC_ID}}", "42"},
		{"{{AGENT}}", "claude-docker"},
		{"{{MODEL}}", "sonnet"},
		{"{{CONTAINER_TYPE}}", "docker"},
		{"{{CONTAINER_NAME}}", "ateam-myproject-security"},
	}

	for _, tt := range tests {
		got := ResolveTemplateArgs([]string{tt.input}, vars)
		if got[0] != tt.want {
			t.Errorf("ResolveTemplateArgs(%q) = %q, want %q", tt.input, got[0], tt.want)
		}
	}
}

func TestResolveTemplateArgsMultipleVarsInOneString(t *testing.T) {
	vars := TemplateVars{
		ProjectDir: "myapp",
		Role:       "security",
		Action:     "report",
		ExecID:     7,
	}

	got := ResolveTemplateArgs([]string{"{{PROJECT_DIR}}-{{ROLE}}-{{ACTION}}-{{EXEC_ID}}"}, vars)
	if got[0] != "myapp-security-report-7" {
		t.Errorf("got %q, want %q", got[0], "myapp-security-report-7")
	}
}

func TestResolveTemplateArgsExecIDZero(t *testing.T) {
	vars := TemplateVars{ExecID: 0, Role: "security"}
	got := ResolveTemplateArgs([]string{"id={{EXEC_ID}}"}, vars)
	if got[0] != "id=" {
		t.Errorf("expected 'id=' for zero EXEC_ID, got %q", got[0])
	}
}

func TestResolveTemplateArgsNoTemplates(t *testing.T) {
	vars := TemplateVars{Role: "security"}
	args := []string{"-p", "--verbose", "--output-format", "stream-json"}
	got := ResolveTemplateArgs(args, vars)
	for i, arg := range args {
		if got[i] != arg {
			t.Errorf("arg[%d] changed: got %q, want %q", i, got[i], arg)
		}
	}
}

func TestResolveTemplateArgsUnknownVar(t *testing.T) {
	got := ResolveTemplateArgs([]string{"{{UNKNOWN_VAR}}"}, TemplateVars{})
	if got[0] != "{{UNKNOWN_VAR}}" {
		t.Errorf("unknown var should be preserved: got %q", got[0])
	}
}

func TestResolveTemplateArgsEmptySlice(t *testing.T) {
	got := ResolveTemplateArgs(nil, TemplateVars{})
	if len(got) != 0 {
		t.Errorf("expected empty slice, got %v", got)
	}
}

func TestResolveTemplateArgsEmptyVarValues(t *testing.T) {
	// All vars empty/zero — templates resolve to empty strings.
	got := ResolveTemplateArgs([]string{"{{ROLE}}-{{ACTION}}"}, TemplateVars{})
	if got[0] != "-" {
		t.Errorf("expected '-', got %q", got[0])
	}
}

func TestResolveTemplateArgsDoesNotMutateInput(t *testing.T) {
	args := []string{"{{ROLE}}", "static"}
	original := make([]string, len(args))
	copy(original, args)

	ResolveTemplateArgs(args, TemplateVars{Role: "security"})

	for i := range args {
		if args[i] != original[i] {
			t.Errorf("input arg[%d] mutated: got %q, want %q", i, args[i], original[i])
		}
	}
}

// --- ResolveTemplateString ---

func TestResolveTemplateString(t *testing.T) {
	vars := TemplateVars{ProjectDir: "myapp", Role: "security"}
	got := ResolveTemplateString("ateam-{{PROJECT_DIR}}-{{ROLE}}", vars)
	if got != "ateam-myapp-security" {
		t.Errorf("got %q, want %q", got, "ateam-myapp-security")
	}
}

func TestResolveTemplateStringNoTemplate(t *testing.T) {
	got := ResolveTemplateString("plain-string", TemplateVars{Role: "x"})
	if got != "plain-string" {
		t.Errorf("got %q, want %q", got, "plain-string")
	}
}

func TestResolveTemplateStringEmpty(t *testing.T) {
	got := ResolveTemplateString("", TemplateVars{})
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

// TestResolveTemplateStringDottedAndLegacyForms ensures the runner's
// Replacer treats `{{exec.id}}` and `{{EXEC_ID}}` (and analogous pairs)
// as equivalent. Defaults/runtime.hcl uses the dotted form as the
// canonical surface — back-compat for the ALL_CAPS aliases keeps
// hand-authored prompts and runtime.hcl files that pre-date the
// lifecycle refactor working unchanged.
func TestResolveTemplateStringDottedAndLegacyForms(t *testing.T) {
	vars := TemplateVars{
		ProjectName:   "ateam",
		ProjectDir:    "myapp",
		Role:          "security",
		Action:        "report",
		Batch:         "B1",
		ExecID:        42,
		Agent:         "claude",
		Model:         "opus",
		ContainerType: "docker-exec",
		ContainerName: "my-container",
		OutputDir:     "/tmp/runtime/42",
		OutputFile:    "/tmp/report.md",
	}
	pairs := []struct {
		dotted, legacy string
		want           string
	}{
		{"{{project.name}}", "{{PROJECT_NAME}}", "ateam"},
		{"{{project.dir}}", "{{PROJECT_DIR}}", "myapp"},
		{"{{prompt.name}}", "{{ROLE}}", "security"},
		{"{{prompt.action}}", "{{ACTION}}", "report"},
		{"{{exec.batch}}", "{{BATCH}}", "B1"},
		{"{{exec.id}}", "{{EXEC_ID}}", "42"},
		{"{{exec.agent}}", "{{AGENT}}", "claude"},
		{"{{exec.model}}", "{{MODEL}}", "opus"},
		{"{{exec.output_dir}}", "{{OUTPUT_DIR}}", "/tmp/runtime/42"},
		{"{{exec.output_file}}", "{{OUTPUT_FILE}}", "/tmp/report.md"},
		{"{{container.type}}", "{{CONTAINER_TYPE}}", "docker-exec"},
		{"{{container.name}}", "{{CONTAINER_NAME}}", "my-container"},
	}
	// {{exec.prompt_file}} is dotted-only (no ALL_CAPS legacy) — keep the
	// pair-test loop above clean and assert it standalone.
	vars.PromptFile = "/tmp/logs/42/prompt.md"
	if got := ResolveTemplateString("{{exec.prompt_file}}", vars); got != "/tmp/logs/42/prompt.md" {
		t.Errorf("exec.prompt_file: got %q want /tmp/logs/42/prompt.md", got)
	}
	for _, p := range pairs {
		t.Run(p.dotted, func(t *testing.T) {
			gotDotted := ResolveTemplateString(p.dotted, vars)
			gotLegacy := ResolveTemplateString(p.legacy, vars)
			if gotDotted != p.want || gotLegacy != p.want {
				t.Errorf("dotted=%q legacy=%q want=%q", gotDotted, gotLegacy, p.want)
			}
		})
	}
}

// The predicate of the sandbox refusals filters on the launch's tag where
// there is one, and never compares with an empty tag: `ENDSWITH ""` has no
// defined meaning in a log predicate.
func TestSandboxRefusalsPredicate(t *testing.T) {
	const entry = "log show --predicate '{{SANDBOX_REFUSALS_PREDICATE}}' # {{SANDBOX_REFUSAL_TAG}}"
	if got, want := ResolveTemplateString(entry, TemplateVars{SandboxRefusalTag: "_0123abcde_SBX"}),
		`log show --predicate 'sender == "Sandbox" AND eventMessage ENDSWITH "_0123abcde_SBX"' # _0123abcde_SBX`; got != want {
		t.Errorf("with a tag:\n got %s\nwant %s", got, want)
	}
	if got, want := ResolveTemplateString(entry, TemplateVars{}), `log show --predicate 'sender == "Sandbox"' # `; got != want {
		t.Errorf("without a tag:\n got %s\nwant %s", got, want)
	}
}

// --- ResolveTemplateMap ---

func TestResolveTemplateMap(t *testing.T) {
	vars := TemplateVars{Role: "security", ProjectDir: "myapp", ExecID: 42}
	m := map[string]string{
		"ATEAM_ROLE":    "{{ROLE}}",
		"ATEAM_SESSION": "{{PROJECT_DIR}}-{{EXEC_ID}}",
		"STATIC":        "unchanged",
	}

	got := ResolveTemplateMap(m, vars)
	if got["ATEAM_ROLE"] != "security" {
		t.Errorf("ATEAM_ROLE: got %q, want %q", got["ATEAM_ROLE"], "security")
	}
	if got["ATEAM_SESSION"] != "myapp-42" {
		t.Errorf("ATEAM_SESSION: got %q, want %q", got["ATEAM_SESSION"], "myapp-42")
	}
	if got["STATIC"] != "unchanged" {
		t.Errorf("STATIC: got %q, want %q", got["STATIC"], "unchanged")
	}
}

func TestResolveTemplateMapDoesNotMutateInput(t *testing.T) {
	m := map[string]string{"KEY": "{{ROLE}}"}
	ResolveTemplateMap(m, TemplateVars{Role: "security"})
	if m["KEY"] != "{{ROLE}}" {
		t.Errorf("original map mutated: got %q", m["KEY"])
	}
}

func TestResolveTemplateMapNil(t *testing.T) {
	got := ResolveTemplateMap(nil, TemplateVars{})
	if got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}

func TestResolveTemplateMapEmpty(t *testing.T) {
	got := ResolveTemplateMap(map[string]string{}, TemplateVars{})
	if len(got) != 0 {
		t.Errorf("expected empty map, got %v", got)
	}
}

func TestResolveTemplateMapKeysNotResolved(t *testing.T) {
	m := map[string]string{"{{ROLE}}": "value"}
	got := ResolveTemplateMap(m, TemplateVars{Role: "security"})
	if _, ok := got["{{ROLE}}"]; !ok {
		t.Error("map key should not be resolved")
	}
	if _, ok := got["security"]; ok {
		t.Error("resolved key should not appear")
	}
}

// --- ResolveAgentTemplateArgs ---

func TestResolveAgentTemplateArgsClaude(t *testing.T) {
	a := &agent.ClaudeAgent{
		Command: "claude",
		Args:    []string{"-p", "--name", "{{PROJECT_DIR}}-{{ROLE}}"},
		Env:     map[string]string{"SESSION": "{{EXEC_ID}}", "STATIC": "val"},
	}
	vars := TemplateVars{ProjectDir: "myapp", Role: "security", ExecID: 99}

	resolved := ResolveAgentTemplateArgs(a, vars)
	got := resolved.(*agent.ClaudeAgent)

	if got.Args[2] != "myapp-security" {
		t.Errorf("Args: got %q, want %q", got.Args[2], "myapp-security")
	}
	if got.Env["SESSION"] != "99" {
		t.Errorf("Env SESSION: got %q, want %q", got.Env["SESSION"], "99")
	}
	if got.Env["STATIC"] != "val" {
		t.Errorf("Env STATIC: got %q, want %q", got.Env["STATIC"], "val")
	}
}

func TestResolveAgentTemplateArgsCodex(t *testing.T) {
	a := &agent.CodexAgent{
		Command: "codex",
		Args:    []string{"--name", "{{ROLE}}-{{ACTION}}"},
		Env:     map[string]string{"ROLE": "{{ROLE}}"},
	}
	vars := TemplateVars{Role: "testing_basic", Action: "exec"}

	resolved := ResolveAgentTemplateArgs(a, vars)
	got := resolved.(*agent.CodexAgent)

	if got.Args[1] != "testing_basic-exec" {
		t.Errorf("Args: got %q, want %q", got.Args[1], "testing_basic-exec")
	}
	if got.Env["ROLE"] != "testing_basic" {
		t.Errorf("Env ROLE: got %q, want %q", got.Env["ROLE"], "testing_basic")
	}
}

func TestResolveAgentTemplateArgsCodexTmux(t *testing.T) {
	a := &agent.CodexTmuxAgent{
		Command: "codex",
		Args:    []string{"--name", "{{ROLE}}-{{ACTION}}"},
		Env:     map[string]string{"ROLE": "{{ROLE}}"},
	}
	vars := TemplateVars{Role: "testing_basic", Action: "review"}

	resolved := ResolveAgentTemplateArgs(a, vars)
	got := resolved.(*agent.CodexTmuxAgent)

	if got.Args[1] != "testing_basic-review" {
		t.Errorf("Args: got %q, want %q", got.Args[1], "testing_basic-review")
	}
	if got.Env["ROLE"] != "testing_basic" {
		t.Errorf("Env ROLE: got %q, want %q", got.Env["ROLE"], "testing_basic")
	}
}

func TestResolveAgentTemplateArgsDoesNotMutateOriginal(t *testing.T) {
	original := &agent.ClaudeAgent{
		Command: "claude",
		Args:    []string{"--name", "{{ROLE}}"},
		Env:     map[string]string{"K": "{{ROLE}}"},
	}
	vars := TemplateVars{Role: "security"}

	resolved := ResolveAgentTemplateArgs(original, vars)

	// Original unchanged
	if original.Args[1] != "{{ROLE}}" {
		t.Errorf("original Args mutated: got %q", original.Args[1])
	}
	if original.Env["K"] != "{{ROLE}}" {
		t.Errorf("original Env mutated: got %q", original.Env["K"])
	}

	// Resolved is different object
	got := resolved.(*agent.ClaudeAgent)
	if got == original {
		t.Error("resolved should be a different pointer than original")
	}
	if got.Args[1] != "security" {
		t.Errorf("resolved Args: got %q, want %q", got.Args[1], "security")
	}
}

func TestResolveAgentTemplateArgsNilEnv(t *testing.T) {
	a := &agent.ClaudeAgent{
		Command: "claude",
		Args:    []string{"--name", "{{ROLE}}"},
		// Env is nil
	}
	vars := TemplateVars{Role: "security"}

	resolved := ResolveAgentTemplateArgs(a, vars)
	got := resolved.(*agent.ClaudeAgent)

	if got.Env != nil {
		t.Errorf("expected nil Env, got %v", got.Env)
	}
	if got.Args[1] != "security" {
		t.Errorf("Args: got %q, want %q", got.Args[1], "security")
	}
}

func TestResolveAgentTemplateArgsMockAgent(t *testing.T) {
	// MockAgent doesn't implement Args — should be returned as-is.
	a := &agent.MockAgent{}
	vars := TemplateVars{Role: "security"}
	resolved := ResolveAgentTemplateArgs(a, vars)
	if resolved != a {
		t.Error("unknown agent type should be returned as-is")
	}
}

// --- resolveContainerTemplates ---

func TestResolveContainerTemplatesDocker(t *testing.T) {
	dc := &container.DockerContainer{
		ExtraArgs:    []string{"--hostname", "{{PROJECT_DIR}}-{{ROLE}}", "--label", "action={{ACTION}}"},
		ExtraVolumes: []string{"{{PROJECT_FULL_PATH}}/data:/data:ro", "/static:/static:ro"},
		Env:          map[string]string{"SESSION": "{{EXEC_ID}}", "PLAIN": "value"},
	}
	vars := TemplateVars{
		ProjectDir:      "myapp",
		ProjectFullPath: "/home/user/myapp",
		Role:            "security",
		Action:          "report",
		ExecID:          7,
	}

	resolveContainerTemplates(dc, vars)

	// ExtraArgs
	if dc.ExtraArgs[1] != "myapp-security" {
		t.Errorf("ExtraArgs[1]: got %q, want %q", dc.ExtraArgs[1], "myapp-security")
	}
	if dc.ExtraArgs[3] != "action=report" {
		t.Errorf("ExtraArgs[3]: got %q, want %q", dc.ExtraArgs[3], "action=report")
	}

	// ExtraVolumes
	if dc.ExtraVolumes[0] != "/home/user/myapp/data:/data:ro" {
		t.Errorf("ExtraVolumes[0]: got %q, want %q", dc.ExtraVolumes[0], "/home/user/myapp/data:/data:ro")
	}
	if dc.ExtraVolumes[1] != "/static:/static:ro" {
		t.Errorf("ExtraVolumes[1] should be unchanged: got %q", dc.ExtraVolumes[1])
	}

	// Env
	if dc.Env["SESSION"] != "7" {
		t.Errorf("Env SESSION: got %q, want %q", dc.Env["SESSION"], "7")
	}
	if dc.Env["PLAIN"] != "value" {
		t.Errorf("Env PLAIN: got %q, want %q", dc.Env["PLAIN"], "value")
	}
}

func TestResolveContainerTemplatesNoTemplates(t *testing.T) {
	dc := &container.DockerContainer{
		ExtraArgs:    []string{"--privileged"},
		ExtraVolumes: []string{"/data:/data:ro"},
	}
	resolveContainerTemplates(dc, TemplateVars{Role: "security"})

	if dc.ExtraArgs[0] != "--privileged" {
		t.Errorf("ExtraArgs should be unchanged: got %q", dc.ExtraArgs[0])
	}
}

func TestResolveContainerTemplatesEmptyFields(t *testing.T) {
	dc := &container.DockerContainer{}
	resolveContainerTemplates(dc, TemplateVars{Role: "security"})
	// Should not panic on empty/nil fields.
}

func TestResolveContainerTemplatesNilContainer(t *testing.T) {
	resolveContainerTemplates(nil, TemplateVars{})
}

func TestResolveContainerTemplatesDockerExecBasic(t *testing.T) {
	dc := &container.DockerExecContainer{
		ContainerName: "ateam-{{PROJECT_DIR}}-{{ROLE}}",
		ExecTemplate:  "docker exec {{CONTAINER}} {{CMD}}",
		WorkDir:       "/workspace/{{PROJECT_DIR}}",
	}
	resolveContainerTemplates(dc, TemplateVars{
		ProjectDir: "myapp",
		Role:       "security",
	})
	if dc.ContainerName != "ateam-myapp-security" {
		t.Errorf("ContainerName: got %q, want %q", dc.ContainerName, "ateam-myapp-security")
	}
	if dc.WorkDir != "/workspace/myapp" {
		t.Errorf("WorkDir: got %q, want %q", dc.WorkDir, "/workspace/myapp")
	}
}

func TestResolveContainerTemplatesDockerExecCollision(t *testing.T) {
	de := &container.DockerExecContainer{
		ContainerName: "myapp-{{ROLE}}",
		ExecTemplate:  "docker exec {{CONTAINER}} {{CMD}}",
		WorkDir:       "/workspace/{{PROJECT_DIR}}",
	}
	vars := TemplateVars{
		Role:          "security",
		ProjectDir:    "myapp",
		ContainerType: "docker-exec",
	}

	resolveContainerTemplates(de, vars)

	if de.ContainerName != "myapp-security" {
		t.Errorf("ContainerName: got %q, want %q", de.ContainerName, "myapp-security")
	}
	// ExecTemplate must NOT be resolved — {{CONTAINER}} and {{CMD}} are exec-specific
	if de.ExecTemplate != "docker exec {{CONTAINER}} {{CMD}}" {
		t.Errorf("ExecTemplate should be preserved: got %q", de.ExecTemplate)
	}
	if de.WorkDir != "/workspace/myapp" {
		t.Errorf("WorkDir: got %q, want %q", de.WorkDir, "/workspace/myapp")
	}
}

func TestResolveContainerTemplatesDockerExecNoTemplates(t *testing.T) {
	de := &container.DockerExecContainer{
		ContainerName: "static-name",
		WorkDir:       "/workspace",
	}
	resolveContainerTemplates(de, TemplateVars{Role: "security"})
	if de.ContainerName != "static-name" {
		t.Errorf("ContainerName should be unchanged: got %q", de.ContainerName)
	}
}

// --- BuildTemplateVars ---

func TestBuildTemplateVars(t *testing.T) {
	r := &AgentExecutor{
		ProjectName:   "myproject",
		SourceDir:     "/home/user/projects/myproject",
		Profile:       "docker",
		ContainerType: "docker",
	}
	opts := RunOpts{
		RoleID: "security",
		Action: "report",
		Batch:  "code-2026-01-01_00-00-00",
	}
	ts := time.Date(2026, 1, 1, 12, 30, 0, 0, time.UTC)

	vars := BuildTemplateVars(r, opts, ts, 42, "claude-docker", "sonnet")

	if vars.ProjectName != "myproject" {
		t.Errorf("ProjectName: got %q", vars.ProjectName)
	}
	if vars.ProjectFullPath != "/home/user/projects/myproject" {
		t.Errorf("ProjectFullPath: got %q", vars.ProjectFullPath)
	}
	if vars.ProjectDir != "myproject" {
		t.Errorf("ProjectDir: got %q", vars.ProjectDir)
	}
	if vars.Role != "security" {
		t.Errorf("Role: got %q", vars.Role)
	}
	if vars.Action != "report" {
		t.Errorf("Action: got %q", vars.Action)
	}
	if vars.Batch != "code-2026-01-01_00-00-00" {
		t.Errorf("Batch: got %q", vars.Batch)
	}
	if vars.Timestamp != "2026-01-01_12-30-00" {
		t.Errorf("Timestamp: got %q", vars.Timestamp)
	}
	if vars.Profile != "docker" {
		t.Errorf("Profile: got %q", vars.Profile)
	}
	if vars.ExecID != 42 {
		t.Errorf("ExecID: got %d", vars.ExecID)
	}
	if vars.Agent != "claude-docker" {
		t.Errorf("Agent: got %q", vars.Agent)
	}
	if vars.Model != "sonnet" {
		t.Errorf("Model: got %q", vars.Model)
	}
	if vars.ContainerType != "docker" {
		t.Errorf("ContainerType: got %q", vars.ContainerType)
	}
}

func TestBuildTemplateVarsEmptySourceDir(t *testing.T) {
	r := &AgentExecutor{}
	opts := RunOpts{RoleID: "security", Action: "report"}
	ts := time.Now()

	vars := BuildTemplateVars(r, opts, ts, 0, "claude", "")

	if vars.ProjectFullPath != "" {
		t.Errorf("ProjectFullPath should be empty: got %q", vars.ProjectFullPath)
	}
	if vars.ProjectDir != "" {
		t.Errorf("ProjectDir should be empty: got %q", vars.ProjectDir)
	}
}

// TestBuildTemplateVarsProjectFollowsProjectDir verifies that
// ProjectFullPath/ProjectDir describe the project root (parent of .ateam),
// not the agent's WorkDir. Regression for remote-project mode where
// r.SourceDir (= WorkDir) diverges from the project.
func TestBuildTemplateVarsProjectFollowsProjectDir(t *testing.T) {
	// Remote-project: agent's WorkDir is /tmp/elsewhere, but the project
	// lives at /Users/foo/work/myproj.
	r := &AgentExecutor{
		ProjectDir: "/Users/foo/work/myproj/.ateam",
		SourceDir:  "/tmp/elsewhere", // agent's cwd in remote mode
	}
	vars := BuildTemplateVars(r, RunOpts{}, time.Now(), 0, "claude", "")
	if vars.ProjectFullPath != "/Users/foo/work/myproj" {
		t.Errorf("ProjectFullPath = %q, want /Users/foo/work/myproj", vars.ProjectFullPath)
	}
	if vars.ProjectDir != "myproj" {
		t.Errorf("ProjectDir = %q, want myproj (project name, not WorkDir basename)", vars.ProjectDir)
	}
}

// TestSelfDocsSubstitution verifies that {{ATEAM_OWN_*}} placeholders resolve
// to the content registered in defaults.SelfDocs by package main at init().
// We seed the map directly here so the test doesn't depend on main running.
func TestSelfDocsSubstitution(t *testing.T) {
	saved := make(map[string]string, len(defaults.SelfDocs))
	for k, v := range defaults.SelfDocs {
		saved[k] = v
	}
	defer func() {
		for k := range defaults.SelfDocs {
			delete(defaults.SelfDocs, k)
		}
		for k, v := range saved {
			defaults.SelfDocs[k] = v
		}
	}()

	defaults.SelfDocs["README"] = "README-CONTENT"
	defaults.SelfDocs["COMMANDS"] = "COMMANDS-CONTENT"
	defaults.SelfDocs["CONFIG"] = "CONFIG-CONTENT"
	defaults.SelfDocs["ISOLATION"] = "ISOLATION-CONTENT"
	defaults.SelfDocs["ROLES"] = "ROLES-CONTENT"

	r := TemplateVars{}.Replacer()
	cases := map[string]string{
		"{{ATEAM_OWN_README}}":    "README-CONTENT",
		"{{ATEAM_OWN_COMMANDS}}":  "COMMANDS-CONTENT",
		"{{ATEAM_OWN_CONFIG}}":    "CONFIG-CONTENT",
		"{{ATEAM_OWN_ISOLATION}}": "ISOLATION-CONTENT",
		"{{ATEAM_OWN_ROLES}}":     "ROLES-CONTENT",
	}
	for placeholder, want := range cases {
		if got := r.Replace(placeholder); got != want {
			t.Errorf("%s resolved to %q, want %q", placeholder, got, want)
		}
	}
}

// TestAutoRolesCommandsOutputSubstitution verifies that the per-call macro
// {{ATEAM_AUTO_ROLES_COMMANDS_OUTPUT}} resolves to the value passed in via
// RunOpts.AutoRolesCommandsOutput.
func TestAutoRolesCommandsOutputSubstitution(t *testing.T) {
	vars := TemplateVars{AutoRolesCommandsOutput: "<pre-baked context body>"}
	got := vars.Replacer().Replace("Before {{ATEAM_AUTO_ROLES_COMMANDS_OUTPUT}} after.")
	want := "Before <pre-baked context body> after."
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
