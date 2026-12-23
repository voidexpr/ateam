package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/skills"
	"github.com/ateam/internal/vm"
)

// launchVM is the VM a profile gives a launch or a place (its block
// `vm "NAME" {}`): a clone of the image of that vm block, one per folder
// the launch works in and block. It is planned with the launch, which
// has no side effect, made when the launch starts, and started when its
// command does.
type launchVM struct {
	machines *vm.Machines
	name     string // the VM
	block    string // the vm block
	// image is what the block's image is built from; cloneImage names
	// instead a VM of the user's to clone, which ateam does not build.
	image      vm.Image
	cloneImage string
	// madeFrom names the VM this one is to be made from, in place of its
	// block's image: `ateam vm up BLOCK --from VM`.
	madeFrom string
	// docker says the launch gets the VM's Docker daemon.
	docker bool
	// workDir is the folder the launch works in, resolved.
	workDir string
	mounts  []vm.Mount
	// ports are the VM's ports published on this machine's 127.0.0.1.
	ports    []vm.Port
	allow    []string
	from     map[string]string // where each host of allow comes from
	deny     []string
	idle     time.Duration
	idleEver bool
	// os is the system; "" for this one.
	os string

	// typed is the path the working folder was reached by when it is not
	// workDir itself (a link above it); "" otherwise.
	typed string

	mu       sync.Mutex
	unseen   sync.Once
	shadowed sync.Once
	linked   sync.Once
}

// vmUpCommand is what a sandboxed command types to have the VM of its
// launch started again (it was stopped by hand, the machine slept): an
// outside command ateam adds to a launch whose profile names a VM.
const vmUpCommand = "ateam-vm-up"

// vmExecCommand is what a sandboxed command types to run a command in
// the VM of its launch, as the VM's user: `ateam-vm-exec CMD ARGS...`.
// The other outside command ateam adds to a launch whose profile has a
// VM. What it opens is the VM, which the launch's Docker already was:
// root in a machine that sees its mounts and reaches its hosts.
const vmExecCommand = "ateam-vm-exec"

// vmStopCommand and vmLsCommand are the two other outside commands of a
// launch whose profile has a VM, for that VM alone: one stops it (with
// vmUpCommand, a restart), the other says its state, its mounts and its
// ports.
const (
	vmStopCommand = "ateam-vm-stop"
	vmLsCommand   = "ateam-vm-ls"
)

// launchVMName names the VM of a block for the folder a launch works in:
// the folder's name, as far as a VM's name takes it, then what tells two
// folders of that name apart, then the block.
func launchVMName(workDir, block string) string {
	base := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, filepath.Base(workDir))
	base = strings.Trim(base, "-")
	if len(base) > 16 {
		base = strings.TrimRight(base[:16], "-")
	}
	if base == "" {
		base = "vm"
	}
	sum := sha256.Sum256([]byte(workDir))
	return base + "-" + hex.EncodeToString(sum[:3]) + "-" + block
}

// vmImage is what the image of a vm block is built from.
func vmImage(def runtime.VMConfig) vm.Image {
	return vm.Image{Block: def.Name, Template: def.CreateTemplate, BuildDomains: def.BuildDomains}
}

