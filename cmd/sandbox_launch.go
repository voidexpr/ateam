package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ateam/internal/agent"
	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/container"
	"github.com/ateam/internal/display"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/spf13/cobra"
)

// launchFlags are the profile options shared by `ateam chat`, `run`,
// `shell` and the `ateam profile` subcommands.
type launchFlags struct {
	profiles []string
	ruleFlags
	// agent and model replace the composed profile's.
	agent   string
	model   string
	command string
	// agentArgs are the agent's arguments a saved profile keeps, as its
	// agent_extra_args: `ateam profile save NAME -- ARG...`.
	agentArgs []string
	dryRun    bool
	// full lists every rule where a summary is printed (--dry-run,
	// profile show).
	full bool
	// noClipboard closes the clipboard of a chat (chat alone has it).
	noClipboard bool
	// reportAllowed is a debugging launch (run, shell, chat): see
	// sandboxpolicy.Policy.ReportAllowed. A flag alone, never a profile's
	// attribute: it cannot be left on.
	reportAllowed bool
	// backend replaces the profile's container with a sandbox backend, by
	// its container name: `ateam profile export --backend`.
	backend string
	// walks holds the folder listings read to expand wildcard rules: a
	// command that loads the configuration twice for one launch (profile
	// show) walks the disk once.
	walks *sandboxpolicy.Walks
}

func addLaunchFlags(cmd *cobra.Command, f *launchFlags) {
	cmd.Flags().StringSliceVar(&f.profiles, "profile", nil, "profile name or .hcl file to compose, in order (repeatable, comma-separated)")
	cmd.Flags().StringVar(&f.agent, "agent", "", "agent name from ateam.hcl, replacing the profile's")
	cmd.Flags().StringVar(&f.model, "model", "", "model of the agent, replacing the profile's")
	addRuleFlags(cmd, &f.ruleFlags)
}

func addFullFlag(cmd *cobra.Command, f *launchFlags, when string) {
	cmd.Flags().BoolVar(&f.full, "full", false, when+"every rule in place of the summary: each path, the filters' wildcards and overrides, what the sandbox does on its own")
}

// ruleFlags are the file and network rules a command line adds to its
// profile: the same flags on attended and unattended commands.
type ruleFlags struct {
	read    []string
	write   []string
	exclude []string
	domains []string
	denied  []string
	listen  []string
	sockets []string
	outside []string
	// base is the folder of a relative path, "" for the current one;
	// source says where the flags are written, "" for the command line.
	base   string
	source string
}

func addRuleFlags(cmd *cobra.Command, f *ruleFlags) {
	cmd.Flags().StringArrayVar(&f.read, "read", nil, "path readable for this launch, replacing an exclude of the profile on that path; a relative path is under the current folder (repeatable)")
	cmd.Flags().StringArrayVar(&f.write, "write", nil, "path writable for this launch, replacing an exclude of the profile on that path; a relative path is under the current folder (repeatable)")
	cmd.Flags().StringArrayVar(&f.exclude, "exclude", nil, "path neither readable nor writable for this launch, replacing an include of the profile on that path; a relative path is under the current folder (repeatable)")
	cmd.Flags().StringArrayVar(&f.domains, "domain", nil, "host, localhost or localhost:PORT reachable for this launch (repeatable)")
	cmd.Flags().StringArrayVar(&f.listen, "listen", nil, "port the command serves on for this launch: PORT, or 0.0.0.0:PORT for other machines too (repeatable)")
	cmd.Flags().StringArrayVar(&f.sockets, "socket", nil, "Unix socket the command may connect to for this launch, by path (the Docker socket); it is readable too (repeatable)")
	cmd.Flags().StringArrayVar(&f.denied, "deny-domain", nil, "host refused for this launch, even when a --domain covers it (repeatable)")
	cmd.Flags().StringArrayVar(&f.outside, "outside-command", nil, "command line the sandboxed command may have run outside its sandbox, typed as it is or through `ateam outside-command`: \"ASKED [=> COMMAND] @ WHERE\", WHERE a profile (a sandbox of its own) or `unsandboxed` (repeatable)")
}

// profile returns the flags as profile entries, to compose on top of the
// named profiles. A path flag is an override line of the launch's own
// filters, which use the profiles'.
func (f *ruleFlags) profile() runtime.ProfileConfig {
	prof := runtime.ProfileConfig{Domains: f.domains, DenyDomains: f.denied, Listen: f.listen, OutsideCommands: f.outside}
	source := f.source
	if source == "" {
		source = "command line"
	}
	for _, path := range f.sockets {
		prof.Sockets = append(prof.Sockets, flagPathIn(f.base, path))
	}
	for _, flag := range []struct {
		kind  string
		paths []string
	}{{sandboxpolicy.LaunchRead, f.read}, {sandboxpolicy.LaunchWrite, f.write}, {sandboxpolicy.LaunchExclude, f.exclude}} {
		for _, path := range flag.paths {
			prof.Extra = append(prof.Extra, sandboxpolicy.LaunchRule{Kind: flag.kind, Path: flagPathIn(f.base, path), Source: source, Flag: "--" + flag.kind + " " + path})
		}
	}
	return prof
}

// flagPath resolves a path of the command line: "~" is the home, and a
// relative path is under the current folder, as in a shell (in a profile's
// filter "./x" is under the folder granted to the launch). The current
// folder is taken where it really is, as the granted folder is.
func flagPath(path string) string { return flagPathIn("", path) }

// flagPathIn is flagPath with a relative path under base, "" for the
// current folder.
func flagPathIn(base, path string) string {
	if strings.HasPrefix(path, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			if expanded, err := sandboxpolicy.ExpandPath(path, home); err == nil {
				return expanded
			}
		}
	}
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	if base != "" {
		return filepath.Join(base, path)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = resolved
	}
	return filepath.Join(cwd, path)
}

// extraRule is a path ateam's configuration adds to a launch (an agent's
// rw_paths, sandbox_extra): "~" is the home.
func extraRule(kind, path, source string) sandboxpolicy.LaunchRule {
	if home, err := os.UserHomeDir(); err == nil {
		if expanded, err := sandboxpolicy.ExpandPath(path, home); err == nil {
			path = expanded
		}
	}
	return sandboxpolicy.LaunchRule{Kind: kind, Path: path, Source: source}
}

