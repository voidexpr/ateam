// Package sandboxpolicy turns a composed ateam profile into a
// backend-neutral file and network policy, and renders it for a sandbox
// backend. A rule a backend cannot express is an error, never dropped.
//
// Design: plans/feature_sandboxing_and_attended_agents.md.
package sandboxpolicy

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Rule is one path of a policy with where it came from, for auditing.
type Rule struct {
	Path   string // absolute, cleaned
	Source string // the profile that set it, "command line", or "ateam" for an implicit rule
	Reason string // why ateam added it; "" for a rule the user wrote
	// Own marks a rule ateam adds itself, whatever a profile is named.
	Own bool
	// Given is the path as the rule names it, before links are followed;
	// "" when it is Path. Expanded: a wildcard rule matched the path.
	Given    string
	Expanded bool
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

// Policy is what a sandboxed command may touch: Read is readable, Write
// writable, except Exclude and ReadOnly. Nothing is added to them on the
// way to a backend: the home is readable when a rule says so (the read
// filter includes ~), the working folder writable when a rule says so
// (the write filter includes .). A path no rule covers gets what the
// backend gives on its own.
type Policy struct {
	Name    string
	Home    string
	WorkDir string
	Read    []Rule // readable
	Write   []Rule // writable
	Exclude []Rule // neither readable nor writable
	// ReadRoot says what the rule on "/" of the read filter is: "closed"
	// (exclude /), "open" (include /) or "" without one, where the
	// backend's own default applies and no rule states it. rootOwn: that
	// rule describes the backend, it is not one to send it.
	// DecidesRead: reading is closed by default by a rule of the launch,
	// so ateam decides what is readable: fence, which reads everything on
	// its own, is told to deny by default; under nono it is nono's own
	// default.
	DecidesRead bool
	ReadRoot    string
	ReadRootBy  string // the profile or flag that wrote the rule on "/"
	rootOwn     bool
	// BackendRead, BackendWrite and BackendExclude are what the sandbox
	// does on its own, as the profiles that describe it say (BackendStamp):
	// its system paths, its own temporary folders, the paths it blocks.
	// They answer what a path no rule of the launch covers gets, and are
	// never rendered: the backend does it already. Stamps says which
	// version of the backend they were taken from.
	// Links are the symbolic links on the way of a grant written through
	// one, where the link's own name is not readable otherwise: each is
	// readable as an entry, so the path as written can be followed.
	Links []Rule
	// GitIncludes are the files the user's global git configuration
	// includes, made readable because the launch reads that configuration
	// (see gitincludes.go). They are among Read.
	GitIncludes    []Rule
	BackendRead    []Rule
	BackendWrite   []Rule
	BackendExclude []Rule
	Stamps         []BackendStamp
	// Backend is the sandbox backend the policy is built for ("nono",
	// "ateam-fence"), "" when none is chosen: it says what a path no rule covers
	// gets, see Readable.
	Backend string
	// workDirAccess is what the rules as written give on the working
	// folder, see WorkDirAccess; "" for a policy not made by Build.
	workDirAccess string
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
	// Domains lists the hosts reachable; none closes the network. Under
	// nono at least one host also opens localhost, every port. An entry is a host, for its ports 443 and 80, or what only ateam's own
	// proxy holds (ProxyOnly): a host with a port, an address, a range.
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
	// Services lists the groups of macOS system services the command may
	// reach (serviceGroups), sorted. The groups left out are closed under
	// both backends; a service ateam has no group for stays as the backend
	// leaves it. No effect on Linux.
	Services []string
	// Sysctls lists the macOS system values the command may read besides
	// the backend's own list, sorted: a name, a prefix ending in "*", or
	// "*". Under nono every value is readable already. No effect on Linux.
	Sysctls []string
	// SystemInfo lists the kinds of macOS system information the command
	// may ask the kernel for besides what the backend gives, sorted
	// ("vfs.disk-space", or "*"). nono gives them on its own. No effect on
	// Linux.
	SystemInfo []string
	// ReportAllowed is a debugging launch under ateam-fence on macOS:
	// every Mach service, system value and kind of system information is
	// open, whatever Services, Sysctls and SystemInfo list, and the
	// system logs each one used. It finds what a tool asks for where a
	// refusal leaves no line in the log. Set by a launch's flag alone.
	ReportAllowed bool
	// Sockets lists the Unix sockets the command may connect to. Each is
	// also a read: a backend needs the path visible. No other socket can
	// be connected to on macOS; on Linux the fence backend has no rule on
	// sockets and any visible one can.
	Sockets []Rule
	// SetEnv lists the variables the profiles set in the command's
	// environment, as NAME=VALUE, sorted, one per name.
	SetEnv []EnvVar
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
	// Expansions lists the wildcard rules of the filters with the paths
	// each matched when the policy was built; Walk what finding them cost.
	// A wildcard covers what exists then: a path created later is not
	// covered.
	Expansions []Expansion
	Walk       WalkStats
}

// Input is a composed profile and the places of one launch.
type Input struct {
	Name    string
	Home    string // the user's home directory
	WorkDir string // the command's working folder
	Backend string // the sandbox backend: "nono", "ateam-fence", or "" for none chosen
	GOOS    string // the system the policy is for; "" for this one
	// Filters holds the filters of the configuration; Profiles names the
	// profiles whose read and write filters the launch uses, Agent the
	// profile of its agent, used above them, and Extra the paths the launch
	// adds on top (see Launch).
	Filters  Filters
	Profiles []string
	Agent    string
	AddAgent bool
	AgentDir string
	Extra    []LaunchRule
	// MaxPaths and MaxEntries limit the expansion of wildcard rules, 0 for
	// the defaults (see Launch).
	MaxPaths   int
	MaxEntries int
	// Domains and Deny are network entries: a host ("github.com",
	// "*.github.com"), and for Domains also a host with a port
	// ("github.com:22"), an address or a range of addresses with or
	// without one, "localhost" or "localhost:PORT".
	Domains []string
	Deny    []string
	// Listen entries: "PORT", "localhost:PORT", "127.0.0.1:PORT" (this
	// machine only) or "0.0.0.0:PORT" (every interface).
	Listen []string
	// Services entries: the names of serviceGroups ("clipboard").
	Services []string
	// Sysctls entries: "kern.hostid", "net.inet.*" or "*".
	Sysctls []string
	// SystemInfo entries: "vfs.disk-space" or "*".
	SystemInfo []string

	// Sockets are the Unix sockets the launch itself serves for the command
	// (the command broker's), by path: "why" says what for.
	Sockets   []string
	SocketWhy string
	// Connect lists the Unix sockets the profiles and the command line let
	// the command connect to (`sockets`, --socket). Each is also a read of
	// the launch on that path: it replaces an exclude written on it.
	Connect []SocketEntry
	// Env lists the variables the profiles set (`env`), "NAME=VALUE", in
	// the order they compose: the last entry of a name wins. Source names
	// the profile of an entry.
	Env []EnvEntry
	// Shims is the folder of the launch's shims, readable and not
	// writable: links to ateam under the names of outside commands. ""
	// without one.
	Shims string
	// ShimTarget is the ateam binary the shims are links to, where it
	// really is. A shim is started inside the sandbox, which must read
	// that one file: where no rule makes it readable it is granted, alone.
	// An exclude that covers it is kept, and the launch is then refused by
	// its caller.
	ShimTarget string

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

// goos is the system the policy is for.
func (in Input) goos() string {
	if in.GOOS == "" {
		return goruntime.GOOS
	}
	return in.GOOS
}

// LocalhostIgnored is said of plain localhost under ateam-fence on Linux.
const LocalhostIgnored = "localhost: ignored: the sandbox has a private localhost, where the command can open and access any port. " +
	"To access a port of this machine: domains = [\"localhost:PORT\"]. To let this machine access a port of the sandbox: listen = [\"PORT\"]"

// SocketEntry is one `sockets` entry: a path starting with ~ or /, and the
// profile it comes from ("command line" for --socket).
type SocketEntry struct {
	Path   string
	Source string
}

// EnvEntry is one `env` entry, "NAME=VALUE", and the profile it comes from.
type EnvEntry struct {
	Entry  string
	Source string
}

// EnvVar is a variable a launch sets for its command.
type EnvVar struct {
	Name, Value, Source string
}

// addEnv records the variables of a launch. A value starting with "~/" is
// under the home, as a path of a filter is.
func (p *Policy) addEnv(entries []EnvEntry) error {
	for _, e := range entries {
		name, value, ok := strings.Cut(e.Entry, "=")
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			return fmt.Errorf("env entry %q (%s): want NAME=VALUE", e.Entry, e.Source)
		}
		if value == "~" || strings.HasPrefix(value, "~/") {
			value, _ = ExpandPath(value, p.Home)
		}
		p.SetEnv = slices.DeleteFunc(p.SetEnv, func(v EnvVar) bool { return v.Name == name })
		p.SetEnv = append(p.SetEnv, EnvVar{Name: name, Value: value, Source: e.Source})
	}
	slices.SortFunc(p.SetEnv, func(a, b EnvVar) int { return strings.Compare(a.Name, b.Name) })
	return nil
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
var ateamClosed = []string{"ateam.hcl", "profiles", "filters", "secrets.env", "state.sqlite", "state.sqlite-wal", "state.sqlite-shm", "logs", "state", "Dockerfile"}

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
	p := &Policy{Name: in.Name, Home: home, WorkDir: workDir, Backend: in.Backend}
	if err := p.addNetwork(in.Domains, in.Deny); err != nil {
		return nil, err
	}
	if err := p.addListen(in.Listen); err != nil {
		return nil, err
	}
	if err := p.addServices(in.Services); err != nil {
		return nil, err
	}
	if err := p.addSysctls(in.Sysctls); err != nil {
		return nil, err
	}
	if err := p.addSystemInfo(in.SystemInfo); err != nil {
		return nil, err
	}
	if err := p.addEnv(in.Env); err != nil {
		return nil, err
	}
	extra := slices.Clone(in.Extra)
	var connect []Rule
	for _, entry := range in.Connect {
		path, err := ExpandPath(entry.Path, home)
		if err != nil {
			return nil, fmt.Errorf("sockets entry %q (%s): %w", entry.Path, entry.Source, err)
		}
		extra = append(extra, LaunchRule{Kind: LaunchRead, Path: path, Source: entry.Source + ", sockets"})
		if real, ok := varRunPath(path); ok {
			extra = append(extra, LaunchRule{Kind: LaunchRead, Path: real, Source: entry.Source + ", sockets"})
		}
		connect = append(connect, Rule{Path: RealPath(path), Source: entry.Source, Reason: "a socket the command may connect to"})
	}
	filters, err := in.Filters.Resolve(Launch{Profiles: in.Profiles, Agent: in.Agent, AddAgent: in.AddAgent, AgentDir: in.AgentDir, Extra: extra,
		MaxPaths: in.MaxPaths, MaxEntries: in.MaxEntries, GOOS: in.GOOS}, workDir, home)
	if err != nil {
		return nil, err
	}
	p.Flags, p.Warnings, p.Replaced = filters.Flags, filters.Warnings, filters.Replaced
	p.Expansions, p.Walk = filters.Expansions, filters.Walk
	// One profile serves both systems: what plain localhost is for, a test
	// with a server on a port it picks, works on Linux without it.
	if p.HostLocalhost && in.Backend == backendFence && in.goos() == "linux" {
		p.HostLocalhost = false
		p.Warnings = append(p.Warnings, LocalhostIgnored)
	}
	if root := filters.ReadRoot; root != nil {
		p.ReadRoot, p.ReadRootBy, p.rootOwn = "closed", root.Source, root.Backend
		if root.Include {
			p.ReadRoot = "open"
		}
	}
	p.DecidesRead = p.ReadRoot == "closed" && !p.rootOwn
	p.Stamps = filters.Stamps
	// Rules that describe a backend are not sent to it: under another
	// backend nothing would do what they say.
	for _, stamp := range p.Stamps {
		if own := backendSoftware[in.Backend]; own != "" && stamp.Software != own {
			return nil, fmt.Errorf("profile %s describes what %s does on its own (backend_defaults = %q), and this launch runs under %s: its rules would be sent to no sandbox. Use the profiles of %s (sandbox/%s/native, sandbox/%s, sandbox/%s/open), or a container of the other backend",
				stamp.Profile, stamp.Software, stamp.Software+" "+stamp.Version+" "+stamp.System, in.Backend, in.Backend, in.Backend, in.Backend, in.Backend)
		}
	}
	for _, rule := range filters.BackendRead {
		switch {
		case rule.Pattern:
		case rule.Include:
			p.BackendRead = append(p.BackendRead, Rule{Path: rule.Path, Source: rule.Source})
		default:
			p.BackendExclude = append(p.BackendExclude, Rule{Path: rule.Path, Source: rule.Source})
		}
	}
	for _, rule := range filters.BackendWrite {
		if rule.Include && !rule.Pattern {
			p.BackendWrite = append(p.BackendWrite, Rule{Path: rule.Path, Source: rule.Source})
		}
	}
	// A path a wildcard matched says so.
	from := func(rule FilterRule) string {
		if rule.Expanded {
			return rule.Source + ", " + rule.Written
		}
		return rule.Source
	}
	// A grant is compared with excludes by where it really is:
	// ~/projects/x and the folder that link leads to are one path.
	// The home keeps the name it is given by: a backend's own lists (what
	// nono blocks, where its state is) use that name.
	grantPath := func(path string) string {
		if path == home {
			return home
		}
		return RealPath(path)
	}
	// grant is the rule of an include: where it really is, and how it was
	// written when that differs.
	grant := func(rule FilterRule) Rule {
		out := Rule{Path: grantPath(rule.Path), Source: from(rule), Expanded: rule.Expanded}
		if out.Path != rule.Path {
			out.Given = rule.Path
		}
		return out
	}
	var excluded, notWritable []Rule
	for _, rule := range filters.Read {
		switch {
		case rule.Inert:
		case rule.Include:
			p.Read = append(p.Read, grant(rule))
		default:
			excluded = append(excluded, Rule{Path: rule.Path, Source: from(rule)})
		}
	}
	for _, rule := range filters.Write {
		switch {
		case !rule.Include:
			notWritable = append(notWritable, Rule{Path: rule.Path, Source: from(rule)})
		default:
			// Compared where the path really is: a link to the home is the
			// home.
			real := RealPath(rule.Path)
			if real == home || real == RealPath(home) || real == "/" {
				through := ""
				if real != rule.Path {
					through = fmt.Sprintf(" (%s leads there through a link)", rule.Path)
				}
				return nil, fmt.Errorf("write filter: %s (%s): refusing to make %s writable%s: everything below it would be", rule.Written, rule.Source, real, through)
			}
			w := Rule{Path: real, Source: from(rule), Expanded: rule.Expanded}
			if real != rule.Path {
				w.Given = rule.Path
			}
			p.Write = append(p.Write, w)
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
	p.Sockets = append(p.Sockets, connect...)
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

	// What a wildcard include matched never opens one of ateam's own
	// excludes: a path of ateam's is opened by a rule written for it.
	var ownSkipped []string
	notOwn := func(g Rule) bool {
		if !g.Expanded {
			return true
		}
		for _, ex := range excluded {
			if ex.Own && slices.ContainsFunc(withRealPath(ex.Path), func(path string) bool { return Within(g.Path, path) || Within(path, g.Path) }) {
				ownSkipped = append(ownSkipped, g.Path)
				return false
			}
		}
		return true
	}
	p.Read = slices.DeleteFunc(p.Read, func(g Rule) bool { return !notOwn(g) })
	p.Write = slices.DeleteFunc(p.Write, func(g Rule) bool { return !notOwn(g) })
	if len(ownSkipped) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s of wildcard includes skipped: at, under or around a path ateam closes itself (its own files, a terminal multiplexer); a rule written for the path opens it: %s",
			countOf(len(ownSkipped), "match"), firstOf(sortedStrings(ownSkipped))))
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
				if grant.Given != "" {
					return nil, fmt.Errorf("%s (%s) leads through a link to %s, which %s excludes: refusing to open an excluded path through a link; write the real path with an `override` line if it is meant", grant.Given, grant.Source, path, ex.Source)
				}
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
	p.addGitIncludes()
	if in.Shims != "" && in.ShimTarget != "" {
		p.addShimTarget(filepath.Clean(in.ShimTarget))
	}
	// A literal include that leads, through a link, to a path a filter
	// excludes would open it without saying so: a command that can write
	// the folder of the link plants one for the next launch. Refused; a
	// path written inside the excluded folder is a path opened on purpose.
	for _, g := range slices.Concat(p.Read, p.Write) {
		if g.Own || g.Given == "" {
			continue
		}
		inside := func(path string) *Rule {
			for i := range p.Exclude {
				if ex := &p.Exclude[i]; !ex.Own && Within(path, ex.Path) {
					return ex
				}
			}
			return nil
		}
		if ex := inside(g.Path); ex != nil && inside(g.Given) == nil {
			return nil, fmt.Errorf("%s (%s) leads through a link to %s, which %s excludes (%s): refusing to open an excluded path through a link; write the real path if it is meant", g.Given, g.Source, g.Path, ex.Source, ex.Path)
		}
	}
	p.addLinks(in.GOOS)
	p.noteLinksOut(in.Filters)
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
		case containsPath(p.Write, path):
			return nil, fmt.Errorf("write filter: %s is excluded (%s) and ateam makes it writable itself", path, r.Source)
		case p.WritableRoot(path) != "" && !containsPath(p.ReadOnly, path):
			p.ReadOnly = append(p.ReadOnly, Rule{Path: path, Source: r.Source, Reason: writeExcluded})
		}
	}
	// Where the command can write them: under a profile that leaves the
	// working folder read-only there is nothing to close.
	if info, err := os.Stat(filepath.Join(workDir, ".git")); err == nil && info.IsDir() {
		for _, name := range guarded {
			if path := filepath.Join(workDir, name); p.WritableRoot(path) != "" {
				p.ReadOnly = append(p.ReadOnly, Rule{Path: path, Source: ateamSource, Own: true,
					Reason: "git runs or reads it outside the sandbox later"})
			}
		}
	}
	switch {
	case filters.RootWritten:
		p.workDirAccess = "readwrite"
	case filters.RootRead:
		p.workDirAccess = "read"
	default:
		p.workDirAccess = "none"
	}
	p.warnOpenReading(in.GOOS)
	// Measured on macOS, nono 0.82.0 (2026-12-04): a launch started with
	// 1,000 matched paths and failed with 5,000 ("sandbox initialization
	// failed: data object length 95042 exceeds maximum (65535)"). What
	// counts toward that length is not known, so nothing is refused here.
	if p.Backend == backendNono && p.Walk.Paths > nonoPathsRun {
		p.Warnings = append(p.Warnings, fmt.Sprintf("the wildcard rules match %d paths: nono on macOS was seen to start with %d and to fail with %d (\"sandbox initialization failed: data object length ... exceeds maximum (65535)\"); if this launch fails that way, write narrower rules", p.Walk.Paths, nonoPathsRun, nonoPathsFailed))
	}
	return p, nil
}