// planLaunchVM reads the VM of a composed profile, nil when it has no vm
// block. workDir is the folder the launch works in: "./" in a mount, and
// what the VM is named after.
func planLaunchVM(cfg *runtime.Config, prof *runtime.ProfileConfig, workDir string) (*launchVM, error) {
	vms, err := cfg.LaunchVMs(prof)
	if err != nil {
		return nil, err
	}
	switch len(vms) {
	case 0:
		return nil, nil
	case 1:
	default:
		return nil, fmt.Errorf("profile %q: %d vm blocks (%q, %q...): a launch gets one VM for now", prof.Name, len(vms), vms[0].Name, vms[1].Name)
	}
	def := vms[0]
	fail := func(err error) (*launchVM, error) {
		return nil, fmt.Errorf("profile %q, vm %q: %w", prof.Name, def.Name, err)
	}
	machines, err := vmMachines()
	if err != nil {
		return fail(err)
	}
	v := &launchVM{machines: machines, block: def.Name, name: launchVMName(workDir, def.Name), workDir: workDir,
		image: vmImage(def), cloneImage: def.CloneImage, docker: def.ExportDockerSocket}
	if err := vm.CheckName(v.name); err != nil {
		return fail(err)
	}
	if v.idle, v.idleEver, err = runtime.ParseIdleStop(def.IdleStop); err != nil {
		return fail(err)
	}
	home, _ := os.UserHomeDir()
	inWorkDir := func(path string) (string, error) {
		switch {
		case path == "." || path == "./":
			return workDir, nil
		case strings.HasPrefix(path, "./"):
			return filepath.Join(workDir, path), nil
		}
		return sandboxpolicy.ExpandPath(path, home)
	}
	for _, entry := range def.Mounts {
		mount, err := parseVMMount(entry, inWorkDir)
		if err != nil {
			return fail(err)
		}
		v.mounts = append(v.mounts, mount)
	}
	v.typed = typedDir(workDir)
	if v.ports, err = vmPorts(def.Ports); err != nil {
		return fail(err)
	}
	v.ports = vm.AutoPorts(v.name, v.ports)
	// The VM reaches the hosts written for it, in its definition and in
	// the profile's block, and those of the profiles they name
	// (domain_profiles).
	v.allow, v.from, v.deny = def.Domains, def.HostFrom, def.DenyDomains
	if _, err := vm.PolicyText(v.allow, v.deny); err != nil {
		return fail(err)
	}
	return v, nil
}

// vmPorts reads the ports of a configuration or of --port.
func vmPorts(entries []string) ([]vm.Port, error) {
	var ports []vm.Port
	for _, entry := range entries {
		host, guest, err := runtime.ParseVMPort(entry)
		if err != nil {
			return nil, err
		}
		ports = append(ports, vm.Port{Host: host, Guest: guest})
	}
	return ports, nil
}

// typedDir is dir, a resolved folder that is the current one or above
// it, as the shell that started this command names it, when that is
// another path: a link on the way (~/projects for ~/SyncDatabox/projects).
// The launch's command has that path as its $PWD, and names it in a
// `docker run -v "$PWD":...`. "" when the two are the same path.
func typedDir(dir string) string {
	typed, err := os.Getwd() // $PWD, when it names the current folder
	if err != nil {
		return ""
	}
	at, err := filepath.EvalSymlinks(typed)
	if err != nil || at == typed {
		return ""
	}
	for ; at != dir; at, typed = filepath.Dir(at), filepath.Dir(typed) {
		if at == filepath.Dir(at) || filepath.Base(at) != filepath.Base(typed) {
			return ""
		}
	}
	if resolved, err := filepath.EvalSymlinks(typed); err != nil || resolved != dir || typed == dir {
		return ""
	}
	return typed
}

// linkTypedScript makes, in a VM, the path its first argument a link to
// its second. A link or a mount that is there is left (a VM made before
// had the folder mounted there). A plain folder of the VM's own disk is
// in the way: Docker made it for a `-v "$PWD":...` from when the folder
// was not mounted. It is moved aside, never removed, and named.
const linkTypedScript = `[ -L "$1" ] && exit 0
mountpoint -q "$1" && exit 0
if [ -e "$1" ]; then aside="$1.before-ateam-$$"; mv "$1" "$aside" && echo "$aside" || exit 1; fi
mkdir -p "$(dirname "$1")" && ln -s "$2" "$1"`

// linkTyped gives the VM the working folder under the path it was typed
// with too, when that is a link on this machine: a VM sees a folder at
// the path it is mounted by, the resolved one, and `docker run -v
// "$PWD":...` names the typed one. A link in the VM, not a second mount:
// it needs no restart, so a launch from either path uses the VM as the
// other left it.
func (v *launchVM) linkTyped(ctx context.Context) {
	if v.typed == "" || !v.seesWorkDir() {
		return
	}
	v.linked.Do(func() {
		out, err := v.machines.Driver.Exec(ctx, v.name, nil, "sudo", "sh", "-c", linkTypedScript, "sh", v.typed, v.workDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ateam: VM %s: the working folder is not linked under %s in it (%v): there it is at %s only\n", v.name, v.typed, err, v.workDir)
			return
		}
		if aside := strings.TrimSpace(string(out)); aside != "" {
			fmt.Fprintf(os.Stderr, "ateam: VM %s: its own disk held a folder at %s, where the working folder is linked now (made by a `docker run -v` before the folder was mounted, or by hand). It is kept, as %s\n", v.name, v.typed, aside)
		}
	})
}

