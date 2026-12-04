package cmd

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/ateam/internal/container"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/fencesandbox/fence/pkg/fence"
	"github.com/spf13/cobra"
)

var (
	fenceExecSettings string
	fenceExecWorkDir  string
	fenceExecExpose   []string
	fenceExecEnv      []string
	fenceExecExpanded int
)

// fenceExecCmd is what a fence container runs: ateam itself, holding the
// sandbox library. The domain proxies live in this process for as long as
// the command runs, so each run has its own and none is shared.
var fenceExecCmd = &cobra.Command{
	Use:    sandboxpolicy.FenceExecCommand + " --settings FILE --workdir DIR -- COMMAND [ARG]...",
	Short:  "Run a command under a fence configuration, with the embedded sandbox",
	Hidden: true,
	Args:   cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		code, err := runFenceExec(fenceExecSettings, fenceExecWorkDir, fenceExecExpose, args, fenceExecExpanded)
		if err != nil {
			return err
		}
		if code != 0 {
			return &ExitError{Code: code}
		}
		return nil
	},
}

func init() {
	fenceExecCmd.Flags().StringVar(&fenceExecSettings, "settings", "", "fence configuration file")
	fenceExecCmd.Flags().StringVar(&fenceExecWorkDir, "workdir", "", "the command's working folder")
	fenceExecCmd.Flags().IntVar(&fenceExecExpanded, "expanded", 0, "paths the wildcard rules of the launch produced, for a message")
	fenceExecCmd.Flags().StringArrayVar(&fenceExecExpose, "expose", nil, "ADDR:PORT the command serves on, to make reachable from outside the sandbox (repeatable)")
	fenceExecCmd.Flags().StringArrayVar(&fenceExecEnv, "env", nil, "NAME=VALUE to add to the command's environment (repeatable)")
	rootCmd.AddCommand(fenceExecCmd)
}

// runFenceExec runs argv under the fence configuration in settings and
// returns its exit code.
func runFenceExec(settings, workDir string, expose, argv []string, expanded int) (int, error) {
	if settings == "" || workDir == "" {
		return 0, fmt.Errorf("--settings and --workdir are required")
	}
	if container.IsInContainer() {
		return 0, fmt.Errorf("already inside a sandbox (%s): a sandbox cannot start inside another", container.IsolationSource())
	}
	if err := fencePreflight(); err != nil {
		return 0, err
	}
	cfg, err := loadFenceConfig(settings)
	if err != nil {
		return 0, err
	}
	exposures, err := fenceExposures(expose)
	if err != nil {
		return 0, err
	}
	manager := fence.NewManager(cfg, false, false)
	defer manager.Cleanup()
	if len(exposures) > 0 {
		manager.SetService(fence.ServiceOptions{Exposures: exposures})
	}
	if goruntime.GOOS == "linux" {
		// On Linux fence starts parts of itself inside the sandbox: ateam
		// is that helper too (fence.DispatchInternalHelper in main).
		self, err := os.Executable()
		if err != nil {
			return 0, err
		}
		if err := manager.SetLinuxHelperPath(self); err != nil {
			return 0, fmt.Errorf("fence: %w", err)
		}
	}
	if err := manager.Initialize(); err != nil {
		return 0, fmt.Errorf("fence: %w", err)
	}
	wrapped, err := manager.WrapCommandInDir(shellJoin(argv), workDir)
	if err != nil {
		return 0, fmt.Errorf("fence: %w", err)
	}
	cmd := exec.Command("/bin/sh", "-c", wrapped)
	cmd.Dir = workDir
	cmd.Env = append(fenceEnv(os.Environ()), sandboxpolicy.InSandboxEnv+"=1", claudeTempEnv+"="+fenceTempDir)
	cmd.Env = append(cmd.Env, fenceExecEnv...)
	if err := checkFenceCommandSize(wrapped, cmd.Env, expanded); err != nil {
		return 0, err
	}
	return runAttached(cmd, nil), nil
}

// argMargin is left free under the system's limit: the pointers of the
// argument and environment lists, and what the shell adds on the way to
// sandbox-exec.
const argMargin = 64 << 10

