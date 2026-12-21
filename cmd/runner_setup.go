package cmd

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ateam/internal/agent"
	"github.com/ateam/internal/config"
	"github.com/ateam/internal/container"
	"github.com/ateam/internal/display"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/secret"
)

// applyContainerNameOverride replaces the container name on a runner's container
// if a --container-name flag was provided. Only effective for container types that support it.
func applyContainerNameOverride(r *runner.AgentExecutor, name string) {
	if name == "" || r.Container == nil {
		return
	}
	if r.Container.SetContainerName(name) {
		r.ContainerName = name
	} else {
		fmt.Fprintf(os.Stderr, "Warning: --container-name has no effect for container type %q\n", r.ContainerType)
	}
}

// applyContainerName applies the --container-name CLI flag override, then
// resolves {{CONTAINER_NAME}} from the secret store if the flag was not set.
// Also sets ContainerNameSource for dry-run display.
func applyContainerName(r *runner.AgentExecutor, env *root.ResolvedEnv, cliFlag string) error {
	applyContainerNameOverride(r, cliFlag)

	if cliFlag != "" {
		r.ContainerNameSource = runner.ContainerNameSourceCLI
		return nil
	}
	if !strings.Contains(r.ContainerName, "{{CONTAINER_NAME}}") {
		r.ContainerNameSource = runner.ContainerNameSourceConfig
		return nil
	}
	resolver := secretResolver(env, secret.DefaultBackend())
	result := resolver.Resolve("CONTAINER_NAME")
	if result.Found {
		r.ContainerName = result.Value
		if r.Container != nil {
			r.Container.SetContainerName(result.Value)
		}
		if result.Source == "env" {
			r.ContainerNameSource = runner.ContainerNameSourceEnv
		} else {
			r.ContainerNameSource = runner.ContainerNameSourceSecret
		}
		return nil
	}
	return fmt.Errorf("container name not set — use --container-name, ateam secret CONTAINER_NAME=<name> --scope project, or set docker_container in runtime.hcl")
}

// resolvedRun is what the shared runner-build path resolved a runner from:
// the fresh runtime.Config, the profile (nil for an agent shorthand), the
// agent block after AgentForRun and before credential isolation (its Env is
// a copy), and the profile's container block (nil for an agent shorthand).
type resolvedRun struct {
	rtCfg *runtime.Config
	prof  *runtime.ProfileConfig
	ac    *runtime.AgentConfig
	cc    *runtime.ContainerConfig
}

// loadRunnerConfig loads a fresh runtime.Config instead of sharing
// env.Runtime (loadRuntime): credential isolation mutates the agent
// block's Env, which would otherwise leak into every other reader.
func loadRunnerConfig(env *root.ResolvedEnv) (*runtime.Config, error) {
	rtCfg, err := runtime.Load(env.Layers)
	if err != nil {
		return nil, fmt.Errorf("cannot load runtime.hcl: %w", err)
	}
	return rtCfg, nil
}

// agentOnProfile returns the rules of a run with the agent the command
// line names on top of its profile. --agent with no profile is the agent
// shorthand, a run without a container: shorthand is true and the rules
// are returned as they are.
func agentOnProfile(profileFlag, agentFlag string, rules runtime.ProfileConfig) (out runtime.ProfileConfig, shorthand bool, err error) {
	if agentFlag == "" {
		return rules, false, nil
	}
	if profileFlag == "" {
		return rules, true, rejectRulesWithoutProfile(agentFlag, rules)
	}
	rules.Agent = agentFlag
	return rules, false, nil
}