// checkRenderable refuses a path a backend's file cannot hold as it is:
// both are JSON, which rewrites a name that is not valid UTF-8, so a rule
// would name another path.
func (p *Policy) checkRenderable() error {
	for _, r := range slices.Concat(p.Read, p.Write, p.Exclude, p.ReadOnly, p.Sealed, p.Sockets) {
		if !utf8.ValidString(r.Path) {
			return fmt.Errorf("%q (%s): the path is not valid UTF-8, and the backend's configuration cannot name it: rename the entry, or write a rule on the folder above it", r.Path, r.Source)
		}
	}
	return nil
}

// The numbers of matched paths nono on macOS was run with: it started with
// the first and failed with the second.
const (
	nonoPathsRun    = 1000
	nonoPathsFailed = 5000
)

// controlSockets are the sockets that control this machine or other
// workloads on Linux, which sandbox/secrets closes.
var controlSockets = []string{"/run/user", "/run/docker.sock", "/var/run/docker.sock"}

// warnOpenReading says it when reading is left to a backend that reads
// everything: the meaning of a profile without a read include under fence
// (sandbox/ateam-fence/native), which must not be quiet.
func (p *Policy) warnOpenReading(goos string) {
	if p.Backend != backendFence || p.DecidesRead {
		return
	}
	if goos == "" {
		goos = goruntime.GOOS
	}
	p.Warnings = append(p.Warnings, "reading is open: ateam-fence leaves every file readable, except what the profile and ateam close. The rule \"exclude /\" in the read filter closes it; sandbox/ateam-fence is that starting point")
	if goos != "linux" {
		return
	}
	var open []string
	for _, socket := range controlSockets {
		if !p.covered(socket) {
			open = append(open, socket)
		}
	}
	if len(open) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("the control sockets are not closed (%s): ateam-fence on Linux filters no Unix socket, so a command can reach the Docker socket or the session bus and act outside the sandbox; the profile sandbox/secrets closes them", strings.Join(open, ", ")))
	}
}