// checkFenceCommandSize refuses a fence launch on macOS whose command line
// the system would not accept. fence passes the whole Seatbelt profile as
// one argument (sandbox-exec -p PROFILE), inside the command line ateam
// gives to /bin/sh: both, with the environment, must fit in kern.argmax.
// Each path of the policy is several rules of that profile, so a launch
// whose wildcard rules match many paths is refused here, before anything
// starts, and not by a failing exec.
func checkFenceCommandSize(wrapped string, env []string, expanded int) error {
	limit := argMax()
	if limit == 0 {
		return nil
	}
	size := len(wrapped) + 64
	for _, entry := range env {
		size += len(entry) + 1 + 8
	}
	if size <= limit-argMargin {
		return nil
	}
	return fenceTooLarge(size, limit, expanded, "")
}

// fenceTooLarge is the refusal of a launch whose command line does not
// fit. about says the size is computed, not measured.
func fenceTooLarge(size, limit, expanded int, about string) error {
	paths := "its rules"
	if expanded > 0 {
		paths = fmt.Sprintf("the %d paths its wildcard rules match", expanded)
	}
	return fmt.Errorf("fence on macOS: the sandbox profile of this launch does not fit on a command line: "+about+"%d bytes with the environment, and this system accepts %d (kern.argmax, with %d kept free).\n"+
		"fence passes the profile as an argument of sandbox-exec, and each path of the policy is several rules of it: %s are too many.\n"+
		"This limit is the backend's on this system, below wildcard_max_paths: write narrower wildcard rules (a literal folder first, a name instead of a pattern), or use the nono backend",
		size, limit, argMargin, paths)
}

// fenceTagged is how much of the command fence writes into every rule of
// the profile, to name the command in the system's log of refusals: its
// first 100 characters. So the size of a profile depends on the command.
const fenceTagged = 100

// checkFenceLaunchSize checks, when a launch is planned, that the command
// line fence would run for it fits (checkFenceCommandSize). Only for a
// policy with expanded wildcards: no other grows without the user writing
// each path. full is the launch's command line; the command fence wraps
// is what follows the first "--". unknownCommand: the command is added
// later (an unattended run's agent), and the longest tag is assumed.
//
// Nothing is started for it: the size is computed from the configuration
// (estimateFenceCommand), since only a running fence renders its profile.
// fence-exec checks again, on the command line it is about to run.
func checkFenceLaunchSize(policy *sandboxpolicy.Policy, cc *runtime.ContainerConfig, configFile string, full []string, unknownCommand bool) error {
	limit := argMax()
	if cc.Type != runtime.ContainerTypeFence || policy.Walk.Paths == 0 || limit == 0 {
		return nil
	}
	cfg, err := loadFenceConfig(configFile)
	if err != nil {
		return err
	}
	command := ""
	if at := slices.Index(full, "--"); at >= 0 {
		command = shellJoin(full[at+1:])
	}
	if unknownCommand {
		command += strings.Repeat("x", fenceTagged)
	}
	size := estimateFenceCommand(cfg, command, fenceEnv(os.Environ()))
	if size <= limit-argMargin {
		return nil
	}
	return fenceTooLarge(size, limit, policy.Walk.Paths, "about ")
}

// macOSAliases are the folders macOS knows by two names: fence writes a
// rule for each.
var macOSAliases = [][2]string{{"/tmp", "/private/tmp"}, {"/var", "/private/var"}, {"/etc", "/private/etc"}}

// estimateFenceCommand computes the size of the command line fence builds
// on macOS for cfg and command, with env: the Seatbelt profile, which is
// one argument of sandbox-exec. It follows how the fork writes the
// profile (GenerateSandboxProfile): one rule per path and operation, each
// carrying the path and a tag made of the first characters of the
// command; for a denied path also a rule against its removal, and one per
// folder above it. It is an estimate: a test compares it with what fence
// renders.
func estimateFenceCommand(cfg *fence.Config, command string, env []string) int {
	tag := len("CMD64__END") + base64.StdEncoding.EncodedLen(min(len(command), fenceTagged)) + 16
	rule := func(path string) int { return len(strconv.Quote(path)) + tag + 56 }
	spellings := func(path string) []string {
		for _, alias := range macOSAliases {
			short, long := alias[0], alias[1]
			switch {
			case path == long || strings.HasPrefix(path, long+"/"):
				return []string{path, short + path[len(long):]}
			case path == short || strings.HasPrefix(path, short+"/"):
				return []string{path, long + path[len(short):]}
			}
		}
		return []string{path}
	}
	fs := cfg.Filesystem
	const fixed = 12 << 10 // the rules that do not depend on the configuration
	size := fixed + 2*len(command)
	for _, entry := range env {
		size += len(entry) + 1 + 8
	}
	denied := func(paths []string, ops int) {
		above := map[string]bool{}
		for _, path := range paths {
			for _, spelling := range spellings(path) {
				size += (ops + 1) * rule(spelling)
				for dir := filepath.Dir(spelling); dir != "/" && dir != "." && !above[dir]; dir = filepath.Dir(dir) {
					above[dir] = true
					size += rule(dir)
				}
			}
		}
	}
	ops := 1
	if fs.DefaultDenyRead {
		ops = 3
	}
	denied(fs.DenyRead, ops)
	denied(fs.DenyWrite, 1)
	// An allow inside a deny is a carve-out: its rules, and the denies of
	// what stays closed inside it, come once more.
	allowed := func(paths, denies []string, ops int) {
		for _, path := range paths {
			for _, spelling := range spellings(path) {
				size += rule(spelling)
				if slices.ContainsFunc(denies, func(deny string) bool { return sandboxpolicy.Within(path, deny) }) {
					size += 2 * ops * rule(spelling)
				}
			}
		}
	}
	allowed(fs.AllowRead, fs.DenyRead, ops)
	allowed(fs.AllowWrite, fs.DenyWrite, 2)
	return size
}