// buildRunnerFromBlocks is the one path that turns resolved profile, agent
// and container blocks into an AgentExecutor: agent-type guards,
// AgentForRun, secrets policy, credential isolation, construction and
// stamping. label is stamped as the runner's Profile ("<profile>" or
// "a:<agent>"), source as its ProfileSource.
//
// minimal builds a runner without project context (scratch mode): the
// secrets policy and credential isolation are skipped, and no container
// image is launched, so such a cc does not pick the agent's context side.
// A sandbox backend needs no project and is launched all the same: its
// profile's rules must not be dropped.
func buildRunnerFromBlocks(env *root.ResolvedEnv, rtCfg *runtime.Config, prof *runtime.ProfileConfig, ac *runtime.AgentConfig, cc *runtime.ContainerConfig, label, source string, minimal bool, roleID string, dockerAutoSetup bool) (*runner.AgentExecutor, *resolvedRun, error) {
	if err := rejectUnenforcedPolicy(prof, cc, label); err != nil {
		return nil, nil, err
	}
	launch := cc
	if cc != nil && sandboxType(cc) == "inside" {
		launch = nil
	}
	if prof != nil && len(prof.OutsideCommands) > 0 && !launch.EnforcesPolicy() {
		noteOutsideNotServed()
	}
	if minimal {
		if !launch.EnforcesPolicy() {
			launch = nil
		}
		if err := rejectCodexTmuxWithoutStateDir(ac, env.StateDir()); err != nil {
			return nil, nil, err
		}
	}
	if ac.Type == agent.NameCodexTmux && launch.Launches() {
		// codex-tmux is host-only in v1: container support requires tmux+codex
		// inside the image plus host↔container path translation that isn't
		// wired up. Reject loudly here instead of silently mis-staging things
		// inside a container that can't run tmux.
		return nil, nil, fmt.Errorf("codex-tmux is host-only in v1; profile %q binds it to container type %q. Use a container=none profile or `--agent codex-tmux`", label, launch.Type)
	}
	run := rtCfg.AgentForRun(prof, ac, runInsideContainer(launch), runMode())
	ac = &run
	if dir, err := agentConfigDirPath(ac, env.StateDir()); err == nil {
		runConfigDirNotice.Do(func() { configDirNotice(os.Stderr, ac.TypeName(), dir) })
	}
	pre := run
	pre.Env = maps.Clone(run.Env)
	resolved := &resolvedRun{rtCfg: rtCfg, prof: prof, ac: &pre, cc: cc}

	var r *runner.AgentExecutor
	if minimal {
		r = minimalRunnerFromAgentConfig(env, ac)
	} else {
		// Validate secrets. IsolateCredentials always runs to strip competing
		// alternatives from the agent env — this is safe even when no secrets
		// are configured.
		resolver := secretResolver(env, secret.DefaultBackend())
		if !launch.RunsOnHost() {
			// Launching the agent into a fresh container: it can't do interactive
			// login, so required creds must be present up front. Hard failure.
			if err := secret.ValidateSecrets(ac, resolver); err != nil {
				return nil, nil, err
			}
		} else if container.IsInContainer() {
			// ateam itself is running inside a container with container=none, so
			// the agent runs in-place. The container may have been pre-configured
			// with interactive/regular auth (e.g. ~/.claude/.credentials.json), in
			// which case missing required_env is fine. Warn instead of failing so
			// the pre-configured-agent workflow keeps working; the agent will
			// error loudly itself if it truly has no usable auth.
			warnMissingSecretsInContainer(secret.ValidateSecrets(ac, resolver), ac)
		}
		logIsolationResults(os.Stderr, secret.IsolateCredentials(ac, resolver))

		r = runnerFromAgentConfig(env, ac)
		r.ProjectID = env.ProjectID()
	}
	r.Profile = label
	r.ProfileSource = source
	if prof != nil {
		r.ExtraArgs = append(r.ExtraArgs, prof.AgentExtraArgs...)
	}
	if minimal && launch == nil {
		return r, resolved, nil
	}

	if err := preflightContainerSupportsWorkDir(launch, env); err != nil {
		return nil, nil, err
	}
	ct, err := buildContainer(env, rtCfg, prof, ac, launch, roleID, dockerAutoSetup)
	if err != nil {
		return nil, nil, err
	}
	// Merge per-project container extras from config.toml [container-extra]
	if ct != nil && env.Config != nil {
		ce := env.Config.ContainerExtra
		ct.ApplyContainerExtra(ce.ExtraArgs, ce.ForwardEnv, ce.Env)
	}
	// Apply agent env (credential isolation + agent-configured env) to the
	// container so that ForwardEnv respects IsolateCredentials decisions.
	if ct != nil {
		ct.ApplyAgentEnv(ac.Env)
	}
	r.Container = ct
	if launch.Launches() {
		r.ContainerType = launch.Type
		r.SandboxRefusalTag = sandboxRefusalTag(launch.Type)
		r.ContainerName = ct.GetContainerName()
	} else {
		r.ContainerType = "none"
	}
	return r, resolved, nil
}

