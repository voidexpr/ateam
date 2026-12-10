package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ateam/internal/container"
	"github.com/ateam/internal/flow"
	"github.com/ateam/internal/prompts"
	"github.com/ateam/internal/prompts/assembler"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
)

// RunnerSpec is the cmd-layer adapter from a command's flag set to the
// runner resolution chain. Each agent-running cmd (exec, parallel,
// report, etc.) bundles its per-flag values into this shape and calls
// buildRunner; the helper handles project vs scratch dispatch, the
// "default" profile fallback for scratch mode, RunnerOverrides
// application, and source-dir writability.
//
// Fields mirror what resolveRunner / resolveRunnerMinimal /
// applyRunnerOverrides consume — see RunnerOverrides for the
// model/effort/container/budget overrides.
type RunnerSpec struct {
	Profile         string
	ProfileSource   string // what chose Profile when it did not come from a flag (e.g. a config.toml role mapping); empty = inferred by resolveRunner
	Agent           string
	Action          string
	Role            string // forwarded to project-mode resolveRunner for per-role profile resolution; empty for parallel
	DockerAutoSetup bool
	Overrides       RunnerOverrides
	// Rules are the command line's file and network rules (ruleFlags),
	// composed on top of the profile of every runner built from the spec.
	Rules runtime.ProfileConfig
}

// buildRunner resolves an *AgentExecutor for the given env+spec. On
// success it returns a ready-to-use runner with overrides applied and
// the source dir marked writable, plus the blocks it was built from. On
// error returns (nil, nil, err) — the
// caller decides whether to short-circuit (parallel/report) or surface
// the error as a warning while continuing (exec --dry-run).
//
// Scratch mode (no project context) falls back to profile="default"
// when neither --profile nor --agent was set; matches the historical
// behavior of every cmd that supports scratch operation.
func buildRunner(env *root.ResolvedEnv, spec RunnerSpec) (*runner.AgentExecutor, *resolvedRun, error) {
	hasProject := env.HasProject()

	var (
		r        *runner.AgentExecutor
		resolved *resolvedRun
		err      error
	)
	if hasProject {
		r, resolved, err = resolveRunner(env, spec.Profile, spec.Agent, spec.Rules, spec.Action, spec.Role, spec.DockerAutoSetup)
	} else {
		profile := spec.Profile
		if profile == "" && spec.Agent == "" {
			profile = "default"
		}
		r, resolved, err = resolveRunnerMinimal(env, profile, spec.Agent, spec.Rules)
	}
	if err != nil {
		return nil, nil, err
	}
	if spec.ProfileSource != "" {
		r.ProfileSource = spec.ProfileSource
	}
	if err := applyRunnerOverrides(r, env, spec.Overrides, spec.Action); err != nil {
		return nil, nil, err
	}
	if err := checkModelConfig(resolved, spec.Overrides); err != nil {
		return nil, nil, err
	}
	setSourceWritable(r)
	r.ShimDir = root.EnsureCLIShim(env)
	return r, resolved, nil
}

// checkModelConfig prints the model warnings for the profile and agent
// blocks the runner was built from (unpinned model, expensive model,
// --model hidden in args) to stderr and refuses a model id that fails the
// agent's model_pattern check; --skip-model-name-check demotes that
// refusal to a warning.
func checkModelConfig(rr *resolvedRun, o RunnerOverrides) error {
	cliModel := flagModel(o.CheaperModel, o.Model)
	printWarnings(rr.rtCfg.ModelWarnings(rr.prof, rr.ac, cliModel))
	err := rr.rtCfg.ModelNameError(rr.prof, rr.ac, cliModel)
	if err != nil && skipModelNameCheck {
		printWarnings([]string{err.Error()})
		return nil
	}
	return err
}

func printWarnings(ws []string) {
	for _, w := range ws {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", w)
	}
}

// resolveProfileAgent maps a runner's Profile ("<profile>" or "a:<agent>")
// back to its profile and agent blocks. A profile name that is really an
// agent shorthand (see newRunner) resolves to that agent with no profile.
func resolveProfileAgent(rtCfg *runtime.Config, profile string) (*runtime.ProfileConfig, *runtime.AgentConfig) {
	name, shorthand := strings.CutPrefix(profile, agentLabelPrefix)
	if !shorthand {
		if prof, ac, cc, _, err := resolveRunProfile(rtCfg, name, noRules); err == nil {
			run := rtCfg.AgentForRun(prof, ac, runInsideContainer(cc), runMode())
			return prof, &run
		}
	}
	if ac, ok := rtCfg.Agents[name]; ok {
		run := rtCfg.AgentForRun(nil, &ac, runInsideContainer(nil), runMode())
		return nil, &run
	}
	return nil, nil
}