// fenceTempDir is the temporary folder fence lets a command write, the
// only writable place under /tmp on macOS.
const fenceTempDir = "/tmp/fence"

// claudeTempEnv points Claude Code to the folder for the files of its
// shell tool. It keeps them directly under /tmp otherwise, and under fence
// every shell command of an agent then fails. Set for every command: an
// attended agent takes its environment from here too, not from its agent
// block. nono leaves /tmp writable and needs nothing.
const claudeTempEnv = "CLAUDE_CODE_TMPDIR"

// fenceExposures parses the --expose entries, ADDR:PORT.
func fenceExposures(entries []string) ([]fence.ExposedPort, error) {
	var out []fence.ExposedPort
	for _, entry := range entries {
		host, port, err := net.SplitHostPort(entry)
		n, perr := strconv.Atoi(port)
		if err != nil || perr != nil || net.ParseIP(host) == nil {
			return nil, fmt.Errorf("--expose %q: want ADDR:PORT, as in 127.0.0.1:3000", entry)
		}
		out = append(out, fence.ExposedPort{BindAddress: host, Port: n})
	}
	return out, nil
}

// fenceEnv drops the variables that load a library into every process:
// the fence command does the same around what it runs.
func fenceEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return strings.HasPrefix(entry, "LD_") || strings.HasPrefix(entry, "DYLD_")
	})
}

// fencePreflight fails, before anything is written or started, when this
// host lacks what the embedded fence needs.
func fencePreflight() error {
	if err := fenceRequirements(goruntime.GOOS, exec.LookPath); err != nil {
		return err
	}
	if goruntime.GOOS != "linux" {
		return nil
	}
	// The probe fence itself makes. When it fails fence goes on without a
	// private network, with the domain rules carried by proxy variables
	// alone: a weakened rule, which ateam refuses.
	truePath, err := exec.LookPath("true")
	if err != nil {
		return err
	}
	if out, err := exec.Command("bwrap", "--unshare-net", "--ro-bind", "/", "/", "--", truePath).CombinedOutput(); err != nil {
		return fmt.Errorf("fence cannot isolate the network here: bwrap cannot create a network namespace (%s). Usual causes: a Docker container without --cap-add=NET_ADMIN, a CI runner, or AppArmor restricting user namespaces (Ubuntu 24.04 and later)", strings.TrimSpace(string(out)))
	}
	return nil
}

// fenceRequirements names the programs fence runs on goos that are not
// installed.
func fenceRequirements(goos string, lookPath func(string) (string, error)) error {
	var need []string
	hint := ""
	switch goos {
	case "darwin":
		need = []string{"sandbox-exec"}
	case "linux":
		need, hint = []string{"bwrap", "socat"}, " (install the packages bubblewrap and socat)"
	default:
		return fmt.Errorf("the embedded fence sandbox does not run on %s", goos)
	}
	var missing []string
	for _, name := range need {
		if _, err := lookPath(name); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the fence sandbox needs %s on %s: not found in PATH: %s%s", strings.Join(need, " and "), goos, strings.Join(missing, ", "), hint)
	}
	return nil
}

func loadFenceConfig(file string) (*fence.Config, error) {
	cfg, err := fence.LoadConfig(file)
	if err != nil {
		return nil, fmt.Errorf("fence configuration %s: %w", file, err)
	}
	if cfg == nil {
		return nil, fmt.Errorf("fence configuration %s: not found or empty", file)
	}
	return cfg, nil
}