// agentLabelPrefix marks an agent in a runner's stamped profile: "a:codex"
// for an agent shorthand, "sandbox/ateam-fence/open+a:codex" for an agent the command
// line put on top of a profile.
const agentLabelPrefix = "a:"

// profileNames splits the profile of an unattended run into the profiles
// it composes and the agent put on top of them ("" without one): "a,b",
// or "a+b+a:AGENT", the name ateam gives the composed result (so a
// runner's stamped profile resolves again).
func profileNames(profile string) (names []string, agentName string) {
	for _, name := range strings.FieldsFunc(profile, func(r rune) bool { return r == ',' || r == '+' }) {
		if rest, ok := strings.CutPrefix(name, agentLabelPrefix); ok {
			agentName = rest
			continue
		}
		names = append(names, name)
	}
	return names, agentName
}

// resolveRunProfile resolves the profile of an unattended run and the
// name to stamp on its runner: one profile as it is, or several composed
// in order, with the command line's rules and agent on top, as `ateam chat`
// does.
func resolveRunProfile(rtCfg *runtime.Config, profile string, rules runtime.ProfileConfig) (*runtime.ProfileConfig, *runtime.AgentConfig, *runtime.ContainerConfig, string, error) {
	names, agentName := profileNames(profile)
	// A file given by path stands for the profiles it defines, as for
	// `ateam run`: the same reading of --profile for every command.
	names, _, err := rtCfg.ExpandProfiles(names)
	if err != nil {
		return nil, nil, nil, "", err
	}
	if rules.Agent == "" && len(names) > 0 {
		rules.Agent = agentName
	}
	if len(names) <= 1 && !rules.HasPolicy() && len(rules.OutsideCommands) == 0 && rules.Agent == "" {
		if len(names) == 1 {
			profile = names[0]
		}
		prof, ac, cc, err := rtCfg.ResolveProfile(profile)
		return prof, ac, cc, profile, err
	}
	composed, err := rtCfg.ComposeProfiles(names, rules)
	if err != nil {
		return nil, nil, nil, "", err
	}
	label := composed.Name
	if rules.Agent != "" {
		label += "+" + agentLabelPrefix + rules.Agent
	}
	prof, ac, cc, err := rtCfg.ResolveComposed(composed)
	if err == nil {
		// The runner stamps the label on its runs: the broker finds them by
		// the profile's name.
		prof.Name = label
	}
	return prof, ac, cc, label, err
}

// noRules is a command line without rule flags.
var noRules runtime.ProfileConfig

// rejectRulesWithoutProfile refuses rule flags on an agent shorthand: it
// runs without a container, so nothing would enforce them.
func rejectRulesWithoutProfile(agentFlag string, rules runtime.ProfileConfig) error {
	if agentFlag != "" && rules.HasPolicy() {
		return fmt.Errorf("--agent %s runs without a container, which enforces no --read, --write, --exclude, --domain or --listen; use --profile with a sandbox backend", agentFlag)
	}
	if agentFlag != "" && len(rules.OutsideCommands) > 0 {
		noteOutsideNotServed()
	}
	return nil
}

// noteOutsideNotServed says that a run's outside commands have no broker:
// the run starts no sandbox of its own, so what it runs is not held back
// by one (or is held by an outer launch's, whose own list applies).
func noteOutsideNotServed() {
	fmt.Fprintln(os.Stderr, "ateam: the outside commands of this run are not served: it starts no sandbox of its own")
}

