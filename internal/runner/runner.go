// Package runner orchestrates agent execution, managing scheduling, output collection, and result persistence.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/agent"
	"github.com/ateam/internal/calldb"
	"github.com/ateam/internal/container"
	"github.com/ateam/internal/display"
	"github.com/ateam/internal/fsclone"
	"github.com/ateam/internal/gitutil"
	"github.com/ateam/internal/runtime"
)

const (
	ActionReport   = "report"
	ActionExec     = "exec"
	ActionParallel = "parallel"
	ActionCode     = "code"
	ActionReview   = "review"
	ActionVerify   = "verify"
	ActionDebug    = "debug"
)

// SandboxConfig groups all sandbox-related settings for agent execution.
type SandboxConfig struct {
	Settings         string   // inline JSON settings template (from runtime.hcl)
	AgentSettings    string   // the agent's plain settings JSON; Settings and its paths are merged over it
	RWPaths          []string // from agent config rw_paths
	ROPaths          []string // from agent config ro_paths
	Denied           []string // from agent config denied_paths
	ExtraWrite       []string // from config.toml [sandbox-extra]
	ExtraRead        []string // from config.toml [sandbox-extra]
	ExtraDomains     []string // from config.toml [sandbox-extra]
	ExtraExcludedCmd []string // from config.toml [sandbox-extra]
	ExtraWriteDirs   []string // additional dirs granted sandbox write access
}

// ContainerNameSource values for AgentExecutor.ContainerNameSource.
const (
	ContainerNameSourceConfig = "config"
	ContainerNameSourceCLI    = "cli"
	ContainerNameSourceSecret = "secret"
	ContainerNameSourceEnv    = "env"
)

// AgentExecutor orchestrates agent execution with logging, file I/O, and progress reporting.
//
// Concurrency contract (see CONCURRENCY.md):
//
//   - All AgentExecutor fields are WRITTEN only during construction in the main
//     goroutine (cmd/runner_setup.go:newRunner and friends, plus applyContainerName
//     and the cmd-layer overrides). After a AgentExecutor is handed to RunPool —
//     including PoolExec.AgentExecutor overrides — its fields become READ-ONLY.
//   - Agent and Container fields look mutable but are cloned per agent exec at the
//     top of Run via CloneWithResolvedTemplates / Clone. The shared originals
//     are never mutated inside Run.
//   - CallDB is a *sql.DB — safe for concurrent use by stdlib guarantee,
//     further serialized to one writer via SetMaxOpenConns(1).
//   - Sandbox, ExtraArgs: slice backing memory is read-only once
//     construction finishes; Run copies r.ExtraArgs into a local before
//     appending.
type AgentExecutor struct {
	Agent         agent.Agent
	Container     container.Container // nil means run on host
	ProjectDir    string              // .ateam/ dir
	HomeDir       string              // the user's .ateam/ dir; scratch-mode state lives under its state/
	SourceDir     string              // project root (parent of .ateam/)
	ProjectName   string              // from config.toml
	ExtraArgs     []string            // extra args passed to the agent
	Sandbox       SandboxConfig       // sandbox filesystem/network restrictions
	ConfigDir     string              // CLAUDE_CONFIG_DIR; relative resolves from ProjectDir
	CallDB        *calldb.CallDB      // required: every Run inserts an exec row
	Profile       string              // profile name for DB
	ProfileSource string              // what chose Profile: a config.toml setting, --profile, --agent, or the built-in default
	ProfileDef    string              // verbatim profile definition (HCL) for cmd.md
	AgentDef      string              // verbatim agent definition (HCL) for cmd.md
	// Effort / MaxBudgetUSD / MaxBudgetUSDBatch mirror the CLI-flag values the
	// runner was built with. Stored here so BuildTemplateVars can surface them
	// as {{EFFORT}} / {{MAX_BUDGET_USD}} / {{MAX_BUDGET_USD_BATCH}} placeholders
	// (used by supervisor prompts to propagate the same caps into sub-execs).
	Effort            string
	ModelOverride     string // the --model / --cheaper-model value applied to the agent, for audits
	MaxBudgetUSD      string
	MaxBudgetUSDBatch string
	// SubRunArgs is an opaque, pre-rendered CLI args fragment surfaced as
	// {{SUBRUN_ARGS}} in prompt bodies. The runner doesn't interpret it —
	// callers (today only `ateam code`) decide what goes in.
	SubRunArgs          string
	ContainerType       string // "none" or "docker" for DB
	ContainerName       string // docker container name for liveness checks
	ContainerNameSource string // where ContainerName came from (ContainerNameSource* constants)
	SandboxRefusalTag   string // what ends the log message of a refusal of this runner's sandboxes, for {{SANDBOX_REFUSAL_TAG}}
	ProjectID           string // project ID for DB

	// StallWarnAfter is the idle duration after which Run logs a stall
	// warning and emits a PhaseStall progress event. Re-armed after each
	// warning. 0 = 5m default. Negative = disable the watchdog.
	StallWarnAfter time.Duration

	// ShimDir is the directory containing an `ateam` symlink resolving
	// to the running ateam binary. When non-empty and Container is nil,
	// buildRequest prepends ShimDir to the agent subprocess PATH so child
	// `ateam` invocations from prompts find the same binary the parent
	// is using. Container modes already mount the binary explicitly via
	// container.DockerContainer.HostCLIPath and don't need the shim.
	// Set once during construction (root.EnsureCLIShim); never mutated.
	ShimDir string
}

// defaultStallWarn is the idle threshold before Run logs a stall warning.
// Five minutes accommodates slow API calls, container startup, and long
// extended-thinking passes between events without producing false alarms.
const defaultStallWarn = 5 * time.Minute

// RunOpts holds per-invocation settings.
//
// All paths are derived from the exec_id returned by InsertCall — callers do
// not pre-compute log or history paths. The runner owns:
//   - logs/<exec_id>/        forensic artefacts (stream, stderr, settings, prompt, cmd.md)
//   - runtime/<exec_id>/     agent-writable output area; primary file driven by OutputKind
//   - <CanonicalDestDir>/    where runtime files are cloned on success (every file copied; used by code's per-session dir)
//   - <CanonicalDestFile>    single-file mode: only the primary runtime file is promoted to this exact path; sidecars stay in runtime/<exec_id>/
type RunOpts struct {
	RoleID            string
	Action            string // "report", "exec", "code", "review", ...
	OutputKind        string // OutputKindReport / Review / Verify / ExecutionReport / SetupOverview / "" (no primary output)
	PromptName        string // basename of the assembled prompt — e.g. "security" for `report/security`. Only consulted for OutputKindReport, where it drives the primary output filename (security.md); kinds with fixed names (review/verify/...) ignore it.
	CanonicalDestDir  string // copy-all mode: every runtime file is cloned into this dir on success. Mutually exclusive with CanonicalDestFile.
	CanonicalDestFile string // single-file mode: only the primary runtime file is cloned to this exact path. Mutually exclusive with CanonicalDestDir.
	WorkDir           string // cwd for the subprocess
	TimeoutMin        int
	Verbose           bool      // print agent and docker commands to stderr
	Batch             string    // groups related agent_execs (e.g. all execs in one ateam code run)
	StartedAt         time.Time // optional override; if zero, Run() uses time.Now()

	// AutoRolesCommandsOutput is the pre-baked context bundle injected into
	// `{{ATEAM_AUTO_ROLES_COMMANDS_OUTPUT}}` for the --auto-roles planner agent.
	// Only set by cmd/auto_roles.go; empty for every other action.
	AutoRolesCommandsOutput string

	// SubRunArgs is the pre-rendered CLI args fragment surfaced as
	// `{{exec.subrun_args}}` to supervisor prompts (today only `ateam code`).
	// Carried on RunOpts so flow.newBundleRuntime can wire it onto the
	// per-run Runtime ahead of Prompt.Resolve; the runner does not
	// substitute the prompt body.
	SubRunArgs string

	// DebugContext is the pre-built debug bundle injected into
	// `{{exec.debug_context}}` for the inspect --auto-debug agent.
	// Only set by cmd/inspect.go; empty for every other action.
	DebugContext string

	// QuietExecID suppresses the `exec_id=N` stderr line that Prepare otherwise
	// emits for orchestrators driving `ateam exec`. Table-rendering commands
	// (report/code/review/verify/parallel) show the id in the rendered table,
	// so the stderr line is pure noise — and worse, gets routed through the
	// renderer's above-live-region writer where it lands mid-table.
	QuietExecID bool

	// AgentEnv is extra process env for this run's agent, layered over the
	// agent config's env block. Used by supervisors to raise the harness's
	// Bash timeout above their sub-runs' timeout (see cmd/code.go) without
	// giving every agent the same cap.
	AgentEnv map[string]string

	// RequireOutputFile makes the primary output file mandatory: if the agent
	// ends cleanly without having written runtime/<exec_id>/<primary>, the run
	// is classified as an error (missing_artifact) instead of falling back to
	// the last streamed text. Set for actions where the on-disk artifact is
	// the contract (verify) — a stray final message like "waiting on the
	// monitor" must not be promoted as the report.
	RequireOutputFile bool
}

