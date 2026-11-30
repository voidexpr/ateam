package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/flow"
	"github.com/ateam/internal/gitutil"
	"github.com/ateam/internal/prompts"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runner"
	"github.com/spf13/cobra"
)

var (
	codeFlags             CommonExecFlags
	codeReview            string
	codePrint             bool
	codeDryRun            bool
	codeSupervisorProfile string
	codeSupervisorAgent   string
	codeForce             bool
	codeMaxBudgetBatch    string
)

// CodeOptions holds configuration for a code run. CommonExecFlags is embedded
// so the 13 shared fields (Profile, Model, Effort, etc.) are reachable via
// promoted-field access (e.g. opts.Profile). Code's --profile/--agent describe
// the sub-run, not the supervisor — the supervisor uses SupervisorProfile /
// SupervisorAgent below.
type CodeOptions struct {
	CommonExecFlags
	Review            string
	Print             bool
	DryRun            bool
	SupervisorProfile string
	SupervisorAgent   string
	Force             bool
	MaxBudgetBatch    string
}

var codeCmd = &cobra.Command{
	Use:   "code",
	Short: "Execute review tasks as code changes",
	Long: `Read the review document and execute prioritized tasks as code changes,
delegating each coding task to the appropriate role via ateam exec. The
command stops after the code phase — run ateam verify (or ateam run-all) to
inspect the resulting commits and run the test suite.

Operators who want to override the management body place a custom
code_management.prompt.md under .ateam/prompts/ (project anchor) or
.ateamorg/prompts/ (org anchor); the standard framing still composes
around it.

Example:
  ateam code
  ateam code --review @custom_review.md
  ateam code --dry-run
  ateam code && ateam verify                     # explicit verify follow-up
  ateam run-all                                  # full pipeline incl. verify`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCode(CodeOptions{
			CommonExecFlags:   codeFlags,
			Review:            codeReview,
			Print:             codePrint,
			DryRun:            codeDryRun,
			SupervisorProfile: codeSupervisorProfile,
			SupervisorAgent:   codeSupervisorAgent,
			Force:             codeForce,
			MaxBudgetBatch:    codeMaxBudgetBatch,
		})
	},
}

func init() {
	codeCmd.Flags().StringVar(&codeReview, "review", "",
		"review content (text or @filepath; defaults to .ateam/supervisor/review.md)")
	registerCommonExecFlags(codeCmd, &codeFlags, commonFlagUsage{
		Timeout:       "timeout in minutes (overrides config)",
		Model:         "model override for the supervisor and every sub-run; takes precedence over --cheaper-model",
		Effort:        "reasoning effort for the supervisor and every sub-run, passed verbatim to the agent CLI",
		MaxBudgetUSD:  "USD spend cap for the supervisor and every sub-run (claude-only)",
		CustomProfile: "profile for sub-runs (passed to ateam exec --profile)",
		CustomAgent:   "agent for sub-runs (passed to ateam exec --agent)",
	})
	codeCmd.Flags().BoolVar(&codePrint, "print", false,
		"print output to stdout after completion")
	codeCmd.Flags().BoolVar(&codeDryRun, "dry-run", false,
		"print the computed prompt without running")
	codeCmd.Flags().StringVar(&codeMaxBudgetBatch, "max-budget-usd-batch", "",
		"stop spawning new sub-runs once the code batch crosses this USD")
	codeCmd.Flags().StringVar(&codeSupervisorProfile, "supervisor-profile", "", "profile for the supervisor itself")
	codeCmd.Flags().StringVar(&codeSupervisorAgent, "supervisor-agent", "", "agent for the supervisor itself")
	codeCmd.MarkFlagsMutuallyExclusive("supervisor-profile", "supervisor-agent")
	addForceFlag(codeCmd, &codeForce)
}

