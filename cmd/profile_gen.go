package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ateam/internal/flow"
	"github.com/ateam/internal/prompts"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
	"github.com/spf13/cobra"
)

const (
	// genBaseProfile comes first in a generated profile when the profiles
	// given name no sandbox backend.
	genBaseProfile = "sandbox/ateam-fence/project"
	// genProfileDefault is the profile of the generator's own run.
	genProfileDefault = "profile-gen"
	genAction         = "profile-gen"
	genPromptPath     = "profile_gen"
)

// genSystems are the values of --os.
var genSystems = []string{"darwin", "linux"}

// profileGenOptions are the flags of `ateam profile gen`. launch is the
// generated profile's own content, as for `profile save`; the gen* fields
// are about the generator's run.
type profileGenOptions struct {
	launch     launchFlags
	out        string
	name       string
	force      bool
	printOnly  bool
	fresh      bool
	systems    []string
	probe      bool
	genProfile string
	// genProfileSet: --gen-profile was given, not its default.
	genProfileSet bool
	genAgent      string
	genModel      string
	timeout       string
	prePrompt     string
	postPrompt    string
	dryRun        bool
	verbose       bool
}

var profileGenOpts profileGenOptions

var profileGenCmd = &cobra.Command{
	Use:   "gen [flags] [-- AGENT_ARG...]",
	Short: "Have an agent write the sandbox profile of the current project",
	Long: `Run an agent that reads the project in the current folder and writes a
sandbox profile for it: the profiles it uses (dev/go...), the paths its
tools read and write outside the project, the hosts they reach, and the
commands that run outside the sandbox. The file starts with the agent's
notes, as // comments: a later run reads them back.

The profile is printed on stdout; --out FILE.hcl also writes it. An
existing file is read back as the starting point (--fresh: not); it is
replaced only with --force, and --print-only prints without writing.

The flags --profile, --read, --write, --exclude, --domain, --deny-domain,
--listen, --outside-command, --agent and --model are the generated
profile's, as for 'profile save': the agent keeps them and adds to them.
Without a sandbox in --profile, the profile starts from
sandbox/ateam-fence/project.

The agent runs under --gen-profile (default profile-gen): the project
read-only, no host but the agent's API, web search only. --gen-agent NAME
picks profile-gen/NAME (profile-gen/codex), or profile-gen with that agent
when it is of profile-gen's agent's type. Before writing,
ateam checks that the file loads, holds the flags given, writes only the
attributes a sandbox profile needs, and plans a launch on this machine;
a WARNING names each risky grant.

Example:
  ateam profile gen --out ../myproject.hcl
  ateam profile gen --out ../myproject.hcl --profile dev/github --outside-command "make release @ unsandboxed"
  ateam profile gen --out ../myproject.hcl --force --probe
  ateam profile gen --out ../myproject.hcl --gen-agent codex
  ateam chat --profile ../myproject.hcl`,
	Args: func(cmd *cobra.Command, args []string) error {
		switch dash := cmd.ArgsLenAtDash(); dash {
		case -1:
			return cobra.NoArgs(cmd, args)
		case 0:
			return nil
		default:
			return fmt.Errorf("gen takes no argument; the agent's arguments go after --")
		}
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		profileGenOpts.launch.agentArgs = args
		profileGenOpts.genProfileSet = cmd.Flags().Changed("gen-profile")
		return runProfileGen(&profileGenOpts)
	},
}

func init() {
	f := profileGenCmd.Flags()
	addLaunchFlags(profileGenCmd, &profileGenOpts.launch)
	f.StringVar(&profileGenOpts.out, "out", "", "also write the profile to this FILE.hcl")
	f.StringVar(&profileGenOpts.name, "name", "", "name of the profile (default: the project folder's name)")
	f.BoolVar(&profileGenOpts.force, "force", false, "replace an existing --out file")
	f.BoolVar(&profileGenOpts.printOnly, "print-only", false, "print the profile, write nothing (an existing --out file is still read back)")
	f.BoolVar(&profileGenOpts.fresh, "fresh", false, "do not read an existing --out file back")
	f.StringSliceVar(&profileGenOpts.systems, "os", genSystems, "systems the profile is written for: darwin, linux")
	f.BoolVar(&profileGenOpts.probe, "probe", false, "then run `ateam probe --start-sandbox` on the profile")
	f.StringVar(&profileGenOpts.genProfile, "gen-profile", genProfileDefault, "profile of the generator's own run; it must give a sandbox")
	f.StringVar(&profileGenOpts.genAgent, "gen-agent", "", "agent of the generator's run: picks profile-gen/AGENT, or profile-gen for an agent of its agent's type")
	f.StringVar(&profileGenOpts.genModel, "gen-model", "", "model of the generator's run, replacing its profile's")
	f.StringVar(&profileGenOpts.timeout, "timeout", "", "wall-clock timeout of the generator's run (Go duration, e.g. 10m)")
	addPromptWrapFlags(profileGenCmd, &profileGenOpts.prePrompt, &profileGenOpts.postPrompt)
	f.BoolVar(&profileGenOpts.dryRun, "dry-run", false, "print the generator's prompt and run, run nothing")
	addVerboseFlag(profileGenCmd, &profileGenOpts.verbose)
	profileCmd.AddCommand(profileGenCmd)
}