// RunProgress is a lightweight status sent on a channel during execution.
type RunProgress struct {
	ExecID         int64
	RoleID         string
	Phase          string
	Subtype        string // populated for PhaseInit: "init", "compact_boundary", ...
	ToolName       string
	ToolInput      string
	Content        string
	ToolCount      int
	TurnCount      int
	EventCount     int
	Elapsed        time.Duration
	StartedAt      time.Time
	AgentFilePath  string
	StderrFilePath string
	ContextTokens  int
	ContextWindow  int

	// Populated for PhaseInit when the agent reports them.
	Model     string
	SessionID string

	// Cumulative usage so far (populated as assistant events arrive; zero
	// until the first one). EstimatedCost is computed via the agent's
	// pricing table and is 0 when no table is configured.
	CumulativeInputTokens  int
	CumulativeOutputTokens int
	EstimatedCost          float64
}

// RunSummary is the final result returned by Run.
type RunSummary struct {
	ExecID    int64
	RoleID    string
	StartedAt time.Time
	EndedAt   time.Time
	Duration  time.Duration
	ExitCode  int
	Err       error

	Output           string
	Cost             float64
	DurationMS       int64
	Turns            int
	IsError          bool
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	ToolCounts       map[string]int

	PeakContextTokens int
	ContextWindow     int

	AgentFilePath  string
	StderrFilePath string

	// ErrorSource / ErrorCause classify why the run failed.
	// Set only when the run ends in error. See internal/agent.ErrorSource*.
	ErrorSource string
	ErrorCause  string
}

// StateDir returns the directory that anchors logs/<id>/, runtime/<id>/, and
// the relative stream/output paths recorded in agent_execs. Mirrors
// root.ResolvedEnv.StateDir so callers driving the runner from a scratch
// context (no .ateam/) land logs in <HomeDir>/state/ instead.
func (r *AgentExecutor) StateDir() string {
	if r.ProjectDir != "" {
		return r.ProjectDir
	}
	if r.HomeDir == "" {
		return ""
	}
	return filepath.Join(r.HomeDir, runtime.StateSubdir)
}

// PreparedRun is the handle returned by Prepare(). It carries the
// allocated exec_id and the per-run paths the runner derives from it.
// Pass it to ExecutePrepared() to actually run the agent.
//
// The split exists so the flow framework can fire AgentExecStart with a
// known exec_id BEFORE the agent process is launched — letting per-run
// observers (e.g. BundleLogReporter) open <LogsDir>/bundle.jsonl up
// front instead of buffering events in memory.
//
// Prepare does NOT create LogsDir / RuntimeDir; ExecutePrepared does so
// idempotently. Observers that need to write into LogsDir before
// ExecutePrepared starts must MkdirAll(LogsDir) themselves.
type PreparedRun struct {
	ExecID       int64
	StateDir     string
	LogsDir      string
	RuntimeDir   string
	AgentFile    string
	StderrFile   string
	SettingsFile string
	CmdFile      string
	PromptFile   string
	StartedAt    time.Time
	AgentName    string
	Model        string
	Cwd          string
	PromptBytes  int
	Opts         RunOpts
}

// Prepare allocates an exec_id and derives the per-run paths. Returns a
// handle that must be passed to ExecutePrepared. On error, no DB row was
// inserted and no filesystem state was touched.
//
// Side effects: InsertCall in the call DB (the row's prompt_file path is set
// once the per-exec logs dir is known), plus UpdateStreamFile to persist the
// canonical stream path. Nothing else.
//
// The prompt is intentionally absent from this surface — prompt resolution
// happens in flow between Prepare and ExecutePrepared, so Prepare can
// allocate the exec_id before the prompt's runtime-dependent values (e.g.
// {{exec.id}}) are known.
func (r *AgentExecutor) Prepare(opts RunOpts) (*PreparedRun, error) {
	startedAt := opts.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}

	if r.CallDB == nil || r.StateDir() == "" {
		return nil, fmt.Errorf("ateam state directory required: no project .ateam/ and no user ateam directory found")
	}

	agentName := r.Agent.Name()
	model := agent.NormalizeModel(extractModel(r.Agent))
	cwd := effectiveWorkDir(opts)
	callID, err := r.CallDB.InsertCall(&calldb.Call{
		ProjectID: r.ProjectID,
		Profile:   r.Profile,
		Agent:     agentName,
		Container: r.ContainerType,
		Action:    opts.Action,
		Role:      opts.RoleID,
		Batch:     opts.Batch,
		Model:     model,
		StartedAt: startedAt,
		// note: resolve from work-dir, not GitRepoDir or AteamDir. The recorded
		// HEAD must reflect the code the agent actually operated on; centralizing
		// this via GitRepoDir would record a misleading hash for worktree runs or
		// external-repo --work-dir invocations.
		GitStartHash:   gitutil.HeadHash(cwd),
		GitStartBranch: gitutil.CurrentBranch(cwd),
		WorkDir:        cwd,
	})
	if err != nil {
		return nil, fmt.Errorf("call tracking insert failed: %w", err)
	}

	// Print exec_id on stderr in a structured form so orchestrators
	// driving `ateam exec` (or any agent-running cmd) can correlate the
	// subprocess with the row, without parsing log output or the JSON
	// progress stream. Suppressed when QuietExecID is set — table-mode
	// commands already surface the id in the rendered row.
	if !opts.QuietExecID {
		fmt.Fprintf(os.Stderr, "exec_id=%d\n", callID)
	}

	stateDir := r.StateDir()
	logsDir := logsDirFor(stateDir, callID)
	agentFile := filepath.Join(logsDir, AgentFileName)
	promptFile := filepath.Join(logsDir, PromptFileName)

	if relStream, relErr := filepath.Rel(stateDir, agentFile); relErr == nil {
		_ = r.CallDB.UpdateStreamFile(callID, relStream)
	}
	if relPrompt, relErr := filepath.Rel(stateDir, promptFile); relErr == nil {
		_ = r.CallDB.UpdatePromptFile(callID, relPrompt)
	}

	return &PreparedRun{
		ExecID:       callID,
		StateDir:     stateDir,
		LogsDir:      logsDir,
		RuntimeDir:   runtimeDirFor(stateDir, callID),
		AgentFile:    agentFile,
		StderrFile:   filepath.Join(logsDir, StderrFileName),
		SettingsFile: filepath.Join(logsDir, SettingsFileName),
		CmdFile:      filepath.Join(logsDir, CmdFileName),
		PromptFile:   promptFile,
		StartedAt:    startedAt,
		AgentName:    agentName,
		Model:        model,
		Cwd:          cwd,
		Opts:         opts,
	}, nil
}

// Execute is the legacy single-call entry point that chains Prepare and
// ExecutePrepared. Non-flow callers (auto_roles, inspect, runner.RunPool)
// use this form; flow.PromptBundle uses the split form to fire
// AgentExecStart with the known exec_id before the agent launches.
//
// onProgress, if non-nil, is invoked synchronously for each RunProgress
// event. It may fire from multiple internal goroutines; implementations
// own their own thread-safety. Pass nil to disable progress reporting.
// For chan-based consumers, wrap a chan with ProgressChan.
func (r *AgentExecutor) Execute(ctx context.Context, prompt string, opts RunOpts, onProgress func(RunProgress)) RunSummary {
	prepared, err := r.Prepare(opts)
	if err != nil {
		startedAt := opts.StartedAt
		if startedAt.IsZero() {
			startedAt = time.Now()
		}
		return failedSummary(opts.RoleID, startedAt, err, 0, "", "")
	}
	// PromptBytes used to land in Prepare; with the prompt no longer
	// reaching Prepare, set it here so per-run observers reading the value
	// off prepared (bundle_events emits prompt_bytes) keep getting it.
	prepared.PromptBytes = len(prompt)
	return r.ExecutePrepared(ctx, prepared, prompt, onProgress)
}