func runCode(opts CodeOptions) error {
	env, err := resolveEnv()
	if err != nil {
		return err
	}
	if err := requireGitRepo(env, runner.ActionCode); err != nil {
		return err
	}

	// Refuse to start if the working tree has uncommitted tracked changes.
	// The coding phase makes commits and its recovery paths inspect git state;
	// starting dirty makes both operations unsafe. Untracked files are fine
	// (matches the supervisor's own historical rule). Skipped for --dry-run
	// since dry-run only prints the prompt without executing anything.
	// Failing here (rather than deferring to the supervisor prompt to abort)
	// gives a hard non-zero exit that `ateam run-all` sees, short-circuiting
	// the verify phase — see cmd/all.go:runAll.
	if !opts.DryRun {
		changes, err := gitutil.UncommittedTrackedChanges(env.GitRepoDir)
		if err != nil {
			return fmt.Errorf("code: git status check failed: %w", err)
		}
		if len(changes) > 0 {
			return fmt.Errorf(
				"code: working tree has %d uncommitted tracked change(s); commit or stash them first (untracked files are OK):\n  %s",
				len(changes), strings.Join(changes, "\n  "),
			)
		}
	}

	// Validate review.md exists (or operator override resolves) up-front so
	// errNoReview surfaces before flow setup. The dynamic
	// (code_mgmt_review) loads the content again at Resolve time — single
	// substitution pass per spec — but the verb owes the operator a
	// fast-fail before any prompt assembly.
	var reviewContent string
	if opts.Review == "" {
		if _, err := os.Stat(env.ReviewPath()); err != nil {
			return errNoReview(env.ReviewPath())
		}
	} else {
		reviewContent, err = prompts.ResolveValue(opts.Review)
		if err != nil {
			return err
		}
	}

	prePrompt, postPrompt, err := prompts.ResolveWrap(opts.PrePrompt, opts.PostPrompt)
	if err != nil {
		return err
	}

	batch := resolveBatch("", "code")

	// Resolve sub-run profile/agent once — used here for the DinD check and
	// folded into subRunArgs so the supervisor pastes the full --profile /
	// --agent / --project / --org / etc. fragment into each `ateam exec`.
	// An --agent given with a --profile goes on top of it on ateam exec.
	subRunProfile := opts.Profile
	if subRunProfile == "" && opts.Agent == "" {
		subRunProfile = env.Config.ResolveProfile(runner.ActionExec, "").Name
	}
	subRunArgs := buildSubRunArgs(opts, subRunProfile, env.SourceDir, homeFlag, workDirFlag)

	timeout := env.Config.Code.EffectiveTimeout(opts.Timeout)
	supervisorEnv := supervisorAgentEnv(env.Config.Exec.EffectiveTimeout(0), timeout)
	supervisorDir := env.SupervisorDir()

	startedAt := time.Now()

	supervisorProfileName := opts.SupervisorProfile
	supervisorProfileSource := ""
	if supervisorProfileName == "" && opts.SupervisorAgent == "" {
		choice := env.Config.ResolveSupervisorProfile(runner.ActionCode)
		supervisorProfileName, supervisorProfileSource = choice.Name, choice.Source
	}

	if err := checkDockerInDocker(env, supervisorProfileName, subRunProfile); err != nil {
		return err
	}

	// Build the supervisor runner even in dry-run so the preview goes through
	// the same TemplateVars + ResolveTemplateString machinery the live exec
	// would use. buildRunner doesn't execute anything; it just constructs an
	// AgentExecutor. Side benefit: dry-run now surfaces profile/agent
	// resolution errors early.
	cr, _, err := buildRunner(env, RunnerSpec{
		Profile:         supervisorProfileName,
		ProfileSource:   supervisorProfileSource,
		Agent:           opts.SupervisorAgent,
		Action:          runner.ActionCode,
		DockerAutoSetup: opts.DockerAutoSetup,
		Overrides: RunnerOverrides{
			ContainerName:     opts.ContainerName,
			CheaperModel:      opts.CheaperModel,
			Model:             opts.Model,
			Effort:            opts.Effort,
			MaxBudgetUSD:      opts.MaxBudgetUSD,
			MaxBudgetUSDBatch: opts.MaxBudgetBatch,
		},
	})
	if err != nil {
		return err
	}
	cr.SubRunArgs = subRunArgs

	bundle := NewCodeBundle(CodeBundleInput{
		Env:           env,
		ReviewContent: reviewContent,
		PrePrompt:     prePrompt,
		PostPrompt:    postPrompt,
		Batch:         batch,
		TimeoutMin:    timeout,
		Verbose:       opts.Verbose,
		Force:         opts.Force,
		Print:         opts.Print,
		StartedAt:     startedAt,
		SharedDir:     env.SharedDir(),
		SupervisorDir: supervisorDir,
		// Per-exec_id canonical dest. The runner's Replacer still
		// expands {{EXEC_ID}} inside opts.CanonicalDestDir at
		// ExecutePrepared time (that's args/path territory, not prompt
		// body), so the literal template stays here.
		CanonicalDest: filepath.Join(env.SharedDir(), "code", "{{EXEC_ID}}"),
		SubRunArgs:    subRunArgs,
		AgentEnv:      supervisorEnv,
	})

	if opts.DryRun {
		// Dry-run resolves the prompt body inline so operators see the
		// final composition before any allocation. ResolvePreview wires
		// ModePreview + BaseVars + Dynamics — exec.* keys render as the
		// AT RUNTIME sentinel, code_mgmt_review renders its sentinel.
		text, err := bundle.ResolvePreview(env, env.WorkDir)
		if err != nil {
			return err
		}
		printModelResolution(cr, env)
		fmt.Printf("\n╔══ code management ══╗\n\n")
		fmt.Println(text)
		fmt.Printf("\n╚══ code management ══╝\n")
		return nil
	}

	fmt.Printf("Code management supervisor running (%dm timeout)...\n", timeout)

	db, err := openStateDB(env)
	if err != nil {
		return err
	}
	defer db.Close()
	cr.CallDB = db

	ctx, stop := cmdContext()
	defer stop()

	rtEnv := flow.RuntimeEnv{
		Executor: cr,
		WorkDir:  env.WorkDir,
		Role:     "supervisor",
		Action:   runner.ActionCode,
		Batch:    batch,
	}
	rc := flow.RunCtx{
		Ctx:      ctx,
		DB:       db,
		Resolved: env,
		Reporter: flow.MultiReporter{
			&flow.StdoutReporter{Stream: true},
			&flow.BundleLogReporter{},
		},
	}
	return flow.Run(*bundle, rtEnv, rc).FirstError()
}