// seesWorkDir reports whether the VM mounts the folder the launch works
// in, by itself or by a folder above it.
func (v *launchVM) seesWorkDir() bool {
	return slices.ContainsFunc(v.mounts, func(m vm.Mount) bool { return pathInside(v.workDir, m.Path) })
}

// sayUnseen says, once, that the launch has the Docker of a VM that does
// not see its working folder: Docker then makes an empty folder on the
// VM's own disk for a `-v "$PWD":...`, with no error.
func (v *launchVM) sayUnseen() {
	if v == nil || !v.docker || v.seesWorkDir() {
		return
	}
	v.unseen.Do(func() {
		fmt.Fprintf(os.Stderr, "ateam: VM %s gives Docker and does not see the working folder: `docker run -v \"$PWD\":...` gets an empty folder there. The profile capability/docker-project mounts it\n", v.name)
	})
}

// shadowScript prints, among the paths it is given, those where the
// VM's own disk holds files under what is mounted there: the disk is
// looked at through a second mount of it, which shows no other mount.
const shadowScript = `d=$(mktemp -d) && mount --bind / "$d" || exit 0
for p in "$@"; do [ -n "$(ls -A "$d$p" 2>/dev/null)" ] && echo "$p"; done
umount "$d"; rmdir "$d"`

// sayShadowed says, once, which mounts of a running VM hide files of the
// VM's own disk: left by a `docker run -v` from when the folder was not
// mounted, or copied there by hand. Nothing is removed.
func (v *launchVM) sayShadowed(ctx context.Context) {
	if len(v.mounts) == 0 {
		return
	}
	v.shadowed.Do(func() {
		argv := []string{"sudo", "sh", "-c", shadowScript, "sh"}
		for _, m := range v.mounts {
			argv = append(argv, m.Path)
		}
		out, err := v.machines.Driver.Exec(ctx, v.name, nil, argv...)
		if err != nil {
			return
		}
		for path := range strings.Lines(string(out)) {
			if path = strings.TrimSpace(path); path != "" {
				fmt.Fprintf(os.Stderr, "ateam: VM %s: its own disk holds files at %s, hidden now that this machine's folder is mounted there (made by a `docker run -v` before the mount, or copied by hand). They are kept, and take room on its disk\n", v.name, path)
			}
		}
	})
}

// parseVMMount reads a mount as it is written, "PATH" or "PATH:w", its
// path made absolute by resolve.
func parseVMMount(entry string, resolve func(string) (string, error)) (vm.Mount, error) {
	path, writable := strings.CutSuffix(entry, ":w")
	path, err := resolve(path)
	if err != nil {
		return vm.Mount{}, fmt.Errorf("mount %q: %w", entry, err)
	}
	if writable {
		path += ":w"
	}
	return vm.ParseMount(path)
}

func (v *launchVM) dir() string          { return v.machines.Dir(v.name) }
func (v *launchVM) dockerSocket() string { return v.machines.Driver.DockerSocket(v.name) }
func (v *launchVM) dockerConfig() string { return v.machines.DockerConfig(v.name) }
func (v *launchVM) source() string       { return "vm " + v.block }

func (v *launchVM) goos() string {
	if v.os != "" {
		return v.os
	}
	return goruntime.GOOS
}

// vmPortEnv starts the name of the variable that tells a launch the port
// of this machine a port of its VM is published on: ATEAM_VM_PORT_3000
// for the VM's port 3000.
const vmPortEnv = "ATEAM_VM_PORT_"