// newRunner creates a AgentExecutor using the resolved profile from runtime.hcl,
// with the command line's rules on top.
// roleID is optional — used for role-specific Dockerfile resolution.
func newRunner(env *root.ResolvedEnv, profileName string, rules runtime.ProfileConfig, roleID string, dockerAutoSetup bool) (*runner.AgentExecutor, *resolvedRun, error) {
	rtCfg, err := loadRunnerConfig(env)
	if err != nil {
		return nil, nil, err
	}
	prof, ac, cc, label, err := resolveRunProfile(rtCfg, profileName, rules)
	if err != nil {
		// If the profile name matches a known agent, treat it as an agent
		// shorthand (like --agent). This allows config.toml [profiles.roles]
		// to reference agent names directly: critical_code_reviewer = "codex"
		if _, ok := rtCfg.Agents[profileName]; ok && rules.Agent == "" {
			if rerr := rejectRulesWithoutProfile(profileName, rules); rerr != nil {
				return nil, nil, rerr
			}
			return agentShorthandRunner(env, rtCfg, profileName, false)
		}
		return nil, nil, err
	}
	return buildRunnerFromBlocks(env, rtCfg, prof, ac, cc, label, "", false, roleID, dockerAutoSetup)
}

// newRunnerFromAgent creates a AgentExecutor using a named agent directly (no profile).
func newRunnerFromAgent(env *root.ResolvedEnv, agentName string, minimal bool) (*runner.AgentExecutor, *resolvedRun, error) {
	rtCfg, err := loadRunnerConfig(env)
	if err != nil {
		return nil, nil, err
	}
	return agentShorthandRunner(env, rtCfg, agentName, minimal)
}

// agentShorthandRunner builds the runner of an agent shorthand: the agent
// with no profile and no container.
func agentShorthandRunner(env *root.ResolvedEnv, rtCfg *runtime.Config, agentName string, minimal bool) (*runner.AgentExecutor, *resolvedRun, error) {
	ac, ok := rtCfg.Agents[agentName]
	if !ok {
		return nil, nil, fmt.Errorf("unknown agent %q", agentName)
	}
	return buildRunnerFromBlocks(env, rtCfg, nil, &ac, nil, agentLabelPrefix+agentName, config.ProfileSourceAgent, minimal, "", false)
}

func minimalRunnerFromAgentConfig(env *root.ResolvedEnv, ac *runtime.AgentConfig) *runner.AgentExecutor {
	r := &runner.AgentExecutor{
		Agent:   buildAgent(ac),
		HomeDir: env.HomeDir,
		Sandbox: runner.SandboxConfig{
			Settings:      ac.Sandbox,
			AgentSettings: ac.Settings,
			RWPaths:       ac.RWPaths,
			ROPaths:       ac.ROPaths,
			Denied:        ac.DeniedPaths,
		},
		ConfigDir: ac.ConfigDir,
	}
	// Scratch mode: codex-tmux roots its socket at <HomeDir>/state/cache/tmux/.
	setCodexTmuxProjectDir(r.Agent, env.StateDir())
	return r
}

// preflightContainerSupportsWorkDir rejects container profiles when WorkDir
// is outside the project tree (remote-project / worktree mode). Container
// support for that case needs (a) mounting env.ProjectDir at a fixed path
// regardless of host layout and (b) translating template-substituted host
// paths in the rendered prompt — neither lands cleanly in this refactor.
// Host mode handles remote WorkDir fine.
func preflightContainerSupportsWorkDir(cc *runtime.ContainerConfig, env *root.ResolvedEnv) error {
	if cc.RunsOnHost() {
		return nil // any working folder works
	}
	if env.ProjectDir == "" || env.WorkDir == "" {
		return nil
	}
	if pathInside(env.WorkDir, env.SourceDir) {
		return nil
	}
	return fmt.Errorf("container profile %q does not yet support running with --work-dir outside the project tree (work-dir %q, project root %q). Use a container=none profile, or run from inside the project", cc.Type, env.WorkDir, env.SourceDir)
}

// setCodexTmuxProjectDir is called by the runner builders after the agent is
// constructed but before the AgentExecutor is returned. codex-tmux needs ProjectDir
// to derive its tmux socket path (`<ProjectDir>/.ateam/cache/tmux/exec-<id>.sock`),
// and the buildAgent helper doesn't see ResolvedEnv directly.
func setCodexTmuxProjectDir(a agent.Agent, projectDir string) {
	if ct, ok := a.(*agent.CodexTmuxAgent); ok {
		ct.ProjectDir = projectDir
	}
}