// printCodeSessionAction is a code-specific Post action that emits the
// per-session summary (execution_report.md contents, session dir, file
// list). Lives here rather than in internal/flow/actions because it
// only makes sense for `ateam code` — other bundles have flat single-
// file artifacts that PrintArtifactPath/PrintArtifactBody handle.
type printCodeSessionAction struct {
	SharedDir     string
	SupervisorDir string
	Print         bool
}

func (a printCodeSessionAction) Run(_ flow.RunCtx, _ flow.RuntimeEnv, res *flow.Result) flow.Flow {
	if res == nil || res.Summary == nil {
		return flow.Flow{State: flow.StateContinue}
	}
	printCodeSessionSummary(a.SharedDir, a.SupervisorDir, res.Summary.ExecID, a.Print, res.Summary.Output)
	return flow.Flow{State: flow.StateContinue}
}

// codeSessionDir returns shared/code/<exec_id>/ when it exists, else "".
// New runs write there; auto-migration moves any pre-Step-4
// supervisor/code/<id>/ trees ahead of this read.
func codeSessionDir(sharedDir string, execID int64) string {
	if execID <= 0 {
		return ""
	}
	candidate := filepath.Join(sharedDir, "code", strconv.FormatInt(execID, 10))
	if info, err := os.Stat(candidate); err == nil && info.IsDir() {
		return candidate
	}
	return ""
}

// checkBatchOutcomeAction is a code-specific PostExec action that refuses
// to let a supervisor run read as ok when its delegated work did not
// succeed. Two sources of evidence, both required to be clean:
//
//   - the call DB: every other exec in the batch (the coding sub-runs) must
//     have ended without is_error — a child still running here means the
//     supervisor ended its turn with work in flight, a child in error
//     (parent_terminated, timeout, …) means that work was lost;
//   - the execution report's Summary counters: Failed, Incomplete after
//     retry and Not attempted must all be zero. A report without those
//     counters only warns — the DB check above still covers hard failures.
type checkBatchOutcomeAction struct {
	Batch     string
	SharedDir string
}

