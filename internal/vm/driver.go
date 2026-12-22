package vm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Driver is one VM technology: it makes, starts and stops the VMs, and
// holds their network. Machines does the rest with any driver: the proxy,
// the setup in the guest, the check of each start, the idle stop.
//
// A new technology is a new implementation of this interface, linked into
// ateam (internal/vm/lima is the one there is).
//
// # What a driver must do to hold a VM's network
//
// A VM started with a Hold reaches one thing, the port of its proxy on
// this machine, by a rule on this machine that root in the VM cannot
// change. No port of the VM is published on this machine but those of
// Hold.Ports, each on 127.0.0.1 alone. The driver's documentation says
// how its technology does it. The Lima driver:
//
//   - macOS: Lima's own start command, run under a profile file written
//     for the VM. Everything allowed, the network closed but the VM's ssh
//     port, the sockets of its Lima folder and its proxy's port:
//
//     /usr/bin/sandbox-exec -f ~/.ateam/state/vm/NAME/sandbox.sb \
//     limactl start --tty=false --timeout 5m NAME
//
//   - Linux: Lima's own start command, with one variable that names a
//     program of ateam's to start QEMU through:
//
//     QEMU_SYSTEM_X86_64=~/.ateam/state/vm/NAME/qemu \
//     limactl start --tty=false --timeout 5m NAME
//
//     That program adds to the one network argument Lima writes for QEMU
//     restrict=on (the VM cut off from everything) and a guestfwd (one
//     address in the VM that leads to its proxy), then becomes QEMU. A
//     network shape it does not know is refused: QEMU is not started.
//
// Both hold the network only: neither does anything about files.
//
// Whatever the driver, Machines checks from inside the VM at each start
// that a connection by number fails and that the proxy refuses a host on
// no list, and stops a VM that fails.
//
// # Secrets
//
// The proxy's URL holds its password. A driver never writes it on a
// command line or in the environment of a process of this machine: other
// processes read those.
type Driver interface {
	// Name is the technology's, as a vm block names it.
	Name() string
	// Check says what keeps the VMs from working on this machine: the
	// tool missing or too old, or a VM name that does not fit ("" for
	// none yet).
	Check(ctx context.Context, name string) error
	// List returns the VMs there are.
	List(ctx context.Context) ([]Instance, error)
	// CreateBase makes the stopped VM name from def, seeing no folder of
	// this machine. What the template installs is installed by the VM's
	// first start.
	CreateBase(ctx context.Context, name string, def BaseDefinition) error
	// Clone makes the VM `to` as a copy of the stopped VM `from`, seeing
	// the folders of mounts and no other.
	Clone(ctx context.Context, from, to string, mounts []Mount) error
	// SetMounts replaces the mounts of a stopped VM.
	SetMounts(ctx context.Context, name string, mounts []Mount) error
	// CanHold says why the network of a VM cannot be held on this
	// machine; nil when it can.
	CanHold(inst Instance) error
	// Start starts a stopped VM and returns once it is ready: with its
	// network held to the proxy of hold, and told that proxy as its own
	// (the proxy variables of its sessions); with the technology's own
	// network, not held, when hold is nil.
	Start(ctx context.Context, inst Instance, hold *Hold) (Facts, error)
	// CheckHeld shows, from this machine, that a running VM was started
	// held, as far as the technology lets it be seen; nil when it shows
	// nothing more than the start did.
	CheckHeld(ctx context.Context, name string) error
	// Exec runs a command in a running VM, as its user, with stdin as its
	// input, and returns its output. A command that fails is an error.
	Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error)
	// Command is a command of this machine that runs argv in a running
	// VM, as its user: its input, its outputs and its exit code are the
	// VM command's. It runs in dir when the VM sees that folder, in the
	// user's home otherwise. Not started: the caller runs it.
	Command(name, dir string, argv ...string) (*exec.Cmd, error)
	// Stop stops a running VM.
	Stop(ctx context.Context, name string) error
	// Delete removes a VM and its disk, running or not.
	Delete(ctx context.Context, name string) error

	// PIDFile is a file that names the process of this machine a running
	// VM lives in. A VM's proxy ends when that process does, and what the
	// file holds tells one start of the VM from another.
	PIDFile(name string) string
	// DockerSocket is where the Docker daemon of a VM is reached on this
	// machine, whether or not the VM has one.
	DockerSocket(name string) string
	// LookCommand is a command line a person runs to get a shell in a
	// running VM, for an error message.
	LookCommand(name string) string
}

// Hold is what a VM's network is held to.
type Hold struct {
	// Listen is where the VM's proxy listens on this machine, a loopback
	// HOST:PORT.
	Listen string
	// URL is the proxy's as this machine names it, password included.
	URL string
	// StateDir is ateam's folder for the VM: a driver writes there the
	// files that hold the VM (a sandbox profile, a wrapper program).
	StateDir string
	// Build says the start is the one an image is built by: what the
	// template installs is installed during it, which takes minutes.
	Build bool
	// Ports are the ports of the VM to publish on this machine's
	// 127.0.0.1, and no other is.
	Ports []Port
}