// validate checks the flags that need nothing loaded.
func (o *profileGenOptions) validate() error {
	if o.force && o.printOnly {
		return fmt.Errorf("--force and --print-only: choose one")
	}
	if o.force && o.out == "" {
		return fmt.Errorf("--force replaces the --out file; there is none")
	}
	if o.out != "" && !strings.HasSuffix(o.out, ".hcl") {
		return fmt.Errorf("--out %s: the file must end in .hcl, so that --profile loads it as a file", o.out)
	}
	if len(o.systems) == 0 {
		return fmt.Errorf("--os: name at least one of %s", strings.Join(genSystems, ", "))
	}
	for _, s := range o.systems {
		if !slices.Contains(genSystems, s) {
			return fmt.Errorf("--os %q: want %s", s, strings.Join(genSystems, ", "))
		}
	}
	if _, files, err := splitProfileArgs(o.launch.profiles); err != nil {
		return err
	} else if len(files) > 0 {
		return fmt.Errorf("a generated profile uses profiles by name, not by file: %s", files[0])
	}
	return nil
}

// genTarget is the --out file: its absolute path and the file it replaces.
type genTarget struct {
	path     string // "" without --out
	exists   bool
	previous string // the existing file, as read back; "" when none or --fresh
}

// readTarget checks the --out file before anything runs: an existing file
// needs --force or --print-only, and holds one profile.
func (o *profileGenOptions) readTarget() (genTarget, error) {
	if o.out == "" {
		return genTarget{}, nil
	}
	path, err := filepath.Abs(o.out)
	if err != nil {
		return genTarget{}, err
	}
	t := genTarget{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	t.exists = true
	if !o.force && !o.printOnly {
		return t, fmt.Errorf("%s exists; --force replaces it, --print-only prints without writing", path)
	}
	if n, err := countProfiles(data, path); err != nil {
		if !o.fresh {
			return t, fmt.Errorf("%s: %w; --fresh writes it again without reading it", path, err)
		}
	} else if n > 1 {
		return t, fmt.Errorf("%s holds %d profiles; profile gen writes a file with one", path, n)
	}
	if !o.fresh {
		t.previous = string(data)
	}
	return t, nil
}

func runProfileGen(o *profileGenOptions) error {
	if err := o.validate(); err != nil {
		return err
	}
	target, err := o.readTarget()
	if err != nil {
		return err
	}
	grantDir, _, layers, err := launchPlaces()
	if err != nil {
		return err
	}
	name := o.name
	if name == "" {
		name = filepath.Base(grantDir)
	}
	if name == "" || strings.ContainsAny(name, " \t\n\"") {
		return fmt.Errorf("profile name %q: no spaces or quotes; --name sets it", name)
	}
	req, err := genRequirements(&o.launch, name, layers, grantDir)
	if err != nil {
		return err
	}
	if err := checkNameFree(layers, name); err != nil {
		return err
	}
	prePrompt, postPrompt, err := prompts.ResolveWrap(o.prePrompt, o.postPrompt)
	if err != nil {
		return err
	}
	env, err := lookupEnv()
	if err != nil {
		return fmt.Errorf("cannot find ateam's user directory: %w", err)
	}

	genProfile, genAgent, err := genRun(req.cfg, o.genProfile, o.genAgent, o.genProfileSet)
	if err != nil {
		return err
	}
	r, blocks, err := buildRunner(env, RunnerSpec{
		Profile:   genProfile,
		Agent:     genAgent,
		Action:    genAction,
		Overrides: RunnerOverrides{Model: o.genModel},
	})
	if err != nil {
		return err
	}
	if blocks.cc == nil || !runtime.IsSandboxBackend(blocks.cc.Type) {
		return fmt.Errorf("--gen-profile %s gives no sandbox (container %q): the generator reads the project and must run in a sandbox", genProfile, containerName(blocks.cc))
	}

	facts := hostFacts(runHostCommand)
	contextText := genContext(genContextInput{
		req: req, name: name, target: target, systems: o.systems, grantDir: grantDir,
		catalog: profileCatalog(req.cfg, genProfile), facts: facts,
	})

	timeoutOverride, err := parseTimeoutFlag(o.timeout)
	if err != nil {
		return err
	}
	timeout := timeoutOverride
	if env.HasProject() {
		timeout = env.Config.Exec.EffectiveTimeout(timeoutOverride)
	}
	opts := runner.RunOpts{Action: genAction, WorkDir: env.WorkDir, Verbose: o.verbose, TimeoutMin: timeout}
	bundle := flow.PromptBundle{
		Name:   genAction,
		Action: genAction,
		Prompt: prompts.PromptFile{Path: genPromptPath, PrePrompt: prePrompt, PostPrompt: postPrompt},
		RunOpts: func(flow.RuntimeEnv) runner.RunOpts {
			return opts
		},
		BaseVars: env.BuildAssemblerVars(genPromptPath, "", genAction),
		Dynamics: prompts.PromptDynamic{
			// The root _pre.context.md asks for it; it is empty without a role.
			"project_info": prompts.ProjectInfoDynamic(env, "", genAction),
			"profile_gen_context": func(prompts.ResolveContext, ...string) (string, error) {
				return contextText, nil
			},
		},
	}

	if o.dryRun {
		prompt, err := bundle.ResolvePreview(env, env.WorkDir)
		if err != nil {
			return err
		}
		// The prompt in full: what ateam gathered is the point of a dry run.
		if err := printExecDryRun(r, env, blocks, "", "", genAction, ""); err != nil {
			return err
		}
		fmt.Printf("\n╔══ prompt ══╗\n\n%s\n╚══ prompt ══╝\n", prompt)
		return nil
	}

	db, err := openStateDB(env)
	if err != nil {
		return err
	}
	defer db.Close()
	r.CallDB = db
	ctx, stop := cmdContext()
	defer stop()
	fmt.Fprintf(os.Stderr, "ateam: profile gen: %s reads %s\n", r.Profile, grantDir)
	res := flow.RunBundle(bundle, flow.RuntimeEnv{Executor: r, WorkDir: env.WorkDir, Action: genAction}, flow.RunCtx{
		Ctx:      ctx,
		DB:       db,
		Resolved: env,
		Reporter: flow.MultiReporter{
			// Everything but the profile goes to stderr: stdout is the file.
			&flow.StdoutReporter{Stream: true, SuppressBundleEnd: true, Out: os.Stderr},
			&flow.BundleLogReporter{},
		},
	})
	if res.Summary == nil {
		if res.Flow.Err != nil {
			return res.Flow.Err
		}
		return fmt.Errorf("internal: flow.RunBundle returned no Summary")
	}
	result := *res.Summary
	printExecSummary(result)
	if result.Err != nil {
		// Why the agent stopped is in its own output, as `exec` shows it.
		if data, err := os.ReadFile(result.StderrFilePath); err == nil && len(data) > 0 {
			fmt.Fprintf(os.Stderr, "\nateam: profile gen: the agent's stderr (%s):\n%s", result.StderrFilePath, data)
		}
		return &ExitError{Code: result.ExitCode}
	}
	if reason, failed := genAgentError(result.Output); failed {
		return fmt.Errorf("the agent could not read the project, nothing written: %s", reason)
	}
	return o.finish(extractGenFile(result.Output), req, layers, target)
}

// finish checks the agent's answer, prints it and writes it.
func (o *profileGenOptions) finish(answer string, req *genRequired, layers []string, target genTarget) error {
	scratch, err := os.CreateTemp("", "ateam-profile-gen-*.hcl")
	if err != nil {
		return err
	}
	defer os.Remove(scratch.Name())
	_, err = scratch.WriteString(answer)
	if cerr := scratch.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	warnings, err := checkGenerated(answer, scratch.Name(), req, layers)
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nateam: profile gen: the agent's answer, not written:\n%s\n", answer)
		return fmt.Errorf("the generated profile is refused: %w", err)
	}
	fmt.Print(answer)
	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "WARNING: profile gen: %s\n", w)
	}
	checkFile := scratch.Name()
	if target.path != "" && !o.printOnly {
		if err := writeGenerated(target, answer); err != nil {
			return err
		}
		checkFile = target.path
		fmt.Fprintf(os.Stderr, "ateam: profile gen: wrote %s\n", target.path)
	}
	probe := []string{"ateam", "probe", "--start-sandbox", "--profile", checkFile}
	if !o.probe {
		if checkFile == target.path {
			fmt.Fprintf(os.Stderr, "ateam: check it from inside the sandbox: %s\n", shellJoin(probe))
		}
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "ateam: %s\n", shellJoin(probe))
	cmd := exec.Command(self, probe[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	err = cmd.Run()
	// The probe exits 1 when a row needs a look: the profile is written all
	// the same, and the exit code says the probe's verdict.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		state := "printed, not written"
		if checkFile == target.path {
			state = "written"
		}
		fmt.Fprintf(os.Stderr, "ateam: profile gen: the probe found rows to look at (RISK, UNMET above); the profile is %s\n", state)
		return &ExitError{Code: exitErr.ExitCode()}
	}
	return err
}

