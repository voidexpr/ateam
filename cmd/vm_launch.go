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
	"strings"
	"sync"
	"time"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/ateam/internal/vm"
)

// launchVM is the VM a profile gives a launch or a place (`vm = "NAME"`):
// a clone of that block's image, one per folder the launch works in and
// block. It is planned with the launch, which has no side effect, made
// when the launch starts, and started when its command does.
type launchVM struct {
	machines *vm.Machines
	name     string // the Lima VM
	block    string // the vm block
	chain    []vm.ImageLayer
	mounts   []vm.Mount
	allow    []string
	deny     []string
	idle     time.Duration
	idleEver bool
	// os is the system; "" for this one.
	os string

	mu sync.Mutex
}

// vmUpCommand is what a sandboxed command types to have the VM of its
// launch started again (it was stopped by hand, the machine slept): an
// outside command ateam adds to a launch whose profile names a VM.
const vmUpCommand = "ateam-vm-up"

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

// vmChain is the image of a vm block as the VMs build it.
func vmChain(cfg *runtime.Config, block string) ([]vm.ImageLayer, []runtime.VMLayer, error) {
	blocks, err := cfg.VMChain(block)
	if err != nil {
		return nil, nil, err
	}
	chain := make([]vm.ImageLayer, len(blocks))
	for i, b := range blocks {
		chain[i] = vm.ImageLayer{Name: b.Name, Template: b.Template, CPUs: b.CPUs, Memory: b.Memory, Disk: b.Disk, BuildDomains: b.BuildDomains}
		for _, s := range b.Scripts {
			chain[i].Scripts = append(chain[i].Scripts, vm.Script{Name: s.Name, Content: s.Content})
		}
	}
	return chain, blocks, nil
}

// planLaunchVM reads the VM of a composed profile, nil when it names
// none. workDir is the folder the launch works in: "./" in a mount, and
// what the VM is named after.
func planLaunchVM(cfg *runtime.Config, prof *runtime.ProfileConfig, workDir string) (*launchVM, error) {
	if prof.VM == "" {
		if len(prof.Mounts) > 0 {
			return nil, fmt.Errorf("profile %q: mounts are a VM's, and the profile names no vm", prof.Name)
		}
		return nil, nil
	}
	fail := func(err error) (*launchVM, error) {
		return nil, fmt.Errorf("profile %q, vm %q: %w", prof.Name, prof.VM, err)
	}
	chain, blocks, err := vmChain(cfg, prof.VM)
	if err != nil {
		return fail(err)
	}
	machines, err := vmMachines()
	if err != nil {
		return fail(err)
	}
	v := &launchVM{machines: machines, block: prof.VM, chain: chain, name: launchVMName(workDir, prof.VM)}
	if err := vm.CheckName(v.name); err != nil {
		return fail(err)
	}
	if v.idle, v.idleEver, err = runtime.ParseIdleStop(blocks[len(blocks)-1].IdleStop); err != nil {
		return fail(err)
	}
	home, _ := os.UserHomeDir()
	for _, entry := range prof.Mounts {
		path, writable := strings.CutSuffix(entry, ":w")
		switch {
		case path == "." || path == "./":
			path = workDir
		case strings.HasPrefix(path, "./"):
			path = filepath.Join(workDir, path)
		default:
			if path, err = sandboxpolicy.ExpandPath(path, home); err != nil {
				return fail(fmt.Errorf("mount %q: %w", entry, err))
			}
		}
		if writable {
			path += ":w"
		}
		mount, err := vm.ParseMount(path)
		if err != nil {
			return fail(err)
		}
		v.mounts = append(v.mounts, mount)
	}
	// The VM reaches what the profile's command reaches, and no port of
	// this machine: a localhost entry is the command's alone.
	notLocal := func(host string) bool {
		return host != "localhost" && !strings.HasPrefix(host, "localhost:") && !strings.HasPrefix(host, "127.0.0.1")
	}
	for _, host := range prof.Domains {
		if notLocal(host) {
			v.allow = append(v.allow, host)
		}
	}
	for _, host := range prof.DenyDomains {
		if notLocal(host) {
			v.deny = append(v.deny, host)
		}
	}
	if _, err := vm.PolicyText(v.allow, v.deny); err != nil {
		return fail(err)
	}
	return v, nil
}

func (v *launchVM) dockerSocket() string { return v.machines.Lima.DockerSocket(v.name) }
func (v *launchVM) dockerConfig() string { return filepath.Join(v.machines.State, v.name, "docker") }
func (v *launchVM) source() string       { return "vm " + v.block }

func (v *launchVM) goos() string {
	if v.os != "" {
		return v.os
	}
	return goruntime.GOOS
}