// grant adds to a launch what its VM gives it. The port of this machine
// each published port of the VM is on, in a variable. And for a VM whose
// block exports its Docker, what reaches it: the socket, the two
// variables the docker command reads, and the Docker client config ateam
// writes for the VM, which hands its proxy to the containers and builds
// docker starts.
func (v *launchVM) grant(connect []sandboxpolicy.SocketEntry, env []sandboxpolicy.EnvEntry, extra []sandboxpolicy.LaunchRule) ([]sandboxpolicy.SocketEntry, []sandboxpolicy.EnvEntry, []sandboxpolicy.LaunchRule) {
	if v == nil {
		return connect, env, extra
	}
	for _, p := range v.ports {
		env = append(env, sandboxpolicy.EnvEntry{Entry: fmt.Sprintf("%s%d=%d", vmPortEnv, p.Guest, p.Host), Source: v.source()})
	}
	if !v.docker {
		return connect, env, extra
	}
	extra = slices.Clone(extra)
	if v.goos() == "linux" {
		// On Linux a sandbox holds the file it was shown, not its path:
		// the socket of a VM started again is another file, which a
		// session that began before would not see. The folder it is in
		// is shown instead (it holds nothing else), and a socket that is
		// visible can be connected to there.
		extra = append(extra, sandboxpolicy.LaunchRule{Kind: sandboxpolicy.LaunchRead, Path: filepath.Dir(v.dockerSocket()), Source: v.source()})
	} else {
		connect = append(connect, sandboxpolicy.SocketEntry{Path: v.dockerSocket(), Source: v.source()})
	}
	env = append(env,
		sandboxpolicy.EnvEntry{Entry: "DOCKER_HOST=unix://" + v.dockerSocket(), Source: v.source()},
		sandboxpolicy.EnvEntry{Entry: "DOCKER_CONFIG=" + v.dockerConfig(), Source: v.source()})
	extra = append(extra,
		sandboxpolicy.LaunchRule{Kind: sandboxpolicy.LaunchRead, Path: v.dockerConfig(), Source: v.source()},
		// buildx keeps its own notes beside the config it reads.
		sandboxpolicy.LaunchRule{Kind: sandboxpolicy.LaunchWrite, Path: filepath.Join(v.dockerConfig(), "buildx"), Source: v.source()})
	if plugins := v.machines.UserDockerPlugins; plugins != "" {
		extra = append(extra, sandboxpolicy.LaunchRule{Kind: sandboxpolicy.LaunchRead, Path: plugins, Source: v.source()})
	}
	return connect, env, extra
}

// reachPorts adds to a launch's hosts the ports of this machine its VM is
// published on, and returns those it added: a command reaches the
// servers of its own VM without its profile naming a number.
func (v *launchVM) reachPorts(domains []string) ([]string, []string) {
	if v == nil {
		return domains, nil
	}
	var added []string
	for _, p := range v.ports {
		entry := fmt.Sprintf("localhost:%d", p.Host)
		if !slices.Contains(domains, entry) && !slices.Contains(added, entry) {
			added = append(added, entry)
		}
	}
	return slices.Concat(domains, added), added
}

// logFile is the log of the VM's proxy, and logSize how long it is now:
// what a launch reads after its command to say what the VM was refused.
func (v *launchVM) logFile() string {
	return filepath.Join(vm.LogDir(v.dir()), "network.jsonl")
}

func (v *launchVM) logSize() int64 {
	if v == nil {
		return 0
	}
	if fi, err := os.Stat(v.logFile()); err == nil {
		return fi.Size()
	}
	return 0
}

// mountsFile records what a VM was made to see of this machine.
func (v *launchVM) mountsFile() string {
	return v.machines.MountsFile(v.name)
}