// failedSummary builds the canonical internal-failure RunSummary shared
// by Execute's Prepare error path and ExecutePrepared's failEarly path.
// execID, agentFile, stderrFile are zero/empty when failure happened
// before a row was allocated (Execute shim) or before logs were created.
func failedSummary(roleID string, startedAt time.Time, err error, execID int64, agentFile, stderrFile string) RunSummary {
	return RunSummary{
		ExecID:         execID,
		RoleID:         roleID,
		StartedAt:      startedAt,
		EndedAt:        time.Now(),
		Duration:       time.Since(startedAt),
		ExitCode:       -1,
		IsError:        true,
		Err:            err,
		ErrorSource:    agent.ErrorSourceAteamInternal,
		ErrorCause:     err.Error(),
		AgentFilePath:  agentFile,
		StderrFilePath: stderrFile,
	}
}

// ExecutePrepared runs the agent with a previously-prepared handle. The
// handle must come from r.Prepare(); passing one from a different
// AgentExecutor or one already used produces undefined behavior.
//
// Same onProgress semantics as Execute. Updates the call DB's prompt
// hash from the resolved prompt before launching the agent.
func (r *AgentExecutor) ExecutePrepared(ctx context.Context, prepared *PreparedRun, prompt string, onProgress func(RunProgress)) RunSummary {
	startedAt := prepared.StartedAt
	callID := prepared.ExecID
	logsDir := prepared.LogsDir
	runtimeDir := prepared.RuntimeDir
	agentFile := prepared.AgentFile
	stderrFile := prepared.StderrFile
	settingsFile := prepared.SettingsFile
	cmdFile := prepared.CmdFile
	promptFile := prepared.PromptFile
	agentName := prepared.AgentName
	model := prepared.Model
	cwd := prepared.Cwd
	opts := prepared.Opts

	failEarly := func(err error) RunSummary {
		s := failedSummary(opts.RoleID, startedAt, err, callID, agentFile, stderrFile)
		appendStderrSummary(stderrFile, s)
		return s
	}

	if opts.TimeoutMin > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(opts.TimeoutMin)*time.Minute)
		defer cancel()
	}

	// Build extra args (settings for claude agents, model overrides, etc.).
	// The agent's own args already reflect the run's context: its
	// inside_container / outside_container block was applied when the
	// runner was built.
	extraArgs := make([]string, len(r.ExtraArgs))
	copy(extraArgs, r.ExtraArgs)

	// Safety warning: --dangerously-skip-permissions outside a container.
	if !container.IsInContainer() && r.Container == nil {
		_, agentArgs := r.Agent.DebugCommandArgs(extraArgs)
		for _, a := range agentArgs {
			if a == "--dangerously-skip-permissions" {
				fmt.Fprintf(os.Stderr, "Warning: --dangerously-skip-permissions used outside a Docker container. This skips all safety checks.\n")
				break
			}
		}
	}

	// Create the per-exec_id dirs.
	if err := os.MkdirAll(logsDir, 0700); err != nil {
		return failEarly(fmt.Errorf("cannot create logs directory: %w", err))
	}
	if opts.OutputKind != "" {
		if err := os.MkdirAll(runtimeDir, 0700); err != nil {
			return failEarly(fmt.Errorf("cannot create runtime directory: %w", err))
		}
	}

	// Write sandbox settings if configured for this context (the built-in
	// agents clear the sandbox in their inside_container block).
	skipSandbox := r.Sandbox.Settings == ""

	// One central warning for all three agent types: if ateam itself
	// appears to be inside an outer sandbox (fence / firejail /
	// Seatbelt / bwrap) and we're about to apply isolation that
	// usually fails to nest — either the agent's own inner sandbox or
	// a container — point the user at sandbox_detection so they don't
	// chase a confusing nested-isolation failure. Inner sandbox takes
	// precedence as the action label when both apply.
	switch {
	case r.Sandbox.Settings != "" && !skipSandbox:
		container.WarnIfInSandbox("apply the agent's inner sandbox")
	case r.Container != nil && r.Container.Type() != "none":
		container.WarnIfInSandbox("run the agent inside a container")
	}

	var settingsJSON []byte
	if r.Sandbox.Settings != "" || r.Sandbox.AgentSettings != "" {
		var serr error
		settingsJSON, serr = r.writeSettings(settingsFile, opts, r.SandboxOffArgs(extraArgs) != nil)
		if serr != nil {
			return failEarly(fmt.Errorf("cannot create settings file: %w", serr))
		}
		extraArgs = append(extraArgs, "--settings", settingsFile)
	} else {
		extraArgs = append(extraArgs, r.SandboxOffArgs(extraArgs)...)
	}

	// Clone the container so per-run template resolution and name refresh
	// never mutate shared state across parallel pool workers.
	var runContainer container.Container
	if r.Container != nil {
		runContainer = r.Container.Clone()
	}
	containerName := r.ContainerName

	// SPEC INVARIANT (plans/feature_prompt_cmd_bundle_aware.md Next-round
	// step 3): the runner does NOT substitute the prompt body. exec.*
	// substitution lives in flow.Runtime.Vars() and runs during
	// Prompt.Resolve before the prompt reaches us. The Replacer below
	// still handles agent args, extra args, container fields, and the
	// canonical-dest paths — those don't pass through Prompt.Resolve.
	tmplVars := BuildTemplateVars(r, opts, startedAt, callID, agentName, model)
	extraArgs = resolveArgs(extraArgs, tmplVars.Replacer())
	runAgent := ResolveAgentTemplateArgs(r.Agent, tmplVars)
	resolveContainerTemplates(runContainer, tmplVars)
	// Resolve {{EXEC_ID}} (and friends) inside the canonical-dest paths so
	// callers can build per-exec_id paths without knowing the id ahead of time.
	opts.CanonicalDestDir = ResolveTemplateString(opts.CanonicalDestDir, tmplVars)
	opts.CanonicalDestFile = ResolveTemplateString(opts.CanonicalDestFile, tmplVars)

	// Build agent request (no longer archives prompt — that's our job below).
	req, err := r.buildRequest(prompt, tmplVars, cwd, agentFile, stderrFile, extraArgs, callID, opts.AgentEnv)
	if err != nil {
		return failEarly(err)
	}

	// Archive the rendered prompt next to the rest of the forensics.
	if err := os.WriteFile(promptFile, []byte(prompt), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to write prompt file %s: %v\n", promptFile, err)
	}

	// Prepare container and translate request paths.
	if name, err := setupContainer(ctx, runContainer, &req, cwd); err != nil {
		return failEarly(err)
	} else if name != "" {
		containerName = name
	}

	command, agentArgs := runAgent.DebugCommandArgs(extraArgs)
	cliStr := command + " " + strings.Join(agentArgs, " ")

	if opts.Verbose {
		fmt.Fprintf(os.Stderr, "[verbose] agent: %s\n", cliStr)
		if runContainer != nil && runContainer.Type() != "none" {
			fmt.Fprintf(os.Stderr, "[verbose] container: %s\n",
				runContainer.DebugCommand(container.RunOpts{Command: command, Args: agentArgs}))
		}
	}

	// Pre-run cmd.md (Run details left as "(pending)" — re-rendered at finalize).
	cmdInfo := cmdFileInfo{
		StartedAt:     startedAt,
		ExecID:        callID,
		Profile:       r.Profile,
		ProfileSource: r.ProfileSource,
		ProfileDef:    r.ProfileDef,
		Agent:         agentName,
		AgentDef:      r.AgentDef,
		Model:         model,
		ContainerType: r.ContainerType,
		ContainerName: containerName,
		Action:        opts.Action,
		Role:          opts.RoleID,
		Batch:         opts.Batch,
		Cwd:           cwd,
		CLI:           cliStr,
		SpecifiedEnv:  mergedAgentEnv(runAgent, req.Env),
		SettingsJSON:  settingsJSON,
	}
	writeCmdFile(cmdFile, cmdInfo)

	// Run the agent and consume events
	events := runAgent.Run(ctx, req)

	var (
		toolCounts        = make(map[string]int)
		eventCount        int
		totalTools        int
		observedTurns     int
		lastOutput        string
		resultEv          *agent.StreamEvent
		peakContextTokens int
		contextWindow     int
		cumInputTokens    int
		cumOutputTokens   int
		estimatedCost     float64
	)

	emitProgress := func(phase, toolName, toolInput, content string, toolCount, evCount int) {
		safeEmit(onProgress, RunProgress{
			ExecID:                 callID,
			RoleID:                 opts.RoleID,
			Phase:                  phase,
			ToolName:               toolName,
			ToolInput:              toolInput,
			Content:                content,
			ToolCount:              toolCount,
			TurnCount:              observedTurns,
			EventCount:             evCount,
			StartedAt:              startedAt,
			Elapsed:                time.Since(startedAt),
			AgentFilePath:          agentFile,
			StderrFilePath:         stderrFile,
			ContextTokens:          peakContextTokens,
			ContextWindow:          contextWindow,
			CumulativeInputTokens:  cumInputTokens,
			CumulativeOutputTokens: cumOutputTokens,
			EstimatedCost:          estimatedCost,
		})
	}

	stallWarn := r.StallWarnAfter
	if stallWarn == 0 {
		stallWarn = defaultStallWarn
	}
	var stallC <-chan time.Time
	var stallTimer *time.Timer
	if stallWarn > 0 {
		stallTimer = time.NewTimer(stallWarn)
		defer stallTimer.Stop()
		stallC = stallTimer.C
	}
	lastEventAt := time.Now()

	processEvent := func(ev agent.StreamEvent) {
		eventCount++
		lastEventAt = time.Now()

		if ev.IsModelResponse {
			observedTurns++
		}

		if ev.ContextTokens > peakContextTokens {
			peakContextTokens = ev.ContextTokens
		}
		// Non-terminal events (assistant, tool_use) carry running totals
		// from the agent. Terminal events (result, error) carry final
		// totals — still monotonically ≥ the last running snapshot.
		if ev.InputTokens > cumInputTokens {
			cumInputTokens = ev.InputTokens
		}
		if ev.OutputTokens > cumOutputTokens {
			cumOutputTokens = ev.OutputTokens
		}
		if ev.Cost > estimatedCost {
			estimatedCost = ev.Cost
		}

		switch ev.Type {
		case "system":
			if ev.PID > 0 && r.CallDB != nil && callID > 0 {
				if err := r.CallDB.SetPID(callID, ev.PID, containerName); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: call tracking SetPID failed: %v\n", err)
				}
			}
			// "process_start" carries only the PID and would otherwise emit
			// a content-less init line; the real init event follows from the
			// agent's own stream.
			if ev.Subtype != "process_start" {
				safeEmit(onProgress, RunProgress{
					ExecID:                 callID,
					RoleID:                 opts.RoleID,
					Phase:                  PhaseInit,
					Subtype:                ev.Subtype,
					Model:                  ev.Model,
					SessionID:              ev.SessionID,
					TurnCount:              observedTurns,
					EventCount:             eventCount,
					StartedAt:              startedAt,
					Elapsed:                time.Since(startedAt),
					AgentFilePath:          agentFile,
					StderrFilePath:         stderrFile,
					ContextTokens:          peakContextTokens,
					ContextWindow:          contextWindow,
					CumulativeInputTokens:  cumInputTokens,
					CumulativeOutputTokens: cumOutputTokens,
					EstimatedCost:          estimatedCost,
				})
			}

		case "assistant":
			if ev.Text != "" {
				lastOutput = ev.Text
				emitProgress(PhaseThinking, "", "", display.Truncate(ev.Text, 200), totalTools, eventCount)
			}

		case "thinking":
			// Distinct from "assistant" so the run's Output isn't
			// overwritten with reasoning content. Emits a progress
			// heartbeat so the live UI keeps redrawing during long
			// extended-thinking passes between tool calls.
			if ev.Text != "" {
				emitProgress(PhaseThinking, "", "", display.Truncate(ev.Text, 200), totalTools, eventCount)
			}

		case "tool_use":
			toolCounts[ev.ToolName]++
			totalTools++
			emitProgress(PhaseTool, ev.ToolName, display.Truncate(ev.ToolInput, 200), "", totalTools, eventCount)

		case "tool_result":
			emitProgress(PhaseToolResult, "", "", display.Truncate(ev.ToolResult, 200), totalTools, eventCount)

		case "result":
			evCopy := ev
			resultEv = &evCopy
			if ev.ContextWindow > 0 {
				contextWindow = ev.ContextWindow
			}

		case "error":
			resultEv = reconcileErrorEvent(resultEv, ev)
		}
	}