// launchMode is what a launch runs.
type launchMode int

const (
	modeRun   launchMode = iota // the profile's command, or the one given
	modeShell                   // the user's shell
	modeChat                    // the profile's agent, attended
	modeExec                    // the profile's agent, unattended: planned here to be shown, run by the runner
)

// launchActions name the modes as {{ACTION}} gives them. An unattended
// run is planned before its action is known: none.
var launchActions = map[launchMode]string{modeRun: "run", modeShell: "shell", modeChat: "chat"}

// launchModes are the kinds of launch by the command that makes one.
var launchModes = map[string]launchMode{"run": modeRun, "shell": modeShell, "chat": modeChat, "exec": modeExec}

// launchPlan is a resolved launch: what runs, where, under which rules.
type launchPlan struct {
	mode launchMode
	cfg  *runtime.Config
	prof *runtime.ProfileConfig
	// vars are the {{VAR}} values of the launch.
	vars runner.TemplateVars
	// current is prof before what ateam adds for the agent: what `current`
	// is in the place of an outside command.
	current   runtime.ProfileConfig
	agentCfg  *runtime.AgentConfig
	container *runtime.ContainerConfig
	argv      []string // the command, before any sandbox wrapper
	grantDir  string   // the folder the sandbox makes writable
	ateamHome string
	policy    *sandboxpolicy.Policy // nil without a sandbox backend
	// silent keeps the backend's own messages off the terminal: for a
	// launch whose output is a report of its own.
	silent bool
	files  []string // profile files named by path
	// outside lists the commands the sandboxed command may have run with
	// no sandbox (outside_commands); broker serves them, nil without any
	// or without a sandbox.
	outside broker.List
	broker  *outsideBroker
	// vm is the VM the profile gives the launch, nil without one.
	vm *launchVM
	// showPaths: describe lists each path a wildcard rule matched, not
	// their number alone (profile show, profile export).
	showPaths bool
	// What the agent's attended block gives the launch: env (NAME=VALUE)
	// added to the command's environment, the config dir it names (opened
	// in the sandbox, made at launch), and for chat the --settings Claude
	// gets ("" for none).
	env       []string
	configDir string
	settings  string
}

// launchPlaces returns the folder a launch may write (the project root
// when the current folder is inside a project, else the current folder),
// the project's .ateam directory ("" without one) and the config layers.
func launchPlaces() (grantDir, projectDir string, layers []string, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", nil, err
	}
	if resolved, rerr := filepath.EvalSymlinks(cwd); rerr == nil {
		cwd = resolved
	}
	// A layer that does not load is an error: dropped, its profiles would
	// be "unknown" and the launch would run without its rules.
	env, err := lookupEnv()
	if err != nil {
		return "", "", nil, err
	}
	if env == nil {
		return cwd, "", envLayers(nil), nil
	}
	grantDir = cwd
	if env.SourceDir != "" {
		if root, rerr := filepath.EvalSymlinks(env.SourceDir); rerr == nil && sandboxpolicy.Within(cwd, root) {
			grantDir = root
		}
	}
	return grantDir, env.ProjectDir, env.Layers, nil
}

// splitProfileArgs separates profile names from profile files (an entry
// with a path separator or ending in .hcl), made absolute.
func splitProfileArgs(args []string) (order []string, files []string, err error) {
	for _, arg := range args {
		if abs, ok := runtime.ProfileFileArg(arg); ok {
			files = append(files, abs)
			order = append(order, abs)
			continue
		}
		order = append(order, arg)
	}
	return order, files, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// warnProfileOverrides warns of each profile of a file loaded by path that
// another layer defines too: the file adds to it, it is not a new one.
// shown is the file as the warning names it.
func warnProfileOverrides(cfg *runtime.Config, file, shown string) {
	overrides := cfg.ProfileOverrides(file)
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		fmt.Fprintf(os.Stderr, "Warning: %s redeclares profile %q of %s: it adds to that profile instead of defining a new one; rename it (profile save --name)\n",
			shown, name, strings.Join(overrides[name], ", "))
	}
}

// composeLaunch loads the configuration with the launch's profile files
// and composes its profiles and flags into one.
func composeLaunch(f *launchFlags, layers []string) (*runtime.Config, runtime.ProfileConfig, []string, error) {
	order, files, err := splitProfileArgs(f.profiles)
	if err != nil {
		return nil, runtime.ProfileConfig{}, nil, err
	}
	cfg, err := runtime.LoadWithFiles(layers, files)
	if err != nil {
		return nil, runtime.ProfileConfig{}, nil, err
	}
	if f.walks != nil {
		cfg.UseWalks(f.walks)
	}
	unusable := cfg.UnusableProfiles()
	for _, name := range slices.Sorted(maps.Keys(unusable)) {
		fmt.Fprintf(os.Stderr, "Warning: profile %q cannot be used until it is changed: %s\n", name, unusable[name])
	}
	names, _, err := cfg.ExpandProfiles(order)
	if err != nil {
		return nil, runtime.ProfileConfig{}, nil, err
	}
	for _, file := range files {
		warnProfileOverrides(cfg, file, file)
	}
	extra := f.profile()
	extra.Agent, extra.Model = f.agent, f.model
	if f.command != "" {
		extra.Command = strings.Fields(f.command)
	}
	extra.AgentExtraArgs = f.agentArgs
	composed, err := cfg.ComposeProfiles(names, extra)
	return cfg, composed, files, err
}