func (v *launchVM) mountsText() string {
	var lines []string
	for _, m := range v.mounts {
		lines = append(lines, m.String())
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n") + "\n"
}

// create makes the VM where it is missing, stopped: its image built
// first when that is missing too, which takes minutes and says so. A VM
// that exists keeps the mounts it was made with: other ones are refused,
// not applied behind the user's back.
func (v *launchVM) create(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.createLocked(ctx)
}

func (v *launchVM) createLocked(ctx context.Context) error {
	if err := v.machines.Driver.Check(ctx, v.name); err != nil {
		return err
	}
	_, found, err := v.machines.Find(ctx, v.name)
	if err != nil {
		return err
	}
	if found {
		_, err := v.syncMounts(ctx)
		return err
	}
	image, what := v.cloneImage, "image"
	switch {
	case v.madeFrom != "":
		image, what = v.madeFrom, "VM"
	case image == "":
		var err error
		if image, err = v.machines.BuildImage(ctx, v.image, false, sayAteam); err != nil {
			return err
		}
	}
	sayAteam(fmt.Sprintf("VM %s: cloning the %s %s", v.name, what, image))
	if _, _, err := v.machines.Create(ctx, vm.UpSpec{Name: v.name, From: image, Mounts: v.mounts}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(v.dockerConfig(), "buildx"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(v.imageFile(), []byte(image+"\n"), 0o600); err != nil {
		return err
	}
	if v.madeFrom != "" {
		if err := os.WriteFile(v.madeFromFile(), []byte(v.madeFrom+"\n"), 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(v.mountsFile(), []byte(v.mountsText()), 0o600)
}

// imageFile records the image a VM was cloned from, and staleFile the
// image the user was last told the VM is not a clone of. madeFromFile
// records the VM it was made from on purpose (`ateam vm up BLOCK --from
// VM`), in place of its block's image.
func (v *launchVM) imageFile() string    { return v.machines.ImageFile(v.name) }
func (v *launchVM) staleFile() string    { return filepath.Join(v.dir(), "image-told") }
func (v *launchVM) madeFromFile() string { return filepath.Join(v.dir(), "made-from") }

// upFrom makes the VM as a clone of the VM source, with the mounts, the
// hosts and the ports of its block, and starts it. Only a VM that is not
// there yet: one that exists is not made again behind the user's back.
func (v *launchVM) upFrom(ctx context.Context, source string) error {
	if err := v.machines.Driver.Check(ctx, v.name); err != nil {
		return err
	}
	if _, found, err := v.machines.Find(ctx, v.name); err != nil {
		return err
	} else if found {
		return fmt.Errorf("this folder has a VM of vm %q already (%s): --from makes it, and does not change one that exists. `ateam vm rm %s` first to have it made again from %s", v.block, v.name, v.name, source)
	}
	v.madeFrom = source
	return v.up(ctx)
}

// sayStale says, once for each new image, that the VM is a clone of
// another image than its block's now: the VM is kept, with what was
// installed and built in it. Not of a VM made from another on purpose.
func (v *launchVM) sayStale() {
	now := v.cloneImage
	if now == "" {
		now = v.machines.ImageName(v.image)
	}
	had, err := os.ReadFile(v.imageFile())
	if err != nil || strings.TrimSpace(string(had)) == now || fileExists(v.madeFromFile()) {
		return
	}
	if told, _ := os.ReadFile(v.staleFile()); strings.TrimSpace(string(told)) == now {
		return
	}
	fmt.Fprintf(os.Stderr, "ateam: VM %s was made from the image %s, and vm %q is defined otherwise now: the VM is kept as it is. `ateam vm rm %s` to have it made again from the new definition\n",
		v.name, strings.TrimSpace(string(had)), v.block, v.name)
	_ = os.WriteFile(v.staleFile(), []byte(now+"\n"), 0o600)
}

// syncMounts gives a VM that exists the profile's mounts when it was made
// with others, and reports whether it stopped the VM for it.
func (v *launchVM) syncMounts(ctx context.Context) (stopped bool, err error) {
	had, err := os.ReadFile(v.mountsFile())
	if err != nil || string(had) == v.mountsText() {
		return false, nil
	}
	// A VM made before 2026-12-23 by a launch started from a link to the
	// folder has the folder mounted under that path too. It is the same
	// folder: it is kept, and nothing is restarted for it.
	for line := range strings.Lines(string(had)) {
		m, err := vm.ParseMount(strings.TrimSpace(line))
		if err != nil || slices.Contains(v.mounts, m) {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(m.Path); err == nil && resolved != m.Path &&
			slices.Contains(v.mounts, vm.Mount{Path: resolved, Writable: m.Writable}) {
			v.mounts = append(v.mounts, m)
		}
	}
	if string(had) == v.mountsText() {
		return false, nil
	}
	// Other mounts than it was made with: the VM is stopped, given the
	// profile's, and started again by what follows. Its disk, and
	// Docker's images and cache in it, stay. Not under another launch
	// that uses it: its containers would end.
	if others := v.machines.OtherUsers(v.name, os.Getpid()); others > 0 {
		return false, fmt.Errorf("the VM %s was made with other mounts than the profile's now, and %d other launch(es) use it: it is not restarted under them. Its mounts:\n%sEnd them, or use the same mounts", v.name, others, had)
	}
	fmt.Fprintf(os.Stderr, "ateam: VM %s: its mounts change (now: %s): it is stopped and started again\n", v.name, mountsLine(v.mountsText()))
	if err := v.machines.SetMounts(ctx, v.name, v.mounts); err != nil {
		return false, err
	}
	return true, os.WriteFile(v.mountsFile(), []byte(v.mountsText()), 0o600)
}

// syncPorts stops a running VM that publishes other ports than the
// profile's now, for the start that follows to give it the profile's:
// ports are set at a start. Not under another launch that uses it.
func (v *launchVM) syncPorts(ctx context.Context) (stopped bool, err error) {
	had := v.machines.Ports(v.name)
	if vm.SamePorts(had, v.ports) {
		return false, nil
	}
	if others := v.machines.OtherUsers(v.name, os.Getpid()); others > 0 {
		return false, fmt.Errorf("the VM %s publishes other ports on this machine (%s) than the profile's now (%s), and %d other launch(es) use it: it is not restarted under them. End them, or use the same ports", v.name, vm.PortsText(had), vm.PortsText(v.ports), others)
	}
	fmt.Fprintf(os.Stderr, "ateam: VM %s: its ports change (now: %s): it is stopped and started again\n", v.name, vm.PortsText(v.ports))
	return true, v.machines.Stop(ctx, v.name)
}

// up has the VM running for this process, which holds a lease on it
// until it ends: made when missing, started when stopped, its network
// held to the profile's hosts, its keeper started.
func (v *launchVM) up(ctx context.Context) error {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	// The lease first: a keeper about to stop the VM sees it.
	if err := v.machines.Lease(v.name, os.Getpid()); err != nil {
		return err
	}
	inst, found, err := v.machines.Find(ctx, v.name)
	if err != nil {
		return err
	}
	if !found {
		if err := v.createLocked(ctx); err != nil {
			return err
		}
	} else if stopped, err := v.syncMounts(ctx); err != nil {
		return err
	} else {
		v.sayStale()
		if stopped {
			inst.Status = "Stopped"
		}
	}
	if inst.Running() {
		stopped, err := v.syncPorts(ctx)
		if err != nil {
			return err
		}
		if stopped {
			inst.Status = "Stopped"
		}
	}
	if !inst.Running() {
		fmt.Fprintf(os.Stderr, "ateam: VM %s: starting it (a few seconds)\n", v.name)
	}
	run, err := v.machines.Up(ctx, vm.RunSpec{UpSpec: vm.UpSpec{Name: v.name}, Allow: v.allow, Deny: v.deny, SetHosts: true, Ports: v.ports, SetPorts: true})
	if err != nil {
		return err
	}
	sayNetwork(run)
	v.linkTyped(ctx)
	if inst.Running() {
		// Its keeper runs already, and sees the lease.
		return nil
	}
	v.sayShadowed(ctx)
	return v.machines.Keep(v.name, v.idle, v.idleEver)
}

// isVMExec reports whether an outside command is the one withVMCommands
// adds: a profile's own entry of that name has the profile as its source.
func isVMExec(entry broker.Entry) bool {
	return strings.HasPrefix(entry.Source, "vm ") && slices.Equal(entry.Asked, []string{vmExecCommand})
}

// tellAgent installs, in the folder the launch works in, the skill that
// tells an agent it has a VM and how to reach it. A folder that cannot be
// written is said, and the launch goes on: the VM is there all the same.
func (v *launchVM) tellAgent(workDir string) {
	if v == nil {
		return
	}
	if err := skills.Install(workDir, skills.VM, v.portsSkill()); err != nil {
		fmt.Fprintf(os.Stderr, "ateam: the skill that tells an agent of its VM was not written (%v): the agent has %s, %s, %s and %s all the same\n", err, vmExecCommand, vmUpCommand, vmStopCommand, vmLsCommand)
	}
}

// portsSkill is what the skill says of this VM's ports, "" for none.
func (v *launchVM) portsSkill() string {
	if len(v.ports) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Ports of the VM reachable from this machine\n\n")
	for _, p := range v.ports {
		fmt.Fprintf(&b, "- `localhost:%d` on this machine reaches port %d of the VM (`$%s%d` is %d).\n", p.Host, p.Guest, vmPortEnv, p.Guest, p.Host)
	}
	b.WriteString("\nA server in the VM that listens on one of these ports is reachable there\na few seconds after it starts listening. No other port of the VM is.\nThis session reaches them too, at `localhost:PORT` with the port of this\nmachine.\n")
	return b.String()
}

// describe says, for a launch's summary, what VM it gets.
func (v *launchVM) describe() string {
	mounts := describeMounts(v.mountsText())
	network := "no network"
	if len(v.allow) > 0 {
		network = "network held to " + strings.Join(v.allow, ", ")
	}
	idle := "never stopped for being unused"
	if v.idleEver {
		idle = "stopped after " + v.idle.String() + " unused"
	}
	docker := "its Docker given to the command"
	if !v.docker {
		docker = "no Docker socket given"
	}
	ports := "no port published on this machine"
	if len(v.ports) > 0 {
		ports = "ports published on 127.0.0.1: " + vm.PortsText(v.ports)
	}
	return fmt.Sprintf("%s (vm %q); %s; %s; %s; %s; %s", v.name, v.block, docker, mounts, network, ports, idle)
}

// describeMounts says what a VM sees of this machine, from the text of
// its mounts file.
func describeMounts(text string) string {
	line := mountsLine(text)
	if line == "" {
		return "nothing of this machine mounted"
	}
	return "mounted: " + line
}

// mountsLine is the text of a mounts file on one line.
func mountsLine(text string) string {
	return strings.ReplaceAll(strings.TrimSpace(text), "\n", ", ")
}

// withVMCommands adds to the outside commands of a launch those that are
// its VM's: the ones that start it again, stop it and describe it, and
// the one that runs a command in it. Each names the launch's VM: none
// reaches another.
func withVMCommands(list broker.List, v *launchVM) (broker.List, error) {
	if v == nil {
		return list, nil
	}
	self, err := ownExecutable()
	if err != nil {
		return nil, err
	}
	return append(list, broker.Entry{
		Text:  vmUpCommand + " => ateam vm up " + v.name + " @ " + broker.Unsandboxed,
		Asked: []string{vmUpCommand}, Run: []string{self, "vm", "up", v.name},
		Where: broker.Unsandboxed, Source: v.source(),
	}, broker.Entry{
		Text:  vmStopCommand + " => ateam vm stop " + v.name + " @ " + broker.Unsandboxed,
		Asked: []string{vmStopCommand}, Run: []string{self, "vm", "stop", "--launch", strconv.Itoa(os.Getpid()), v.name},
		Where: broker.Unsandboxed, Source: v.source(),
	}, broker.Entry{
		Text:  vmLsCommand + " => ateam vm ls " + v.name + " @ " + broker.Unsandboxed,
		Asked: []string{vmLsCommand}, Run: []string{self, "vm", "ls", v.name},
		Where: broker.Unsandboxed, Source: v.source(),
	}, broker.Entry{
		Text:  vmExecCommand + " * => ateam vm exec " + v.name + " -- @ " + broker.Unsandboxed,
		Asked: []string{vmExecCommand}, Run: []string{self, "vm", "exec", v.name, "--"}, Open: true,
		Where: broker.Unsandboxed, Source: v.source(),
	}), nil
}