func (a checkBatchOutcomeAction) Run(rc flow.RunCtx, _ flow.RuntimeEnv, res *flow.Result) flow.Flow {
	if res == nil || res.Summary == nil || rc.DB == nil {
		return flow.Flow{State: flow.StateContinue}
	}
	rows, err := rc.DB.CallsByBatch(a.Batch)
	if err != nil {
		return flow.Flow{State: flow.StateError, Reason: "batch lookup failed", Err: err}
	}
	var problems []string
	for _, r := range rows {
		switch {
		case r.ID == res.Summary.ExecID:
		case r.EndedAt == "":
			problems = append(problems, fmt.Sprintf("exec %d still running", r.ID))
		case r.IsError:
			problems = append(problems, fmt.Sprintf("exec %d failed: %s", r.ID, r.ErrorMessage))
		}
	}

	report := filepath.Join(codeSessionDir(a.SharedDir, res.Summary.ExecID), "execution_report.md")
	if data, err := os.ReadFile(report); err == nil {
		counts, found := reportFailureCounts(string(data))
		if !found {
			fmt.Fprintf(os.Stderr, "warning: %s has no Summary counters; task outcomes not verified\n", report)
		}
		problems = append(problems, counts...)
	}

	if len(problems) == 0 {
		return flow.Flow{State: flow.StateContinue}
	}
	return flow.Flow{
		State:  flow.StateError,
		Reason: "coding tasks did not all succeed",
		Err:    fmt.Errorf("code: coding tasks did not all succeed: %s", strings.Join(problems, "; ")),
	}
}

// reportFailureCounts scans the execution report's Summary section for the
// non-success counters (`- **Failed**: N` etc.) and returns one entry per
// counter above zero. found is false when none of the counters is present.
func reportFailureCounts(report string) (problems []string, found bool) {
	for _, m := range summaryCounterRe.FindAllStringSubmatch(report, -1) {
		found = true
		if n, _ := strconv.Atoi(m[2]); n > 0 {
			problems = append(problems, fmt.Sprintf("execution report: %s=%d", m[1], n))
		}
	}
	return problems, found
}

var summaryCounterRe = regexp.MustCompile(`(?m)^\s*-\s*\*\*(Failed|Incomplete after retry|Not attempted)\*\*:\s*(\d+)`)

func printCodeSessionSummary(sharedDir, supervisorDir string, execID int64, printOutput bool, output string) {
	cwd, _ := os.Getwd()
	lastMsg := relPath(cwd, filepath.Join(supervisorDir, "code_output.md"))

	sessionDir := codeSessionDir(sharedDir, execID)
	if sessionDir == "" {
		fmt.Printf("Last message: %s\n", lastMsg)
		if printOutput {
			fmt.Printf("\n%s\n", output)
		}
		return
	}

	reportFile := filepath.Join(sessionDir, "execution_report.md")
	if data, err := os.ReadFile(reportFile); err == nil {
		fmt.Printf("%s\n", data)
	}

	fmt.Printf("Last message: %s\n", lastMsg)

	fmt.Printf("Session: %s\n", relPath(cwd, sessionDir))
	taskEntries, _ := os.ReadDir(sessionDir)
	for _, e := range taskEntries {
		if e.IsDir() || e.Name() == "current_task.md" {
			continue
		}
		fmt.Printf("  %s\n", e.Name())
	}

	if printOutput {
		fmt.Printf("\n%s\n", output)
	}
}

// checkDockerInDocker returns an error if both the supervisor and sub-run profiles
// resolve to docker containers, since we don't support docker-in-docker yet.
func checkDockerInDocker(env *root.ResolvedEnv, supervisorProfile, subRunProfile string) error {
	if supervisorProfile == "" && subRunProfile == "" {
		return nil
	}
	rtCfg, err := loadRuntime(env)
	if err != nil {
		return nil // let the runner resolution surface this error later
	}
	isDocker := func(profileName string) bool {
		if profileName == "" {
			return false
		}
		// As a run resolves it: one profile or several composed.
		_, _, cc, _, err := resolveRunProfile(rtCfg, profileName, noRules)
		if err != nil {
			return false
		}
		return cc != nil && cc.Type == "docker"
	}
	if isDocker(supervisorProfile) && isDocker(subRunProfile) {
		return fmt.Errorf("docker-in-docker is not supported: both --supervisor-profile %q and --profile %q use docker containers", supervisorProfile, subRunProfile)
	}
	return nil
}

