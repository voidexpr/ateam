// Package sandboxpolicy turns a composed ateam profile into a
// backend-neutral file and network policy, and renders it for a sandbox
// backend. A rule a backend cannot express is an error, never dropped.
//
// Design: plans/feature_sandboxing_and_attended_agents.md.
package sandboxpolicy

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Rule is one path of a policy with where it came from, for auditing.
type Rule struct {
	Path   string // absolute, cleaned
	Source string // the profile that set it, "command line", or "ateam" for an implicit rule
	Reason string // why ateam added it; "" for a rule the user wrote
	// Own marks a rule ateam adds itself, whatever a profile is named.
	Own bool
	// Reopens is set on a read that opens a path an exclude closed.
	Reopens bool
}

// ListenPort is a port the sandboxed command serves on. Public is false
// for this machine only (127.0.0.1) and true for every interface
// (0.0.0.0): other machines can then reach it.
type ListenPort struct {
	Port   int
	Public bool
}

// Addr is the address the port is reachable at from outside the sandbox.
func (l ListenPort) Addr() string {
	if l.Public {
		return fmt.Sprintf("0.0.0.0:%d", l.Port)
	}
	return fmt.Sprintf("127.0.0.1:%d", l.Port)
}

// Policy is what a sandboxed command may touch. Reading is open below
// Home, except Exclude; writing is the working folder plus Write, except
// ReadOnly.
type Policy struct {
	Name    string
	Home    string
	WorkDir string
	Read    []Rule // readable, beside the home
	Write   []Rule // writable, beside the working folder
	Exclude []Rule // neither readable nor writable
	// ReadOnly lists paths inside a writable folder that stay readable
	// but must not be written, renamed or removed: an exclude of the write
	// filter, a read that reopens an excluded path there, and the files of
	// the working folder's repository that git runs or reads outside the
	// sandbox later.
	ReadOnly []Rule
	// Sealed lists folders inside a writable folder in which nothing new
	// may be created; what is already there keeps its own rules. The
	// project's .ateam is one: every name ateam may read there later is
	// closed, also the ones that do not exist yet. A backend that closes
	// paths by name needs nothing more; one that needs a path to exist
	// (mounts) seals the folder instead.
	Sealed []Rule
	// Domains lists the hosts reachable; none closes the network. With at
	// least one host the command can also use localhost for itself: on
	// macOS that is the host's localhost, every port (a sandbox there
	// cannot tell its own from the host's); on Linux a private one.
	Domains []string
	// DeniedDomains are refused even when a Domains entry covers them.
	DeniedDomains []string
	// HostLocalhost opens the host's localhost, every port; HostPorts
	// opens single ports of it.
	HostLocalhost bool
	HostPorts     []int
	// Listen lists the ports the command serves on, for this machine or
	// for other machines to reach.
	Listen []ListenPort
	// Sockets lists the Unix sockets the command may connect to. Each is
	// also a read: a backend needs the path visible. No other socket can
	// be connected to on macOS; on Linux the fence backend has no rule on
	// sockets and any visible one can.
	Sockets []Rule
	// Prepared lists what ateam creates for the launch between planning it
	// and starting the command: absent when planned, there when it runs.
	Prepared []Rule
	// DropEnv names the variables removed from the command's environment:
	// those of a terminal multiplexer that stays closed.
	DropEnv []string
	// Gaps lists what the policy means to protect and no backend rule
	// below does; a renderer adds its own. Shown at launch and in exports.
	Gaps []string
	// Flags lists the command-line path flags with the absolute path each
	// resolved to and the rules it replaced; Warnings what the filters
	// hold that a sandbox ignores, and what the filter library warns of.
	// Both are for the launch summary and `ateam profile show`.
	Flags    []AppliedFlag
	Warnings []string
	// Replaced lists every rule of the filters an override replaced, with
	// the override: a flag, the agent's profile, a profile's override
	// line, a path of ateam's configuration.
	Replaced []Replacement
}

