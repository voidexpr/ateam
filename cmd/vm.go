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
	"slices"
	"strings"
	"sync"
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

A profile gives a launch a VM by a block ` + "`vm \"NAME\" {}`" + ` (the built-in
profiles capability/docker-project and capability/docker-no-mounts give
Docker in one): the VM is made at the
first launch in a folder, a clone of the image of that vm block, and
kept. These commands look after the VMs there are.

up, stop, rm, log and rebuild take no name in a folder that has VMs:
they mean that folder's. A name is a vm block's (this folder's VM of
that block) or a VM's own, as ` + "`ateam vm ls`" + ` shows it. --all is every
folder's.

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

var (
	vmVerbose bool
	vmAll     bool
)

// vmFolderPrefix starts the name of every VM of the folder this command
// runs for: a VM's name is that, then its vm block.
func vmFolderPrefix() (string, error) {
	grantDir, _, _, err := launchPlaces()
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(launchVMName(grantDir, "x"), "x"), nil
}

// vmTargets is what a vm command means among the VMs there are, list:
// with no name the VMs of this folder (their names start with prefix),
// with all every folder's, and else the VM a name is, a VM's own name or
// the vm block of one of this folder's. An image is named only by its
// own name.
func vmTargets(list []vm.Instance, prefix string, args []string, all bool) ([]string, error) {
	var names []string
	has := func(name string) bool {
		return slices.ContainsFunc(list, func(i vm.Instance) bool { return i.Name == name })
	}
	switch {
	case all && len(args) > 0:
		return nil, fmt.Errorf("--all is every VM: no name with it")
	case len(args) > 0:
		switch name := args[0]; {
		case has(name):
			return []string{name}, nil
		case has(prefix + name):
			return []string{prefix + name}, nil
		default:
			return nil, fmt.Errorf("no VM named %q, and this folder has no VM of a vm block %q (ateam vm ls)", name, name)
		}
	}
	for _, inst := range list {
		if !vm.IsImage(inst.Name) && (all || strings.HasPrefix(inst.Name, prefix)) {
			names = append(names, inst.Name)
		}
	}
	if len(names) == 0 {
		if all {
			return nil, fmt.Errorf("no VM (ateam vm ls)")
		}
		return nil, fmt.Errorf("this folder has no VM: name one, or --all (ateam vm ls)")
	}
	return names, nil
}

// vmCommandTargets resolves the names of a vm command run now.
func vmCommandTargets(cmd *cobra.Command, machines *vm.Machines, args []string) ([]string, error) {
	if err := machines.Driver.Check(cmd.Context(), ""); err != nil {
		return nil, err
	}
	list, err := machines.Driver.List(cmd.Context())
	if err != nil {
		return nil, err
	}
	prefix, err := vmFolderPrefix()
	if err != nil {
		return nil, err
	}
	return vmTargets(list, prefix, args, vmAll)
}

var (
	vmUpImage   string
	vmUpFrom    string
	vmUpProfile []string
	vmUpMounts  []string
	vmUpPorts   []string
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
	m := &vm.Machines{Driver: vmDriver(self), State: vmStateRoot(), Self: self, Upstream: envUpstream()}
	if home, err := os.UserHomeDir(); err == nil {
		if plugins := filepath.Join(home, ".docker", "cli-plugins"); dirExists(plugins) {
			m.UserDockerPlugins = plugins
		}
	}
	return m, nil
}

var envUpstreamSaid sync.Once

// envUpstream is the proxy this machine is behind, which ateam's proxies
// send what they allow through. A variable it cannot use is said once.
func envUpstream() *proxy.Upstream {
	up, skipped := vm.EnvUpstream(os.Getenv)
	if len(skipped) > 0 {
		envUpstreamSaid.Do(func() {
			fmt.Fprintf(os.Stderr, "ateam: warning: %s: only an http:// proxy can carry what ateam's proxy allows; the variable is not used, and connections are direct\n", strings.Join(skipped, ", "))
		})
	}
	return up
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

var vmUpCmd = &cobra.Command{
	Use:   "up [NAME] [--all] [--image BLOCK | --from VM [--profile NAME]...] [--mount PATH[:w]]... [--domain HOST]... [--port PORT[:GUEST_PORT]]...",
	Short: "Have VMs running: this folder's, or the one named, started when stopped",
	Long: `With no name, starts the VMs of this folder that are stopped, each as