// genRun picks the profile of the generator's run and the agent put on top
// of it ("" for the profile's own). Without --gen-agent: --gen-profile.
// With it: profile-gen/AGENT when that profile exists; else profile-gen,
// for its own agent or another of the same type (its agent_extra_args are
// written for that type).
func genRun(cfg *runtime.Config, genProfile, genAgent string, profileSet bool) (profile, agent string, err error) {
	if genAgent == "" {
		return genProfile, "", nil
	}
	if profileSet {
		return "", "", fmt.Errorf("--gen-agent and --gen-profile: choose one (--gen-agent %s picks %s/%s)", genAgent, genProfileDefault, genAgent)
	}
	ac, ok := cfg.Agents[genAgent]
	if !ok {
		return "", "", fmt.Errorf("--gen-agent %s: no such agent", genAgent)
	}
	if _, ok := cfg.Profiles[genProfileDefault+"/"+genAgent]; ok {
		return genProfileDefault + "/" + genAgent, "", nil
	}
	base := cfg.Profiles[genProfileDefault]
	if base.Agent == genAgent {
		return genProfileDefault, "", nil
	}
	if own, ok := cfg.Agents[base.Agent]; ok && own.TypeName() == ac.TypeName() {
		return genProfileDefault, genAgent, nil
	}
	return "", "", fmt.Errorf("--gen-agent %s: no profile %s/%s, and %s is a %s agent where %s runs %s; declare one:\n"+
		"  profile %q {\n    use   = [\"sandbox/ateam-fence/readonly\"]\n    agent = %q\n  }",
		genAgent, genProfileDefault, genAgent, genAgent, ac.TypeName(), genProfileDefault, base.Agent,
		genProfileDefault+"/"+genAgent, genAgent)
}