// Input is a composed profile and the places of one launch.
type Input struct {
	Name    string
	Home    string // the user's home directory
	WorkDir string // the command's working folder
	// Filters holds the filters of the configuration; Profiles names the
	// profiles whose read and write filters the launch uses, Agent the
	// profile of its agent, used above them, and Extra the paths the launch
	// adds on top (see Launch).
	Filters  Filters
	Profiles []string
	Agent    string
	AddAgent bool
	Extra    []LaunchRule
	// Domains and Deny are network entries: a host ("github.com",
	// "*.github.com"), and for Domains also "localhost" or
	// "localhost:PORT".
	Domains []string
	Deny    []string
	// Listen entries: "PORT", "localhost:PORT", "127.0.0.1:PORT" (this
	// machine only) or "0.0.0.0:PORT" (every interface).
	Listen []string

	// Sockets are the Unix sockets the launch itself serves for the command
	// (the command broker's), by path: "why" says what for.
	Sockets   []string
	SocketWhy string
	// Shims is the folder of the launch's shims, readable and not
	// writable: links to ateam under the names of outside commands. ""
	// without one.
	Shims string

	// Environ reads the environment of the launch, for the terminal
	// multiplexers it names (multiplexers.go); nil for none.
	Environ func(string) string

	// OpenAteam leaves ateam's own files reachable and writable: for a
	// command that runs ateam itself.
	OpenAteam    bool
	AteamHome    string   // the user's ateam directory (~/.ateam); "" to skip
	ProjectDir   string   // the project's .ateam directory; "" without a project
	ProfileFiles []string // profile files given by path for this launch
}

// ateamOpen is what a sandboxed command may reach in a project's .ateam:
// its own output, what agents share, the prompts, the test scripts a role
// generates, and the .gitignore git reads. Everything else there is
// ateam's own.
var ateamOpen = []string{"runtime", "shared", "prompts", "cache", ".gitignore"}

// AteamOpenFolders are the folders of a project's .ateam a sandboxed
// command writes into. In a sealed .ateam they must exist before the
// launch: the command cannot create them.
var AteamOpenFolders = []string{"runtime", "shared", "cache"}

// ateamClosed is closed in a project's .ateam even before it exists, so a
// command cannot create the config its next launch would read.
var ateamClosed = []string{"ateam.hcl", "profiles", "secrets.env", "state.sqlite", "state.sqlite-wal", "state.sqlite-shm", "logs", "state", "Dockerfile"}