its last launch left it: the same folders, the same hosts. With a name,
that VM.

For one VM it prints, on stdout, what reaches its Docker daemon from
this machine:

  eval "$(ateam vm up docker)" && docker ps

A VM by hand, outside any profile: NAME with --image (a vm block, whose
image is built when missing) or --from (a stopped VM) is made as a clone
when it does not exist, seeing the --mount folders (at the same path as
on this machine) and nothing else. A VM that exists keeps the mounts it
was made with.

This folder's VM made from another VM: when NAME is a vm block of the
configuration and this folder has no VM of it, --from VM makes that VM
(the one a launch here uses) as a clone of VM, which must be stopped,
and starts it. A second checkout of a project starts that way from the
first one's VM, with what was installed in it; typed once.

  ateam vm stop planify-998869-planify
  ateam vm up planify --from planify-998869-planify --profile planify

Its mounts, hosts and ports are those the configuration writes for the
block, never those of VM: with --profile, what a launch with those
profiles gives it; without, the block's own lists, and the first launch
adds its profile's (a restart when mounts or ports differ). --mount,
--domain and --port do not apply.

Its network is held to a proxy that allows the --domain hosts and no
other, by a rule on this machine that root in the VM cannot change: no
--domain, no network. The hosts given replace the VM's list, also while
it runs; given none, it keeps the list it had. ` + "`ateam vm log NAME --blocked`" + `
says what to add. With --open the VM gets Lima's own network instead:
the internet and this machine's localhost.