// runInsideContainer reports whether a run with container cc (nil for
// none) executes its agent inside a container: ateam itself runs in one,
// or the profile launches one. This picks the agent's inside_container or
// outside_container block. buildContainer asks the same question, so
// "inside" is never true for a container that is not launched.
func runInsideContainer(cc *runtime.ContainerConfig) bool {
	return container.IsInContainer() || cc.Launches()
}

// runMode is the mode of an agent run: attended when ateam runs inside an
// attended launch (ateam exec typed in a chat), else unattended.
func runMode() string {
	if os.Getenv(runtime.ModeEnv) == runtime.ModeAttended {
		return runtime.ModeAttended
	}
	return runtime.ModeUnattended
}

// buildArgPrompt picks the Prompt implementation for an
// `ateam exec`-style CLI argument. --pre-prompt / --post-prompt are
// stamped onto the resulting Prompt's PrePrompt/PostPrompt fields and
// reach the agent as RAW text on every impl (spec implementer note 2).
// Single dispatch rule (spec lines 471-478):
//
//   - --raw set                                → RawTextPrompt
//   - `@PATH` where PATH is a filesystem-shape
//     .prompt.md reference                     → PromptFile with an
//     explicit TempAnchor rooted at PATH's parent dir; sibling
//     `<basename>.pre.*.md` and dir-level `_pre.*.md` fragments
//     compose around the body
//   - otherwise (literal text, `@PATH` not ending in `.prompt.md`,
//     `@-` stdin)                              → PromptText
//
// The PromptFile branch does NOT pre-read the file — PromptFile reads
// it through the assembler at Resolve time. The other branches
// pre-read via prompts.ResolveValue so the body is known up front.
func buildArgPrompt(env *root.ResolvedEnv, arg, prePrompt, postPrompt string, raw bool) (prompts.Prompt, error) {
	if !raw && strings.HasPrefix(arg, "@") && !strings.HasPrefix(arg, "@-") {
		cleanPath := strings.TrimPrefix(arg, "@")
		if assembler.IsFilesystemPath(cleanPath) {
			parentDir := filepath.Dir(cleanPath)
			if parentDir == "" {
				parentDir = "."
			}
			pf := prompts.PromptFile{
				Path:       cleanPath,
				PrePrompt:  prePrompt,
				PostPrompt: postPrompt,
			}
			if env != nil {
				pf.Assembler = assembler.NewTempAnchor(parentDir, env.Assembler())
			}
			return pf, nil
		}
	}
	body, err := prompts.ResolveValue(arg)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve prompt: %w", err)
	}
	if raw {
		return prompts.RawTextPrompt{Text: body, PrePrompt: prePrompt, PostPrompt: postPrompt}, nil
	}
	return prompts.PromptText{Text: body, PrePrompt: prePrompt, PostPrompt: postPrompt}, nil
}

// staticBundle constructs a PromptBundle around an already-composed
// prompt body. The caller picks the Prompt implementation:
//
//   - prompts.PromptText{Text: …}: variable substitution and dynamics
//     run against rt.Vars()/rt.Dynamics(). Spec step 10 makes this the
//     default for `ateam exec` — operators piping pre-assembled prompts
//     can still reference {{exec.output_dir}} / {{prompt.name}} etc.
//   - prompts.RawTextPrompt{Text: …}: bytes-through, no engine. Used by
//     `ateam exec --raw` and by sub-step bundles that already finished
//     their own expansion.
//
// env seeds BaseVars/Dynamics so non-exec namespaces ({{prompt.name}},
// {{project.name}}, {{git.branch}}, {{env.X}}, {{dynamic.project_info}})
// resolve for non-raw bodies — same substitution surface factory bundles
// expose. RawTextPrompt bypasses expansion regardless.
//
// Runner-level substitution (args / container fields / canonical-dest
// path) still applies — that lives inside ExecutePrepared and runs
// against runner.TemplateVars, not against ctx.Vars().
func staticBundle(name, role, action string, prompt prompts.Prompt, opts runner.RunOpts, env *root.ResolvedEnv) flow.PromptBundle {
	b := flow.PromptBundle{
		Name:   name,
		Role:   role,
		Action: action,
		Prompt: prompt,
		RunOpts: func(flow.RuntimeEnv) runner.RunOpts {
			return opts
		},
	}
	if env != nil {
		b.BaseVars = env.BuildAssemblerVars(name, role, action)
		b.Dynamics = prompts.PromptDynamic{
			"project_info": prompts.ProjectInfoDynamic(env, role, action),
		}
	}
	return b
}