// Build resolves the filters of a launch into absolute rules and adds
// ateam's own. The filter library decides between the rules a user wrote
// (closest match, contradiction, override); ateam decides for the rules
// it adds itself.
func Build(in Input) (*Policy, error) {
	if !filepath.IsAbs(in.Home) || !filepath.IsAbs(in.WorkDir) {
		return nil, fmt.Errorf("sandbox policy: home %q and working folder %q must be absolute", in.Home, in.WorkDir)
	}
	home, workDir := filepath.Clean(in.Home), filepath.Clean(in.WorkDir)
	if workDir == home || workDir == "/" {
		return nil, fmt.Errorf("refusing to run in %s: everything below it would be writable", workDir)
	}
	p := &Policy{Name: in.Name, Home: home, WorkDir: workDir}
	if err := p.addNetwork(in.Domains, in.Deny); err != nil {
		return nil, err
	}
	if err := p.addListen(in.Listen); err != nil {
		return nil, err
	}
	filters, err := in.Filters.Resolve(Launch{Profiles: in.Profiles, Agent: in.Agent, AddAgent: in.AddAgent, Extra: in.Extra}, workDir, home)
	if err != nil {
		return nil, err
	}
	p.Flags, p.Warnings, p.Replaced = filters.Flags, filters.Warnings, filters.Replaced
	// A grant is compared with excludes by where it really is:
	// ~/projects/x and the folder that link leads to are one path.
	var excluded, notWritable []Rule
	for _, rule := range filters.Read {
		if rule.Include {
			p.Read = append(p.Read, Rule{Path: RealPath(rule.Path), Source: rule.Source})
		} else {
			excluded = append(excluded, Rule{Path: rule.Path, Source: rule.Source})
		}
	}
	for _, rule := range filters.Write {
		switch {
		case !rule.Include:
			notWritable = append(notWritable, Rule{Path: rule.Path, Source: rule.Source})
		case rule.Path == home || rule.Path == "/":
			return nil, fmt.Errorf("write filter: %s (%s): refusing to make %s writable: everything below it would be", rule.Written, rule.Source, rule.Path)
		default:
			p.Write = append(p.Write, Rule{Path: RealPath(rule.Path), Source: rule.Source})
		}
	}
	// What an override line reopened: a place of a terminal multiplexer
	// inside it follows the reopening.
	var lifted []Rule
	for _, r := range filters.Replaced {
		if r.Exclude && r.InRead {
			lifted = append(lifted, Rule{Path: r.Path})
		}
	}
	// A socket of the launch lies in a folder of ateam's, closed below: it
	// is opened there alone, for reading, like any read inside a folder
	// that stays excluded.
	for _, path := range in.Sockets {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("socket %q: not an absolute path", path)
		}
		rule := Rule{Path: RealPath(filepath.Clean(path)), Source: ateamSource, Own: true, Reason: in.SocketWhy}
		p.Sockets = append(p.Sockets, rule)
		p.Prepared = append(p.Prepared, rule)
		p.Read = append(p.Read, rule)
	}
	if in.Shims != "" {
		if !filepath.IsAbs(in.Shims) {
			return nil, fmt.Errorf("shim folder %q: not an absolute path", in.Shims)
		}
		rule := Rule{Path: RealPath(filepath.Clean(in.Shims)), Source: ateamSource, Own: true, Reason: "the outside commands of this launch, by name"}
		p.Prepared = append(p.Prepared, rule)
		p.Read = append(p.Read, rule)
	}
	// opensAteam reports whether a grant opens one of ateam's own rules.
	opensAteam := func(grant, path string) bool { return false }
	if in.OpenAteam {
		for _, dir := range []string{in.AteamHome, in.ProjectDir} {
			if dir != "" {
				p.Write = append(p.Write, Rule{Path: RealPath(dir), Source: ateamSource, Own: true, Reason: "ateam_files is open: a command that runs ateam"})
			}
		}
	} else {
		// A grant that names a place of ateam's opens ateam's own rules
		// below it: `write = ["<project>/.ateam"]` means all of it.
		ateamDirs := []string{}
		for _, dir := range []string{in.AteamHome, in.ProjectDir} {
			if dir != "" {
				ateamDirs = append(ateamDirs, withRealPath(filepath.Clean(dir))...)
			}
		}
		inAteam := func(path string) bool {
			return slices.ContainsFunc(ateamDirs, func(dir string) bool { return Within(path, dir) })
		}
		opensAteam = func(grant, path string) bool {
			return inAteam(grant) && Within(RealPath(path), grant)
		}
		// A grant inside the user's ateam directory (an unattended run's
		// output, the agent's config folder) is a path opened inside an
		// excluded folder: every backend expresses that.
		excluded = append(excluded, implicitExcludes(in)...)
	}

	if in.Environ != nil {
		excluded = append(excluded, multiplexerExcludes(in.Environ, slices.Concat(excluded, lifted))...)
	}

	// Between the rules of the filters the library has decided. What is
	// left is ateam's: a read or write of exactly a path ateam excludes
	// itself reopens it, and a grant ateam adds itself opens exactly the
	// path a filter excludes. A wider grant keeps the narrower exclude.
	granted := func(path string) (Rule, bool) {
		for _, g := range slices.Concat(p.Read, p.Write) {
			if g.Path == path {
				return g, true
			}
		}
		return Rule{}, false
	}
	for _, ex := range excluded {
		// An excluded path reached through a link is excluded where the
		// link leads too.
		both := withRealPath(ex.Path)
		own := ex.Own
		for i := range p.Read {
			read := p.Read[i].Path
			if slices.ContainsFunc(both, func(path string) bool { return Within(read, path) }) || own && opensAteam(read, ex.Path) {
				p.Read[i].Reopens = true
			}
		}
		reopened := false
		for _, path := range both {
			grant, ok := granted(path)
			if !ok {
				continue
			}
			// Two rules of the filters on one place, which the library
			// could not see: one of them is written through a link.
			if !own && !grant.Own {
				return nil, fmt.Errorf("%s is excluded (%s) and granted (%s): the two rules name one place through a link; write both with the same path and an `override` line, or delete one", path, ex.Source, grant.Source)
			}
			reopened = true
		}
		if reopened {
			continue
		}
		if own && slices.ContainsFunc(slices.Concat(p.Read, p.Write), func(g Rule) bool { return opensAteam(g.Path, ex.Path) }) {
			continue
		}
		for _, path := range both {
			if !containsPath(p.Exclude, path) {
				p.Exclude = append(p.Exclude, Rule{Path: path, Source: ex.Source, Reason: ex.Reason, Own: ex.Own})
			}
		}
	}
	if in.Environ != nil {
		p.closeMultiplexers(in.Environ)
	}
	if dir := filepath.Clean(in.ProjectDir); in.ProjectDir != "" && !in.OpenAteam && p.WritableRoot(dir) != "" && !containsPath(p.Write, RealPath(dir)) {
		p.Sealed = append(p.Sealed, Rule{Path: dir, Source: ateamSource, Own: true, Reason: "ateam reads this folder outside the sandbox later"})
	}
	for _, r := range p.Read {
		if r.Reopens && !containsPath(p.Write, r.Path) && p.WritableRoot(r.Path) != "" {
			p.ReadOnly = append(p.ReadOnly, r)
		}
	}
	// An exclude of the write filter closes writing and leaves reading as
	// it is: inside a writable folder it is a read-only path. Elsewhere
	// nothing is writable, and an excluded path is closed already.
	for _, r := range notWritable {
		path := RealPath(r.Path)
		switch {
		case p.covered(path):
		case path == workDir:
			return nil, fmt.Errorf("write filter: %s is excluded (%s): the working folder is writable under every sandbox profile", path, r.Source)
		case containsPath(p.Write, path):
			return nil, fmt.Errorf("write filter: %s is excluded (%s) and ateam makes it writable itself", path, r.Source)
		case p.WritableRoot(path) != "" && !containsPath(p.ReadOnly, path):
			p.ReadOnly = append(p.ReadOnly, Rule{Path: path, Source: r.Source, Reason: writeExcluded})
		}
	}
	if info, err := os.Stat(filepath.Join(workDir, ".git")); err == nil && info.IsDir() {
		for _, name := range guarded {
			p.ReadOnly = append(p.ReadOnly, Rule{Path: filepath.Join(workDir, name), Source: ateamSource, Own: true,
				Reason: "git runs or reads it outside the sandbox later"})
		}
	}
	return p, nil
}