No port of the VM is reachable from this machine but those given with
--port: PORT of this machine's 127.0.0.1 leads to GUEST_PORT of the VM
(the same number when one is given). Ports are set when a VM starts and
kept with it: a later ` + "`ateam vm up NAME`" + ` publishes the same; a VM that
runs is stopped first to change them (ateam vm stop).
`,
	Args: cobra.MaximumNArgs(1),
	RunE: runVMUp,
}

func runVMUp(cmd *cobra.Command, args []string) error {
	machines, err := vmMachines()
	if err != nil {
		return err
	}
	spec := vm.RunSpec{
		Allow: vmUpDomains, Deny: vmUpDenied, Open: vmUpOpen,
		SetHosts: cmd.Flags().Changed("domain") || cmd.Flags().Changed("deny-domain"),
	}
	if spec.Open && spec.SetHosts {
		return fmt.Errorf("--open gives the VM Lima's own network: --domain and --deny-domain do not apply")
	}
	if spec.SetPorts = cmd.Flags().Changed("port"); spec.SetPorts {
		if spec.Open {
			return fmt.Errorf("--open gives the VM Lima's own network, which publishes its ports by itself: --port does not apply")
		}
		if err := runtime.CheckVMPorts(vmUpPorts); err != nil {
			return err
		}
		if spec.Ports, err = vmPorts(vmUpPorts); err != nil {
			return err
		}
	}
	if vmUpFrom != "" && len(args) == 1 && !vmAll {
		v, err := folderVMOfBlock(args[0])
		if err != nil {
			return err
		}
		if v != nil {
			if vmUpImage != "" || len(vmUpMounts) > 0 || spec.SetHosts || spec.SetPorts || spec.Open {
				return fmt.Errorf("%q is a vm block: --from makes this folder's VM of it (%s), with the mounts, the hosts and the ports the configuration writes for the block. --image, --mount, --domain, --deny-domain, --port and --open do not apply", args[0], v.name)
			}
			if err := v.upFrom(cmd.Context(), vmUpFrom); err != nil {
				return err
			}
			spec.UpSpec = vm.UpSpec{Name: v.name}
			return upVM(cmd, machines, spec, false, true)
		}
	}
	if len(vmUpProfile) > 0 {
		return fmt.Errorf("--profile is for a vm block's name with --from: this folder's VM of that block, made from another VM")
	}
	// A VM made by hand is named in full.
	if vmUpImage != "" || vmUpFrom != "" || len(vmUpMounts) > 0 {
		if len(args) != 1 || vmAll {
			return fmt.Errorf("--image, --from and --mount make one VM: name it")
		}
		if spec.UpSpec, err = handMadeVM(cmd, machines, args[0]); err != nil {
			return err
		}
		return upVM(cmd, machines, spec, true, true)
	}
	names, err := vmCommandTargets(cmd, machines, args)
	if err != nil {
		return err
	}
	if spec.SetPorts && len(names) > 1 {
		return fmt.Errorf("--port is for one VM: name one of %s", strings.Join(names, ", "))
	}
	for _, name := range names {
		spec.UpSpec = vm.UpSpec{Name: name}
		if err := upVM(cmd, machines, spec, false, len(names) == 1); err != nil {
			return err
		}
	}
	return nil
}

// folderVMOfBlock plans this folder's VM of the vm block name, as a
// launch here would: nil when the configuration has no block of that
// name. With --profile it is the VM a launch with those profiles gets,
// and without, the VM of the block's own lists: the first launch then
// gives it what its profile adds.
func folderVMOfBlock(name string) (*launchVM, error) {
	grantDir, _, layers, err := launchPlaces()
	if err != nil {
		return nil, err
	}
	cfg, composed, _, err := composeLaunch(&launchFlags{profiles: vmUpProfile}, layers)
	if err != nil {
		return nil, err
	}
	if _, ok := cfg.VMs[name]; !ok {
		return nil, nil
	}
	prof := &runtime.ProfileConfig{Name: "ateam vm up", VMs: []runtime.ProfileVM{{Name: name}}}
	if len(vmUpProfile) > 0 {
		if prof, _, _, err = cfg.ResolveComposed(composed); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(prof.VMs, func(v runtime.ProfileVM) bool { return v.Name == name }) {
			return nil, fmt.Errorf("--profile %s: no vm %q block there", strings.Join(vmUpProfile, ","), name)
		}
	}
	return planLaunchVM(cfg, prof, grantDir)
}

// handMadeVM is what --image, --from and --mount make the VM name of,
// when it does not exist.
func handMadeVM(cmd *cobra.Command, machines *vm.Machines, name string) (vm.UpSpec, error) {
	spec := vm.UpSpec{Name: name, From: vmUpFrom}
	for _, entry := range vmUpMounts {
		m, err := parseVMMount(entry, func(path string) (string, error) { return flagPath(path), nil })
		if err != nil {
			return spec, err
		}
		spec.Mounts = append(spec.Mounts, m)
	}
	if vmUpImage == "" {
		return spec, nil
	}
	if vmUpFrom != "" {
		return spec, fmt.Errorf("--image names a vm block and --from a VM: give one")
	}
	// The image is looked for, and built, only for a VM to make.
	_, found, err := machines.Find(cmd.Context(), name)
	if err != nil || found {
		return spec, err
	}
	spec.From, err = buildVMImage(cmd, machines, vmUpImage, false)
	return spec, err
}

// upVM has one VM running, and prints what reaches its Docker when
// asked. byHand says the flags that make a VM were given.
func upVM(cmd *cobra.Command, machines *vm.Machines, spec vm.RunSpec, byHand, export bool) error {
	fmt.Fprintf(os.Stderr, "ateam: VM %s: cloning it if missing, starting it if stopped (a few seconds)...\n", spec.Name)
	run, err := machines.Up(cmd.Context(), spec)
	if err != nil {
		return err
	}
	if byHand && !run.Created {
		fmt.Fprintf(os.Stderr, "ateam: the VM %s exists: it keeps what it was made with, --image, --from and --mount are not applied (ateam vm rm %s to make it again)\n", run.Name, run.Name)
	}
	sayNetwork(run)
	if run.Confined {
		fmt.Fprintf(os.Stderr, "ateam: the network of the VM %s is held to its proxy (ateam vm log %s --blocked)\n", run.Name, run.Name)
	} else {
		fmt.Fprintf(os.Stderr, "ateam: WARNING the network of the VM %s is not confined: it reaches the internet and this machine's localhost\n", run.Name)
	}
	if !export {
		return nil
	}
	if has, err := machines.HasDocker(cmd.Context(), run.Name); err != nil {
		return err
	} else if !has {
		fmt.Fprintf(os.Stderr, "ateam: the VM %s has no Docker: DOCKER_HOST is not printed\n", run.Name)
		return nil
	}
	fmt.Printf("export DOCKER_HOST=%s\n", run.DockerHost)
	if run.DockerConfig != "" {
		// The docker command hands the proxy named in this config to the
		// containers and builds it starts.
		fmt.Printf("export DOCKER_CONFIG=%s\n", run.DockerConfig)
	}
	return nil
}

// buildVMImage returns the name of the image of the vm block name,
// built where it is missing, and anew with again.
func buildVMImage(cmd *cobra.Command, machines *vm.Machines, name string, again bool) (string, error) {
	cfg, err := vmConfig()
	if err != nil {
		return "", err
	}
	def, ok := cfg.VMs[name]
	if !ok {
		return "", fmt.Errorf("no vm block named %q (ateam.hcl)", name)
	}
	if def.CloneImage != "" {
		if again {
			return "", fmt.Errorf("vm %q uses the VM %s as its image (clone_image): ateam does not build it", name, def.CloneImage)
		}
		return def.CloneImage, nil
	}
	return machines.BuildImage(cmd.Context(), vmImage(def), again, sayAteam)
}

// vmConfig is the configuration as a launch in this folder reads it.
func vmConfig() (*runtime.Config, error) {
	_, _, layers, err := launchPlaces()
	if err != nil {
		return nil, err
	}
	return runtime.Load(layers)
}

var vmPruneDryRun bool

var vmPruneCmd = &cobra.Command{
	Use:   "prune [--dry-run]",
	Short: "Remove the images nothing uses",
	Long: `Removes the images that are neither the image of a vm block (as read in
this folder) nor the one a VM that is there was made from, and that are
not running or being built. --dry-run lists them and removes nothing.

