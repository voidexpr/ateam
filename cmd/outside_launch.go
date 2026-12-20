package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/container"
	"github.com/ateam/internal/root"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/secret"
	"github.com/spf13/cobra"
)

// outsideBroker is the command broker of one sandboxed launch: the
// outside commands of its profile, where the broker listens and which
// processes it serves. It is planned with the launch, which has no side
// effect (a dry run plans one too), and started when a command starts.
//
// One per rendered sandbox profile: an attended launch has one; an
// unattended command has one per runner, shared by that runner's runs.
// A nil *outsideBroker is a launch without outside commands.
type outsideBroker struct {
	list     broker.List
	stateDir string // the state folder of the launch, closed to the sandbox
	dir      string // this broker's folder in it
	socket   string
	// places are the sandboxes the commands of the list run in, by the
	// Where of their entries. An unsandboxed entry has none.
	places map[string]*outsidePlace
	// names are the shims of the launch: links to ateam in shimDir.
	names    []string
	instance string
	profile  string
	workDir  string
	// vars are the launch's {{VAR}} values (currentLaunch.vars).
	vars runner.TemplateVars
	// owns reports whether a direct child of this process is a sandboxed
	// command of this broker, and names it for the log.
	owns func(pid int) (label string, ok bool)

	start sync.Once
	err   error
	b     *broker.Broker
	log   *os.File

	mu       sync.Mutex
	children map[int]string // attended: the commands this launch started
}

// outsideSeq numbers the brokers one process plans.
var outsideSeq atomic.Int64

// outsideStateDir is where a launch keeps what only ateam uses: the
// project's .ateam/state, else the user directory's sandbox state. Both
// are closed to a sandboxed command.
func outsideStateDir(ateamHome, projectDir string) string {
	if projectDir != "" {
		return filepath.Join(projectDir, "state")
	}
	return sandboxStateDir(ateamHome)
}

// planOutsideBroker returns the broker of a launch with these outside
// commands, nil without any, and the commands it serves. Nothing is
// created.
//
// A Unix socket path is short (about 100 bytes): for a project deep in
// the tree the broker's files go to the user directory instead. Where
// that is too deep as well, a launch whose only outside command is the
// built-in ps goes on without it, and says so: every launch has that
// entry on macOS, and none must fail for it.
func planOutsideBroker(cfg *runtime.Config, env *root.ResolvedEnv, list broker.List, ateamHome, projectDir, workDir, profile string, current currentLaunch) (*outsideBroker, broker.List, error) {
	o, err := planBroker(cfg, env, list, ateamHome, projectDir, workDir, profile, current)
	var tooLong *broker.SocketPathError
	if errors.As(err, &tooLong) && !slices.ContainsFunc(list, func(e broker.Entry) bool { return e.Source != psProfile }) {
		fmt.Fprintf(os.Stderr, "ateam: ps is not sent outside the sandbox, where macOS refuses to run it: %v\n", err)
		return nil, nil, nil
	}
	return o, list, err
}

func planBroker(cfg *runtime.Config, env *root.ResolvedEnv, list broker.List, ateamHome, projectDir, workDir, profile string, current currentLaunch) (*outsideBroker, error) {
	if len(list) == 0 {
		return nil, nil
	}
	o := &outsideBroker{list: list, profile: profile, workDir: workDir, names: shimNames(list), vars: current.vars}
	if err := o.planPlaces(cfg, env, ateamHome, projectDir, current); err != nil {
		return nil, err
	}
	o.instance = fmt.Sprintf("%d.%d", os.Getpid(), outsideSeq.Add(1))
	var err error
	for _, stateDir := range []string{outsideStateDir(ateamHome, projectDir), sandboxStateDir(ateamHome)} {
		o.stateDir = stateDir
		o.dir = filepath.Join(stateDir, o.instance)
		o.socket = filepath.Join(o.dir, "broker.sock")
		if err = broker.CheckSocketPath(o.socket); err == nil {
			o.owns = o.started
			return o, nil
		}
	}
	return nil, err
}

