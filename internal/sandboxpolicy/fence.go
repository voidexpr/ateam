package sandboxpolicy

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// FenceConfig is a fence settings file (fence.json): what
// ateam's embedded sandbox loads, and what `fence --settings` reads.
type FenceConfig struct {
	Network    fenceNetwork    `json:"network"`
	Filesystem fenceFilesystem `json:"filesystem"`
	Command    fenceCommand    `json:"command"`
	AllowPty   bool            `json:"allowPty"`
	MacOS      *fenceMacOS     `json:"macos,omitempty"`
}

// fenceMacOS holds the system services (Mach names) a command may reach
// or offer, and the system values (sysctl) it may read besides fence's own lists:
// fence refuses every other.
type fenceMacOS struct {
	Mach struct {
		Lookup   []string `json:"lookup"`
		Register []string `json:"register,omitempty"`
	} `json:"mach"`
	Sysctl struct {
		Read []string `json:"read,omitempty"`
	} `json:"sysctl"`
	SystemInfo    []string `json:"systemInfo,omitempty"`
	ReportAllowed bool     `json:"reportAllowed,omitempty"`
}

type fenceNetwork struct {
	AllowedDomains          []string `json:"allowedDomains"`
	DeniedDomains           []string `json:"deniedDomains"`
	AllowLocalBinding       bool     `json:"allowLocalBinding"`
	AllowLocalOutbound      bool     `json:"allowLocalOutbound"`
	AllowLocalOutboundPorts []int    `json:"allowLocalOutboundPorts,omitempty"`
	// AllowLocalBindingPorts are the ports of localhost the command serves
	// on macOS, where it has no localhost of its own.
	AllowLocalBindingPorts []int `json:"allowLocalBindingPorts,omitempty"`
	// AllowUnixSockets lists the socket paths the command may connect to.
	// Enforced on macOS; on Linux fence has no rule on sockets.
	AllowUnixSockets []string `json:"allowUnixSockets,omitempty"`
}

type fenceFilesystem struct {
	DefaultDenyRead bool     `json:"defaultDenyRead"`
	AllowRead       []string `json:"allowRead"`
	DenyRead        []string `json:"denyRead"`
	AllowWrite      []string `json:"allowWrite"`
	DenyWrite       []string `json:"denyWrite"`
}

type fenceCommand struct {
	UseDefaults bool `json:"useDefaults"`
}

// FenceNotes is what fence applies on goos whatever a policy says. None of
// it opens a path the policy excludes. Shown at launch and in exports.
func FenceNotes(goos string) []string {
	notes := []string{
		"ateam-fence also refuses writes to .gitmodules, .mcp.json, .ripgreprc, .vscode, .idea and shell startup files in the working folder, and to shell startup files and .gitconfig in the home; no setting lifts this",
		"a new pseudo-terminal may be opened",
	}
	if goos == "linux" {
		return append(notes,
			"ateam-fence also lets ~/.npm/_logs be written and the system folders be read; /tmp is a private, empty folder",
			"the sandbox has a localhost of its own; the host's is closed, but for the ports a profile lists as localhost:PORT")
	}
	return append(notes, "ateam-fence also lets its own temporary folder (/tmp/fence), the per-user temporary and cache folder (/var/folders/XX/YYY) and ~/.npm/_logs be written, and that folder, the system folders, /tmp and /opt be read")
}

// FenceGaps lists the rules of a policy fence does not enforce on goos.
//
// On Linux fence closes a path with a mount, which needs the path to
// exist. An excluded or read-only path that does not exist yet inside a
// writable folder can be created by the command: closed "before it
// exists" does not hold there. Outside a writable folder nothing can be
// created anyway, and nothing can be created in a sealed folder, which
// RenderFence mounts read-only. What ateam prepares for the launch (its
// socket, its shims) is not listed: it does not exist when the launch is
// planned and does when the command starts.
func FenceGaps(p *Policy, goos string) []Rule {
	if goos != "linux" {
		return nil
	}
	var gaps []Rule
	for _, r := range slices.Concat(p.Exclude, p.ReadOnly) {
		if _, err := os.Lstat(r.Path); err == nil || p.WritableRoot(r.Path) == "" || containsPath(p.Sealed, filepath.Dir(r.Path)) || containsPath(p.Prepared, r.Path) {
			continue
		}
		gaps = append(gaps, r)
	}
	return gaps
}