An image is left behind when a block's create_template or build_domains
change. Removing one breaks no VM, a VM is a full copy: it costs a build
if a folder still defines the block that way. No VM is removed: that is
` + "`ateam vm rm`" + `.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		if err := machines.Driver.Check(cmd.Context(), ""); err != nil {
			return err
		}
		cfg, err := vmConfig()
		if err != nil {
			return err
		}
		var current []string
		for _, def := range cfg.VMs {
			if def.CloneImage != "" {
				current = append(current, def.CloneImage)
				continue
			}
			current = append(current, machines.ImageName(vmImage(def)))
		}
		unused, err := machines.UnusedImages(cmd.Context(), current)
		if err != nil {
			return err
		}
		if len(unused) == 0 {
			fmt.Println("no unused image")
		}
		for _, inst := range unused {
			verb := "removing"
			if vmPruneDryRun {
				verb = "would remove"
			}
			fmt.Printf("%s %s (%s on disk)\n", verb, inst.Name, gib(vm.DiskUsed(inst.Dir)))
			if vmPruneDryRun {
				continue
			}
			if err := machines.Remove(cmd.Context(), inst.Name); err != nil {
				return err
			}
		}
		return nil
	},
}

// sayAteam says a line of ateam's own on standard error.
func sayAteam(line string) { fmt.Fprintln(os.Stderr, "ateam: "+line) }