// URLFor is the proxy's URL as named from where the proxy is at addr
// (HOST:PORT), password included.
func (h Hold) URLFor(addr string) string {
	return strings.Replace(h.URL, "@"+h.Listen, "@"+addr, 1)
}

// Facts is what a start says of a VM.
type Facts struct {
	// ProxyInVM is the VM's proxy as the VM names it, HOST:PORT; "" for a
	// VM that is not held.
	ProxyInVM string
}

// BaseDefinition is what a VM is first made of.
type BaseDefinition struct {
	// Template is the VM's template, in the technology's own format: the
	// text of a vm block's create_template.
	Template string
}

// Instance is a VM as its driver lists it.
type Instance struct {
	Name         string `json:"name"`
	Status       string `json:"status"` // Running, Stopped, Broken...
	Dir          string `json:"dir"`
	VMType       string `json:"vmType"`
	Arch         string `json:"arch"`
	CPUs         int    `json:"cpus"`
	Memory       int64  `json:"memory"` // bytes
	Disk         int64  `json:"disk"`   // bytes, the ceiling
	SSHLocalPort int    `json:"sshLocalPort"`
}

// Running reports whether the VM runs.
func (i Instance) Running() bool { return i.Status == "Running" }

// Port is a TCP port of a VM reachable from this machine: Host on
// 127.0.0.1 here leads to Guest in the VM, whether its server listens on
// 127.0.0.1 or on every address there.
type Port struct {
	Host, Guest int
}

// Auto ports: a port of this machine left to ateam ("0:GUEST_PORT") is
// taken from this range, outside the ports a system gives out by itself
// (from 32768 on Linux, 49152 on macOS).
const (
	autoPortFirst = 20000
	autoPortCount = 12768
)

// AutoPorts gives each port of ports whose Host is 0 a port of this
// machine: a number that follows the VM's name and the port of the VM,
// so that it is the same at every start, known before the VM is, and
// another for the VM of another folder. A number the list already holds
// is passed over. Nothing says it is free: a start refuses a port that
// is taken, and names it.
func AutoPorts(name string, ports []Port) []Port {
	if !slices.ContainsFunc(ports, func(p Port) bool { return p.Host == 0 }) {
		return ports
	}
	taken := map[int]bool{}
	for _, p := range ports {
		taken[p.Host] = true
	}
	out := slices.Clone(ports)
	for i, p := range out {
		if p.Host != 0 {
			continue
		}
		sum := sha256.Sum256(fmt.Appendf(nil, "%s:%d", name, p.Guest))
		n := int(binary.BigEndian.Uint32(sum[:4]) % autoPortCount)
		for taken[autoPortFirst+n] {
			n = (n + 1) % autoPortCount
		}
		out[i].Host = autoPortFirst + n
		taken[out[i].Host] = true
	}
	return out
}

// String is the port as a configuration writes it: "PORT", or
// "HOST_PORT:GUEST_PORT" when the two differ.
func (p Port) String() string {
	if p.Host == p.Guest {
		return strconv.Itoa(p.Host)
	}
	return strconv.Itoa(p.Host) + ":" + strconv.Itoa(p.Guest)
}

// SamePorts reports whether a and b publish the same ports, in whatever
// order each lists them: two profiles that add the same ports to a vm
// block compose them in their own order.
func SamePorts(a, b []Port) bool {
	byHost := func(x, y Port) int { return cmp.Or(cmp.Compare(x.Host, y.Host), cmp.Compare(x.Guest, y.Guest)) }
	a, b = slices.Clone(a), slices.Clone(b)
	slices.SortFunc(a, byHost)
	slices.SortFunc(b, byHost)
	return slices.Equal(a, b)
}

// PortsText is ports as one line, "-" for none.
func PortsText(ports []Port) string {
	if len(ports) == 0 {
		return "-"
	}
	texts := make([]string, len(ports))
	for i, p := range ports {
		texts[i] = p.String()
	}
	return strings.Join(texts, ",")
}

// Mount is a folder of the host a VM sees, at the same path.
type Mount struct {
	Path     string // absolute
	Writable bool
}

// ParseMount reads "PATH" or "PATH:w". The path must be absolute: the
// caller resolves "./" and "~".
func ParseMount(s string) (Mount, error) {
	path, writable := strings.CutSuffix(s, ":w")
	if !filepath.IsAbs(path) || strings.ContainsAny(path, ",\n") {
		return Mount{}, fmt.Errorf("mount %q: want an absolute path, with :w for writable", s)
	}
	clean := filepath.Clean(path)
	if clean == "/" {
		return Mount{}, fmt.Errorf("mount %q: the whole disk is not mounted in a VM", s)
	}
	return Mount{Path: clean, Writable: writable}, nil
}

// String is the mount as ParseMount reads it.
func (m Mount) String() string {
	if m.Writable {
		return m.Path + ":w"
	}
	return m.Path
}