// writeFenceConfig renders a policy for the embedded fence, writes it to
// configFile and has fence itself confirm every rule of the policy on the
// file it will load. It returns the ateam binary that runs it. What fence
// does not enforce on this system is said on stderr at every launch, or
// refused when the container is strict.
func writeFenceConfig(policy *sandboxpolicy.Policy, configFile string, strict bool) (string, error) {
	if goruntime.GOOS == "linux" {
		// A sealed folder is mounted read-only with its existing entries
		// writable: the folders a command writes into must be there.
		for _, dir := range policy.Sealed {
			for _, name := range sandboxpolicy.AteamOpenFolders {
				if err := os.MkdirAll(filepath.Join(dir.Path, name), 0o755); err != nil {
					return "", err
				}
			}
		}
	}
	rendered, err := sandboxpolicy.RenderFence(policy, goruntime.GOOS)
	if err != nil {
		return "", err
	}
	if err := fencePreflight(); err != nil {
		return "", err
	}
	err = sandboxpolicy.WriteFenceConfig(rendered, configFile, func(tmp string) error {
		cfg, err := loadFenceConfig(tmp)
		if err != nil {
			return err
		}
		return checkFenceConfig(cfg, policy)
	})
	if err != nil {
		return "", err
	}
	if err := reportFenceGaps(os.Stderr, sandboxpolicy.FenceGaps(policy, goruntime.GOOS), strict); err != nil {
		_ = os.Remove(configFile)
		return "", err
	}
	return os.Executable()
}

// reportFenceGaps says which rules fence does not enforce: a warning on w,
// or an error when strict.
func reportFenceGaps(w io.Writer, gaps []sandboxpolicy.Rule, strict bool) error {
	if len(gaps) == 0 {
		return nil
	}
	paths := make([]string, len(gaps))
	for i, r := range gaps {
		paths[i] = r.Path
	}
	msg := fmt.Sprintf("NOT ENFORCED by fence on Linux: these %d paths do not exist yet and the command can create them:\n  %s", len(paths), strings.Join(paths, "\n  "))
	if strict {
		return fmt.Errorf("%s\nthe container is strict: create the paths first, or remove `strict`", msg)
	}
	fmt.Fprintf(w, "ateam: %s\n", msg)
	return nil
}

// checkFenceConfig asks fence, rule by rule, whether cfg does what the
// policy says. fence has paths it never lets be written (.gitconfig, shell
// startup files, .vscode, ...): a grant of one is an error that names the
// rule, not a grant that does nothing.
//
// fence compares the path it is asked about as written, and its own rules
// by where they really are, as the kernel does: a rule is asked about by
// its real path, or an excluded link would look open.
func checkFenceConfig(cfg *fence.Config, policy *sandboxpolicy.Policy) error {
	expect := func(rules []sandboxpolicy.Rule, verb string, check func(*fence.Config, string, string) error, allowed bool) error {
		for _, r := range rules {
			err := check(cfg, sandboxpolicy.RealPath(r.Path), policy.WorkDir)
			if (err == nil) == allowed {
				continue
			}
			var blocked *fence.PathBlockedError
			if errors.As(err, &blocked) {
				return fmt.Errorf("fence cannot let %s be %s (%s): %s", r.Path, verb, r.Source, blocked.Reason)
			}
			return fmt.Errorf("fence would let %s be %s, which the profile forbids (%s)", r.Path, verb, r.Source)
		}
		return nil
	}
	for _, host := range policy.DeniedDomains {
		if !strings.Contains(host, "*") && fence.CheckURL(cfg, "https://"+host+"/") == nil {
			return fmt.Errorf("fence would let %s be reached, which the profile forbids", host)
		}
	}
	for _, host := range policy.Domains {
		if strings.Contains(host, "*") || slices.Contains(policy.DeniedDomains, host) {
			continue
		}
		if err := fence.CheckURL(cfg, "https://"+host+"/"); err != nil {
			return fmt.Errorf("fence cannot let %s be reached: %w", host, err)
		}
	}
	writable := policy.Writable()
	return errors.Join(
		expect(writable, "written", fence.CheckWritePath, true),
		expect(slices.Concat(writable, policy.Read, policy.ReadOnly), "read", fence.CheckReadPath, true),
		expect(policy.Exclude, "read", fence.CheckReadPath, false),
		expect(slices.Concat(policy.Exclude, policy.ReadOnly), "written", fence.CheckWritePath, false),
	)
}