var vmRebuildCmd = &cobra.Command{
	Use:   "rebuild [BLOCK]",
	Short: "Build the image of a vm block again",
	Long: `Builds again the image of the vm block BLOCK (ateam.hcl; "docker" is
built in) and prints its name; with no name, the images of the vm
blocks this folder has VMs of. For a newer system or newer packages, the
block's template being the same. A change of the template or of
build_domains needs no command: the image is built again by itself at
the next use.

The image is created from the block's create_template and started once
with build_domains as its only network; what the template installs is
installed then, which takes minutes (--verbose shows Lima's progress).

The VMs made from the image of before are copies and stay as they are:
` + "`ateam vm rm NAME`" + ` to have one made again from the new image.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		blocks := args
		if len(blocks) == 0 {
			// The blocks of this folder's VMs: a VM's name ends with its
			// block's.
			names, err := vmCommandTargets(cmd, machines, nil)
			if err != nil {
				return err
			}
			prefix, err := vmFolderPrefix()
			if err != nil {
				return err
			}
			for _, name := range names {
				blocks = append(blocks, strings.TrimPrefix(name, prefix))
			}
		} else if err := machines.Driver.Check(cmd.Context(), ""); err != nil {
			return err
		}
		for _, block := range blocks {
			image, err := buildVMImage(cmd, machines, block, true)
			if err != nil {
				return err
			}
			fmt.Println(image)
		}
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
	Use:   "ls [NAME]",
	Short: "List the VMs, or say one VM's state, mounts and ports",
	Long: `Lists the VMs and the images: status, CPUs, memory, what each takes
on disk, the ports published on this machine. This folder's VMs come
first.

With a name (a vm block's, for this folder's VM of that block, or a
VM's own), that VM alone, then what it sees of this machine and the port
of this machine each of its published ports is on.

A sandboxed session whose profile has a VM runs the second for its own
VM as ` + "`ateam-vm-ls`" + `, an outside command ateam adds to it.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Listing starts nothing: the driver needs no ateam executable.
		driver := vmDriver("")
		if err := driver.Check(cmd.Context(), ""); err != nil {
			return err
		}
		list, err := driver.List(cmd.Context())
		if err != nil {
			return err
		}
		prefix, err := vmFolderPrefix()
		if err != nil {
			return err
		}
		machines := &vm.Machines{State: vmStateRoot()}
		if len(args) == 0 {
			printVMList(os.Stdout, list, prefix, machines.Ports)
			return nil
		}
		names, err := vmTargets(list, prefix, args, false)
		if err != nil {
			return err
		}
		list = slices.DeleteFunc(list, func(i vm.Instance) bool { return i.Name != names[0] })
		mounts, _ := os.ReadFile(machines.MountsFile(names[0]))
		printVM(os.Stdout, list, prefix, string(mounts), machines.Ports(names[0]))
		return nil
	},
}

// sayNetwork warns of a VM just started whose tools are told the proxy
// with its password, and of one that ran already whose proxy goes through
// another proxy than the one this process is behind.
func sayNetwork(run vm.Running) {
	if run.NoRelay {
		fmt.Fprintf(os.Stderr, "ateam: WARNING the VM %s has no dnsmasq, socat and nft: no transparent mode, and its proxy variables hold a password, which a browser drops (it then gets a 407). Install them in its image\n", run.Name)
	}
	if run.OtherUpstream {
		fmt.Fprintf(os.Stderr, "ateam: WARNING the VM %s was started with other proxy variables (HTTPS_PROXY, HTTP_PROXY, NO_PROXY) than those set now, and keeps them. If it has no network: ateam vm stop %s, then start it again\n", run.Name, run.Name)
	}
}

// printVM prints one VM, the only one of list: its line of the list,
// what it sees of this machine by the record of its mounts ("" for a VM
// with none: made by hand), and its ports.
func printVM(w io.Writer, list []vm.Instance, prefix, mounts string, ports []vm.Port) {
	printVMList(w, list, prefix, func(string) []vm.Port { return ports })
	if mounts != "" {
		fmt.Fprintln(w, describeMounts(mounts))
	}
	for _, p := range ports {
		fmt.Fprintf(w, "localhost:%d on this machine reaches port %d of the VM\n", p.Host, p.Guest)
	}
	if len(ports) == 0 {
		fmt.Fprintln(w, "no port of the VM is reachable from this machine")
	}
}