func runnerFromAgentConfig(env *root.ResolvedEnv, ac *runtime.AgentConfig) *runner.AgentExecutor {
	// Sandbox grants and AgentExecutor.SourceDir follow WorkDir (where the agent
	// actually runs) — not the parent of .ateam/. This ensures --work-dir
	// is honored end-to-end: rw to the worktree, ro to the wider git repo.
	extraWriteDirs := gitWriteDirs(env.WorkDir)
	// Always grant write access to the project's .ateam directory. In typical
	// project-local mode this is redundant (it's inside WorkDir), but in
	// remote-project / worktree mode the agent still writes its runtime
	// output and per-exec runtime/<id>/ files under env.ProjectDir even
	// though that path is outside WorkDir.
	if env.ProjectDir != "" {
		extraWriteDirs = append(extraWriteDirs, env.ProjectDir)
	}
	r := &runner.AgentExecutor{
		Agent:       buildAgent(ac),
		ProjectDir:  env.ProjectDir,
		HomeDir:     env.HomeDir,
		SourceDir:   env.WorkDir,
		ProjectName: env.ProjectName,
		Sandbox: runner.SandboxConfig{
			Settings:       ac.Sandbox,
			AgentSettings:  ac.Settings,
			RWPaths:        ac.RWPaths,
			ROPaths:        ac.ROPaths,
			Denied:         ac.DeniedPaths,
			ExtraWriteDirs: extraWriteDirs,
		},
		ConfigDir: ac.ConfigDir,
	}
	if env.Config != nil {
		r.Sandbox.ExtraWrite = env.Config.SandboxExtra.AllowWrite
		r.Sandbox.ExtraRead = env.Config.SandboxExtra.AllowRead
		r.Sandbox.ExtraDomains = env.Config.SandboxExtra.AllowDomains
		r.Sandbox.ExtraExcludedCmd = env.Config.SandboxExtra.UnsandboxedCommands
	}
	// Grant read access to the entire git repo when WorkDir is nested within it
	// (monorepo subdir or external worktree of a wider repo).
	if env.GitRepoDir != "" && env.GitRepoDir != env.WorkDir {
		r.Sandbox.ExtraRead = append(r.Sandbox.ExtraRead, env.GitRepoDir)
	}
	setCodexTmuxProjectDir(r.Agent, env.StateDir())
	return r
}

// newRunnerDefault creates a AgentExecutor using the default profile.
func newRunnerDefault(env *root.ResolvedEnv) (*runner.AgentExecutor, error) {
	r, _, err := newRunnerFromChoice(env, env.Config.ResolveProfile("", ""), noRules, "", false)
	return r, err
}

// newRunnerFromChoice is newRunner for a profile picked by config.toml,
// stamping the setting that picked it onto the runner.
func newRunnerFromChoice(env *root.ResolvedEnv, choice config.ProfileChoice, rules runtime.ProfileConfig, roleID string, dockerAutoSetup bool) (*runner.AgentExecutor, *resolvedRun, error) {
	r, resolved, err := newRunner(env, choice.Name, rules, roleID, dockerAutoSetup)
	if err != nil {
		return nil, nil, err
	}
	r.ProfileSource = choice.Source
	return r, resolved, nil
}

// resolveRunnerMinimal builds a AgentExecutor without project context (just org dir).
// Docker containers are not supported without project context.
func resolveRunnerMinimal(env *root.ResolvedEnv, profileFlag, agentFlag string, rules runtime.ProfileConfig) (*runner.AgentExecutor, *resolvedRun, error) {
	rules, shorthand, err := agentOnProfile(profileFlag, agentFlag, rules)
	if err != nil {
		return nil, nil, err
	}
	if shorthand {
		return newRunnerFromAgent(env, agentFlag, true)
	}
	rtCfg, err := loadRunnerConfig(env)
	if err != nil {
		return nil, nil, err
	}
	choice := config.ProfileChoice{Name: profileFlag, Source: config.ProfileSourceFlag}
	if profileFlag == "" {
		choice = config.ProfileChoice{Name: "default", Source: config.ProfileSourceBuiltin}
	}
	prof, ac, cc, label, err := resolveRunProfile(rtCfg, choice.Name, rules)
	if err != nil {
		return nil, nil, err
	}
	return buildRunnerFromBlocks(env, rtCfg, prof, ac, cc, label, choice.Source, true, "", false)
}