// planLaunch resolves a launch and checks that its rules can be enforced.
func planLaunch(f *launchFlags, mode launchMode, args []string) (*launchPlan, error) {
	grantDir, projectDir, layers, err := launchPlaces()
	if err != nil {
		return nil, err
	}
	cfg, composed, files, err := composeLaunch(f, layers)
	if err != nil {
		return nil, err
	}
	if f.backend != "" {
		if !runtime.IsSandboxBackend(f.backend) {
			return nil, fmt.Errorf("--backend %q: want %s or %s", f.backend, runtime.ContainerTypeNono, runtime.ContainerTypeFence)
		}
		composed.Container = f.backend
	}
	prof, ac, cc, err := cfg.ResolveComposed(composed)
	if err != nil {
		return nil, err
	}
	current := composed
	if f.noClipboard {
		current.Services = withoutClipboard(current.Services)
	}
	// Under a sandbox backend, an attended agent also needs its own files
	// and API hosts: the agent/<type> profile.
	if mode == modeChat && cc.EnforcesPolicy() {
		if prof, ac, cc, err = cfg.ResolveComposed(cfg.WithAgentProfile(cfg.WithChatProfile(composed), ac.TypeName())); err != nil {
			return nil, err
		}
	}
	if mode == modeExec {
		return planExec(cfg, prof, ac, cc)
	}
	if f.noClipboard {
		if goruntime.GOOS != "darwin" || !cc.EnforcesPolicy() {
			return nil, fmt.Errorf("--no-clipboard closes a system service of macOS, under a sandbox backend: this launch has none to close")
		}
		prof.Services = withoutClipboard(prof.Services)
	}
	if f.reportAllowed && (goruntime.GOOS != "darwin" || cc.Type != runtime.ContainerTypeFence) {
		return nil, fmt.Errorf("--report-allowed has macOS log what an ateam-fence sandbox allows: this launch has none (--profile sandbox/ateam-fence/open, on macOS)")
	}
	plan := &launchPlan{cfg: cfg, mode: mode, prof: prof, current: current, agentCfg: ac, container: cc, grantDir: grantDir, ateamHome: homeDirFlag(), files: files}
	// The project of the launch, nil without one: a Docker place of an
	// outside command is built from it.
	launchEnv, _ := lookupEnv()
	plan.vars = launchTemplateVars(mode, prof, ac, cc, launchEnv, grantDir)
	if plan.argv, err = launchCommand(mode, prof, ac, args, plan.vars); err != nil {
		return nil, err
	}
	if err := plan.planAttended(cfg, mode, projectDir); err != nil {
		return nil, err
	}
	if plan.outside, err = outsideCommands(prof, plan.vars); err != nil {
		return nil, err
	}
	switch sandboxType(cc) {
	case runtime.ContainerTypeNono, runtime.ContainerTypeFence:
		if err := plan.planSandbox(launchEnv, prof.Name, projectDir); err != nil {
			return nil, err
		}
		if f.reportAllowed {
			plan.policy.ReportAllowed = true
			plan.policy.Warnings = append(plan.policy.Warnings, reportAllowedWarning)
		}
	case "inside":
	case "", "none":
		if prof.HasPolicy() {
			return nil, fmt.Errorf("profile %q sets a read or write filter or domains, but its container %q enforces none of them; add a sandbox backend (--profile sandbox/nono/open or sandbox/ateam-fence/open)", prof.Name, cc.Name)
		}
	default:
		return nil, fmt.Errorf("container type %q (container %q) is not supported by chat, run and shell yet; use a nono, ateam-fence or none container", cc.Type, cc.Name)
	}
	resolveEnvTemplates(plan.policy, plan.vars)
	return plan, nil
}

// resolveEnvTemplates resolves {{VAR}} in the values of the variables the
// profiles set (`env`). An unattended run resolves them when it starts,
// with its own values (SandboxContainer.ResolveTemplates).
func resolveEnvTemplates(policy *sandboxpolicy.Policy, vars runner.TemplateVars) {
	if policy == nil {
		return
	}
	for i := range policy.SetEnv {
		policy.SetEnv[i].Value = runner.ResolveTemplateString(policy.SetEnv[i].Value, vars)
	}
}

// reportAllowedWarning is said at a launch with --report-allowed: it is
// wider than its profile.
const reportAllowedWarning = "--report-allowed, a debugging launch: every system service (Mach), system value and kind of system information is open, whatever the profile lists, and macOS logs each one used"

func withoutClipboard(services []string) []string {
	return slices.DeleteFunc(slices.Clone(services), func(group string) bool { return group == "clipboard" })
}

// planSandbox plans what a sandboxed launch gets besides its command: its
// VM, its outside commands and the policy of its sandbox. name is the
// profile's, as the broker logs it.
func (p *launchPlan) planSandbox(env *root.ResolvedEnv, name, projectDir string) error {
	var err error
	if p.vm, err = planLaunchVM(p.cfg, p.prof, p.grantDir); err != nil {
		return err
	}
	if p.outside, err = withVMCommands(p.outside, p.vm); err != nil {
		return err
	}
	current := currentLaunch{prof: &p.current, configDir: p.prof.AgentConfigDir, files: p.files, vars: p.vars}
	if p.broker, p.outside, err = planOutsideBroker(p.cfg, env, p.outside, p.ateamHome, projectDir, p.grantDir, name, current); err != nil {
		return err
	}
	p.policy, err = buildSandboxPolicy(p.cfg, p.prof, p.grantDir, projectDir, p.ateamHome, p.files, p.broker)
	return err
}

// planExec plans an unattended run of the profile's agent, as the runner
// starts one (buildSandboxContainer), for profile show: nothing is made.
func planExec(cfg *runtime.Config, prof *runtime.ProfileConfig, ac *runtime.AgentConfig, cc *runtime.ContainerConfig) (*launchPlan, error) {
	env, err := lookupEnv()
	if err != nil {
		return nil, err
	}
	run := cfg.AgentForRun(prof, ac, runInsideContainer(cc), runtime.ModeUnattended)
	composed := unattendedProfile(env, cfg, prof, &run)
	plan := &launchPlan{cfg: cfg, mode: modeExec, prof: &composed, current: *prof, agentCfg: &run, container: cc, grantDir: env.WorkDir, ateamHome: env.HomeDir,
		vars: launchTemplateVars(modeExec, prof, &run, cc, env, env.WorkDir)}
	dir, err := agentConfigDirPath(&run, env.StateDir())
	if err != nil {
		return nil, err
	}
	if dir != "" {
		plan.env = append(plan.env, agent.ConfigDirEnv(run.TypeName())+"="+dir)
	}
	if !cc.EnforcesPolicy() {
		if cc.Type != "" && cc.Type != "none" {
			return nil, fmt.Errorf("an unattended run under the container %q gets what that container has, not the rules of a sandbox (ISOLATION.md)", cc.Name)
		}
		return plan, nil
	}
	if plan.outside, err = outsideCommands(&composed, plan.vars); err != nil {
		return nil, err
	}
	return plan, plan.planSandbox(env, prof.Name, env.ProjectDir)
}