// currentLaunch is the launch outside commands belong to: what `current`
// stands for in a place.
type currentLaunch struct {
	// prof is its composed profile, the flags of its command line
	// included, without what ateam adds for the agent it runs.
	prof *runtime.ProfileConfig
	// configDir is the config dir of its agent, for a place with that
	// agent's profile (runtime.ProfileConfig.AgentConfigDir).
	configDir string
	// files are the profile files it was given by path, which no place
	// may write either.
	files []string
	// vars are its {{VAR}} values, for the env of a place's profiles.
	vars runner.TemplateVars
}

// resolvePlace resolves where an entry runs: its profiles, `current` being
// the launch's, and its flags on top. It returns the path flags too.
func resolvePlace(cfg *runtime.Config, entry broker.Entry, workDir string, current currentLaunch) (*runtime.ProfileConfig, *runtime.ContainerConfig, []string, error) {
	profiles, words := entry.Place()
	names, _ := profileNames(profiles)
	ofLaunch := slices.Contains(names, runtime.CurrentProfile)
	if !ofLaunch && len(words) == 0 {
		prof, _, cc, _, err := resolveRunProfile(cfg, profiles, noRules)
		return prof, cc, nil, err
	}
	rules := ruleFlags{base: workDir, source: "@ " + entry.Where}
	if err := parsePlaceFlags(&rules, words); err != nil {
		return nil, nil, nil, err
	}
	added := rules.profile()
	composed, err := cfg.ComposePlace(names, current.prof, added, rules.source)
	if err != nil {
		return nil, nil, nil, err
	}
	prof, _, cc, err := cfg.ResolveComposed(composed)
	if err != nil {
		return nil, nil, nil, err
	}
	if ofLaunch {
		prof.AgentConfigDir = current.configDir
	}
	var flags []string
	for _, rule := range added.Extra {
		flags = append(flags, rule.Flag)
	}
	return prof, cc, flags, nil
}

// parsePlaceFlags reads the flags of a place: those a command line adds to
// its profile, without the outside commands a place does not have.
func parsePlaceFlags(rules *ruleFlags, words []string) error {
	cmd := &cobra.Command{Use: "place"}
	addRuleFlags(cmd, rules)
	flags := cmd.Flags()
	flags.SetOutput(io.Discard)
	if err := flags.Parse(words); err != nil {
		return fmt.Errorf("the flags after the profile: %w", err)
	}
	if rest := flags.Args(); len(rest) > 0 {
		return fmt.Errorf("the flags after the profile: unexpected word %q", rest[0])
	}
	if len(rules.outside) > 0 {
		return errors.New("a place has no outside commands of its own: no --outside-command after the profile")
	}
	return nil
}

// replacing says what each path flag of the entry replaced.
func (p *outsidePlace) replacing() []string {
	if p.policy == nil {
		return nil
	}
	var lines []string
	for _, flag := range p.policy.Flags {
		if slices.Contains(p.flags, flag.Flag) && len(flag.Replaced) > 0 {
			lines = append(lines, flag.Flag+" replaces "+strings.Join(flag.Replaced, ", "))
		}
	}
	return lines
}

// outsidePlace is where the outside commands of one "@ PROFILE" run: a
// sandbox or a container of their own, apart from the session's. It is
// planned with the launch and made ready when the broker starts, before
// the sandboxed command does: the backend profile of a sandbox is written,
// a container's image is built. A build prints on this terminal, which an
// attended session would otherwise have to share with it.
type outsidePlace struct {
	container *runtime.ContainerConfig

	// A sandbox backend.
	policy *sandboxpolicy.Policy
	// vm is the VM the place's profile gives its commands, nil without
	// one: made when the broker starts, started when a command runs.
	vm     *launchVM
	file   string   // the backend profile
	prefix []string // the backend's command line, up to the command
	flags  []string // the path flags of the entry ("--read ~/x")

	// A Docker container, one-shot or running already.
	docker  container.Container
	workDir string // the launch's working folder, on the host
}