// supervisorAgentEnv returns the env that lets the code supervisor wait on
// a whole sub-run inside ONE foreground Bash call. The harness caps a Bash
// call at 10 minutes by default and a headless session kills backgrounded
// work when the turn ends, so the supervisor's cap (and its default, for
// calls made without a timeout) is set to the sub-run timeout plus slack
// for ateam's own startup and finalize. Only the supervisor gets this —
// sub-runs keep the stock limits for their own commands. A missing
// sub-run timeout falls back to the supervisor's, and nil means "leave
// the harness defaults".
func supervisorAgentEnv(subRunTimeoutMin, supervisorTimeoutMin int) map[string]string {
	minutes := subRunTimeoutMin
	if minutes <= 0 {
		minutes = supervisorTimeoutMin
	}
	if minutes <= 0 {
		return nil
	}
	ms := strconv.Itoa((minutes + supervisorBashSlackMin) * 60 * 1000)
	return map[string]string{
		"BASH_DEFAULT_TIMEOUT_MS": ms,
		"BASH_MAX_TIMEOUT_MS":     ms,
	}
}

// supervisorBashSlackMin is added on top of the sub-run timeout so the
// supervisor's Bash call outlives ateam's own startup, stall grace and
// finalize around the child agent.
const supervisorBashSlackMin = 10

// buildSubRunArgs renders the {{exec.subrun_args}} fragment supervisor prompts
// paste verbatim into each `ateam exec`. Positive list — propagate every
// `ateam code` flag that's meaningful for an exec sub-run. The classified
// exclusions (supervisor-only flags, mode controls, output controls) are
// intentionally absent; keep them off this list when adding new options:
//
//	NEVER propagate:
//	  --supervisor-profile / --supervisor-agent (definitionally supervisor-only)
//	  --management / --review                   (supervisor inputs)
//	  --timeout                                 (supervisor's own clock)
//	  --dry-run / --force / --print             (mode controls)
//	  --verbose / --no-stream / --no-summary    (supervisor I/O)
//	  --quiet / --format / --progress-fd        (supervisor I/O)
//	  --agent-args                              (supervisor-specific extras)
//	  --docker-auto-setup                       (already ran for the parent;
//	                                             sub-runs reuse those containers)
//
// An agent given with a profile goes on top of it, as on the CLI.
// Project path is shell-quoted because it can contain spaces or shell-
// significant chars; other fields are CLI tokens without spaces in practice.
func buildSubRunArgs(opts CodeOptions, subRunProfile, sourceDir, orgPath, workDir string) string {
	var parts []string
	if subRunProfile != "" {
		parts = append(parts, "--profile", subRunProfile)
	}
	if opts.Agent != "" {
		parts = append(parts, "--agent", opts.Agent)
	}
	if opts.CheaperModel {
		parts = append(parts, "--cheaper-model")
	}
	if opts.ContainerName != "" {
		parts = append(parts, "--container-name", opts.ContainerName)
	}
	if opts.Effort != "" {
		parts = append(parts, "--effort", opts.Effort)
	}
	if opts.Model != "" {
		parts = append(parts, "--model", opts.Model)
	}
	if opts.MaxBudgetUSD != "" {
		parts = append(parts, "--max-budget-usd", opts.MaxBudgetUSD)
	}
	if opts.MaxBudgetBatch != "" {
		parts = append(parts, "--max-budget-usd-batch", opts.MaxBudgetBatch)
	}
	if sourceDir != "" {
		parts = append(parts, "--project", shellQuoteSingle(sourceDir))
	}
	if orgPath != "" {
		parts = append(parts, "--home", shellQuoteSingle(orgPath))
	}
	if workDir != "" {
		parts = append(parts, "--work-dir", shellQuoteSingle(workDir))
	}
	return strings.Join(parts, " ")
}