eventLoop:
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				break eventLoop
			}
			processEvent(ev)
		case now := <-stallC:
			// `select` picks randomly among ready cases, so the timer
			// branch can win even when an event is already buffered.
			// Try a non-blocking receive first to avoid false stalls.
			select {
			case ev, ok := <-events:
				if !ok {
					break eventLoop
				}
				processEvent(ev)
				stallTimer.Reset(stallWarn)
				continue
			default:
			}
			// Once ctx is cancelled the run is already terminating;
			// further warnings are noise. Keep the timer armed but
			// stay quiet until events closes.
			if ctx.Err() != nil {
				stallTimer.Reset(stallWarn)
				continue
			}
			idle := now.Sub(lastEventAt)
			if idle < stallWarn {
				stallTimer.Reset(stallWarn - idle)
				continue
			}
			msg := fmt.Sprintf("no agent events for %s", idle.Round(time.Second))
			fmt.Fprintf(os.Stderr, "Warning: %s [role=%s action=%s exec=%d]\n",
				msg, opts.RoleID, opts.Action, callID)
			emitProgress(PhaseStall, "", "", msg, totalTools, eventCount)
			stallTimer.Reset(stallWarn)
		}
	}

	endedAt := time.Now()
	duration := endedAt.Sub(startedAt)

	output := lastOutput
	if resultEv != nil && resultEv.Output != "" {
		output = resultEv.Output
	}

	summary := RunSummary{
		ExecID:            callID,
		RoleID:            opts.RoleID,
		StartedAt:         startedAt,
		EndedAt:           endedAt,
		Duration:          duration,
		Output:            output,
		ToolCounts:        toolCounts,
		PeakContextTokens: peakContextTokens,
		ContextWindow:     contextWindow,
		AgentFilePath:     agentFile,
		StderrFilePath:    stderrFile,
	}

	if resultEv != nil {
		summary.ExitCode = resultEv.ExitCode
		summary.Cost = resultEv.Cost
		summary.DurationMS = resultEv.DurationMS
		if summary.DurationMS == 0 {
			summary.DurationMS = duration.Milliseconds()
		}
		summary.IsError = resultEv.IsError
		summary.InputTokens = resultEv.InputTokens
		summary.OutputTokens = resultEv.OutputTokens
		summary.CacheReadTokens = resultEv.CacheReadTokens
		summary.CacheWriteTokens = resultEv.CacheWriteTokens
	} else if agentFile != "" {
		// No result event received (timeout, crash). Try to extract
		// cost/usage from the stream file which may have been written
		// before the process was killed.
		if res := scanAgentFileForResult(agentFile); res != nil {
			summary.Cost = res.Cost
			summary.DurationMS = res.DurationMS
			summary.InputTokens = res.InputTokens
			summary.OutputTokens = res.OutputTokens
			summary.CacheReadTokens = res.CacheReadTokens
			summary.CacheWriteTokens = res.CacheWriteTokens
			summary.ContextWindow = res.ContextWindow
		}
	}

	// Turns: prefer the count we observed from IsModelResponse markers
	// across agents. Fall back to the agent-reported value only when we
	// saw nothing (e.g. early crash before any assistant event).
	summary.Turns = observedTurns
	if summary.Turns == 0 && resultEv != nil {
		summary.Turns = resultEv.Turns
	}

	// Streamed-text fallback: if the agent didn't Write a primary OUTPUT_FILE
	// but produced text, seed it into runtime/<exec_id>/<primary>.md so the
	// promote step still copies a non-empty canonical file. Real agents
	// (claude with the Write tool) populate the file directly; this catches
	// mocks and prompts that go off-script. Skipped when RequireOutputFile —
	// there a missing write is an error, not something to paper over.
	if !summary.IsError && opts.OutputKind != "" && output != "" && !opts.RequireOutputFile {
		primary := PrimaryOutputName(opts.OutputKind, opts.PromptName)
		if primary != "" {
			target := filepath.Join(runtimeDir, primary)
			if _, err := os.Stat(target); os.IsNotExist(err) {
				if err := os.WriteFile(target, []byte(output), 0600); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: write fallback output %s: %v\n", target, err)
				}
			}
		}
	}

	// Finalize: promote runtime files, re-render cmd.md, update DB.
	r.finalizeCall(ctx, callID, &summary, resultEv, opts, runtimeDir, cmdFile, cmdInfo)
	if summary.IsError {
		emitProgress(PhaseError, "", "", "", totalTools, eventCount)
	} else {
		emitProgress(PhaseDone, "", "", "", totalTools, eventCount)
	}

	return summary
}