// sealedEntries returns, for a sealed folder, the entries in it that stay
// writable: the ones no exclude or read-only rule covers.
func sealedEntries(p *Policy, dir string) []Rule {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	closed := slices.Concat(p.Exclude, p.ReadOnly)
	var open []Rule
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if !slices.ContainsFunc(closed, func(r Rule) bool { return Within(path, r.Path) || Within(RealPath(path), r.Path) }) {
			open = append(open, Rule{Path: path})
		}
	}
	return open
}

// RenderFence renders a policy as a fence configuration for goos.
//
// ateam builds with its fork of fence (github.com/voidexpr/fence, see
// go.mod), in which a read allowed inside a denied folder stays readable:
// the deepest path wins. Upstream fence denies the folder as a whole.
//
// When the policy decides what is readable (it has a read include),
// reading is closed by default and opened for the policy's grants; fence
// adds the system folders. Otherwise reading is left as fence has it, open
// everywhere, and only the excludes are denied. Writing is closed but for
// the policy's writable paths; nothing is added to them here.
//   - An excluded path is denied for reads and for writes: a write grant
//     around it would otherwise leave it writable.
//   - A read inside a folder that stays excluded is opened by the fork's
//     rule above. It stays read-only: the folder's write deny covers it.
//   - A read-only path is a write deny, and fence refuses the rename of
//     the folders above a denied path.
//   - A write inside a folder that stays excluded is the same carve-out,
//     for writes.
//   - Linux: a sealed folder is a write deny on the folder, with each
//     entry that stays writable allowed inside it. Nothing new can then be
//     created in it, which a mount per name cannot do for a name that does
//     not exist yet.
//
// Localhost: on macOS the sandbox shares this machine's, opened one port
// at a time or whole; Linux gives the sandbox one of its own and reaches
// the host's one listed port at a time. A form the
// system does not have is refused. See FenceGaps for what Linux does not
// enforce.
func RenderFence(p *Policy, goos string) (*FenceConfig, error) {
	if goos != "darwin" && goos != "linux" {
		return nil, fmt.Errorf("the ateam-fence backend supports macOS and Linux (this is %s)", goos)
	}
	if err := p.checkRenderable(); err != nil {
		return nil, err
	}
	writable := slices.Clone(p.Writable())
	var sealed []Rule
	if goos == "linux" {
		for _, dir := range p.Sealed {
			sealed = append(sealed, dir)
			writable = append(writable, sealedEntries(p, dir.Path)...)
		}
		// On Linux a read-only path is a mount, and the folder above a
		// mount can be renamed away. A folder that is a mount of its own
		// cannot: each folder above a read-only path is listed as
		// writable, which fence binds onto itself. On macOS fence refuses
		// the rename itself.
		for _, dir := range p.PinnedDirs() {
			writable = append(writable, Rule{Path: dir})
		}
	}
	// A grant written through a link: on macOS the link entry is readable
	// (a path that names the link names nothing below it). On Linux fence
	// mounts a path where it really is, and no entry can be given: see
	// addLinks.
	var links []Rule
	if goos == "darwin" {
		links = p.Links
	}
	cfg := &FenceConfig{
		Filesystem: fenceFilesystem{
			DefaultDenyRead: p.DecidesRead,
			// A write grant does not make a path readable in fence's
			// Seatbelt profile: every writable path is listed here too.
			AllowRead:  sortedPaths(slices.Concat(p.Read, writable, links)),
			DenyRead:   sortedPaths(p.Exclude),
			AllowWrite: sortedPaths(writable),
			DenyWrite:  sortedPaths(slices.Concat(p.Exclude, p.ReadOnly, sealed)),
		},
		// The policy holds no command rule: fence's own list of refused
		// commands is left out, so both backends run the same commands.
		Command:  fenceCommand{UseDefaults: false},
		AllowPty: true,
	}
	if names := p.machServices(true); goos == "darwin" && len(names)+len(p.Sysctls)+len(p.SystemInfo) > 0 {
		cfg.MacOS = &fenceMacOS{}
		cfg.MacOS.Mach.Lookup = names
		cfg.MacOS.Mach.Register = p.registeredServices()
		cfg.MacOS.Sysctl.Read = p.Sysctls
		cfg.MacOS.SystemInfo = p.SystemInfo
	}
	if goos == "darwin" && p.ReportAllowed {
		all := []string{"*"}
		cfg.MacOS = &fenceMacOS{SystemInfo: all, ReportAllowed: true}
		cfg.MacOS.Mach.Lookup = all
		cfg.MacOS.Mach.Register = p.registeredServices()
		cfg.MacOS.Sysctl.Read = all
	}
	// fence's list holds names alone. The rest is given to ateam's proxy
	// when the command starts (FenceReach).
	proxyOnly := p.ProxyOnly()
	cfg.Network.AllowedDomains = slices.DeleteFunc(sortedStrings(p.Domains), func(entry string) bool { return slices.Contains(proxyOnly, entry) })
	cfg.Network.DeniedDomains = sortedStrings(p.DeniedDomains)
	cfg.Network.AllowUnixSockets = sortedPaths(p.Sockets)
	switch {
	case goos == "linux":
		// Plain localhost opens nothing of the host's here: Build says so
		// (LocalhostIgnored).
		// The sandbox has a localhost of its own. Each listed port of the
		// host's is bridged into it; each served port is bridged out
		// (FenceExposures, given to fence when the command starts).
		cfg.Network.AllowLocalOutbound = len(p.HostPorts) > 0
		cfg.Network.AllowLocalOutboundPorts = slices.Clone(p.HostPorts)
	case p.HostLocalhost:
		cfg.Network.AllowLocalBinding = true
		cfg.Network.AllowLocalOutbound = true
	default:
		// The sandbox shares this machine's localhost: the ports listed
		// and the ones it serves, and no other. A command that talks to a
		// server of its own on a port it picks needs all of localhost.
		cfg.Network.AllowLocalOutbound = len(p.HostPorts) > 0
		cfg.Network.AllowLocalOutboundPorts = slices.Clone(p.HostPorts)
		for _, l := range p.Listen {
			cfg.Network.AllowLocalBindingPorts = append(cfg.Network.AllowLocalBindingPorts, l.Port)
		}
	}
	if goos == "darwin" {
		if err := p.checkListenIsLocal("ateam-fence on macOS"); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// FenceExposures returns the served ports fence must bridge out of the
// sandbox on goos, as ADDR:PORT: on Linux each one. On macOS the sandbox
// shares this machine's localhost and nothing is bridged.
func FenceExposures(p *Policy, goos string) []string {
	if goos != "linux" {
		return nil
	}
	var out []string
	for _, l := range p.Listen {
		out = append(out, l.Addr())
	}
	return out
}

// FenceStart is what a command under fence is started with beside its
// configuration file.
type FenceStart struct {
	// Exposures are the served ports to bridge out (FenceExposures).
	Exposures []string
	// Reach are the hosts with a port and the addresses the command
	// reaches: fence's file does not hold them, ateam's proxy does.
	Reach []string
	// RefusalTag is the tag of the process that starts the command, which
	// the refusals of the command's sandbox carry in the system's log
	// (macOS). Empty: the tag of the process that holds the sandbox.
	RefusalTag string
}

// FenceStartOf is how a command under the policy is started on goos.
func FenceStartOf(p *Policy, goos string) FenceStart {
	return FenceStart{Exposures: FenceExposures(p, goos), Reach: sortedStrings(p.ProxyOnly())}
}

// WriteFenceConfig writes the configuration beside dest, has validate
// accept that file, then renames it.
func WriteFenceConfig(cfg *FenceConfig, dest string, validate func(tmp string) error) error {
	return writeValidated(cfg, dest, validate)
}

// FenceExecCommand is the hidden ateam subcommand that runs a command
// under a fence configuration with the embedded library.
const FenceExecCommand = "fence-exec"

// FencePrefix is the command line up to the command to run: ateam itself,
// which holds the sandbox, so no other binary is needed.
func FencePrefix(ateam, configFile, workDir string, start FenceStart) []string {
	args := []string{ateam, FenceExecCommand, "--settings", configFile, "--workdir", workDir}
	for _, addr := range start.Exposures {
		args = append(args, "--expose", addr)
	}
	for _, entry := range start.Reach {
		args = append(args, "--reach", entry)
	}
	if start.RefusalTag != "" {
		args = append(args, "--refusal-tag", start.RefusalTag)
	}
	return append(args, "--")
}

// FenceCLIPrefix is the same for the fence command itself, without ateam:
// what an exported profile runs. fence takes the current folder as the
// working folder.
func FenceCLIPrefix(configFile string, exposures []string) []string {
	args := []string{"env", InSandboxEnv + "=1", "fence", "--settings", configFile}
	for _, addr := range exposures {
		args = append(args, "-p", addr)
	}
	return append(args, "--")
}