// inside returns, for a Docker place, the folder in the container that is
// cwd on the host: cwd lies in the launch's working folder, which the
// container holds as its own working folder.
func (p *outsidePlace) inside(cwd string) (string, error) {
	rel, err := filepath.Rel(p.workDir, cwd)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("the folder %s is not in the container", cwd)
	}
	base := p.docker.TranslatePath(p.workDir)
	if running, ok := p.docker.(*container.DockerExecContainer); ok {
		base = running.WorkDir
	}
	return filepath.Join(base, rel), nil
}

// planPlaces resolves where each entry runs. A profile must give a sandbox
// backend: an outside command has no sandbox only when its entry says so.
func (o *outsideBroker) planPlaces(cfg *runtime.Config, env *root.ResolvedEnv, ateamHome, projectDir string, current currentLaunch) error {
	for _, entry := range o.list {
		if entry.Where == broker.Unsandboxed || o.places[entry.Where] != nil {
			continue
		}
		fail := func(format string, args ...any) error {
			return fmt.Errorf("outside command %q (%s): %s", entry.Text, entry.Source, fmt.Sprintf(format, args...))
		}
		prof, cc, flags, err := resolvePlace(cfg, entry, o.workDir, current)
		if err != nil {
			return fail("%v", err)
		}
		if o.places == nil {
			o.places = map[string]*outsidePlace{}
		}
		switch {
		case cc.EnforcesPolicy():
		case cc.Launches():
			if err := rejectUnenforcedPolicy(prof, cc, entry.Where); err != nil {
				return fail("%v", err)
			}
			docker, err := outsideDocker(env, cfg, prof, cc, o.workDir)
			if err != nil {
				return fail("%v", err)
			}
			o.places[entry.Where] = &outsidePlace{container: cc, docker: docker, workDir: o.workDir}
			continue
		default:
			return fail("profile %s gives no sandbox and no container (container %q); name one that does (sandbox/nono/open, sandbox/ateam-fence/open), or write %q to run it with none",
				entry.Where, cc.Name, "@ "+broker.Unsandboxed)
		}
		policy, err := buildSandboxPolicy(cfg, prof, o.workDir, projectDir, ateamHome, current.files, nil)
		if err != nil {
			return fail("%v", err)
		}
		machine, err := planLaunchVM(cfg, prof, o.workDir)
		if err != nil {
			return fail("%v", err)
		}
		o.places[entry.Where] = &outsidePlace{
			container: cc, policy: policy, vm: machine, flags: flags,
			file: filepath.Join(sandboxStateDir(ateamHome), fmt.Sprintf("profile.%d.outside.%d.json", os.Getpid(), sandboxProfileSeq.Add(1))),
		}
	}
	return nil
}

// outsideDocker builds the container of a Docker place with the
// constructor of unattended runs, for a command that is no agent. A
// running container (docker-exec) has the mounts its owner gave it.
//
// The container's working folder is workDir, the launch's: an attended
// launch started below the project root has the root as its working
// folder, not the folder it was started from.
func outsideDocker(env *root.ResolvedEnv, cfg *runtime.Config, prof *runtime.ProfileConfig, cc *runtime.ContainerConfig, workDir string) (container.Container, error) {
	if env == nil || !env.HasProject() {
		return nil, fmt.Errorf("a %s container needs a project (its image, its mounts): there is none here", cc.Type)
	}
	if workDir != "" && workDir != env.WorkDir {
		placeEnv := *env
		if err := placeEnv.OverrideWorkDir(workDir); err != nil {
			return nil, err
		}
		env = &placeEnv
	}
	ct, err := buildContainer(env, cfg, prof, nil, cc, "", false)
	if err != nil {
		return nil, err
	}
	if c, ok := ct.(*container.DockerExecContainer); ok {
		// A name left as a template ({{container.name}}, {{CONTAINER_NAME}})
		// is the one a run takes from the CONTAINER_NAME secret.
		if strings.Contains(c.ContainerName, "{{") {
			name := secretResolver(env, secret.DefaultBackend()).Resolve("CONTAINER_NAME")
			if !name.Found {
				return nil, fmt.Errorf("the container has no name: set docker_container on the container, or `ateam secret CONTAINER_NAME=<name> --scope project`")
			}
			c.ContainerName = name.Value
		}
	}
	return ct, nil
}