// reconcileErrorEvent decides which event to keep when a stream "error" event
// arrives. A prior "result" event already classified the run (with cost,
// usage, IsError, ErrorSource=agent_api); the trailing process error from
// cmd.Wait is usually just the agent exiting non-zero to surface its own
// is_error, so we keep the richer result and only inherit the exit code.
// Without a prior result, the error event becomes the terminal event.
func reconcileErrorEvent(prev *agent.StreamEvent, ev agent.StreamEvent) *agent.StreamEvent {
	if prev != nil && prev.Type == "result" {
		if ev.ExitCode != 0 && prev.ExitCode == 0 {
			prev.ExitCode = ev.ExitCode
		}
		return prev
	}
	evCopy := ev
	return &evCopy
}

// buildRequest resolves CLAUDE_CONFIG_DIR and assembles the agent.Request.
// The prompt is expected to already have its templates resolved.
func (r *AgentExecutor) buildRequest(prompt string, tmplVars TemplateVars, cwd, agentFile, stderrFile string, extraArgs []string, execID int64, extraEnv map[string]string) (agent.Request, error) {
	var reqEnv map[string]string
	if len(extraEnv) > 0 {
		reqEnv = make(map[string]string, len(extraEnv))
		for k, v := range extraEnv {
			reqEnv[k] = v
		}
	}

	// Resolve config_dir for isolated agents into the env var the agent CLI
	// reads (CLAUDE_CONFIG_DIR, CODEX_HOME). Relative config_dir is resolved
	// from the state dir (the project .ateam/, else ~/.ateam/state); absolute is used as-is.
	configDir := display.ExpandHome(ResolveTemplateString(r.ConfigDir, tmplVars))
	agentType := ""
	if r.Agent != nil {
		agentType = r.Agent.Name()
	}
	if envVar := agent.ConfigDirEnv(agentType); configDir != "" && envVar != "" {
		var configPath string
		if filepath.IsAbs(configDir) {
			configPath = configDir
		} else {
			stateDir := r.StateDir()
			if stateDir == "" {
				return agent.Request{}, fmt.Errorf("relative config_dir requires a project .ateam/ or the user ateam directory")
			}
			configPath = filepath.Join(stateDir, configDir)
		}
		if reqEnv == nil {
			reqEnv = map[string]string{}
		}
		reqEnv[envVar] = configPath
	}

	// On host execution (no container), prepend the per-project ateam
	// shim dir to PATH so child `ateam` invocations from agent prompts
	// resolve to the same binary the parent is using. Container modes
	// mount the binary explicitly via HostCLIPath and don't need this.
	if r.ShimDir != "" && r.Container == nil {
		if reqEnv == nil {
			reqEnv = map[string]string{}
		}
		if parentPath := os.Getenv("PATH"); parentPath != "" {
			reqEnv["PATH"] = r.ShimDir + string(os.PathListSeparator) + parentPath
		} else {
			reqEnv["PATH"] = r.ShimDir
		}
	}

	return agent.Request{
		Prompt:     prompt,
		WorkDir:    cwd,
		AgentFile:  agentFile,
		StderrFile: stderrFile,
		ExtraArgs:  extraArgs,
		Env:        reqEnv,
		ExecID:     execID,
	}, nil
}

// setupContainer prepares the container for execution and translates the
// request's WorkDir and settings paths to container-relative paths. It
// operates on the per-run container clone (never the shared original) and
// returns the resolved container name so the caller can record it locally.
func setupContainer(ctx context.Context, c container.Container, req *agent.Request, cwd string) (string, error) {
	if c == nil {
		return "", nil
	}
	if err := c.Prepare(ctx); err != nil {
		return "", err
	}
	// Forward request-scoped env into the container (translated to container
	// paths). Once the agent attaches CmdFactory it skips buildProcessEnv,
	// so without this step per-run overrides like CLAUDE_CONFIG_DIR never
	// reach the docker invocation. req.Env itself is left untranslated so
	// host-side preflight (e.g. mkdir for an isolated config dir) still
	// targets the bind-mounted host path.
	if len(req.Env) > 0 {
		translated := make(map[string]string, len(req.Env))
		for k, v := range req.Env {
			translated[k] = c.TranslatePath(v)
		}
		c.ApplyAgentEnv(translated)
	}
	if factory := c.CmdFactory(); factory != nil {
		req.CmdFactory = factory
	}
	// Note: AgentFile and StderrFile are NOT translated — they are
	// opened by the host process (os.Create) to capture piped output,
	// not accessed inside the container.
	req.WorkDir = c.TranslatePath(cwd)
	for i, a := range req.ExtraArgs {
		if a == "--settings" && i+1 < len(req.ExtraArgs) {
			req.ExtraArgs[i+1] = c.TranslatePath(req.ExtraArgs[i+1])
		}
	}
	return c.GetContainerName(), nil
}

// finalizeCall handles post-execution work: promotes runtime files to their
// canonical destinations, re-renders cmd.md with `# Run details` filled in
// and a `# Files Copy` section, and updates the agent_execs row. On failure
// it sets summary.IsError, ErrorSource, ErrorCause, and Err so callers can
// branch off summary.IsError without a separate return value.
func (r *AgentExecutor) finalizeCall(ctx context.Context, callID int64, summary *RunSummary, resultEv *agent.StreamEvent, opts RunOpts, runtimeDir, cmdFile string, cmdInfo cmdFileInfo) {
	success := resultEv != nil && resultEv.Type == "result" && resultEv.ExitCode == 0 && !resultEv.IsError

	// A clean exit without the mandatory artifact is still a failure: the
	// agent went off-script (e.g. ended its turn "waiting on a monitor")
	// and there is nothing worth promoting.
	var missingArtifact string
	if success && opts.RequireOutputFile {
		if primary := PrimaryOutputName(opts.OutputKind, opts.PromptName); primary != "" {
			if _, err := os.Stat(filepath.Join(runtimeDir, primary)); err != nil {
				success = false
				missingArtifact = primary
			}
		}
	}

	var copyEntries []fileCopyEntry
	var primaryRuntime string

	if success {
		copyEntries, primaryRuntime = r.promoteRuntimeFiles(runtimeDir, opts.CanonicalDestDir, opts.CanonicalDestFile, opts.OutputKind, opts.PromptName)
	} else {
		summary.IsError = true
		var source, cause string
		if missingArtifact != "" {
			source = agent.ErrorSourceMissingArtifact
			cause = fmt.Sprintf("agent ended cleanly but never wrote the required output file %s", missingArtifact)
		} else {
			source, cause = classifyFailure(ctx, resultEv, opts.TimeoutMin)
		}
		summary.ErrorSource = source
		summary.ErrorCause = cause
		summary.Err = fmt.Errorf("[%s] %s", source, cause)
		appendStderrSummary(summary.StderrFilePath, *summary)
		// Even on failure, record what was found in runtime/ so the trace is
		// complete (files are not promoted, just listed).
		copyEntries = r.listRuntimeForReport(runtimeDir)
	}

	// Re-render cmd.md with finalized run details and the file copy log.
	// EndedAt non-zero is what flips writeCmdFile from "(pending)" to concrete values.
	cmdInfo.Status = summaryStatus(*summary)
	cmdInfo.EndedAt = summary.EndedAt
	cmdInfo.ExitCode = summary.ExitCode
	cmdInfo.FileCopy = copyEntries
	if cmdInfo.Model == "" {
		cmdInfo.Model = resolveExecModel(resultEv, r.Agent)
	}
	writeCmdFile(cmdFile, cmdInfo)

	// Persist the immutable per-exec runtime path (not the canonical, which is
	// overwritten on every run). History views need a stable per-row pointer.
	if primaryRuntime != "" {
		if rel, err := filepath.Rel(r.StateDir(), primaryRuntime); err == nil {
			_ = r.CallDB.UpdateOutputFile(callID, rel)
		}
	}

	if r.CallDB != nil && callID > 0 {
		errMsg := ""
		if summary.Err != nil {
			errMsg = summary.Err.Error()
		}
		resultModel := resolveExecModel(resultEv, r.Agent)
		cwd := effectiveWorkDir(opts)
		if err := r.CallDB.UpdateCall(callID, &calldb.CallResult{
			EndedAt:           summary.EndedAt,
			DurationMS:        summary.DurationMS,
			ExitCode:          summary.ExitCode,
			IsError:           summary.IsError,
			ErrorMessage:      errMsg,
			CostUSD:           summary.Cost,
			InputTokens:       summary.InputTokens,
			OutputTokens:      summary.OutputTokens,
			CacheReadTokens:   summary.CacheReadTokens,
			CacheWriteTokens:  summary.CacheWriteTokens,
			Turns:             summary.Turns,
			Model:             resultModel,
			PeakContextTokens: summary.PeakContextTokens,
			ContextWindow:     summary.ContextWindow,
			// note: resolve from work-dir. See GitStartHash note above — the
			// recorded HEAD must reflect the agent's actual work-dir, not a
			// project-wide GitRepoDir or AteamDir.
			GitEndHash:   gitutil.HeadHash(cwd),
			GitEndBranch: gitutil.CurrentBranch(cwd),
		}); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: call tracking update failed: %v\n", err)
		}
	}
}