// planAttended applies the agent's attended block to the launch: its
// config dir is named in the command's environment and opened in the
// sandbox, and a chat with Claude gets its settings and sandbox settings,
// or Claude's sandbox off where it cannot nest. ateam started inside the
// launch runs its agents attended too (runtime.ModeEnv).
func (p *launchPlan) planAttended(cfg *runtime.Config, mode launchMode, projectDir string) error {
	ac := cfg.AgentForRun(nil, p.agentCfg, runInsideContainer(p.container), runtime.ModeAttended)
	p.env = append(p.env, runtime.ModeEnv+"="+runtime.ModeAttended)
	stateDir := projectDir
	if stateDir == "" {
		stateDir = filepath.Join(p.ateamHome, runtime.StateSubdir)
	}
	dir, err := agentConfigDirPath(&ac, stateDir)
	if err != nil {
		return err
	}
	if dir != "" {
		p.configDir = dir
		p.env = append(p.env, agent.ConfigDirEnv(ac.TypeName())+"="+dir)
	}
	// Opened by the agent's profile, which a run or a shell has only when
	// it is listed.
	openConfigDir(p.prof, &ac, dir, mode == modeChat && p.container.EnforcesPolicy())
	if mode != modeChat || ac.TypeName() != agent.NameClaude {
		return nil
	}
	off := p.container.Launches() || container.IsInContainer()
	r := &runner.AgentExecutor{HomeDir: p.ateamHome, Sandbox: runner.SandboxConfig{
		Settings: ac.Sandbox, AgentSettings: ac.Settings, RWPaths: ac.RWPaths, ROPaths: ac.ROPaths, Denied: ac.DeniedPaths,
	}}
	data, err := r.RenderLaunchSettings(p.grantDir, off)
	switch {
	case err != nil:
		return err
	case data != nil:
		var compact bytes.Buffer
		if err := json.Compact(&compact, data); err != nil {
			return err
		}
		p.settings = compact.String()
	case off:
		p.settings = agent.ClaudeSandboxOff
	}
	return nil
}

