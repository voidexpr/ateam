package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/vm"
	"github.com/ateam/internal/vm/lima"
	"github.com/ateam/internal/vmproxy/proxy"
	"github.com/spf13/cobra"
)

var vmCmd = &cobra.Command{
	Use:   "vm",
	Short: "The Linux VM of a project, and its network proxy",
	Long: `The Linux VM ateam gives a project beside a launch, and the proxy that
holds its network to an allow list.

This is being built (plans/feature_vm_lima_build_spec.md). What works
today: ` + "`ateam vm up`" + ` clones and starts a VM whose Docker is reached from this
machine, its network held to the hosts you list; ` + "`ateam vm proxy`" + ` runs the filtering proxy
alone, to try an allow list.

The VMs run on Lima (limactl), in a Lima home of ateam's own
(~/.ateam/lima), apart from your own Lima and Colima VMs.`,
}

// vmDriver is the VM technology of ateam's VMs: Lima, in a Lima home of
// ateam's own, with self as the ateam executable. limactl's own progress,
// some forty lines a start, is shown only when asked for: a failure
// carries its last lines either way.
func vmDriver(self string) vm.Driver {
	driver := &lima.Driver{Home: filepath.Join(homeDirFlag(), "lima"), Self: self}
	if vmVerbose {
		driver.Out = os.Stderr
	}
	return driver
}

var vmVerbose bool

var (
	vmUpImage   string
	vmUpFrom    string
	vmUpMounts  []string
	vmUpDomains []string
	vmUpDenied  []string
	vmUpOpen    bool
)