// SandboxOffArgs returns the arguments that turn the agent's own sandbox
// off: for a claude run that carries no settings file and whose boundary
// is outside the agent (a container, a sandbox backend, or an ateam that
// itself runs inside one). Without them Claude follows the settings.json
// of its config dir, which may enable a sandbox that cannot nest. A
// --settings already among the agent's arguments is left alone.
func (r *AgentExecutor) SandboxOffArgs(extraArgs []string) []string {
	if r.Sandbox.Settings != "" || r.Agent == nil || r.Agent.Name() != agent.NameClaude {
		return nil
	}
	launched := r.Container != nil && r.Container.Type() != "none"
	if !launched && !container.IsInContainer() {
		return nil
	}
	if _, args := r.Agent.DebugCommandArgs(extraArgs); slices.Contains(args, "--settings") {
		return nil
	}
	return []string{"--settings", agent.ClaudeSandboxOff}
}

// renderSettingsJSON builds the settings Claude gets: the agent's plain
// settings, with the sandbox settings and their runtime paths merged over
// them, or, without sandbox settings and when sandboxOff, Claude's sandbox
// turned off. Returns nil, nil when the agent has neither.
func (r *AgentExecutor) renderSettingsJSON(workDir string, extraDenyWrite []string, sandboxOff bool) ([]byte, error) {
	if r.Sandbox.Settings == "" && r.Sandbox.AgentSettings == "" {
		return nil, nil
	}
	settings := map[string]any{}
	if r.Sandbox.AgentSettings != "" {
		if err := json.Unmarshal([]byte(r.Sandbox.AgentSettings), &settings); err != nil {
			return nil, fmt.Errorf("cannot parse the agent's settings: %w", err)
		}
	}
	switch {
	case r.Sandbox.Settings != "":
		var sandbox map[string]any
		if err := json.Unmarshal([]byte(r.Sandbox.Settings), &sandbox); err != nil {
			return nil, fmt.Errorf("cannot parse sandbox settings: %w", err)
		}
		r.mergeSandboxPaths(sandbox, workDir, extraDenyWrite)
		mergeSettings(settings, sandbox)
	case sandboxOff:
		mergeSettings(settings, map[string]any{"sandbox": map[string]any{"enabled": false}})
	}
	return json.MarshalIndent(settings, "", "  ")
}

// mergeSettings merges src into dst: objects key by key, lists as a union,
// any other value from src.
func mergeSettings(dst, src map[string]any) {
	for k, v := range src {
		switch sv := v.(type) {
		case map[string]any:
			if dv, ok := dst[k].(map[string]any); ok {
				mergeSettings(dv, sv)
				continue
			}
		case []any:
			if dv, ok := dst[k].([]any); ok {
				for _, item := range sv {
					if !slices.ContainsFunc(dv, func(d any) bool { return reflect.DeepEqual(d, item) }) {
						dv = append(dv, item)
					}
				}
				dst[k] = dv
				continue
			}
		}
		dst[k] = v
	}
}

// RenderSettings generates the merged settings JSON without writing to
// disk, for a run on the host. workDir is the effective working directory
// (e.g. SourceDir).
func (r *AgentExecutor) RenderSettings(workDir string) ([]byte, error) {
	return r.renderSettingsJSON(workDir, nil, false)
}

// RenderLaunchSettings is RenderSettings for an attended launch:
// sandboxOff turns Claude's own sandbox off when the agent has no sandbox
// settings, as a run in a container or a sandbox backend gets.
func (r *AgentExecutor) RenderLaunchSettings(workDir string, sandboxOff bool) ([]byte, error) {
	return r.renderSettingsJSON(workDir, nil, sandboxOff)
}

// writeSettings renders the settings (renderSettingsJSON) and writes them
// to settingsPath, which the sandbox settings keep read-only.
func (r *AgentExecutor) writeSettings(settingsPath string, opts RunOpts, sandboxOff bool) ([]byte, error) {
	data, err := r.renderSettingsJSON(effectiveWorkDir(opts), []string{settingsPath}, sandboxOff)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, nil
	}
	if err := os.WriteFile(settingsPath, data, 0600); err != nil {
		return nil, err
	}
	return data, nil
}

// mergeSandboxPaths merges runtime-discovered paths into the parsed settings JSON.
// extraDenyWrite contains paths to deny (e.g. the settings file itself).
func (r *AgentExecutor) mergeSandboxPaths(settings map[string]any, workDir string, extraDenyWrite []string) {
	runtimeWriteDirs := []string{workDir}
	runtimeWriteDirs = append(runtimeWriteDirs, r.Sandbox.ExtraWriteDirs...)
	runtimeWriteDirs = append(runtimeWriteDirs, r.Sandbox.RWPaths...)
	runtimeWriteDirs = append(runtimeWriteDirs, r.Sandbox.ExtraWrite...)

	var runtimeReadDirs []string
	if r.HomeDir != "" {
		runtimeReadDirs = append(runtimeReadDirs, r.HomeDir)
	}
	runtimeReadDirs = append(runtimeReadDirs, r.Sandbox.ExtraRead...)

	// additionalDirectories: project root, the user's .ateam/, agent ro_paths
	runtimeAdditionalDirs := []string{workDir}
	if r.HomeDir != "" {
		runtimeAdditionalDirs = append(runtimeAdditionalDirs, r.HomeDir)
	}
	runtimeAdditionalDirs = append(runtimeAdditionalDirs, r.Sandbox.ROPaths...)

	mergeStringList(settings, []string{"sandbox", "filesystem", "allowWrite"}, runtimeWriteDirs)
	mergeStringList(settings, []string{"sandbox", "filesystem", "allowRead"}, runtimeReadDirs)
	denyPaths := append([]string{}, extraDenyWrite...)
	denyPaths = append(denyPaths, r.Sandbox.Denied...)
	if len(denyPaths) > 0 {
		mergeStringList(settings, []string{"sandbox", "filesystem", "denyWrite"}, denyPaths)
	}
	mergeStringList(settings, []string{"permissions", "additionalDirectories"}, runtimeAdditionalDirs)
	if len(r.Sandbox.ExtraDomains) > 0 {
		mergeStringList(settings, []string{"sandbox", "network", "allowedDomains"}, r.Sandbox.ExtraDomains)
	}
	if len(r.Sandbox.ExtraExcludedCmd) > 0 {
		mergeStringList(settings, []string{"sandbox", "excludedCommands"}, r.Sandbox.ExtraExcludedCmd)
	}
}

func mergeStringList(obj map[string]any, keyPath []string, values []string) {
	m := obj
	for _, key := range keyPath[:len(keyPath)-1] {
		child, ok := m[key].(map[string]any)
		if !ok {
			child = make(map[string]any)
			m[key] = child
		}
		m = child
	}
	lastKey := keyPath[len(keyPath)-1]
	var existing []any
	if arr, ok := m[lastKey].([]any); ok {
		existing = arr
	}
	for _, v := range values {
		existing = append(existing, v)
	}
	m[lastKey] = existing
}