// grant adds to a launch what reaches its VM's Docker: the socket, the
// two variables the docker command reads, and the Docker client config
// ateam writes for the VM, which hands its proxy to the containers and
// builds docker starts.
func (v *launchVM) grant(connect []sandboxpolicy.SocketEntry, env []sandboxpolicy.EnvEntry, extra []sandboxpolicy.LaunchRule) ([]sandboxpolicy.SocketEntry, []sandboxpolicy.EnvEntry, []sandboxpolicy.LaunchRule) {
	if v == nil {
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

// logFile is the log of the VM's proxy, and logSize how long it is now:
// what a launch reads after its command to say what the VM was refused.
func (v *launchVM) logFile() string {
	return filepath.Join(vm.LogDir(filepath.Join(v.machines.State, v.name)), "network.jsonl")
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
	return filepath.Join(v.machines.State, v.name, "mounts")
}

func (v *launchVM) mountsText() string {
	var lines []string
	for _, m := range v.mounts {
		line := m.Path
		if m.Writable {
			line += ":w"
		}
		lines = append(lines, line)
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
	if err := v.machines.Lima.Check(ctx, v.name); err != nil {
		return err
	}
	_, found, err := v.machines.Lima.Find(ctx, v.name)
	if err != nil {
		return err
	}
	if found {
		_, err := v.syncMounts(ctx)
		return err
	}
	say := func(line string) { fmt.Fprintln(os.Stderr, "ateam: "+line) }
	image, err := v.machines.BuildImage(ctx, v.chain, say)
	if err != nil {
		return err
	}
	say(fmt.Sprintf("VM %s: cloning the image %s", v.name, image))
	if _, _, err := v.machines.Create(ctx, vm.UpSpec{Name: v.name, From: image, Mounts: v.mounts}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(v.dockerConfig(), "buildx"), 0o700); err != nil {
		return err
	}
	return os.WriteFile(v.mountsFile(), []byte(v.mountsText()), 0o600)
}

// syncMounts gives a VM that exists the profile's mounts when it was made
// with others, and reports whether it stopped the VM for it.
func (v *launchVM) syncMounts(ctx context.Context) (stopped bool, err error) {
	had, err := os.ReadFile(v.mountsFile())
	if err != nil || string(had) == v.mountsText() {
		return false, nil
	}
	// Other mounts than it was made with: the VM is stopped, given the
	// profile's, and started again by what follows. Its disk, and
	// Docker's images and cache in it, stay. Not under another launch
	// that uses it: its containers would end.
	if others := v.machines.OtherUsers(v.name, os.Getpid()); others > 0 {
		return false, fmt.Errorf("the VM %s was made with other mounts than the profile's now, and %d other launch(es) use it: it is not restarted under them. Its mounts:\n%sEnd them, or use the same mounts", v.name, others, had)
	}
	fmt.Fprintf(os.Stderr, "ateam: VM %s: its mounts change (now: %s): it is stopped and started again\n", v.name, strings.ReplaceAll(strings.TrimSpace(v.mountsText()), "\n", ", "))
	if err := v.machines.SetMounts(ctx, v.name, v.mounts); err != nil {
		return false, err
	}
	return true, os.WriteFile(v.mountsFile(), []byte(v.mountsText()), 0o600)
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
	inst, found, err := v.machines.Lima.Find(ctx, v.name)
	if err != nil {
		return err
	}
	if !found {
		if err := v.createLocked(ctx); err != nil {
			return err
		}
	} else if stopped, err := v.syncMounts(ctx); err != nil {
		return err
	} else if stopped {
		inst.Status = "Stopped"
	}
	if !inst.Running() {
		fmt.Fprintf(os.Stderr, "ateam: VM %s: starting it (a few seconds)\n", v.name)
	}
	if _, err := v.machines.Up(ctx, vm.RunSpec{UpSpec: vm.UpSpec{Name: v.name}, Allow: v.allow, Deny: v.deny, SetHosts: true}); err != nil {
		return err
	}
	if inst.Running() {
		// Its keeper runs already, and sees the lease.
		return nil
	}
	return v.machines.Keep(v.name, v.idle, v.idleEver)
}

// describe says, for a launch's summary, what VM it gets.
func (v *launchVM) describe() string {
	mounts := "nothing of this machine mounted"
	if len(v.mounts) > 0 {
		mounts = "mounted: " + strings.ReplaceAll(strings.TrimSpace(v.mountsText()), "\n", ", ")
	}
	network := "no network"
	if len(v.allow) > 0 {
		network = "network held to " + strings.Join(v.allow, ", ")
	}
	idle := "never stopped for being unused"
	if v.idleEver {
		idle = "stopped after " + v.idle.String() + " unused"
	}
	return fmt.Sprintf("%s (vm %q); %s; %s; %s", v.name, v.block, mounts, network, idle)
}

// withVMUp adds to the outside commands of a launch the one that starts
// its VM again.
func withVMUp(list broker.List, v *launchVM) (broker.List, error) {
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
	}), nil
}