// preparePlaces makes each place ready: the backend profile of a sandbox,
// the image or the running container of a Docker place.
func (o *outsideBroker) preparePlaces() error {
	for where, place := range o.places {
		if place.docker != nil {
			fmt.Fprintf(os.Stderr, "ateam: preparing the %s container of the outside commands of %s\n", place.container.Type, where)
			if err := place.docker.Prepare(context.Background()); err != nil {
				return fmt.Errorf("outside commands of %s: %w", where, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(place.file), 0o700); err != nil {
			return err
		}
		if place.vm != nil {
			// Made now, when a first build may print for minutes; started
			// when a command of the place runs.
			if err := place.vm.create(context.Background()); err != nil {
				return fmt.Errorf("outside commands of %s: %w", where, err)
			}
		}
		resolveEnvTemplates(place.policy, o.vars)
		prefix, err := sandboxPrefix(context.Background(), place.policy, place.container, place.file, true, nil, "", nil)
		if err != nil {
			return fmt.Errorf("outside commands of %s: %w", where, err)
		}
		place.prefix = prefix
	}
	return nil
}

// command returns the process of an entry that runs in a place of its own,
// nil for an unsandboxed one. The place starts in the launch's working
// folder; the command moves to the folder it was asked from.
func (o *outsideBroker) command(entry broker.Entry, cwd string) (*exec.Cmd, error) {
	place := o.places[entry.Where]
	if place == nil {
		return nil, nil
	}
	move := []string{"/bin/sh", "-c", `cd "$0" && exec "$@"`}
	if place.docker != nil {
		inside, err := place.inside(cwd)
		if err != nil {
			return nil, err
		}
		argv := slices.Concat(move, []string{inside}, entry.Run)
		return place.docker.CmdFactory()(context.Background(), argv[0], argv[1:]...), nil
	}
	// Started when stopped: after its idle stop, a stop by hand, a sleep
	// of the machine.
	if err := place.vm.up(context.Background()); err != nil {
		return nil, err
	}
	argv := slices.Concat(place.prefix, move, []string{cwd}, entry.Run)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = place.policy.WorkDir
	return cmd, nil
}

// sockets returns what the sandbox must let the command connect to.
func (o *outsideBroker) sockets() []string {
	if o == nil {
		return nil
	}
	return []string{o.socket}
}

// shimDir returns the folder put first in the sandboxed command's PATH.
// "" without any shim.
func (o *outsideBroker) shimDir() string {
	if o == nil || len(o.names) == 0 {
		return ""
	}
	return shimDir(o.socket)
}

// makeShims creates the shim folder: one link to this ateam per name.
func (o *outsideBroker) makeShims() error {
	shims := o.shimDir()
	if shims == "" {
		return nil
	}
	ateam, err := ownExecutable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(shims, 0o700); err != nil {
		return err
	}
	for _, name := range o.names {
		if err := os.Symlink(ateam, filepath.Join(shims, name)); err != nil {
			return err
		}
	}
	return nil
}

// env returns what the sandboxed command needs in its environment to find
// the broker.
func (o *outsideBroker) env() []string {
	if o == nil {
		return nil
	}
	return []string{broker.SocketEnv + "=" + o.socket}
}

// register records a command this launch started as one of the broker's.
func (o *outsideBroker) register(pid int, label string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.children == nil {
		o.children = map[int]string{}
	}
	o.children[pid] = label
}

func (o *outsideBroker) started(pid int) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	label, ok := o.children[pid]
	return label, ok
}

// pruneOutsideDirs removes the folders of brokers whose ateam process is
// gone.
func pruneOutsideDirs(stateDir string) {
	entries, _ := os.ReadDir(stateDir)
	for _, entry := range entries {
		pidText, _, ok := strings.Cut(entry.Name(), ".")
		pid, err := strconv.Atoi(pidText)
		if !ok || err != nil || !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(stateDir, entry.Name(), "broker.sock")); err != nil {
			continue
		}
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			_ = os.RemoveAll(filepath.Join(stateDir, entry.Name()))
		}
	}
}