// safeEmit calls fn(p) when fn is non-nil. Receiver is the synchronous
// progress callback contract; non-blocking semantics (drop on overflow)
// are the responsibility of the callback implementation. ProgressChan
// preserves the legacy drop-on-full chan behavior for callers wrapping
// a buffered chan.
func safeEmit(fn func(RunProgress), p RunProgress) {
	if fn == nil {
		return
	}
	fn(p)
}

// ProgressChan adapts a buffered RunProgress chan into the onProgress
// callback shape Execute / RunPool expect. The send is non-blocking
// (select/default), preserving the drop-on-overflow semantic the
// previous chan-based API guaranteed. Returns nil when ch is nil so the
// caller can pass the result directly.
func ProgressChan(ch chan<- RunProgress) func(RunProgress) {
	if ch == nil {
		return nil
	}
	return func(p RunProgress) {
		select {
		case ch <- p:
		default:
		}
	}
}

// classifyFailure determines why a run failed given the context state and
// the final stream event received (may be nil).
func classifyFailure(ctx context.Context, resultEv *agent.StreamEvent, timeoutMin int) (source, cause string) {
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return agent.ErrorSourceAteamTimeout,
			fmt.Sprintf("ateam timed out the run after %d minutes", timeoutMin)
	case ctx.Err() == context.Canceled:
		// Long-running commands cancel ctx on SIGINT/SIGTERM (see cmdContext),
		// so both surface here as context.Canceled with the signal recorded as
		// the cancel cause. Distinguish an interactive Ctrl-C from a SIGTERM —
		// the latter typically means the parent process (e.g. a supervisor's
		// headless claude session) exited and tore down its subtree, which is
		// not an operator decision and must not read as "user_canceled".
		if errors.Is(context.Cause(ctx), agent.ErrSignalTerminate) {
			return agent.ErrorSourceParentTerminated, "run received SIGTERM (parent process exited or external kill — not a user Ctrl-C)"
		}
		return agent.ErrorSourceUserCanceled, "run canceled (Ctrl-C or parent context canceled)"
	case resultEv != nil && resultEv.ErrorCause != "":
		src := resultEv.ErrorSource
		if src == "" {
			src = agent.ErrorSourceAgentProcess
		}
		return src, resultEv.ErrorCause
	case resultEv != nil && resultEv.Err != nil:
		return agent.ErrorSourceAgentProcess, resultEv.Err.Error()
	case resultEv != nil && resultEv.IsError:
		return agent.ErrorSourceAgentAPI, "agent reported is_error=true with no message"
	default:
		return agent.ErrorSourceAteamInternal, "agent produced no result event"
	}
}

// appendStderrSummary writes a short, grep-able failure summary to the stderr
// log so the cause is visible without parsing _stream.jsonl. No-op if path is
// empty or the file cannot be opened.
func appendStderrSummary(path string, s RunSummary) {
	if path == "" || s.ErrorSource == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	started := s.ExitCode != -1 || s.Duration != 0
	fmt.Fprintf(f, "\n--- ateam: run failed ---\nsource: %s\ncause: %s\nexit: %d\nduration: %s\nstarted: %v\n",
		s.ErrorSource, s.ErrorCause, s.ExitCode, display.FormatDuration(s.Duration), started)
	if !started {
		fmt.Fprintf(f, "note: process never launched (exit=-1, duration=0s)\n")
	}
	if strings.Contains(s.ErrorCause, "resource temporarily unavailable") {
		fmt.Fprintf(f, "hint: EAGAIN on fork — OS process table full; a runaway agent spin loop likely exhausted available process slots\n")
	}
	if s.ErrorSource == agent.ErrorSourceAteamTimeout && s.ToolCounts["Agent"] > 0 {
		fmt.Fprintf(f, "note: Agent subagent was called %d time(s) — a subagent was likely still running when the timeout hit\n", s.ToolCounts["Agent"])
		fmt.Fprintf(f, "hint: if other processes on this machine failed with EAGAIN during this run, the subagent spin loop likely exhausted OS process slots\n")
	}
	// agent_api failures carry real totals from the result event; every
	// other failure path with non-zero tokens means we reconstructed the
	// figure from partial assistant events — flag it as estimated.
	if s.ErrorSource != agent.ErrorSourceAgentAPI && s.InputTokens > 0 {
		fmt.Fprintf(f, "estimated: true (tokens and cost recovered from partial stream)\n")
	}
}

func effectiveWorkDir(opts RunOpts) string {
	if opts.WorkDir != "" {
		return opts.WorkDir
	}
	cwd, _ := os.Getwd()
	return cwd
}

// ParseTimestampPrefix parses the leading TimestampFormat prefix
// ("YYYY-MM-DD_HH-MM-SS") from a filename. Returns ok=false when the
// name is too short or doesn't match. Local timezone is used.
func ParseTimestampPrefix(name string) (time.Time, bool) { return display.ParseTimestampPrefix(name) }

// fileCopyEntry records one runtime/<exec_id>/* file's promote decision so
// cmd.md can include a verifiable trace of "what landed where".
type fileCopyEntry struct {
	Source string // path relative to ProjectDir, e.g. "runtime/42/report.md"
	Dest   string // path relative to ProjectDir; empty when skipped
	Note   string // "cloned" or "SKIPPED (...)"
}

// cmdFileInfo bundles the metadata recorded into logs/<exec_id>/cmd.md.
// Written twice: once before the run starts (EndedAt zero → renders as
// "(pending)"), then re-rendered at finalize time with run-result fields
// and the file copy log.
type cmdFileInfo struct {
	StartedAt     time.Time
	EndedAt       time.Time // zero before the run finishes
	ExecID        int64
	Action        string
	Role          string
	Batch         string
	Profile       string
	ProfileSource string
	ProfileDef    string
	Agent         string
	AgentDef      string
	Model         string
	ContainerType string
	ContainerName string
	Cwd           string
	CLI           string
	SpecifiedEnv  map[string]string
	SettingsJSON  []byte
	ExitCode      int
	Status        string
	FileCopy      []fileCopyEntry
}