// addNetwork sorts network entries into hosts, the host's localhost and
// its ports. A form no backend takes is refused here, by name.
func (p *Policy) addNetwork(allow, deny []string) error {
	for _, entry := range allow {
		host, port, hasPort := entry, "", false
		if h, p, err := net.SplitHostPort(entry); err == nil {
			host, port, hasPort = h, p, true
		}
		// 127.0.0.1 and ::1 are localhost. Any other address is refused:
		// a backend's proxy filters names, and what it does with an
		// address was not checked.
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			switch {
			case ip.IsLoopback():
				host = "localhost"
			case ip.IsUnspecified():
				return fmt.Errorf("network entry %q: this is an address a server listens on, not one to reach; a port the command listens on is not supported yet", entry)
			default:
				return fmt.Errorf("network entry %q: an IP address is not supported yet; write a host name, or localhost", entry)
			}
		}
		switch {
		case entry == "" || strings.ContainsAny(entry, "/ "):
			return fmt.Errorf("network entry %q: want a host, localhost or localhost:PORT", entry)
		case host == "localhost" && !hasPort:
			p.HostLocalhost = true
		case host == "localhost":
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return fmt.Errorf("network entry %q: the port must be a number from 1 to 65535", entry)
			}
			if !slices.Contains(p.HostPorts, n) {
				p.HostPorts = append(p.HostPorts, n)
			}
		case hasPort:
			return fmt.Errorf("network entry %q: a port on a host is not supported yet; only localhost:PORT", entry)
		case strings.Contains(host, ":"):
			return fmt.Errorf("network entry %q: want a host, localhost or localhost:PORT", entry)
		case !slices.Contains(p.Domains, host):
			p.Domains = append(p.Domains, host)
		}
	}
	for _, entry := range deny {
		if entry == "" || strings.ContainsAny(entry, ":/ ") || entry == "localhost" {
			return fmt.Errorf("network deny entry %q: want a host", entry)
		}
		if !slices.Contains(p.DeniedDomains, entry) {
			p.DeniedDomains = append(p.DeniedDomains, entry)
		}
	}
	slices.Sort(p.HostPorts)
	return nil
}