// rejectCodexTmuxWithoutStateDir errors out when codex-tmux has no anchor for
// its tmux socket. The agent writes to `<StateDir>/cache/tmux/`, where
// StateDir is the project's .ateam/ if present else ~/.ateam/state.
// With neither resolved we'd fail inside the agent with a cryptic "requires
// project context" message; catch it here so the operator gets actionable
// guidance instead.
func rejectCodexTmuxWithoutStateDir(ac *runtime.AgentConfig, stateDir string) error {
	if ac == nil || ac.Type != agent.NameCodexTmux {
		return nil
	}
	if stateDir != "" {
		return nil
	}
	return fmt.Errorf("codex-tmux requires a state directory (a project .ateam/ or the user ateam directory); run from inside a project or use a different agent")
}

// resolveRunner builds a AgentExecutor from --profile/--agent flags, falling back to config resolution.
// rules are the command line's file and network rules, composed on top of the profile.
func resolveRunner(env *root.ResolvedEnv, profileFlag, agentFlag string, rules runtime.ProfileConfig, action, roleID string, dockerAutoSetup bool) (*runner.AgentExecutor, *resolvedRun, error) {
	rules, shorthand, err := agentOnProfile(profileFlag, agentFlag, rules)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case shorthand:
		return newRunnerFromAgent(env, agentFlag, false)
	case profileFlag != "":
		return newRunnerFromChoice(env, config.ProfileChoice{Name: profileFlag, Source: config.ProfileSourceFlag}, rules, roleID, dockerAutoSetup)
	default:
		return newRunnerFromChoice(env, env.Config.ResolveProfile(action, roleID), rules, roleID, dockerAutoSetup)
	}
}

// mergedPricingFromConfig builds a PricingTable that merges all agents' pricing.
// This is useful when tailing mixed agent types (codex + claude).
func mergedPricingFromConfig(cfg *runtime.Config) (agent.PricingTable, string) {
	merged := make(agent.PricingTable)
	var defaultModel string
	for _, ac := range cfg.Agents {
		t, dm := agent.PricingFromConfig(ac.Pricing)
		if t == nil {
			continue
		}
		if defaultModel == "" {
			defaultModel = dm
		}
		for name, price := range t {
			merged[name] = price
		}
	}
	if len(merged) == 0 {
		return nil, ""
	}
	return merged, defaultModel
}

// buildAgent constructs an agent.Agent from config.
func buildAgent(ac *runtime.AgentConfig) agent.Agent {
	pricing, defaultModel := agent.PricingFromConfig(ac.Pricing)
	switch ac.Type {
	case "builtin":
		return &agent.MockAgent{
			DefaultModel:              defaultModel,
			WriteResponseToOutputFile: true,
		}
	case "codex":
		cmd := ac.Command
		if cmd == "" {
			cmd = "codex"
		}
		return &agent.CodexAgent{
			Command:      cmd,
			Args:         ac.Args,
			Model:        ac.Model,
			Effort:       ac.Effort,
			MaxBudgetUSD: ac.MaxBudgetUSD,
			DefaultModel: defaultModel,
			Pricing:      pricing,
			Env:          ac.Env,
		}
	case "codex-tmux":
		cmd := ac.Command
		if cmd == "" {
			cmd = "codex"
		}
		// ProjectDir is set later in runnerFromAgentConfig (after we know
		// the resolved env) — buildAgent is called from minimalRunner too
		// where ProjectDir isn't available; the runner layer fills it in.
		return &agent.CodexTmuxAgent{
			Command:          cmd,
			Args:             ac.Args,
			Model:            ac.Model,
			Effort:           ac.Effort,
			MaxBudgetUSD:     ac.MaxBudgetUSD,
			DefaultModel:     defaultModel,
			Pricing:          pricing,
			Env:              ac.Env,
			StartTimeout:     parseRuntimeDuration(ac.StartTimeout, "start_timeout"),
			BusyTimeout:      parseRuntimeDuration(ac.BusyTimeout, "busy_timeout"),
			QuiescenceWindow: parseRuntimeDuration(ac.QuiescenceWindow, "quiescence_window"),
			TmuxWidth:        ac.TmuxWidth,
			TmuxHeight:       ac.TmuxHeight,
		}
	default: // "claude", "", or any unknown type
		cmd := ac.Command
		if cmd == "" {
			cmd = ac.Name
		}
		return &agent.ClaudeAgent{
			Command:      cmd,
			Args:         ac.Args,
			Model:        ac.Model,
			Effort:       ac.Effort,
			MaxBudgetUSD: ac.MaxBudgetUSD,
			DefaultModel: defaultModel,
			Pricing:      pricing,
			Env:          ac.Env,
		}
	}
}