// printVMList prints the VMs, with what each really takes on disk beside
// the ceiling of its disk. The VMs of this folder, whose names start
// with prefix, come first and are marked. ports gives the ports of a VM
// published on this machine.
func printVMList(w io.Writer, list []vm.Instance, prefix string, ports func(name string) []vm.Port) {
	if len(list) == 0 {
		fmt.Fprintln(w, "no VM")
		return
	}
	here := func(inst vm.Instance) bool { return !vm.IsImage(inst.Name) && strings.HasPrefix(inst.Name, prefix) }
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b vm.Instance) int {
		switch {
		case here(a) && !here(b):
			return -1
		case here(b) && !here(a):
			return 1
		}
		return 0
	})
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// The mark is the last column: the ones before keep their place for
	// a script that reads them.
	fmt.Fprintln(tw, "NAME\tKIND\tSTATUS\tCPUS\tMEMORY\tON DISK\tDISK MAX\tPORTS\tFOLDER")
	for _, inst := range list {
		kind, folder := "vm", ""
		switch {
		case vm.IsImage(inst.Name):
			kind = "image"
		case here(inst):
			folder = "this one"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", inst.Name, kind, inst.Status, inst.CPUs,
			gib(inst.Memory), gib(vm.DiskUsed(inst.Dir)), gib(inst.Disk), vm.PortsText(ports(inst.Name)), folder)
	}
	_ = tw.Flush()
}

// gib is a size in GiB, with one decimal.
func gib(bytes int64) string {
	return fmt.Sprintf("%.1f GiB", float64(bytes)/(1<<30))
}

var vmExecCmd = &cobra.Command{
	Use:   "exec [NAME] -- CMD [ARGS...]",
	Short: "Run a command in a VM, as its user",
	Long: `Runs CMD in the VM of this folder, or in the VM named, as the VM's
user, with this terminal as its input and output, and ends with its exit
code. The VM must run (` + "`ateam vm up`" + `).

  ateam vm exec -- uname -a
  ateam vm exec docker -- sudo apt-get install -y jq
  ateam vm exec -- sh -c 'cd /tmp && ls | wc -l'

The command starts in the current folder when the VM mounts it, and in
the VM's home otherwise. It reaches what the VM reaches: the hosts of
its profile, through the VM's proxy.

A sandboxed session whose profile has a VM runs the same as
` + "`ateam-vm-exec CMD ARGS...`" + `, an outside command ateam adds to it.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		dash := cmd.ArgsLenAtDash()
		if dash < 0 || dash > 1 || len(args) == dash {
			return fmt.Errorf("want: ateam vm exec [NAME] -- CMD [ARGS...]")
		}
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		names, err := vmCommandTargets(cmd, machines, args[:dash])
		if err != nil {
			return err
		}
		if len(names) != 1 {
			return fmt.Errorf("this folder has several VMs: name one of %s", strings.Join(names, ", "))
		}
		inst, _, err := machines.Find(cmd.Context(), names[0])
		if err != nil {
			return err
		}
		if !inst.Running() {
			return fmt.Errorf("the VM %s is %s: start it first (ateam vm up %s; ateam-vm-up from a sandboxed session)", inst.Name, inst.Status, inst.Name)
		}
		// A lease while the command runs: a keeper does not stop the VM
		// under a command that asks nothing of the network.
		if err := machines.Lease(inst.Name, os.Getpid()); err != nil {
			return err
		}
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		run, err := machines.Driver.Command(inst.Name, dir, args[dash:]...)
		if err != nil {
			return err
		}
		if code := runAttached(run, nil); code != 0 {
			os.Exit(code)
		}
		return nil
	},
}

// eachVMTarget runs do for each VM a command means, saying which.
func eachVMTarget(cmd *cobra.Command, args []string, verb string, do func(*vm.Machines, string) error) error {
	machines, err := vmMachines()
	if err != nil {
		return err
	}
	names, err := vmCommandTargets(cmd, machines, args)
	if err != nil {
		return err
	}
	for _, name := range names {
		fmt.Fprintf(os.Stderr, "ateam: %s %s\n", verb, name)
		if err := do(machines, name); err != nil {
			return err
		}
	}
	return nil
}

var vmStopCmd = &cobra.Command{
	Use:   "stop [NAME] [--all]",
	Short: "Stop VMs: this folder's, or the one named (their disks are kept)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return eachVMTarget(cmd, args, "stopping", func(m *vm.Machines, name string) error {
			// Stopped all the same: a VM that misbehaves or idles must
			// stay easy to stop, and a launch starts it again.
			if n := m.OtherUsers(name, vmStopLaunch); n > 0 {
				fmt.Fprintf(os.Stderr, "ateam: warning: %d other launch(es) use the VM %s and lose it now, with what runs in it (ateam-vm-up from their session, or ateam vm up %s, starts it again)\n", n, name, name)
			}
			return m.Stop(cmd.Context(), name)
		})
	},
}

// vmStopLaunch is the process of the launch that asks for the stop
// (ateam-vm-stop), which is not one of the others that use the VM.
var vmStopLaunch int

var vmRmCmd = &cobra.Command{
	Use:   "rm [NAME] [--all]",
	Short: "Remove VMs and their disks, running or not: this folder's, or the one named",
	Long: `Removes the VMs of this folder, or the VM named, with their disks and
what was installed and built in them. The next launch whose profile
gives the folder a VM makes it again, from the image of its vm block.

An image is removed by its own name (` + "`ateam vm ls`" + `): it is built again at
the next use.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return eachVMTarget(cmd, args, "removing", func(m *vm.Machines, name string) error { return m.Remove(cmd.Context(), name) })
	},
}