func writeCmdFile(path string, info cmdFileInfo) {
	if path == "" {
		return
	}
	var b strings.Builder

	// # Runtime — what configured the agent (profile/agent/model)
	fmt.Fprintf(&b, "# Runtime\n")
	if info.Profile != "" {
		fmt.Fprintf(&b, "* profile: %s", info.Profile)
		if info.ProfileSource != "" {
			fmt.Fprintf(&b, " (chosen by %s)", info.ProfileSource)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "* agent: %s\n", info.Agent)
	if info.Model != "" {
		fmt.Fprintf(&b, "* model: %s\n", info.Model)
	}
	if info.ProfileDef != "" {
		fmt.Fprintf(&b, "\n## profile definition\n```hcl\n%s\n```\n", strings.TrimRight(info.ProfileDef, "\n"))
	}
	if info.AgentDef != "" {
		fmt.Fprintf(&b, "\n## agent definition\n```hcl\n%s\n```\n", strings.TrimRight(info.AgentDef, "\n"))
	}

	// # Run details — start/end/model/status (two-pass; EndedAt zero on first write)
	hasResult := !info.EndedAt.IsZero()
	endedAt, exitCode, status := "(pending)", "(pending)", "(pending)"
	if hasResult {
		endedAt = info.EndedAt.Format(time.RFC3339)
		exitCode = strconv.Itoa(info.ExitCode)
		status = info.Status
	}
	fmt.Fprintf(&b, "\n# Run details\n")
	fmt.Fprintf(&b, "* Started At: %s\n", info.StartedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "* Ended At: %s\n", endedAt)
	fmt.Fprintf(&b, "* Model: %s\n", info.Model)
	fmt.Fprintf(&b, "* Exit Code: %s\n", exitCode)
	fmt.Fprintf(&b, "* Status: %s\n", status)

	// # Command — invocation context
	fmt.Fprintf(&b, "\n# Command\n")
	if info.ExecID > 0 {
		fmt.Fprintf(&b, "* exec_id: %d\n", info.ExecID)
	}
	if info.ContainerType != "" && info.ContainerType != "none" {
		c := info.ContainerType
		if info.ContainerName != "" {
			c += " (" + info.ContainerName + ")"
		}
		fmt.Fprintf(&b, "* container: %s\n", c)
	}
	fmt.Fprintf(&b, "* action: %s\n", info.Action)
	fmt.Fprintf(&b, "* role: %s\n", info.Role)
	if info.Batch != "" {
		fmt.Fprintf(&b, "* batch: %s\n", info.Batch)
	}
	fmt.Fprintf(&b, "* cwd: %s\n", info.Cwd)
	fmt.Fprintf(&b, "* coding agent cli:\n  ```bash\n  %s\n  ```\n", info.CLI)

	fmt.Fprintf(&b, "\n# Env\n")
	fmt.Fprintf(&b, "## Inherited\n```\n")
	env := os.Environ()
	sort.Strings(env)
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		if looksLikeSecret(k) {
			fmt.Fprintf(&b, "%s=<redacted:%d>\n", k, len(v))
		} else {
			fmt.Fprintf(&b, "%s\n", e)
		}
	}
	fmt.Fprintf(&b, "```\n\n## Specified\n```\n")
	keys := make([]string, 0, len(info.SpecifiedEnv))
	for k := range info.SpecifiedEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := info.SpecifiedEnv[k]
		switch {
		case v == "":
			// agent.Env / reqEnv entries with empty values mean "unset from
			// the parent process env" (see buildProcessEnv).
			fmt.Fprintf(&b, "unsets %s\n", k)
		case looksLikeSecret(k):
			fmt.Fprintf(&b, "%s=<redacted:%d>\n", k, len(v))
		default:
			fmt.Fprintf(&b, "%s=%s\n", k, v)
		}
	}
	fmt.Fprintf(&b, "```\n")

	if len(info.SettingsJSON) > 0 {
		fmt.Fprintf(&b, "\n# Settings\n```json\n%s\n```\n", string(info.SettingsJSON))
	}

	if hasResult {
		fmt.Fprintf(&b, "\n# Files Copy\n")
		if len(info.FileCopy) == 0 {
			fmt.Fprintf(&b, "_(no files in runtime/%d)_\n", info.ExecID)
		} else {
			for _, e := range info.FileCopy {
				if e.Dest != "" {
					fmt.Fprintf(&b, "* %s → %s  (%s)\n", e.Source, e.Dest, e.Note)
				} else {
					fmt.Fprintf(&b, "* %s  %s\n", e.Source, e.Note)
				}
			}
		}
	}

	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to write cmd file %s: %v\n", path, err)
	}
}

// summaryStatus maps a RunSummary onto the short label written into cmd.md's
// `# Run details > Status`.
func summaryStatus(s RunSummary) string {
	switch {
	case s.IsError && s.ErrorSource != "":
		return "error: " + s.ErrorSource
	case s.IsError:
		return "error"
	case s.ExitCode == 0:
		return "ok"
	default:
		return fmt.Sprintf("exit %d", s.ExitCode)
	}
}

// promoteRuntimeFiles promotes successful runtime output to its canonical
// destination. Two modes:
//
//   - destDir set: copy-all — clone every file in runtimeDir into destDir.
//     Used by code's per-session layout (shared/code/<exec_id>/).
//   - destFile set: single-file — clone only the primary runtime file (named
//     per OutputKind) to that exact path; sidecars stay in runtimeDir. Used
//     by report/review/verify (shared/report/<role>.md, shared/review.md, ...).
//   - neither set: no promotion.
//
// Returns the per-file decisions for cmd.md and the absolute path of the
// primary file in runtimeDir (the immutable per-exec copy), used for the
// agent_execs.output_file column. The canonical copy is overwritten on
// subsequent runs and is not suitable as a per-row pointer.
//
// `*_prompt.md` files are always skipped — they're sub-run prompts the code
// session emits, not user-visible output.
// TODO: get rid of this exclusion once configured prompts are kept separate
// from files.
func (r *AgentExecutor) promoteRuntimeFiles(runtimeDir, destDir, destFile, outputKind, promptName string) ([]fileCopyEntry, string) {
	var entries []fileCopyEntry
	primary := PrimaryOutputName(outputKind, promptName)
	primaryRuntime := ""

	dir, err := os.ReadDir(runtimeDir)
	if err != nil || len(dir) == 0 {
		return entries, ""
	}

	stateDir := r.StateDir()
	for _, e := range dir {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		src := filepath.Join(runtimeDir, name)
		entry := fileCopyEntry{Source: relToStateDir(stateDir, src)}
		if strings.HasSuffix(name, "_prompt.md") {
			entry.Note = "SKIPPED (*_prompt.md exclusion)"
			entries = append(entries, entry)
			continue
		}
		if name == primary {
			primaryRuntime = src
		}
		var dst string
		switch {
		case destFile != "":
			if name != primary {
				entry.Note = "SKIPPED (single-file mode; sidecar stays in runtime)"
				entries = append(entries, entry)
				continue
			}
			dst = destFile
		case destDir != "":
			dst = filepath.Join(destDir, name)
		default:
			entry.Note = "SKIPPED (action has no canonical destination)"
			entries = append(entries, entry)
			continue
		}
		if err := fsclone.Clone(src, dst); err != nil {
			entry.Note = fmt.Sprintf("FAILED (%v)", err)
			fmt.Fprintf(os.Stderr, "Warning: clone %s → %s: %v\n", src, dst, err)
		} else {
			entry.Dest = relToStateDir(stateDir, dst)
			entry.Note = "cloned"
		}
		entries = append(entries, entry)
	}
	return entries, primaryRuntime
}

// listRuntimeForReport mirrors promoteRuntimeFiles but does not copy; used on
// the failure path so cmd.md still shows what landed in runtime/<exec_id>/.
func (r *AgentExecutor) listRuntimeForReport(runtimeDir string) []fileCopyEntry {
	dir, err := os.ReadDir(runtimeDir)
	if err != nil {
		return nil
	}
	stateDir := r.StateDir()
	var entries []fileCopyEntry
	for _, e := range dir {
		if e.IsDir() {
			continue
		}
		entries = append(entries, fileCopyEntry{
			Source: relToStateDir(stateDir, filepath.Join(runtimeDir, e.Name())),
			Note:   "SKIPPED (run failed; not promoted)",
		})
	}
	return entries
}

// relToStateDir returns path rewritten relative to stateDir, falling back to
// the absolute path if Rel fails or stateDir is empty. Used by promoteRuntimeFiles
// to render compact source/dest entries in cmd.md.
func relToStateDir(stateDir, path string) string {
	if stateDir == "" {
		return path
	}
	if rel, err := filepath.Rel(stateDir, path); err == nil {
		return rel
	}
	return path
}

func extractModel(a agent.Agent) string {
	if mp, ok := a.(agent.ModelProvider); ok {
		return mp.ModelName()
	}
	return ""
}

// mergedAgentEnv returns the union of the agent's configured env and the
// per-request env. reqEnv wins on conflicts, mirroring buildProcessEnv.
// Returns nil when both inputs are empty so writeCmdFile can skip the
// section entirely.
func mergedAgentEnv(a agent.Agent, reqEnv map[string]string) map[string]string {
	var agentEnv map[string]string
	if ep, ok := a.(agent.EnvProvider); ok {
		agentEnv = ep.AgentEnv()
	}
	if len(agentEnv) == 0 && len(reqEnv) == 0 {
		return nil
	}
	out := make(map[string]string, len(agentEnv)+len(reqEnv))
	for k, v := range agentEnv {
		out[k] = v
	}
	for k, v := range reqEnv {
		out[k] = v
	}
	return out
}

// resolveExecModel returns the canonical model name to write into the
// agent_execs row at finalize time. The stream-reported model wins because
// it reflects what actually ran; fall back to the agent's configured model
// so rows that crashed or timed out before the stream produced a result are
// still labelled with the requested model.
func resolveExecModel(resultEv *agent.StreamEvent, a agent.Agent) string {
	if resultEv != nil && resultEv.Model != "" {
		return agent.NormalizeModel(resultEv.Model)
	}
	return agent.NormalizeModel(extractModel(a))
}

func looksLikeSecret(name string) bool {
	up := strings.ToUpper(name)
	switch up {
	case "TOKEN", "KEY", "SECRET", "PASSWORD":
		return true
	}
	for _, suffix := range []string{"_TOKEN", "_KEY", "_SECRET", "_PASSWORD"} {
		if strings.HasSuffix(up, suffix) {
			return true
		}
	}
	return false
}