// openConfigDir gives the launch's profile the config dir of its agent:
// dir, else the one the environment names, which the CLI then uses. The
// agent/TYPE profile opens it ({{agent.config_dir}}). An agent type without
// such a profile gets it as a path of the launch, when grant is set.
func openConfigDir(prof *runtime.ProfileConfig, ac *runtime.AgentConfig, dir string, grant bool) {
	if dir == "" {
		dir = os.Getenv(agent.ConfigDirEnv(ac.TypeName()))
		if dir == "" {
			return
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	prof.AgentConfigDir = dir
	if prof.FilterAgent == "" && grant {
		prof.Extra = append(prof.Extra, extraRule(sandboxpolicy.LaunchWrite, dir, "agent "+ac.Name+", config_dir"))
	}
}

// configDirNotice says when the environment names another config dir than
// the agent's: the agent's is used.
func configDirNotice(w io.Writer, agentType, dir string) {
	name := agent.ConfigDirEnv(agentType)
	if v := os.Getenv(name); dir != "" && v != "" && v != dir {
		fmt.Fprintf(w, "ateam: %s=%s from the environment is not used: the agent's config_dir is %s\n", name, v, display.TildeHome(dir))
	}
}

// launchTemplateVars are the {{VAR}} values of a launch: those of an
// unattended run that a launch has, without a role, batch, exec id or
// output folder.
func launchTemplateVars(mode launchMode, prof *runtime.ProfileConfig, ac *runtime.AgentConfig, cc *runtime.ContainerConfig, env *root.ResolvedEnv, grantDir string) runner.TemplateVars {
	vars := runner.TemplateVars{
		Action: launchActions[mode], Timestamp: time.Now().Format(display.TimestampFormat),
		Profile: prof.Name, Agent: ac.Name, Model: prof.Model, Effort: prof.Effort, ContainerType: cc.Type,
		ProjectFullPath: grantDir, SandboxRefusalTag: sandboxRefusalTag(cc.Type),
	}
	if env != nil && env.ProjectDir != "" {
		vars.ProjectName, vars.ProjectFullPath = env.ProjectName, filepath.Dir(env.ProjectDir)
	}
	vars.ProjectDir = filepath.Base(vars.ProjectFullPath)
	return vars
}

// launchCommand returns what a mode runs. The profile's agent_extra_args
// and command resolve {{VAR}} as an unattended run's arguments do; the
// arguments typed after -- are used as they are.
func launchCommand(mode launchMode, prof *runtime.ProfileConfig, ac *runtime.AgentConfig, args []string, vars runner.TemplateVars) ([]string, error) {
	switch mode {
	case modeShell:
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		return append([]string{shell}, args...), nil
	case modeChat:
		command := ac.Command
		if command == "" {
			command = agent.DefaultCommand(ac.TypeName())
		}
		if command == "" {
			return nil, fmt.Errorf("agent %q (type %q) has no CLI to chat with", ac.Name, ac.TypeName())
		}
		argv := []string{command}
		if prof.Model != "" {
			argv = append(argv, "--model", prof.Model)
		}
		argv = append(argv, runner.ResolveTemplateArgs(prof.AgentExtraArgs, vars)...)
		return append(argv, args...), nil
	}
	if len(prof.Command) > 0 {
		return append(runner.ResolveTemplateArgs(prof.Command, vars), args...), nil
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("nothing to run: profile %q saves no command; give one after --", prof.Name)
	}
	return args, nil
}

// sandboxType returns the container type a launch applies. Inside a
// sandbox or container already in place, a sandbox backend is not started
// again (it cannot nest): the outer one is the boundary, and its rules
// apply, not the profile's.
func sandboxType(cc *runtime.ContainerConfig) string {
	if cc.EnforcesPolicy() && container.IsInContainer() {
		fmt.Fprintf(os.Stderr, "ateam: already inside a sandbox (%s): container %q is not started again, the outer rules apply\n", container.IsolationSource(), cc.Name)
		return "inside"
	}
	return cc.Type
}

// buildSandboxPolicy turns a composed profile into the policy of one
// launch, attended or not: the same rules either way.
func buildSandboxPolicy(cfg *runtime.Config, prof *runtime.ProfileConfig, grantDir, projectDir, ateamHome string, files []string, outside *outsideBroker) (*sandboxpolicy.Policy, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var connect []sandboxpolicy.SocketEntry
	for _, path := range prof.Sockets {
		connect = append(connect, sandboxpolicy.SocketEntry{Path: path, Source: prof.EntryOrigin("sockets", path)})
	}
	var env []sandboxpolicy.EnvEntry
	for _, entry := range prof.Env {
		env = append(env, sandboxpolicy.EnvEntry{Entry: entry, Source: prof.EntryOrigin("env", entry)})
	}
	// A profile's VM: its Docker is reached like any socket a profile
	// lists. The VM itself is made and started by the caller.
	machine, err := planLaunchVM(cfg, prof, grantDir)
	if err != nil {
		return nil, err
	}
	connect, env, extra := machine.grant(connect, env, prof.Extra)
	domains, vmPorts := machine.reachPorts(prof.Domains)
	policy, err := sandboxpolicy.Build(sandboxpolicy.Input{
		Name: prof.Name, Home: home, WorkDir: grantDir, Backend: cfg.Containers[prof.Container].Type,
		Filters: cfg.FilterSource(), Profiles: prof.FilterUses, Extra: extra,
		Agent: prof.FilterAgent, AddAgent: prof.FilterAgentAdded, AgentDir: prof.AgentConfigDir,
		MaxPaths: prof.WildcardMaxPaths, MaxEntries: prof.WildcardMaxEntries,
		Domains: domains, Deny: prof.DenyDomains, Listen: prof.Listen, Services: prof.Services, Sysctls: prof.Sysctls, SystemInfo: prof.SystemInfo,
		OpenAteam: prof.AteamFiles == "open",
		AteamHome: ateamHome, ProjectDir: projectDir, ProfileFiles: launchProfileFiles(files),
		Sockets: outside.sockets(), SocketWhy: "the command broker of this launch", Connect: connect, Env: env,
		Shims: outside.shimDir(), ShimTarget: shimTarget(outside), Environ: os.Getenv,
	})
	if err != nil {
		return nil, err
	}
	if len(vmPorts) > 0 {
		policy.Warnings = append(policy.Warnings, fmt.Sprintf("the command reaches %s of this machine: the ports its VM %s publishes here, opened for it without a line in `domains`, since a port ateam chooses differs from one folder to the next", strings.Join(vmPorts, ", "), machine.name))
	}
	if drift := policy.Drift(installedBackend(policy.Backend), cfg.FilterSource(), goruntime.GOOS); drift != "" {
		policy.Warnings = append(policy.Warnings, drift)
	}
	return policy, checkShimTarget(policy, outside)
}

// launchProfileFiles are the profile files a launch was given by path:
// its own, and those of the command line of this process (an unattended
// command names them the same way).
func launchProfileFiles(files []string) []string {
	all := slices.Concat(files, runtime.ProfileFiles())
	slices.Sort(all)
	return slices.Compact(all)
}

// installedBackend says which version of a backend a launch would start;
// a variable, so tests do not depend on the nono of the machine. Each
// backend is asked once per process: a launch builds a policy for itself
// and one per place of its outside commands.
var installedBackend = func() func(string) sandboxpolicy.Installed {
	var mu sync.Mutex
	asked := map[string]sandboxpolicy.Installed{}
	return func(backend string) sandboxpolicy.Installed {
		mu.Lock()
		defer mu.Unlock()
		in, ok := asked[backend]
		if !ok {
			nono, _ := exec.LookPath("nono")
			in = sandboxpolicy.InstalledBackend(backend, nono)
			asked[backend] = in
		}
		return in
	}
}()

// sandboxStateDir holds the backend profiles of launches.
func sandboxStateDir(ateamHome string) string {
	return filepath.Join(ateamHome, runtime.StateSubdir, "sandbox")
}

const sandboxProfileKeep = 7 * 24 * time.Hour

func pruneSandboxProfiles(dir string) {
	entries, _ := filepath.Glob(filepath.Join(dir, "profile.*.json"))
	for _, file := range entries {
		if info, err := os.Stat(file); err == nil && time.Since(info.ModTime()) > sandboxProfileKeep {
			_ = os.Remove(file)
		}
	}
}

// writeNonoProfile renders a policy with what the installed nono applies
// on its own, writes it to profileFile and returns the nono binary.
func writeNonoProfile(ctx context.Context, policy *sandboxpolicy.Policy, containerName, profileFile string) (string, error) {
	nono, err := exec.LookPath("nono")
	if err != nil {
		return "", fmt.Errorf("container %q needs nono, which is not in PATH (https://nono.sh): %w", containerName, err)
	}
	info, err := sandboxpolicy.QueryNono(ctx, nono)
	if err != nil {
		return "", err
	}
	prof, err := sandboxpolicy.RenderNono(policy, info, goruntime.GOOS)
	if err != nil {
		return "", err
	}
	return nono, sandboxpolicy.WriteNonoProfile(ctx, nono, prof, profileFile)
}

// wrapped returns the full command line of the plan: under a sandbox
// backend, the backend's command around argv, with its profile written to
// profileFile.
func (p *launchPlan) wrapped(ctx context.Context, profileFile string) ([]string, error) {
	argv := slices.Clone(p.argv)
	// A command that is itself a shim of the launch (`ateam run -- ps
	// aux`, or `sandbox-refusals`, a name only an entry gives) keeps its
	// name: it is found through PATH, where the shims come first. With its
	// full path it would be the real program, inside the sandbox; a name
	// that is no program here would not be found at all.
	if p.policy == nil || p.broker == nil || !slices.Contains(p.broker.names, argv[0]) {
		binary, err := exec.LookPath(argv[0])
		if err != nil {
			return nil, fmt.Errorf("%s not found in PATH: %w", argv[0], err)
		}
		argv[0] = binary
	}
	if p.settings != "" && !slices.Contains(argv, "--settings") {
		argv = slices.Insert(argv, 1, "--settings", p.settings)
	}
	if p.policy == nil {
		return argv, nil
	}
	prefix, err := sandboxPrefix(ctx, p.policy, p.container, profileFile, p.silent, append(p.broker.env(), p.env...), p.broker.shimDir(), argv)
	if err != nil {
		return nil, err
	}
	return append(prefix, argv...), nil
}

// sandboxPrefix writes the backend's profile of a policy to profileFile
// and returns the command line that runs a command under it, up to the
// command. silent keeps nono's own messages off the terminal; fence prints
// none. env, as NAME=VALUE, is added to the command's environment, the
// policy's DropEnv removed from it, and pathFirst, when given, put first
// in its PATH.
func sandboxPrefix(ctx context.Context, policy *sandboxpolicy.Policy, cc *runtime.ContainerConfig, profileFile string, silent bool, env []string, pathFirst string, argv []string) ([]string, error) {
	var inner []string
	if len(policy.DropEnv) > 0 {
		inner = append(inner, "/usr/bin/env")
		for _, name := range policy.DropEnv {
			inner = append(inner, "-u", name)
		}
	}
	if pathFirst != "" {
		// PATH is whatever the command is started with (a runner adds to
		// it): it is extended where the command starts, not replaced by a
		// value known here.
		inner = append(inner, "/bin/sh", "-c", `PATH="$0:$PATH" exec "$@"`, pathFirst)
	}
	// The profiles' variables first: one the launch sets itself wins.
	var set []string
	for _, v := range policy.SetEnv {
		set = append(set, v.Name+"="+v.Value)
	}
	if err := prepareDockerConfig(policy); err != nil {
		return nil, err
	}
	prefix, err := backendPrefix(ctx, policy, cc, profileFile, silent, append(set, env...))
	if err != nil {
		return nil, err
	}
	return append(prefix, inner...), nil
}

func backendPrefix(ctx context.Context, policy *sandboxpolicy.Policy, cc *runtime.ContainerConfig, profileFile string, silent bool, env []string) ([]string, error) {
	if cc.Type == runtime.ContainerTypeFence {
		ateam, err := writeFenceConfig(policy, profileFile, cc.Strict)
		if err != nil {
			return nil, err
		}
		start := sandboxpolicy.FenceStartOf(policy, goruntime.GOOS)
		start.RefusalTag = sandboxRefusalTag(cc.Type)
		prefix := sandboxpolicy.FencePrefix(ateam, profileFile, policy.WorkDir, start)
		var flags []string
		for _, entry := range env {
			flags = append(flags, "--env", entry)
		}
		// Before the "--" that ends fence-exec's own arguments.
		return slices.Insert(prefix, len(prefix)-1, flags...), nil
	}
	nono, err := writeNonoProfile(ctx, policy, cc.Name, profileFile)
	if err != nil {
		return nil, err
	}
	// The prefix ends with `env NAME=VALUE`: more of them follow.
	return append(sandboxpolicy.NonoPrefix(nono, profileFile, policy.WorkDir, silent, policy.WorkDirAccess() != "none"), env...), nil
}

// print prints the plan by sections, or with full every rule of it.
func (p *launchPlan) print(w io.Writer, full bool) {
	if full {
		p.showPaths = true
		p.describe(w)
		return
	}
	p.summarize(w)
	p.summarizeWarnings(w)
}

// describe prints every rule of the plan, as the backend gets it, with
// where it comes from, and what the rules leave open.
func (p *launchPlan) describe(w io.Writer) {
	fmt.Fprintf(w, "profile    %s\n", p.prof.Name)
	fmt.Fprintf(w, "container  %s (%s)\n", p.container.Name, p.container.Type)
	if len(p.env) > 0 {
		fmt.Fprintf(w, "env        set: %s (attended launch)\n", strings.Join(p.env, ", "))
	}
	if p.policy == nil {
		fmt.Fprintln(w, "sandbox    none: the command runs with your own access")
		if len(p.outside) > 0 {
			fmt.Fprintln(w, "outside    not needed: without a sandbox every command already runs outside")
		}
		return
	}
	fmt.Fprintf(w, "folder     %s (the folder granted to the launch: ./ in a filter)\n", p.policy.WorkDir)
	printRules(w, "writable  ", p.policy.Write)
	printRules(w, "readable  ", p.policy.Read)
	printRules(w, "link      ", p.policy.Links)
	printRules(w, "excluded  ", p.policy.Exclude)
	switch p.policy.ReadRoot {
	case "closed":
		fmt.Fprintf(w, "reading    closed by default: exclude / (%s)\n", p.policy.ReadRootBy)
	case "open":
		fmt.Fprintf(w, "reading    open by default: include / (%s)\n", p.policy.ReadRootBy)
	default:
		fmt.Fprintf(w, "reading    left to %s: the read filter has no rule on /\n", p.container.Type)
	}
	if len(p.policy.Stamps) > 0 {
		fmt.Fprintf(w, "backend    %s: what it opens and closes on its own is no rule sent to it (`ateam profile show --full` lists it)\n", stampsText(p.policy.Stamps))
	}
	printWildcards(w, p.policy.Expansions, p.policy.Walk, p.showPaths)
	printFilterNotes(w, p.policy.Flags, p.policy.Replaced, p.policy.Warnings)
	fence := p.container.Type == runtime.ContainerTypeFence
	fmt.Fprintf(w, "network    %s\n", networkSummary(p.policy, fence && goruntime.GOOS == "linux"))
	for _, l := range p.policy.Listen {
		fmt.Fprintf(w, "serves     %s\n", l.Addr())
	}
	if goruntime.GOOS == "darwin" {
		services := "none of " + strings.Join(sandboxpolicy.ServiceGroups(), ", ")
		if len(p.policy.Services) > 0 {
			services = strings.Join(p.policy.Services, ", ")
		}
		fmt.Fprintf(w, "mac_services %s\n", services)
		if len(p.policy.Sysctls) > 0 {
			fmt.Fprintf(w, "mac_sysctls %s\n", strings.Join(p.policy.Sysctls, ", "))
		}
		if len(p.policy.SystemInfo) > 0 {
			fmt.Fprintf(w, "mac_system_info %s\n", strings.Join(p.policy.SystemInfo, ", "))
		}
		if p.policy.ReportAllowed {
			fmt.Fprintln(w, "report_allowed every system service, system value and kind of system information is open, and logged when used (--report-allowed)")
		}
	}
	printRules(w, "read-only ", p.policy.ReadOnly)
	printRules(w, "socket    ", p.policy.Sockets)
	for _, v := range p.policy.SetEnv {
		fmt.Fprintf(w, "env        %s=%s (%s)\n", v.Name, v.Value, v.Source)
	}
	if len(p.policy.DropEnv) > 0 {
		fmt.Fprintf(w, "env        removed: %s (a terminal multiplexer, closed)\n", strings.Join(p.policy.DropEnv, ", "))
	}
	if p.vm != nil {
		fmt.Fprintf(w, "vm         %s\n", p.vm.describe())
	}
	describeOutside(w, p.outside, p.policy)
	if p.broker != nil {
		for _, where := range slices.Sorted(maps.Keys(p.broker.places)) {
			place := p.broker.places[where]
			if place.vm != nil {
				fmt.Fprintf(w, "outside in %s: vm %s\n", where, place.vm.describe())
			}
			if place.docker != nil {
				fmt.Fprintf(w, "outside in %s: a %s container; the project is in it as that container mounts it\n", where, place.container.Type)
				continue
			}
			fmt.Fprintf(w, "outside in %s: its own %s sandbox; writable %s; network %s\n", where, place.container.Type,
				strings.Join(pathsOfRules(place.policy.Write), ", "),
				networkSummary(place.policy, place.container.Type == runtime.ContainerTypeFence && goruntime.GOOS == "linux"))
			for _, flag := range place.replacing() {
				fmt.Fprintf(w, "outside in %s: %s\n", where, flag)
			}
			for _, warning := range place.policy.Warnings {
				fmt.Fprintf(w, "WARNING    outside in %s: %s\n", where, warning)
			}
		}
	}
	if p.broker != nil && len(p.broker.names) > 0 {
		fmt.Fprintf(w, "shims      %s (first in PATH: the listed command lines run outside, any other in place)\n", strings.Join(p.broker.names, ", "))
	}
	if fence {
		for _, note := range sandboxpolicy.FenceNotes(goruntime.GOOS) {
			fmt.Fprintf(w, "note       %s\n", note)
		}
		if goruntime.GOOS == "linux" {
			printRules(w, "sealed    ", p.policy.Sealed)
		}
		printRules(w, "NOT ENFORCED (does not exist yet, can be created)", sandboxpolicy.FenceGaps(p.policy, goruntime.GOOS))
	}
}

// launchFilters is what the filters of a composed profile are made of.
func launchFilters(p *runtime.ProfileConfig) sandboxpolicy.Launch {
	return sandboxpolicy.Launch{Profiles: p.FilterUses, Agent: p.FilterAgent, AddAgent: p.FilterAgentAdded, AgentDir: p.AgentConfigDir, Extra: p.Extra,
		MaxPaths: p.WildcardMaxPaths, MaxEntries: p.WildcardMaxEntries}
}

// printFilterNotes prints what the filters of a launch say beside its
// rules: each path flag with the absolute path it resolved to and the
// rules it replaced, every other rule an override replaced with the
// override (the agent's profile, a profile's override line, a path of
// ateam's configuration), and the warnings.
// printWildcards prints what the wildcard rules of a launch became: each
// rule with the number of paths it matched (with paths, each path), then
// what the walk cost.
func printWildcards(w io.Writer, expansions []sandboxpolicy.Expansion, walk sandboxpolicy.WalkStats, paths bool) {
	if len(expansions) == 0 {
		return
	}
	for _, e := range expansions {
		matched := fmt.Sprintf("%d paths", len(e.Paths))
		switch len(e.Paths) {
		case 0:
			matched = "matches nothing now"
		case 1:
			matched = "1 path"
		}
		fmt.Fprintf(w, "wildcard   %s (%s): %s\n", e.Rule, e.Where, matched)
		if paths {
			for _, path := range e.Paths {
				fmt.Fprintf(w, "             %s\n", path)
			}
		}
	}
	fmt.Fprintf(w, "walk       %d entries visited in %s for %d wildcard rules, %d paths; a wildcard covers what exists now, not what is created later\n",
		walk.Entries, walk.Elapsed.Round(time.Millisecond), walk.Rules, walk.Paths)
}

func printFilterNotes(w io.Writer, flags []sandboxpolicy.AppliedFlag, replaced []sandboxpolicy.Replacement, warnings []string) {
	for _, flag := range flags {
		replaced := "replaces no rule"
		if len(flag.Replaced) > 0 {
			replaced = "replaces " + strings.Join(flag.Replaced, ", ")
		}
		resolved := ""
		if !strings.HasSuffix(flag.Flag, " "+flag.Path) {
			resolved = " = " + flag.Path
		}
		fmt.Fprintf(w, "flag       %s%s: %s\n", flag.Flag, resolved, replaced)
	}
	for _, r := range replaced {
		if !r.Flag {
			fmt.Fprintf(w, "override   %s: replaces %s (%s)\n", r.By, r.Rule, r.Where)
		}
	}
	for _, warning := range warnings {
		fmt.Fprintf(w, "WARNING    %s\n", warning)
	}
}

// warnFilters says on w what a launch that prints no summary must still
// show: the warnings of the filters, and for an unattended run (all) every
// rule an override replaced: nobody typed the paths ateam's configuration
// gives it (rw_paths, sandbox_extra), nor read a summary.
func warnFilters(w io.Writer, policy *sandboxpolicy.Policy, all bool) {
	for _, r := range policy.Replaced {
		if all {
			fmt.Fprintf(w, "ateam: %s replaces %s (%s)\n", r.By, r.Rule, r.Where)
		}
	}
	for _, warning := range policy.Warnings {
		fmt.Fprintf(w, "ateam: warning: %s\n", warning)
	}
}

// warnPlaces says the warnings of the filters of each place an outside
// command runs in: a place has a profile and a policy of its own.
func warnPlaces(w io.Writer, outside *outsideBroker) {
	if outside == nil {
		return
	}
	for _, where := range slices.Sorted(maps.Keys(outside.places)) {
		if place := outside.places[where]; place.policy != nil {
			for _, warning := range place.policy.Warnings {
				fmt.Fprintf(w, "ateam: warning: outside in %s: %s\n", where, warning)
			}
		}
	}
}

// networkSummary says what a policy reaches. privateLocalhost is a backend
// that gives the sandbox a localhost of its own (fence on Linux): there
// the host's localhost is only what the policy lists.
func networkSummary(p *sandboxpolicy.Policy, privateLocalhost bool) string {
	if p.NetworkClosed() || len(p.Domains) == 0 && !p.HostLocalhost && len(p.HostPorts) == 0 {
		return "closed"
	}
	parts := slices.Clone(p.Domains)
	switch {
	case privateLocalhost:
		for _, port := range p.HostPorts {
			parts = append(parts, fmt.Sprintf("localhost:%d", port))
		}
	case p.LocalhostOpen():
		parts = append(parts, "localhost (any local port)")
	default:
		for _, port := range p.HostPorts {
			parts = append(parts, fmt.Sprintf("localhost:%d", port))
		}
	}
	out := strings.Join(parts, ", ")
	if len(p.DeniedDomains) > 0 {
		out += "; refused: " + strings.Join(p.DeniedDomains, ", ")
	}
	return out
}

// describeOutside prints the commands a launch may have run with no
// sandbox, both sides of each, and the warnings about them.
func describeOutside(w io.Writer, list broker.List, policy *sandboxpolicy.Policy) {
	for _, entry := range list {
		fmt.Fprintf(w, "outside    %s (%s)\n", entry.Text, entry.Source)
	}
	for _, warning := range outsideWarnings(list, policy) {
		fmt.Fprintf(w, "WARNING    %s\n", warning)
	}
}

func pathsOfRules(rules []sandboxpolicy.Rule) []string {
	paths := make([]string, len(rules))
	for i, r := range rules {
		paths[i] = r.Path
	}
	return paths
}

func printRules(w io.Writer, label string, rules []sandboxpolicy.Rule) {
	for _, r := range rules {
		from := r.Source
		if r.Reason != "" {
			from += ": " + r.Reason
		}
		fmt.Fprintf(w, "%s %s (%s)\n", label, r.Path, from)
	}
}

// shellSafe reports whether r needs no quoting in a shell word.
func shellSafe(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:,@+", r)
}

func shellJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = a
		if a == "" || strings.IndexFunc(a, func(r rune) bool { return !shellSafe(r) }) >= 0 {
			quoted[i] = shellQuoteSingle(a)
		}
	}
	return strings.Join(quoted, " ")
}