// begin starts the broker unless it runs already. Safe to call from
// several runs at once, and on a nil broker.
func (o *outsideBroker) begin() error {
	if o == nil {
		return nil
	}
	o.start.Do(func() {
		if o.err = os.MkdirAll(o.dir, 0o700); o.err != nil {
			return
		}
		if o.err = o.makeShims(); o.err != nil {
			return
		}
		if o.err = o.preparePlaces(); o.err != nil {
			return
		}
		pruneOutsideDirs(o.stateDir)
		if o.log, o.err = os.OpenFile(filepath.Join(o.stateDir, "broker.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); o.err != nil {
			return
		}
		o.b, o.err = broker.Listen(o.socket, broker.Config{
			List: o.list, WorkDir: o.workDir, Env: broker.OutsideEnviron(os.Environ()),
			Run: o.owns, Log: o.log, Instance: o.instance, Profile: o.profile, Command: o.command,
		})
	})
	return o.err
}

// end stops the broker and removes its folder. With w, it says how many
// outside commands ran and were refused, when there were any.
func (o *outsideBroker) end(w io.Writer) {
	if o == nil || o.b == nil {
		return
	}
	served, refused := o.b.Counts()
	o.b.Close()
	_ = o.log.Close()
	_ = os.RemoveAll(o.dir)
	for _, place := range o.places {
		if place.file != "" {
			_ = os.Remove(place.file)
		}
	}
	if w != nil && served+refused > 0 {
		fmt.Fprintf(w, "ateam: outside commands: %d ran, %d refused (log: %s)\n", served, refused, filepath.Join(o.stateDir, "broker.log"))
	}
}

// outsideBrokers holds the brokers of the unattended runs of one ateam
// command, stopped when the command ends. Runs are prepared from pool
// workers: every access takes the mutex.
type outsideBrokers struct {
	mu   sync.Mutex
	list []*outsideBroker
}

// runOutsideBrokers is the registry of this process. The pointer never
// changes.
var runOutsideBrokers = &outsideBrokers{}

func (r *outsideBrokers) add(o *outsideBroker) {
	if o == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, o)
}

func (r *outsideBrokers) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.list {
		o.end(nil)
	}
	r.list = nil
}

// runOwner returns, for the unattended runs of one runner, the check that
// a direct child of this process is one of them: the runner stores the
// PID of every agent it starts with the run, under the runner's profile.
// Without a call database a run cannot be told from another runner's, and
// nothing is served.
func runOwner(env *root.ResolvedEnv, profile string) func(pid int) (string, bool) {
	var once sync.Once
	var lookup func(pid int, profile string) (int64, bool)
	return func(pid int) (string, bool) {
		once.Do(func() {
			db, err := openStateDB(env)
			if err != nil {
				return
			}
			lookup = func(pid int, profile string) (int64, bool) {
				id, ok, err := db.RunningExecByPID(pid, profile)
				return id, ok && err == nil
			}
		})
		if lookup == nil {
			return "", false
		}
		id, ok := lookup(pid, profile)
		return "exec " + strconv.FormatInt(id, 10), ok
	}
}