func parseRuntimeDuration(value, field string) time.Duration {
	if value == "" {
		return 0
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: invalid runtime.hcl %s %q: %v\n", field, value, err)
		return 0
	}
	return d
}

// gitWriteDirs returns the .git directories that need sandbox write access
// for git operations. In a worktree, this includes both the worktree's
// .git dir and the main repo's common git dir.
func gitWriteDirs(sourceDir string) []string {
	gitDir := execGitCmd(sourceDir, "rev-parse", "--git-dir")
	if gitDir == "" {
		return nil
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(sourceDir, gitDir)
	}
	dirs := []string{gitDir}
	commonDir := execGitCmd(sourceDir, "rev-parse", "--git-common-dir")
	if commonDir != "" {
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(sourceDir, commonDir)
		}
		if commonDir != gitDir {
			dirs = append(dirs, commonDir)
		}
	}
	return dirs
}

// rejectUnenforcedPolicy refuses a run whose profile carries file or
// network rules on a container that enforces none of them: a rule that is
// not enforced must not be dropped silently.
func rejectUnenforcedPolicy(prof *runtime.ProfileConfig, cc *runtime.ContainerConfig, label string) error {
	if prof == nil || !prof.HasPolicy() {
		return nil
	}
	if cc.EnforcesPolicy() {
		return nil
	}
	return fmt.Errorf("profile %q sets a read or write filter or domains, which its container enforces none of; add a sandbox backend (use = [\"sandbox/nono/open\"] or [\"sandbox/ateam-fence/open\"])", label)
}

// sandboxProfileSeq numbers the backend profiles one process writes: a
// command can build several runners.
var sandboxProfileSeq atomic.Int64

// runConfigDirNotice says once per command that the environment's config
// dir is not used: a command may build a runner per role.
var runConfigDirNotice sync.Once

// buildSandboxContainer renders the profile of an unattended run into the
// profile of its sandbox backend (nono or ateam-fence) and returns the container
// that runs the agent under it. The
// rules are the ones `ateam chat` applies, plus what an unattended agent
// needs: its config directory, its output folder, the agent's rw_paths
// and ro_paths, and the project's sandbox_extra.
func buildSandboxContainer(env *root.ResolvedEnv, rtCfg *runtime.Config, prof *runtime.ProfileConfig, ac *runtime.AgentConfig, cc *runtime.ContainerConfig) (container.Container, error) {
	return buildSandboxContainerFrom(env, rtCfg, prof, unattendedProfile(env, rtCfg, prof, ac), cc, launchTemplateVars(modeExec, prof, ac, cc, env, env.WorkDir))
}

// unattendedProfile is the profile of an unattended run with what the run
// needs on top: the agent's own profile, used above the others, and the
// paths ateam's configuration gives. Each path is an override line of the
// run's own filters, as a command-line flag is: it replaces the opposite
// rule a profile wrote on exactly that path, and what it replaces is said.
func unattendedProfile(env *root.ResolvedEnv, rtCfg *runtime.Config, prof *runtime.ProfileConfig, ac *runtime.AgentConfig) runtime.ProfileConfig {
	composed := rtCfg.WithAgentProfile(*prof, ac.TypeName())
	add := func(kind, source string, paths ...string) {
		for _, path := range paths {
			composed.Extra = append(composed.Extra, extraRule(kind, path, source))
		}
	}
	add(sandboxpolicy.LaunchWrite, "agent "+ac.Name+", rw_paths", ac.RWPaths...)
	add(sandboxpolicy.LaunchRead, "agent "+ac.Name+", ro_paths", ac.ROPaths...)
	if stateDir := env.StateDir(); stateDir != "" {
		add(sandboxpolicy.LaunchWrite, "the run's output folder", filepath.Join(stateDir, "runtime"))
	}
	openConfigDir(&composed, ac, configDirGrant(ac.ConfigDir, env.StateDir()), true)
	if env.Config != nil {
		extra := env.Config.SandboxExtra
		add(sandboxpolicy.LaunchWrite, "sandbox_extra allow_write", extra.AllowWrite...)
		add(sandboxpolicy.LaunchRead, "sandbox_extra allow_read", extra.AllowRead...)
		composed.Domains = append(composed.Domains, extra.AllowDomains...)
	}
	return composed
}