// launchFiles returns where this process keeps the backend profile of its
// launch and the copy of the git files it guards. Old profiles are pruned.
func launchFiles(ateamHome string) (profileFile, gitBackup string) {
	dir := sandboxStateDir(ateamHome)
	pruneSandboxProfiles(dir)
	return filepath.Join(dir, fmt.Sprintf("profile.%d.json", os.Getpid())), filepath.Join(dir, fmt.Sprintf("git.%d", os.Getpid()))
}

// runLaunch plans a launch and runs it, or with --dry-run prints what it
// would run. Without a sandbox the command replaces this process; under
// one, ateam waits for it to compare the repository's hooks afterwards.
func runLaunch(f *launchFlags, mode launchMode, args []string) error {
	plan, err := planLaunch(f, mode, args)
	if err != nil {
		return err
	}
	profileFile, gitBackup := launchFiles(plan.ateamHome)
	argv, err := plan.wrapped(context.Background(), profileFile)
	if err != nil {
		return err
	}
	if f.dryRun {
		plan.print(os.Stdout, f.full)
		fmt.Println()
		fmt.Println(shellJoin(argv))
		return nil
	}
	configDirNotice(os.Stderr, plan.agentCfg.TypeName(), plan.configDir)
	if plan.configDir != "" {
		// Opened in the sandbox, which on Linux opens only a path that
		// exists; Claude makes it on its own otherwise.
		if err := os.MkdirAll(plan.configDir, 0o700); err != nil {
			return err
		}
	}
	if plan.policy == nil {
		return syscall.Exec(argv[0], argv, append(os.Environ(), plan.env...))
	}
	if err := plan.vm.up(context.Background()); err != nil {
		return err
	}
	plan.vm.tellAgent(plan.policy.WorkDir)
	plan.vm.sayUnseen()
	warnFilters(os.Stderr, plan.policy, false)
	warnPlaces(os.Stderr, plan.broker)
	for _, warning := range outsideWarnings(plan.outside, plan.policy) {
		fmt.Fprintf(os.Stderr, "ateam: %s\n", warning)
	}
	seen := plan.vm.logSize()
	code := runGuarded(argv, plan.policy.WorkDir, gitBackup, plan.broker)
	if plan.vm != nil {
		sayRefused(os.Stderr, "the VM "+plan.vm.name, refusedHosts(plan.vm.logFile(), seen), plan.policy.WorkDir)
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// runGuarded runs argv attached to this terminal, with a git check around
// it and the launch's command broker beside it, and returns its exit code.
func runGuarded(argv []string, workDir, backupDir string, outside *outsideBroker) int {
	check, err := startGitCheck(workDir, backupDir)
	if err == nil {
		err = outside.begin()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ateam: %v\n", err)
		return 1
	}
	defer outside.end(os.Stderr)
	code := runAttached(exec.Command(argv[0], argv[1:]...), func(pid int) { outside.register(pid, "attended") })
	if check.finish(os.Stderr) && code == 0 {
		code = gitCheckExitCode
	}
	return code
}

// runAttached runs cmd on this process's input and outputs and returns
// its exit code. started, when given, gets the PID of the command once it
// runs.
func runAttached(cmd *exec.Cmd, started func(pid int)) int {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// The command shares the terminal: an interrupt reaches it directly.
	// Signals sent to ateam alone are passed on. ateam catches the
	// interrupt and drops it, for the rest of its run: an ignored signal
	// would stay ignored in the command, which Ctrl-C then could not stop.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT, syscall.SIGQUIT)
	forwarded := make(chan os.Signal, 1)
	signal.Notify(forwarded, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(forwarded)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "ateam: %v\n", err)
		return 127
	}
	if started != nil {
		started(cmd.Process.Pid)
	}
	go func() {
		for sig := range forwarded {
			_ = cmd.Process.Signal(sig)
		}
	}()
	if err := cmd.Wait(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		return 1
	}
	return 0
}