// addListen parses the ports the command serves on.
func (p *Policy) addListen(entries []string) error {
	for _, entry := range entries {
		host, port := "localhost", entry
		if h, pt, err := net.SplitHostPort(entry); err == nil {
			host, port = h, pt
		}
		l := ListenPort{}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		switch {
		case host == "localhost" || ip != nil && ip.IsLoopback():
		case ip != nil && ip.IsUnspecified():
			l.Public = true
		default:
			return fmt.Errorf("listen entry %q: want PORT, 127.0.0.1:PORT (this machine only) or 0.0.0.0:PORT (every interface)", entry)
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("listen entry %q: the port must be a number from 1 to 65535", entry)
		}
		l.Port = n
		if !slices.Contains(p.Listen, l) {
			p.Listen = append(p.Listen, l)
		}
	}
	return nil
}

// checkListenWithoutPrivateNetwork is the rule of every backend that
// shares this machine's localhost with the sandbox (macOS): a served port
// is reachable when all of localhost is open, which such a backend cannot
// narrow to one port, and never from other machines.
func (p *Policy) checkListenWithoutPrivateNetwork(backend string) error {
	for _, l := range p.Listen {
		if l.Public {
			return fmt.Errorf("%s cannot let other machines reach a port (listen %s): only 127.0.0.1", backend, l.Addr())
		}
	}
	if len(p.Listen) > 0 && !p.LocalhostOpen() {
		return fmt.Errorf("%s opens all of localhost or none of it, not one served port (listen %d): add localhost to domains", backend, p.Listen[0].Port)
	}
	return nil
}

// LocalhostOpen reports whether a backend without a private network
// (macOS) must open all of localhost: asked for, or needed by a command
// that reaches hosts and talks to what it starts.
func (p *Policy) LocalhostOpen() bool {
	return p.HostLocalhost || len(p.Domains) > 0
}

// NetworkClosed reports whether the policy allows no network at all.
func (p *Policy) NetworkClosed() bool {
	return len(p.Domains) == 0 && !p.HostLocalhost && len(p.HostPorts) == 0 && len(p.Listen) == 0
}

// ateamSource is the Source of a rule ateam adds itself.
const ateamSource = "ateam"

// writeExcluded is the Reason of a read-only path that comes from an
// exclude of the write filter.
const writeExcluded = "the write filter excludes it"

// nearest returns the rule that decides whether path can be read: the
// longest one that covers it, among the excludes and the grants. granted
// is false for an exclude; at the same path the exclude decides. ok is
// false when no rule covers path.
func (p *Policy) nearest(path string) (rule Rule, granted, ok bool) {
	consider := func(rules []Rule, grant bool) {
		for _, r := range rules {
			if Within(path, r.Path) && (!ok || len(r.Path) > len(rule.Path) || len(r.Path) == len(rule.Path) && !grant) {
				rule, granted, ok = r, grant, true
			}
		}
	}
	// The home is a read grant every backend adds for now.
	consider(slices.Concat([]Rule{{Path: p.Home, Source: "the home"}}, p.Read, p.Writable()), true)
	consider(p.Exclude, false)
	return rule, granted, ok
}

// covered reports whether an exclude decides for path.
func (p *Policy) covered(path string) bool {
	_, granted, ok := p.nearest(path)
	return ok && !granted
}