// vmMachines runs ateam's VMs: their driver, ateam's own state beside it,
// and this executable for their proxies.
func vmMachines() (*vm.Machines, error) {
	self, err := ownExecutable()
	if err != nil {
		return nil, err
	}
	m := &vm.Machines{Driver: vmDriver(self), State: filepath.Join(homeDirFlag(), "state", "vm"), Self: self}
	if home, err := os.UserHomeDir(); err == nil {
		if plugins := filepath.Join(home, ".docker", "cli-plugins"); dirExists(plugins) {
			m.UserDockerPlugins = plugins
		}
	}
	return m, nil
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

var vmUpCmd = &cobra.Command{
	Use:   "up NAME [--from VM] [--mount PATH[:w]]... [--domain HOST]...",
	Short: "Have a VM running: cloned when it does not exist, started when stopped",
	Long: `Returns once the VM NAME runs and prints, on stdout, what reaches its
Docker daemon from this machine:

  eval "$(ateam vm up build --from docker-ref --domain registry-1.docker.io)" && docker ps

A VM that does not exist is made as a clone of the stopped VM --from
names, seeing the --mount folders (at the same path as on this machine)
and nothing else. A VM that exists keeps the mounts it was made with:
remove it to change them.

Its network is held to a proxy that allows the --domain hosts and no
other, by a rule on this machine that root in the VM cannot change: no
--domain, no network. The hosts given replace the VM's list, also while
it runs; given none, it keeps the list it had. ` + "`ateam vm log NAME --blocked`" + `
says what to add. With --open the VM gets Lima's own network instead:
the internet and this machine's localhost.
`,
	Args: cobra.ExactArgs(1),
	RunE: runVMUp,
}

func runVMUp(cmd *cobra.Command, args []string) error {
	var mounts []vm.Mount
	for _, entry := range vmUpMounts {
		path, writable := strings.CutSuffix(entry, ":w")
		path = flagPath(path)
		if writable {
			path += ":w"
		}
		m, err := vm.ParseMount(path)
		if err != nil {
			return err
		}
		mounts = append(mounts, m)
	}
	machines, err := vmMachines()
	if err != nil {
		return err
	}
	setHosts := cmd.Flags().Changed("domain") || cmd.Flags().Changed("deny-domain")
	if vmUpOpen && setHosts {
		return fmt.Errorf("--open gives the VM Lima's own network: --domain and --deny-domain do not apply")
	}
	if vmUpImage != "" {
		if vmUpFrom != "" {
			return fmt.Errorf("--image names a vm block and --from a VM: give one")
		}
		// The image is looked for, and built, only for a VM to make.
		if _, found, err := machines.Find(cmd.Context(), args[0]); err != nil {
			return err
		} else if !found {
			if vmUpFrom, err = buildVMImage(cmd, machines, vmUpImage); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(os.Stderr, "ateam: VM %s: cloning it if missing, starting it if stopped (a few seconds)...\n", args[0])
	run, err := machines.Up(cmd.Context(), vm.RunSpec{
		UpSpec: vm.UpSpec{Name: args[0], From: vmUpFrom, Mounts: mounts},
		Allow:  vmUpDomains, Deny: vmUpDenied, SetHosts: setHosts, Open: vmUpOpen,
	})
	if err != nil {
		return err
	}
	if !run.Created && (vmUpFrom != "" || vmUpImage != "" || len(mounts) > 0) {
		fmt.Fprintf(os.Stderr, "ateam: the VM %s exists: it keeps what it was made with, --image, --from and --mount are not applied (ateam vm rm %s to make it again)\n", run.Name, run.Name)
	}
	if run.Confined {
		fmt.Fprintf(os.Stderr, "ateam: the network of the VM %s is held to its proxy (ateam vm log %s --blocked)\n", run.Name, run.Name)
	} else {
		fmt.Fprintf(os.Stderr, "ateam: WARNING the network of the VM %s is not confined: it reaches the internet and this machine's localhost\n", run.Name)
	}
	fmt.Printf("export DOCKER_HOST=%s\n", run.DockerHost)
	if run.DockerConfig != "" {
		// The docker command hands the proxy named in this config to the
		// containers and builds it starts.
		fmt.Printf("export DOCKER_CONFIG=%s\n", run.DockerConfig)
	}
	return nil
}

// buildVMImage builds the image of the vm block name where it is missing
// and returns its Lima name.
func buildVMImage(cmd *cobra.Command, machines *vm.Machines, name string) (string, error) {
	_, _, layers, err := launchPlaces()
	if err != nil {
		return "", err
	}
	cfg, err := runtime.Load(layers)
	if err != nil {
		return "", err
	}
	chain, _, err := vmChain(cfg, name)
	if err != nil {
		return "", err
	}
	return machines.BuildImage(cmd.Context(), chain, func(line string) { fmt.Fprintln(os.Stderr, "ateam: "+line) })
}

var vmBuildCmd = &cobra.Command{
	Use:   "build VM",
	Short: "Build the image of a vm block, where it is missing or its recipe changed",
	Long: `Builds the image of the vm block VM (ateam.hcl; "base" and "docker" are
built in) and prints its name. An image is a stopped VM: ` + "`ateam vm up NAME --image VM`" + `
clones it, and builds it first when needed, so this command is for
building ahead.

Each block of the chain (` + "`from`" + `) is an image of its own: Lima's template
first, then each block's provision scripts, run as root in the VM with
the build_domains of the chain as its only network. A build takes
minutes; --verbose shows the scripts' output. An image whose recipe
changed (a script, a host, its template, a block it is built on) is
built again under another name; the old one stays until ` + "`ateam vm rm`" + `.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		if err := machines.Driver.Check(cmd.Context(), ""); err != nil {
			return err
		}
		image, err := buildVMImage(cmd, machines, args[0])
		if err != nil {
			return err
		}
		fmt.Println(image)
		return nil
	},
}

// vmProxyDaemonCmd is the proxy of a VM, as ateam starts it detached
// before the VM: it runs until Lima's host process for the VM is gone.
var vmProxyDaemonCmd = &cobra.Command{
	Use:                vm.ProxyCommand + " [flags]",
	Short:              "Run a VM's proxy (started by ateam vm up)",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return proxy.Main(ctx, args, vmProxyIO())
	},
}

// vmQEMUCmd is what Lima starts QEMU through on Linux, by the program
// ateam writes for a VM: the real QEMU, with the VM's network restricted
// to its proxy. It becomes QEMU; a command line it does not know how to
// restrict is refused.
var vmQEMUCmd = &cobra.Command{
	Use:                lima.QEMUCommand + " QEMU PROXY_ADDR [QEMU's arguments]",
	Short:              "Run QEMU with a VM's network held to its proxy (started by Lima)",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE: func(_ *cobra.Command, args []string) error {
		if len(args) < 2 {
			return fmt.Errorf("want QEMU's path and the proxy's address")
		}
		self, err := ownExecutable()
		if err != nil {
			return err
		}
		restricted, err := lima.QEMUExec(self, args[1], args[2:])
		if err != nil {
			return fmt.Errorf("QEMU is not started: %w", err)
		}
		return syscall.Exec(args[0], append([]string{args[0]}, restricted...), os.Environ())
	},
}

// vmPipeCmd carries one connection of a VM to its proxy: QEMU runs it
// for each, with the connection as its input and output.
var vmPipeCmd = &cobra.Command{
	Use:    lima.PipeCommand + " PROXY_ADDR",
	Short:  "Carry a VM's connection to its proxy (started by QEMU)",
	Hidden: true,
	Args:   cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Its error output is the VM's connection too: nothing is said.
		if err := lima.Pipe(cmd.Context(), args[0], os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return nil
	},
}

// vmKeeperCmd keeps one VM: started detached with it, it stops the VM
// once no launch uses it and nothing went through its proxy for IDLE.
var vmKeeperCmd = &cobra.Command{
	Use:    vm.KeeperCommand + " NAME IDLE",
	Short:  "Stop a VM once it is unused (started by ateam with the VM)",
	Hidden: true,
	Args:   cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		idle, err := time.ParseDuration(args[1])
		if err != nil {
			return err
		}
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return (&vm.Keeper{M: machines, Name: args[0], Idle: idle, Log: os.Stdout}).Run(ctx)
	},
}

var vmLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the VMs",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		// Listing starts nothing: the driver needs no ateam executable.
		driver := vmDriver("")
		if err := driver.Check(cmd.Context(), ""); err != nil {
			return err
		}
		list, err := driver.List(cmd.Context())
		if err != nil {
			return err
		}
		printVMList(os.Stdout, list)
		return nil
	},
}

// printVMList prints the VMs, with what each really takes on disk beside
// the ceiling of its disk.
func printVMList(w io.Writer, list []vm.Instance) {
	if len(list) == 0 {
		fmt.Fprintln(w, "no VM")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tKIND\tSTATUS\tCPUS\tMEMORY\tON DISK\tDISK MAX")
	for _, inst := range list {
		kind := "vm"
		if vm.IsImage(inst.Name) {
			kind = "image"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", inst.Name, kind, inst.Status, inst.CPUs,
			gib(inst.Memory), gib(vm.DiskUsed(inst.Dir)), gib(inst.Disk))
	}
	_ = tw.Flush()
}

// gib is a size in GiB, with one decimal.
func gib(bytes int64) string {
	return fmt.Sprintf("%.1f GiB", float64(bytes)/(1<<30))
}

var vmStopCmd = &cobra.Command{
	Use:   "stop NAME",
	Short: "Stop a VM (its disk is kept)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := vm.CheckName(args[0]); err != nil {
			return err
		}
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		return machines.Stop(cmd.Context(), args[0])
	},
}

var vmPruneDryRun bool

var vmPruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "Remove the images no vm block builds any more",
	Long: `Removes the images (img-VM-KEY) that are not the image of a vm block of
the configuration read here, nor one it is built on: what a changed
recipe left behind. The VMs cloned from them are not touched: a clone
has its own disk.

A project that changes a vm block has images of its own: run from
another folder, this command takes them for left behind. --dry-run
lists what would go.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		_, _, layers, err := launchPlaces()
		if err != nil {
			return err
		}
		cfg, err := runtime.Load(layers)
		if err != nil {
			return err
		}
		current := map[string]bool{}
		for name := range cfg.VMs {
			chain, _, err := vmChain(cfg, name)
			if err != nil {
				return err
			}
			for _, image := range vm.ImageNames(chain) {
				current[image] = true
			}
		}
		list, err := machines.Driver.List(cmd.Context())
		if err != nil {
			return err
		}
		removed := 0
		for _, inst := range list {
			if !vm.IsImage(inst.Name) || current[inst.Name] {
				continue
			}
			removed++
			if vmPruneDryRun {
				fmt.Printf("would remove %s (%s on disk)\n", inst.Name, gib(vm.DiskUsed(inst.Dir)))
				continue
			}
			fmt.Printf("removing %s (%s on disk)\n", inst.Name, gib(vm.DiskUsed(inst.Dir)))
			if err := machines.Remove(cmd.Context(), inst.Name); err != nil {
				return err
			}
		}
		if removed == 0 {
			fmt.Println("no image left behind")
		}
		return nil
	},
}

var vmRmCmd = &cobra.Command{
	Use:   "rm NAME",
	Short: "Remove a VM and its disk, running or not",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := vm.CheckName(args[0]); err != nil {
			return err
		}
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		return machines.Remove(cmd.Context(), args[0])
	},
}

var (
	vmProxyDomains []string
	vmProxyDenied  []string
	vmProxyListen  string
)

var vmProxyCmd = &cobra.Command{
	Use:   "proxy --domain HOST [--domain HOST]...",
	Short: "Run a filtering proxy in the foreground, to try an allow list",
	Long: `Runs the proxy a VM's network goes through, alone and in the
foreground, until Ctrl-C. It prints its URL, with its password, then one
JSON line per decision: allowed (tunnel, forward) or blocked.

An entry is a host (example.com), its subdomains (*.example.com), or
either with a port (example.com:22); without a port, 443 and 80.

Try it from another terminal:

  curl -x "$URL" https://example.com/      # allowed when listed
  curl -x "$URL" https://www.google.com/   # 403 from the proxy otherwise`,
	Args: cobra.NoArgs,
	RunE: runVMProxy,
}

func runVMProxy(cmd *cobra.Command, _ []string) error {
	listen := vmProxyListen
	if listen == "" {
		var err error
		if listen, err = vm.FreeLoopbackPort(); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "ateam-vmproxy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	files, err := vm.WriteProxy(vm.ProxySpec{
		Name: "ateam-try", Dir: dir, Listen: listen,
		Allow: vmProxyDomains, Deny: vmProxyDenied, Foreground: true,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "ateam: proxy on %s, %d allow and %d deny entries; Ctrl-C stops it\n", listen, len(vmProxyDomains), len(vmProxyDenied))
	fmt.Fprintf(os.Stderr, "ateam: URL=%s\n", files.URL)
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return proxy.Main(ctx, []string{"-config", files.Config}, vmProxyIO())
}

// vmProxyIO is what a proxy's two processes are given of ateam: their
// output, no built-in policy, no secret and no login store (those parts
// of the proxy are not configured), and on macOS the sandbox its child
// starts under.
func vmProxyIO() proxy.IO {
	std := proxy.IO{
		Stdout: os.Stdout, Stderr: os.Stderr, OutFile: os.Stdout, ErrFile: os.Stderr,
		FS: noFiles{},
	}
	if goruntime.GOOS == "darwin" {
		std.Seatbelt = vm.ProxyChildSandbox
	}
	return std
}

// noFiles is the proxy's built-in policies: ateam has none, every rule
// comes from a profile.
type noFiles struct{}

func (noFiles) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// vmProxyChildCmd is the child of a proxy's broker: the process that reads
// the VM's traffic, started by the broker alone, with its socket and its
// listener, under a sandbox. Its name is the proxy package's.
var vmProxyChildCmd = &cobra.Command{
	Use:                proxy.ChildCommand + " [flags]",
	Short:              "Run a VM proxy's child (started by the proxy itself)",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE: func(_ *cobra.Command, args []string) error {
		return proxy.ChildMain(args, vmProxyIO())
	},
}

var (
	vmLogFollow  bool
	vmLogBlocked bool
	vmLogJSON    bool
)

var vmLogCmd = &cobra.Command{
	Use:   "log [NAME|FILE]",
	Short: "Print a VM proxy's log of decisions",
	Long: `Prints what a VM's proxy allowed and blocked, a line per decision.
NAME is a VM's name; FILE is a log file (network.jsonl) by its path.
With neither, the VM of the current folder (the project's root inside a
project), when it has one VM.

  ateam vm log --blocked         # the hosts to add to the profile's domains
  ateam vm log NAME -f           # as they are decided

` + "`ateam proxy logs`" + ` shows a folder's sandboxed commands and VMs together.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runVMLog,
}

// vmStateDir is where ateam keeps what it writes for a VM: its proxy's
// config, policy and logs.
func vmStateDir(name string) string {
	return filepath.Join(homeDirFlag(), "state", "vm", name)
}

// folderVMs returns the VMs of the current folder that have a log: the
// ones ateam named after it.
func folderVMs() ([]string, string, error) {
	grantDir, _, _, err := launchPlaces()
	if err != nil {
		return nil, "", err
	}
	prefix := strings.TrimSuffix(launchVMName(grantDir, "x"), "x")
	logs, _ := filepath.Glob(filepath.Join(homeDirFlag(), "state", "vm", prefix+"*", "logs", "network.jsonl"))
	var names []string
	for _, log := range logs {
		names = append(names, filepath.Base(filepath.Dir(filepath.Dir(log))))
	}
	return names, grantDir, nil
}

func runVMLog(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		names, folder, err := folderVMs()
		switch {
		case err != nil:
			return err
		case len(names) == 0:
			return fmt.Errorf("no VM with a log for %s: name one (ateam vm ls)", folder)
		case len(names) > 1:
			return fmt.Errorf("%s has several VMs: name one of %s, or see them together with ateam proxy logs", folder, strings.Join(names, ", "))
		}
		args = names
	}
	path := args[0]
	if filepath.Base(path) == path {
		path = filepath.Join(vm.LogDir(vmStateDir(args[0])), "network.jsonl")
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && filepath.Base(args[0]) == args[0] {
			return fmt.Errorf("no log for a VM named %q (%s)", args[0], path)
		}
		return err
	}
	defer f.Close()
	return printVMLog(cmd.Context().Done(), f, os.Stdout, vmLogBlocked, vmLogJSON, vmLogFollow)
}

// printVMLog prints the events of a proxy's log, read from r. With follow
// it goes on with the lines written after the end, until done closes.
func printVMLog(done <-chan struct{}, r io.Reader, w io.Writer, blockedOnly, asJSON, follow bool) error {
	br := bufio.NewReader(r)
	var partial []byte
	for {
		line, err := br.ReadBytes('\n')
		if err == nil {
			printVMEvent(w, append(partial, line...), blockedOnly, asJSON)
			partial = nil
			continue
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
		// A line the proxy has not finished writing is kept for the next read.
		partial = append(partial, line...)
		if !follow {
			return nil
		}
		select {
		case <-done:
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func printVMEvent(w io.Writer, line []byte, blockedOnly, asJSON bool) {
	var e proxy.Event
	if json.Unmarshal(line, &e) != nil || e.Event == "" {
		return
	}
	printProxyEvent(w, line, e, blockedOnly, asJSON, false)
}

func init() {
	vmProxyCmd.Flags().StringArrayVar(&vmProxyDomains, "domain", nil, "host the proxy allows: HOST, *.HOST, or either with :PORT (repeatable)")
	vmProxyCmd.Flags().StringArrayVar(&vmProxyDenied, "deny-domain", nil, "host the proxy refuses, even when a --domain covers it (repeatable)")
	vmProxyCmd.Flags().StringVar(&vmProxyListen, "listen", "", "loopback address and port to listen on (default: 127.0.0.1 and a free port)")
	vmLogCmd.Flags().BoolVarP(&vmLogFollow, "follow", "f", false, "go on with the decisions made after the end of the log")
	vmLogCmd.Flags().BoolVar(&vmLogBlocked, "blocked", false, "only what was blocked")
	vmLogCmd.Flags().BoolVar(&vmLogJSON, "json", false, "the log's own JSON lines")
	vmUpCmd.Flags().StringVar(&vmUpImage, "image", "", "the vm block (ateam.hcl) whose image is cloned when NAME does not exist; built when missing")
	vmUpCmd.Flags().StringVar(&vmUpFrom, "from", "", "the stopped VM to clone when NAME does not exist, by its own name")
	vmUpCmd.Flags().StringArrayVar(&vmUpMounts, "mount", nil, "folder of this machine a new clone sees, at the same path; :w for writable (repeatable)")
	vmUpCmd.Flags().StringArrayVar(&vmUpDomains, "domain", nil, "host the VM reaches: HOST, *.HOST, or either with :PORT; replaces the VM's list (repeatable)")
	vmUpCmd.Flags().StringArrayVar(&vmUpDenied, "deny-domain", nil, "host the VM is refused, even when a --domain covers it (repeatable)")
	vmUpCmd.Flags().BoolVar(&vmUpOpen, "open", false, "Lima's own network, not confined: the internet and this machine's localhost")
	vmCmd.PersistentFlags().BoolVar(&vmVerbose, "verbose", false, "show limactl's own progress lines")
	vmPruneCmd.Flags().BoolVar(&vmPruneDryRun, "dry-run", false, "list the images that would be removed")
	vmCmd.AddCommand(vmUpCmd, vmBuildCmd, vmPruneCmd, vmLsCmd, vmStopCmd, vmRmCmd, vmProxyCmd, vmLogCmd)
	rootCmd.AddCommand(vmCmd, vmProxyChildCmd, vmProxyDaemonCmd, vmQEMUCmd, vmPipeCmd, vmKeeperCmd)
}