// varRunPath is a path under /var/run by its name under /run, where the
// system makes the first a link to the second (Linux). Both names are the
// system's for one place, and sandbox/secrets closes both: a socket entry
// that names one opens it under the two. Any other link is left alone: a
// command may have planted it, and an excluded path is not opened through
// one.
func varRunPath(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/var/run/")
	if !ok {
		return "", false
	}
	real := filepath.Join("/run", rest)
	return real, RealPath("/var/run") == "/run" && RealPath(path) == real
}

// addNetwork sorts network entries into hosts, the host's localhost and
// its ports. A form no backend takes is refused here, by name.
func (p *Policy) addNetwork(allow, deny []string) error {
	for _, entry := range allow {
		host, port, hasPort := entry, "", false
		if h, p, err := net.SplitHostPort(entry); err == nil {
			host, port, hasPort = h, p, true
		}
		// 127.0.0.1 and ::1 are localhost.
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			switch {
			case ip.IsLoopback():
				host = "localhost"
			case ip.IsUnspecified():
				return fmt.Errorf("network entry %q: this is an address a server listens on, not one to reach; a port the command listens on goes in listen", entry)
			}
		}
		if isRange, err := addressRange(entry); err != nil {
			return fmt.Errorf("network entry %q: %w", entry, err)
		} else if isRange {
			p.addDomain(entry)
			continue
		}
		switch {
		case entry == "" || strings.ContainsAny(entry, "/ "):
			return fmt.Errorf("network entry %q: want a host, an address or localhost, each with or without :PORT", entry)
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
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || host == "" || host == "*" {
				return fmt.Errorf("network entry %q: want HOST:PORT, the port a number from 1 to 65535", entry)
			}
			p.addDomain(entry)
		case strings.Contains(host, ":") && net.ParseIP(host) == nil:
			return fmt.Errorf("network entry %q: want a host, an address or localhost, each with or without :PORT", entry)
		default:
			p.addDomain(host)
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

func (p *Policy) addDomain(entry string) {
	if !slices.Contains(p.Domains, entry) {
		p.Domains = append(p.Domains, entry)
	}
}

// addressRange reports whether entry is a range of addresses, with or
// without a port ("10.0.0.0/24", "10.0.0.0/24:5432"). One that holds this
// machine's own localhost is refused: localhost is opened by its name, by
// rules of its own.
func addressRange(entry string) (bool, error) {
	r, err := netip.ParsePrefix(entry)
	if err != nil {
		i := strings.LastIndexByte(entry, ':')
		if i < 0 {
			return false, nil
		}
		if r, err = netip.ParsePrefix(entry[:i]); err != nil {
			return false, nil
		}
		if n, err := strconv.Atoi(entry[i+1:]); err != nil || n < 1 || n > 65535 || r.Addr().Is6() {
			return false, fmt.Errorf("want RANGE:PORT, the port a number from 1 to 65535 and the range one of IPv4 addresses")
		}
	}
	for _, own := range []string{"127.0.0.0/8", "::1/128", "::ffff:127.0.0.0/104"} {
		if r.Overlaps(netip.MustParsePrefix(own)) {
			return false, fmt.Errorf("the range holds this machine's localhost: write localhost or localhost:PORT for it, and a range without it")
		}
	}
	return true, nil
}

// ProxyOnly returns the entries of Domains a backend's own host list
// cannot hold and ateam's proxy can: a host with a port, an address, a
// range of addresses.
func (p *Policy) ProxyOnly() []string {
	var out []string
	for _, entry := range p.Domains {
		if strings.ContainsAny(entry, ":/") || net.ParseIP(entry) != nil {
			out = append(out, entry)
		}
	}
	return out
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

// checkListenIsLocal is the rule of every backend that shares this
// machine's localhost with the sandbox (macOS): a served port is never
// reachable from other machines.
func (p *Policy) checkListenIsLocal(backend string) error {
	for _, l := range p.Listen {
		if l.Public {
			return fmt.Errorf("%s cannot let other machines reach a port (listen %s): only 127.0.0.1", backend, l.Addr())
		}
	}
	return nil
}

// LocalhostOpen reports whether every port of this machine's localhost is
// open on macOS: asked for, or, under nono, with any host (single ports
// under nono were not checked).
func (p *Policy) LocalhostOpen() bool {
	return p.HostLocalhost || p.Backend == backendNono && len(p.Domains) > 0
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
	consider(slices.Concat(p.Read, p.Write), true)
	consider(p.Exclude, false)
	return rule, granted, ok
}

// covered reports whether an exclude decides for path.
func (p *Policy) covered(path string) bool {
	_, granted, ok := p.nearest(path)
	return ok && !granted
}

// Granted reports whether a rule of the policy makes path readable: the
// nearest rule that covers it, or where it really is, is a read or a
// write and not an exclude.
func (p *Policy) Granted(path string) bool {
	granted := false
	for _, at := range withRealPath(path) {
		_, grant, ok := p.nearest(at)
		if ok && !grant {
			return false
		}
		granted = granted || ok
	}
	return granted
}

// Readable reports whether the command can read path under the policy.
// Rules decide, in this order:
//   - the nearest rule of the launch that covers the path: a read or a
//     write, yes; an exclude, no;
//   - else the nearest rule that describes the backend (its system paths,
//     the paths it blocks), as a profile like sandbox/nono/native holds
//     them;
//   - else the rule on "/": "exclude /" no, "include /" yes.
//
// Only a policy with no rule on "/" (a profile that names a sandbox
// container and uses no built-in sandbox profile) falls back on what the
// backend is known to do: nothing of the home under nono, everything
// elsewhere.
func (p *Policy) Readable(path string) bool {
	for _, at := range withRealPath(path) {
		if _, granted, ok := p.nearest(at); ok && !granted {
			return false
		}
	}
	if p.Granted(path) {
		return true
	}
	// What the sandbox does on its own, as the profile that describes it
	// says: the nearest of its rules.
	nearest, readable := "", false
	for _, at := range withRealPath(path) {
		for _, r := range slices.Concat(p.BackendRead, p.BackendWrite) {
			if Within(at, r.Path) && len(r.Path) > len(nearest) {
				nearest, readable = r.Path, true
			}
		}
		for _, r := range p.BackendExclude {
			if Within(at, r.Path) && len(r.Path) >= len(nearest) {
				nearest, readable = r.Path, false
			}
		}
	}
	switch {
	case nearest != "":
		return readable
	case p.ReadRoot != "":
		return p.ReadRoot == "open"
	}
	// No rule on "/": the backend's own default, which no rule states.
	if !Within(path, p.Home) && !Within(RealPath(path), p.Home) {
		return true
	}
	return p.Backend != backendNono
}

// The access a path gets, see Access.
const (
	AccessDenied = "denied"
	AccessRead   = "read"
	AccessWrite  = "write"
)

// Access says what the rules give the command on path: AccessWrite (it is
// readable too), AccessRead or AccessDenied, with the rule that decides: one
// of the launch, else one that describes the backend. The rule is zero
// when none covers the path: the rule on "/" or the backend's own default
// decides. As Readable, it is what the rules say, and no file is opened.
func (p *Policy) Access(path string) (string, Rule) {
	if !p.Readable(path) {
		for _, at := range withRealPath(path) {
			if rule, excluded := p.Excluded(at); excluded {
				return AccessDenied, rule
			}
		}
		return AccessDenied, p.backendRule(path)
	}
	rule, writable, ok := p.writeRule(path)
	switch {
	case writable:
		return AccessWrite, rule
	case ok && !containsPath(p.BackendExclude, rule.Path):
		return AccessRead, rule
	}
	for _, at := range withRealPath(path) {
		if rule, _, ok := p.nearest(at); ok {
			return AccessRead, rule
		}
	}
	return AccessRead, p.backendRule(path)
}

// backendRule returns the longest rule describing the backend that covers
// path or where it really is, zero without one.
func (p *Policy) backendRule(path string) Rule {
	var best Rule
	for _, at := range withRealPath(path) {
		for _, r := range slices.Concat(p.BackendExclude, p.BackendRead, p.BackendWrite) {
			if Within(at, r.Path) && len(r.Path) > len(best.Path) {
				best = r
			}
		}
	}
	return best
}

// Sandboxed reports whether the policy is built for a sandbox backend:
// without one nothing enforces its rules.
func (p *Policy) Sandboxed() bool { return backendSoftware[p.Backend] != "" }

// writeRule returns the rule that decides whether a readable path can be
// written: the longest one that covers it, or where it really is, among
// the writable folders and the paths kept read-only inside them; at the
// same path the read-only one decides. A path that does not exist inside
// a sealed folder cannot be created. Without a rule of the launch, the
// backend's own writable folders count. ok is false when no rule covers
// path.
func (p *Policy) writeRule(path string) (rule Rule, writable, ok bool) {
	consider := func(at string, rules []Rule, grant bool) {
		for _, r := range rules {
			if Within(at, r.Path) && (!ok || len(r.Path) > len(rule.Path) || len(r.Path) == len(rule.Path) && !grant) {
				rule, writable, ok = r, grant, true
			}
		}
	}
	for _, at := range withRealPath(path) {
		consider(at, p.Write, true)
		consider(at, p.ReadOnly, false)
		if !ok {
			consider(at, p.BackendWrite, true)
			consider(at, p.BackendExclude, false)
		}
		if ok && !writable {
			return rule, false, true
		}
	}
	if !writable {
		return rule, false, ok
	}
	if _, err := os.Lstat(path); err != nil {
		for _, sealed := range p.Sealed {
			if path != sealed.Path && Within(RealPath(path), sealed.Path) {
				return sealed, false, true
			}
		}
	}
	return rule, true, true
}

// addShimTarget makes the ateam binary readable for a launch with shims,
// as one exact file, unless a rule reads it already or an exclude covers
// it.
func (p *Policy) addShimTarget(ateam string) {
	for _, at := range withRealPath(ateam) {
		if slices.ContainsFunc(p.Exclude, func(ex Rule) bool { return Within(at, ex.Path) }) {
			return
		}
	}
	if p.Readable(ateam) {
		return
	}
	p.Read = append(p.Read, Rule{Path: RealPath(ateam), Source: ateamSource, Own: true, Reason: "ateam itself: the outside commands of this launch start through it"})
}

// linkEntries returns the symbolic links met on the way of path, each as
// the path of the link itself: for ~/.gitconfig -> ~/dotfiles/.gitconfig
// with ~/dotfiles a link too, both ~/.gitconfig and ~/dotfiles.
func linkEntries(path string) []string {
	var links []string
	rest := strings.Split(strings.TrimPrefix(filepath.Clean(path), "/"), "/")
	at := "/"
	for hops := 0; len(rest) > 0 && hops < 40; {
		next := filepath.Join(at, rest[0])
		rest = rest[1:]
		info, err := os.Lstat(next)
		if err != nil {
			break
		}
		if info.Mode()&os.ModeSymlink == 0 {
			at = next
			continue
		}
		target, err := os.Readlink(next)
		if err != nil {
			break
		}
		hops++
		if !slices.Contains(links, next) {
			links = append(links, next)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(at, target)
		}
		rest = append(strings.Split(strings.TrimPrefix(filepath.Clean(target), "/"), "/"), rest...)
		at = "/"
	}
	return links
}

// readableByName reports whether a path is readable under the name given,
// without following links: a rule of the launch or of the backend covers
// the name, or reading is open.
func (p *Policy) readableByName(path string) bool {
	if p.ReadRoot == "open" || p.ReadRoot == "" && p.Backend == backendFence {
		return true
	}
	return slices.ContainsFunc(slices.Concat(p.Read, p.Write, p.BackendRead, p.BackendWrite), func(r Rule) bool { return Within(path, r.Path) })
}

// addLinks finds, for each grant written through a symbolic link, the
// link entries a command must read to follow the path as written. A grant
// is held where it really is: with the folder of the link closed
// (~/.claude a link, the home not readable) nothing could follow the name
// to it. Only the entry is opened, not the folder that holds it; one that
// is readable already, or that an exclude covers, is left alone.
//
// ateam-fence on Linux cannot do it: a path exists in that sandbox when it
// is mounted, and fence mounts every path where it really is. The grant
// holds by its real path only, and the launch says so.
func (p *Policy) addLinks(goos string) {
	if goos == "" {
		goos = goruntime.GOOS
	}
	for _, g := range slices.Concat(p.Read, p.Write) {
		if g.Given == "" {
			continue
		}
		for _, link := range linkEntries(g.Given) {
			excluded := slices.ContainsFunc(p.Exclude, func(ex Rule) bool { return Within(link, ex.Path) })
			if excluded || p.readableByName(link) || containsPath(p.Links, link) {
				continue
			}
			if p.Backend == backendFence && goos == "linux" {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s (%s) is written through the link %s, whose folder is not readable: ateam-fence on Linux cannot make the link lead there, so the path is reachable as %s only", g.Given, g.Source, link, g.Path))
				break
			}
			p.Links = append(p.Links, Rule{Path: link, Source: g.Source, Given: g.Given, Reason: "a link on the way to " + g.Given})
		}
	}
}

// noteLinksOut notes, for each folder under the home that the user
// included (not one of a built-in profile, nor a wildcard match), the
// symbolic links directly in it whose target the command cannot read: they
// are listed with the folder and read as missing, with nothing to say why.
// One level only: an included folder is not walked. One line per folder.
// The system's folders are left out: what they link to, the profiles that
// describe the backend open.
func (p *Policy) noteLinksOut(f Filters) {
	const maxEntries = 2000
	for _, g := range slices.Concat(p.Read, p.Write) {
		if g.Own || g.Expanded || f.Profiles[g.Source].Builtin || !Within(g.Path, p.Home) {
			continue
		}
		entries, err := os.ReadDir(g.Path)
		if err != nil || len(entries) > maxEntries {
			continue
		}
		var out []string
		for _, e := range entries {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			link := filepath.Join(g.Path, e.Name())
			target, err := filepath.EvalSymlinks(link)
			if err != nil || p.Readable(target) {
				continue
			}
			if text := e.Name() + " -> " + homeShort(target, p.Home); !slices.Contains(out, text) {
				out = append(out, text)
			}
		}
		if len(out) > 0 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s (%s) holds %s to a path this launch does not open, which read as missing: %s; include the path it leads to if it is meant",
				homeShort(g.Path, p.Home), g.Source, countOf(len(out), "link"), firstOf(out)))
		}
	}
}