// vars are the {{VAR}} values known before a run starts: for the outside
// commands, which the runner's broker serves to all its runs. The env of
// the profiles is resolved when each run starts, with its own values.
func buildSandboxContainerFrom(env *root.ResolvedEnv, rtCfg *runtime.Config, prof *runtime.ProfileConfig, composed runtime.ProfileConfig, cc *runtime.ContainerConfig, vars runner.TemplateVars) (container.Container, error) {
	list, err := outsideCommands(&composed, vars)
	if err != nil {
		return nil, err
	}
	machine, err := planLaunchVM(rtCfg, &composed, env.WorkDir)
	if err != nil {
		return nil, err
	}
	if list, err = withVMCommands(list, machine); err != nil {
		return nil, err
	}
	outside, list, err := planOutsideBroker(rtCfg, env, list, env.HomeDir, env.ProjectDir, env.WorkDir, prof.Name,
		currentLaunch{prof: prof, configDir: composed.AgentConfigDir, vars: vars})
	if err != nil {
		return nil, err
	}
	policy, err := buildSandboxPolicy(rtCfg, &composed, env.WorkDir, env.ProjectDir, env.HomeDir, nil, outside)
	if err != nil {
		return nil, err
	}
	// The run's output folder is opened inside ateam's own, which is
	// closed: ateam-fence on Linux opens there only a path that exists,
	// and outside a project nothing has created it before the first run.
	if stateDir := env.StateDir(); stateDir != "" {
		if err := os.MkdirAll(filepath.Join(stateDir, "runtime"), 0o755); err != nil {
			return nil, err
		}
	}
	warnFilters(os.Stderr, policy, true)
	warnPlaces(os.Stderr, outside)
	for _, warning := range outsideWarnings(list, policy) {
		fmt.Fprintf(os.Stderr, "ateam: %s\n", warning)
	}
	dir := sandboxStateDir(env.HomeDir)
	pruneSandboxProfiles(dir)
	profileFile := filepath.Join(dir, fmt.Sprintf("profile.%d.%d.json", os.Getpid(), sandboxProfileSeq.Add(1)))
	// The agent's command comes later (nil).
	prefix, err := sandboxPrefix(context.Background(), policy, cc, profileFile, true, outside.env(), outside.shimDir(), nil)
	if err != nil {
		return nil, err
	}
	if outside != nil {
		// The runs of this runner are the broker's: the runner stores each
		// agent's PID with its run, under this profile.
		outside.owns = runOwner(env, prof.Name)
		runOutsideBrokers.add(outside)
	}
	return &container.SandboxContainer{
		Kind: cc.Type, Prefix: prefix, WorkDir: policy.WorkDir,
		OnPrepare: func(ctx context.Context) error {
			if err := runGitChecks.start(policy.WorkDir, dir); err != nil {
				return err
			}
			if err := machine.up(ctx); err != nil {
				return err
			}
			machine.tellAgent(policy.WorkDir)
			machine.sayUnseen()
			return outside.begin()
		},
	}, nil
}

// configDirGrant returns the folder to make writable for an agent's
// config_dir: the directory itself, or for a templated one
// ("agents/{{ROLE}}") the folder above the first template. "" without a
// config_dir: the agent/<type> profile then opens the CLI's own folder.
func configDirGrant(configDir, stateDir string) string {
	if configDir == "" {
		return ""
	}
	if i := strings.Index(configDir, "{{"); i >= 0 {
		configDir = filepath.Dir(configDir[:i] + "x")
	}
	dir := display.ExpandHome(configDir)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(stateDir, dir)
	}
	return dir
}