// writeGenerated writes the file through a scratch file in its folder,
// and prints a diff on stderr when it replaces one.
func writeGenerated(t genTarget, content string) error {
	part := t.path + ".part"
	if err := os.WriteFile(part, []byte(content), 0o600); err != nil {
		return err
	}
	if t.exists {
		printDiff(t.path, part)
	}
	if err := os.Rename(part, t.path); err != nil {
		os.Remove(part)
		return err
	}
	return nil
}

// printDiff prints `diff -u OLD NEW` on stderr, when diff is installed.
func printDiff(oldFile, newFile string) {
	diff, err := exec.LookPath("diff")
	if err != nil {
		fmt.Fprintf(os.Stderr, "ateam: profile gen: replacing %s (no diff command to show the changes)\n", oldFile)
		return
	}
	var out bytes.Buffer
	cmd := exec.Command(diff, "-u", "--label", oldFile, "--label", oldFile+" (new)", oldFile, newFile)
	cmd.Stdout = &out
	_ = cmd.Run() // exit 1: the files differ
	if out.Len() == 0 {
		fmt.Fprintf(os.Stderr, "ateam: profile gen: %s is unchanged\n", oldFile)
		return
	}
	fmt.Fprintf(os.Stderr, "ateam: profile gen: changes to %s:\n%s", oldFile, out.String())
}

func containerName(cc *runtime.ContainerConfig) string {
	if cc == nil {
		return "none"
	}
	return cc.Name
}