var (
	vmProxyDomains []string
	vmProxyDenied  []string
	vmProxyListen  string
)

var proxyRunCmd = &cobra.Command{
	Use:   "run --domain HOST [--domain HOST]...",
	Short: "Run a filtering proxy in the foreground, to try an allow list",
	Long: `Runs the proxy the network of a sandbox or of a VM goes through, alone and in the
foreground, until Ctrl-C. It prints its URL, with its password, then one
JSON line per decision: allowed (tunnel, forward) or blocked.

An entry is a host (example.com), its subdomains (*.example.com), or
either with a port (example.com:22); without a port, 443 and 80.

Try it from another terminal:

  curl -x "$URL" https://example.com/      # allowed when listed
  curl -x "$URL" https://www.google.com/   # 403 from the proxy otherwise`,
	Args: cobra.NoArgs,
	RunE: runProxy,
}

func runProxy(cmd *cobra.Command, _ []string) error {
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
		Allow: vmProxyDomains, Deny: vmProxyDenied, Foreground: true, Upstream: envUpstream(),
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

  ateam vm log --blocked         # the hosts to add to the domains of the profile's vm block
  ateam vm log NAME -f           # as they are decided

` + "`ateam proxy logs`" + ` shows a folder's sandboxed commands and VMs together.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runVMLog,
}

// vmStateRoot is where ateam keeps what it writes for the VMs, a folder a
// VM: its proxy's config, policy and logs.
func vmStateRoot() string { return filepath.Join(homeDirFlag(), "state", "vm") }