// rootGrant adds the whole filesystem to reads when a rule of the launch,
// not one that describes the backend, includes "/": for a backend that is
// closed by default (nono), it is a grant like another.
func (p *Policy) rootGrant(reads []Rule) []Rule {
	if p.ReadRoot == "open" && !p.rootOwn {
		return append(slices.Clone(reads), Rule{Path: "/"})
	}
	return reads
}

// The backends a policy is built for, by container type.
const (
	backendNono  = "nono"
	backendFence = "ateam-fence"
)

// backendSoftware is the software a BackendStamp names for each backend.
var backendSoftware = map[string]string{backendNono: SoftwareNono, backendFence: SoftwareFence}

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

// WritableRoot returns the writable folder holding path, "" when path is
// not inside one. A path that is itself a writable folder has no root: it
// is writable on purpose.
func (p *Policy) WritableRoot(path string) string {
	best := ""
	for _, root := range pathsOf(p.Writable()) {
		if path != root && Within(path, root) && len(root) > len(best) {
			best = root
		}
	}
	return best
}

// Writable returns every writable folder. The working folder is one of
// them when a rule says so.
func (p *Policy) Writable() []Rule {
	return p.Write
}

// WorkDirAccess says what the rules give on the working folder itself:
// "readwrite" when a write rule names it, "read" when a read rule does,
// "none" otherwise (a wider rule may still cover it). The rules count as
// written, before the overrides: an --exclude of the folder closes it with
// a deny, and does not change what the profile asked of the backend.
func (p *Policy) WorkDirAccess() string {
	if p.workDirAccess != "" {
		return p.workDirAccess
	}
	switch {
	case containsPath(p.Write, p.WorkDir):
		return "readwrite"
	case containsPath(p.Read, p.WorkDir):
		return "read"
	}
	return "none"
}

// PinnedDirs returns the folders above each read-only path, up to and not
// including the writable folder that holds it. Renaming or removing one
// would move the path out from under its rule: a backend must pin them.
func (p *Policy) PinnedDirs() []string {
	return p.pinnedAbove(p.ReadOnly)
}

// PinnedAboveExcludes is PinnedDirs for the excluded paths that lie inside
// a writable folder, literal ones and those a wildcard matched alike. A
// backend that closes a path by its name (nono on macOS) must pin them:
// renaming a folder above an excluded file gives the file a name no rule
// closes. Each folder is listed once, however many paths lie below it.
func (p *Policy) PinnedAboveExcludes() []string {
	return p.pinnedAbove(p.Exclude)
}

// pinnedAbove returns, once each, the folders above the paths of rules up
// to and not including the writable folder that holds each path.
func (p *Policy) pinnedAbove(rules []Rule) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, r := range rules {
		root := p.WritableRoot(r.Path)
		for dir := filepath.Dir(r.Path); root != "" && dir != root && Within(dir, root) && !seen[dir]; dir = filepath.Dir(dir) {
			seen[dir] = true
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