// Readable reports whether the command can read path under the policy:
// the nearest rule that covers it, or where it really is, is a grant (a
// read, a writable folder, the home) and not an exclude. "Not excluded"
// is not enough: inside the home a path no rule covers is not readable.
// Outside the home such a path gets what the backend gives on its own
// (the system folders are readable under nono and under fence): ateam has
// no rule there, and the answer is true.
func (p *Policy) Readable(path string) bool {
	for _, at := range withRealPath(path) {
		if _, granted, ok := p.nearest(at); ok && !granted {
			return false
		}
	}
	for _, at := range withRealPath(path) {
		if _, _, ok := p.nearest(at); ok {
			return true
		}
	}
	return !Within(path, p.Home) && !Within(RealPath(path), p.Home)
}

// Excluded returns the exclude that keeps path from the command, when one
// does: the nearest rule that covers it. See Readable for a path no rule
// covers.
func (p *Policy) Excluded(path string) (Rule, bool) {
	rule, granted, ok := p.nearest(path)
	if !ok || granted {
		return Rule{}, false
	}
	return rule, true
}

// WritableRoot returns the writable folder holding path (the working
// folder or a write grant), "" when path is not inside one. A path that is
// itself a writable folder has no root: it is writable on purpose.
func (p *Policy) WritableRoot(path string) string {
	best := ""
	for _, root := range pathsOf(p.Writable()) {
		if path != root && Within(path, root) && len(root) > len(best) {
			best = root
		}
	}
	return best
}

// Writable returns every writable folder: the working folder, then the
// write grants.
func (p *Policy) Writable() []Rule {
	return append([]Rule{{Path: p.WorkDir, Source: "the working folder"}}, p.Write...)
}

// PinnedDirs returns the folders above each read-only path, up to and not
// including the writable folder that holds it. Renaming or removing one
// would move the path out from under its rule: a backend must pin them.
func (p *Policy) PinnedDirs() []string {
	var dirs []string
	for _, r := range p.ReadOnly {
		root := p.WritableRoot(r.Path)
		for dir := filepath.Dir(r.Path); root != "" && dir != root && Within(dir, root); dir = filepath.Dir(dir) {
			dirs = append(dirs, dir)
		}
	}
	return sortedStrings(dirs)
}

func pathsOf(rules []Rule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.Path)
	}
	return out
}

func implicitExcludes(in Input) []Rule {
	var rules []Rule
	add := func(path, reason string) {
		rules = append(rules, Rule{Path: filepath.Clean(path), Source: ateamSource, Own: true, Reason: reason})
	}
	if in.AteamHome != "" {
		add(in.AteamHome, "ateam's user configuration, state and secrets")
	}
	if in.ProjectDir != "" {
		names := slices.Clone(ateamClosed)
		if entries, err := os.ReadDir(in.ProjectDir); err == nil {
			for _, e := range entries {
				if !slices.Contains(ateamOpen, e.Name()) && !slices.Contains(names, e.Name()) {
					names = append(names, e.Name())
				}
			}
		}
		slices.Sort(names)
		for _, name := range names {
			add(filepath.Join(in.ProjectDir, name), "ateam's project configuration and state")
		}
	}
	for _, file := range in.ProfileFiles {
		add(file, "the profile of this launch")
	}
	return rules
}

// ExpandPath resolves a path of ateam's configuration to an absolute path:
// "~", "~/x" or "/x". Anything else is refused.
func ExpandPath(entry, home string) (string, error) {
	switch {
	case entry == "~":
		return home, nil
	case strings.HasPrefix(entry, "~/"):
		return filepath.Join(home, entry[2:]), nil
	case filepath.IsAbs(entry):
		return filepath.Clean(entry), nil
	}
	return "", fmt.Errorf("not a path starting with ~ or /")
}

// Within reports whether path is base or lies below it.
func Within(path, base string) bool {
	if path == base {
		return true
	}
	if base == "/" {
		return true
	}
	return strings.HasPrefix(path, base+string(filepath.Separator))
}

// RealPath returns where path really is, following links. For a path
// that does not exist yet, the links of the part that exists are followed.
func RealPath(path string) string {
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		if dir == filepath.Dir(dir) {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// withRealPath returns path and, when it goes through a link, where it
// really is.
func withRealPath(path string) []string {
	if real := RealPath(path); real != path {
		return []string{path, real}
	}
	return []string{path}
}

func containsPath(rules []Rule, path string) bool {
	return slices.ContainsFunc(rules, func(r Rule) bool { return r.Path == path })
}