func runVMLog(cmd *cobra.Command, args []string) error {
	// A log's file is named as it is; else a VM, this folder's by default.
	if len(args) == 0 || filepath.Base(args[0]) == args[0] {
		machines, err := vmMachines()
		if err != nil {
			return err
		}
		names, err := vmCommandTargets(cmd, machines, args)
		switch {
		case err != nil && len(args) == 0:
			return err
		case err != nil:
			// A VM that is gone may still have a log, by its own name.
		case len(names) > 1:
			return fmt.Errorf("this folder has several VMs: name one of %s, or see them together with ateam proxy logs", strings.Join(names, ", "))
		default:
			args = names
		}
	}
	path := args[0]
	if filepath.Base(path) == path {
		path = filepath.Join(vm.LogDir(filepath.Join(vmStateRoot(), args[0])), "network.jsonl")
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
	proxyRunCmd.Flags().StringArrayVar(&vmProxyDomains, "domain", nil, "host the proxy allows: HOST, *.HOST, or either with :PORT (repeatable)")
	proxyRunCmd.Flags().StringArrayVar(&vmProxyDenied, "deny-domain", nil, "host the proxy refuses, even when a --domain covers it (repeatable)")
	proxyRunCmd.Flags().StringVar(&vmProxyListen, "listen", "", "loopback address and port to listen on (default: 127.0.0.1 and a free port)")
	vmLogCmd.Flags().BoolVarP(&vmLogFollow, "follow", "f", false, "go on with the decisions made after the end of the log")
	vmLogCmd.Flags().BoolVar(&vmLogBlocked, "blocked", false, "only what was blocked")
	vmLogCmd.Flags().BoolVar(&vmLogJSON, "json", false, "the log's own JSON lines")
	vmUpCmd.Flags().StringVar(&vmUpImage, "image", "", "the vm block (ateam.hcl) whose image is cloned when NAME does not exist; built when missing")
	vmStopCmd.Flags().IntVar(&vmStopLaunch, "launch", 0, "the process of the launch that asks (ateam-vm-stop)")
	_ = vmStopCmd.Flags().MarkHidden("launch")
	vmUpCmd.Flags().StringVar(&vmUpFrom, "from", "", "the stopped VM to clone when NAME does not exist, by its own name; with a vm block as NAME, this folder's VM of that block is made from it")
	vmUpCmd.Flags().StringArrayVar(&vmUpProfile, "profile", nil, "with a vm block as NAME and --from: the profile a launch here uses, for what it adds to the block's mounts, hosts and ports (repeatable)")
	vmUpCmd.Flags().StringArrayVar(&vmUpMounts, "mount", nil, "folder of this machine a new clone sees, at the same path; :w for writable (repeatable)")
	vmUpCmd.Flags().StringArrayVar(&vmUpPorts, "port", nil, "port of the VM reachable from this machine's 127.0.0.1: PORT, or PORT:GUEST_PORT; replaces the VM's list (repeatable)")
	vmUpCmd.Flags().StringArrayVar(&vmUpDomains, "domain", nil, "host the VM reaches: HOST, *.HOST, or either with :PORT; replaces the VM's list (repeatable)")
	vmUpCmd.Flags().StringArrayVar(&vmUpDenied, "deny-domain", nil, "host the VM is refused, even when a --domain covers it (repeatable)")
	vmUpCmd.Flags().BoolVar(&vmUpOpen, "open", false, "Lima's own network, not confined: the internet and this machine's localhost")
	vmCmd.PersistentFlags().BoolVar(&vmVerbose, "verbose", false, "show limactl's own progress lines")
	for _, c := range []*cobra.Command{vmUpCmd, vmStopCmd, vmRmCmd} {
		c.Flags().BoolVar(&vmAll, "all", false, "every folder's VMs, not this folder's")
	}
	vmPruneCmd.Flags().BoolVar(&vmPruneDryRun, "dry-run", false, "list the images, remove nothing")
	vmCmd.AddCommand(vmUpCmd, vmExecCmd, vmRebuildCmd, vmPruneCmd, vmLsCmd, vmStopCmd, vmRmCmd, vmLogCmd)
	proxyCmd.AddCommand(proxyRunCmd)
	rootCmd.AddCommand(vmCmd, vmProxyChildCmd, vmProxyDaemonCmd, vmQEMUCmd, vmPipeCmd, vmKeeperCmd)
}
