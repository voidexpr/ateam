package sandboxpolicy

import (
	"bufio"
	"errors"
	"fmt"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"

	"github.com/voidexpr/autoversion/filterrules"
)

// A sandbox filter is a text in version 2 of the shared filter syntax (the
// one of autoversion and targy). A profile carries two, read_filter and
// write_filter; a profile that uses another uses its filters, and the
// library combines them: closest match, contradiction, overrides that only
// reach down. ateam holds no copy of those rules.

// FilterSet holds the named filters, name -> text: what a `use NAME` line
// inside a filter names. A named filter starts with `version 2`.
type FilterSet map[string]string

// Names lists the named filters, sorted.
func (fs FilterSet) Names() []string {
	names := make([]string, 0, len(fs))
	for name := range fs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ProfileFilters is what one profile brings to the filters of a launch:
// its own two texts and the profiles it uses.
type ProfileFilters struct {
	Read  string
	Write string
	Use   []string
	// Backend is the profile's backend_defaults: "SOFTWARE VERSION SYSTEM"
	// ("nono 0.82.0 darwin"). Its filters then describe what that sandbox
	// does on its own, on that system: see BackendStamp.
	Backend string
	// Builtin: the filters are ateam's own, not a user's: an include of
	// theirs that changes nothing under one profile and not under another
	// draws no warning.
	Builtin bool
}

// BackendStamp says where the rules of a profile that describes a backend
// were taken from. Such rules repeat what the sandbox does with no rule of
// ateam's: its system paths, the paths it blocks, whether reading is open
// or closed by default. They are part of the combined filters (an override
// above them replaces one, visibly) and of what ateam answers about a path,
// and they are never sent to the backend, which does all of it already.
// They apply on System only.
type BackendStamp struct {
	Profile  string
	Software string // "nono", "fence"
	Version  string
	System   string // "darwin", "linux"
}

// ParseBackendStamp reads a profile's backend_defaults.
func ParseBackendStamp(profile, text string) (BackendStamp, error) {
	fields := strings.Fields(text)
	if len(fields) != 3 || fields[2] != "darwin" && fields[2] != "linux" {
		return BackendStamp{}, fmt.Errorf("profile %q: backend_defaults = %q; want \"SOFTWARE VERSION SYSTEM\", SYSTEM being darwin or linux, as in \"nono 0.82.0 darwin\"", profile, text)
	}
	return BackendStamp{Profile: profile, Software: fields[0], Version: fields[1], System: fields[2]}, nil
}

// Filters is every filter of a configuration.
type Filters struct {
	Named    FilterSet
	Profiles map[string]ProfileFilters
	// Walks holds the folder listings read to expand wildcard rules: one
	// per launch, shared by everything that builds a policy for it. nil:
	// each resolution reads the disk itself.
	Walks *Walks
}

// The kinds of a LaunchRule.
const (
	LaunchRead    = "read"
	LaunchWrite   = "write"
	LaunchExclude = "exclude"
)

// LaunchRule is a path a launch adds on top of its profiles' filters: a
// command-line flag, or a path ateam's configuration gives (an agent's
// rw_paths, sandbox_extra). It is an override line of the launch's own
// filters, which use the profiles': a read or a write is an `override
// include`, an exclude an `override exclude` of both filters.
type LaunchRule struct {
	Kind   string
	Path   string // absolute
	Source string // "command line", or what in ateam's configuration set it
	// Flag is the flag as typed ("--read ./x"); "" for a rule that is not a
	// flag. The launch summary lists the flags with what each replaced.
	Flag string
}

// by names the launch rule in a message.
func (l LaunchRule) by() string {
	if l.Flag != "" {
		return l.Flag
	}
	return fmt.Sprintf("%s %s (%s)", l.Kind, l.Path, l.Source)
}

// Launch is what the filters of one launch are made of. The order of use:
// the launch's own rules (Extra), then the agent's profile, then the
// profiles selected. So an override of the launch reaches every profile,
// and one of the agent's profile reaches the profiles selected.
type Launch struct {
	// Profiles names the profiles selected for the launch.
	Profiles []string
	// Agent names the profile of the agent the launch runs ("agent/claude"),
	// "" without one. It is used once, above the profiles selected: when
	// ateam adds it (AddAgent), or when a profile selected names it, itself
	// or through `use`. Where a profile uses it, that use is left out.
	Agent    string
	AddAgent bool
	// AgentDir is the config dir of that agent, absolute: what its profile
	// names {{agent.config_dir}}. "": the CLI's own (~/.claude, ~/.codex).
	AgentDir string
	Extra    []LaunchRule
	// MaxPaths and MaxEntries limit the expansion of the wildcard rules:
	// the paths produced and the entries visited, an error above. 0: the
	// defaults. NoExpand leaves the wildcard rules unexpanded: for the
	// check that runs when the configuration loads, which reads no disk.
	MaxPaths   int
	MaxEntries int
	NoExpand   bool
	// GOOS is the system the launch is for: the rules of a profile that
	// describes a backend apply on their own system only. "": this one.
	GOOS string
}

// FilterRule is one rule of a combined filter, bound to the folders of a
// launch.
type FilterRule struct {
	Include bool
	Path    string // absolute, cleaned
	Written string // as written, with its keyword: "exclude ~/.ssh"
	Source  string // the profile or the filter it is written in, or a LaunchRule's source
	Line    int    // its line in that filter, 0 for a rule of the launch
	Where   string // its filter and line, for a message
	// Expanded: the path is what a wildcard rule (Written) matched at
	// launch.
	Expanded bool
	// By names the rule as the one that replaced another: a flag as typed,
	// a path of ateam's configuration, or the rule with its filter and
	// line. Launch and Flag: it is a rule of the launch, a flag.
	By     string
	Launch bool
	Flag   bool
	// Backend: the rule describes what the sandbox does on its own (see
	// BackendStamp). Pattern: it is a wildcard rule, not expanded: Path is
	// empty.
	Backend bool
	Pattern bool
	// Inert: an include of a built-in profile that changes nothing in this
	// launch, since nothing above it is excluded. It is listed, and not
	// sent to the backend.
	Inert bool
}

// Replacement is a rule an override replaced.
type Replacement struct {
	// By is the override: a flag as typed, a path of ateam's configuration
	// with what set it, or an override line with its profile and line.
	By string
	// Launch: By is a rule of the launch itself, a command-line flag (Flag)
	// or a path of ateam's configuration.
	Launch bool
	Flag   bool
	// Rule is the rule replaced, as written; Where its filter ("read
	// filter" or "write filter"), its profile and its line.
	Rule  string
	Where string
	// Path is the path of both. Exclude: the rule replaced was an exclude.
	Path    string
	Exclude bool
	// InRead: the rule replaced is of the read filter.
	InRead bool
}

// AppliedFlag is a command-line flag with the path it resolved to and the
// rules it replaced.
type AppliedFlag struct {
	Kind     string // of its LaunchRule
	Flag     string
	Path     string
	Replaced []string
	// InRead and InWrite: the flag replaced a rule, and so has to be an
	// override line, in the read filter or in the write filter. A --write
	// that opens a path the read filter excludes is one of the write
	// filter.
	InRead  bool
	InWrite bool
}

// ResolvedFilters is the read and the write filter of a launch, combined
// and bound.
type ResolvedFilters struct {
	Read  []FilterRule
	Write []FilterRule
	// Replaced lists every rule an override replaced, with the override.
	Replaced []Replacement
	Flags    []AppliedFlag
	Warnings []string
	// ReadRoot is the rule on "/" of the read filter, nil without one:
	// "exclude /" closes reading by default, and ateam then decides what is
	// readable; "include /" leaves it open. It is a rule like another: an
	// override above it replaces it, and that is listed. It is not among
	// Read. WriteRoot is the same for the write filter.
	ReadRoot  *FilterRule
	WriteRoot *FilterRule
	// BackendRead and BackendWrite hold the rules that describe what the
	// sandbox does on its own: not among Read and Write, never sent to the
	// backend. Stamps says where they were taken from.
	BackendRead  []FilterRule
	BackendWrite []FilterRule
	Stamps       []BackendStamp
	// RootRead and RootWritten: an include as written names the folder
	// granted to the launch, in the read filter or in the write filter.
	// Counted before the overrides too.
	RootRead    bool
	RootWritten bool
	// Expansions lists the wildcard rules with what each became; Walk
	// what expanding them cost.
	Expansions []Expansion
	Walk       WalkStats
}

// profileGroup starts the name a profile's filter has for the library. No
// named filter may start with it.
const profileGroup = "profile "

const (
	readSide  = "read_filter"
	writeSide = "write_filter"
)

// convertHint says how a version 1 filter becomes a version 2 one.
const convertHint = "ateam reads version 2 only; convert it with `autoversion filter convert --anchor '~' FILE` (--anchor / for a filter that had `root /`)"

// filterError is an error of ateam's about one filter text: it says where
// by itself, and is shown without the chain of use lines above it.
type filterError struct{ text string }

func (e *filterError) Error() string { return e.text }

// ruleKey names a rule by its filter and its text as written.
type ruleKey struct{ group, written string }

// filterResolver gives the library the filters of one side (read or
// write): the named filters, and one filter per profile that uses the
// filters of the profiles it uses.
type filterResolver struct {
	src   Filters
	side  string
	warns *[]string
	// agent is the profile used once, above the selected ones; "" for none.
	agent    string
	agentDir string // Launch.AgentDir
	selected []string
	// goos is the system of the launch; backend holds the filters, as the
	// library names them, that describe a backend, and stamps what they
	// say of themselves.
	goos    string
	backend map[string]bool
	stamps  *[]BackendStamp
	// root and home bind a rule as written; user holds, by what a rule
	// says, the first rule of a filter that describes no backend.
	root, home string
	user       map[writtenRule]filterrules.RuleSource
	// injected holds the override includes of write filters that count in
	// the read filter too, with their line in the write filter.
	injected map[ruleKey]int
}

func (r *filterResolver) warn(where, message string) {
	if r.warns == nil {
		return
	}
	text := where + ": " + message
	if !slices.Contains(*r.warns, text) {
		*r.warns = append(*r.warns, text)
	}
}

// Names implements filterrules.Resolver.
func (r *filterResolver) Names() []string {
	names := r.src.Named.Names()
	for name := range r.src.Profiles {
		names = append(names, profileGroup+name)
	}
	return names
}

// Lookup implements filterrules.Resolver.
func (r *filterResolver) Lookup(name string) (*filterrules.File, error) {
	if text, ok := r.src.Named[name]; ok {
		if !hasVersionLine(text) {
			return nil, &filterError{"filter " + name + ": a named filter starts with `version 2`"}
		}
		file, err := r.parse(text, "filter "+name)
		if err != nil {
			return nil, err
		}
		r.recordUser(name, file)
		return file, nil
	}
	profile, ok := strings.CutPrefix(name, profileGroup)
	p, known := r.src.Profiles[profile]
	if !ok || !known {
		return nil, nil
	}
	text := p.Read
	if r.side == writeSide {
		text = p.Write
	}
	if p.Backend != "" {
		stamp, err := ParseBackendStamp(profile, p.Backend)
		if err != nil {
			return nil, &filterError{err.Error()}
		}
		// The rules of another system are not this launch's.
		if stamp.System != r.goos {
			text = ""
		} else {
			r.backend[name] = true
			if r.stamps != nil && !slices.Contains(*r.stamps, stamp) {
				*r.stamps = append(*r.stamps, stamp)
			}
		}
	}
	dir := ""
	if profile == r.agent {
		dir = r.agentDir
	}
	values, err := agentValues(profile, dir, r.home)
	if err != nil {
		return nil, &filterError{err.Error()}
	}
	where := r.side + " of profile " + profile
	if text, err = putValues(text, values, where); err != nil {
		return nil, err
	}
	file, err := r.parse(text, where)
	if err != nil {
		return nil, err
	}
	if !r.backend[name] {
		r.recordUser(name, file)
	}
	if r.side == readSide {
		// An override include of the profile's write filter counts as the
		// same line of its read filter: the library then applies to it
		// what it applies to any override (reach, contradiction,
		// overrides-nothing). A text that does not parse is reported by
		// the write side.
		quiet := &filterResolver{src: r.src, side: writeSide}
		writeText, err := putValues(p.Write, values, "")
		if err != nil {
			writeText = ""
		}
		if write, err := quiet.parse(writeText, ""); err == nil {
			for _, rule := range write.Rules {
				if !rule.Override || rule.Kind != filterrules.Include {
					continue
				}
				if err := file.AddOverride(filterrules.Include, rule.Text); err != nil {
					return nil, err
				}
				r.injected[ruleKey{name, rule.Written()}] = rule.Line()
			}
		}
	}
	used := slices.Clone(p.Use)
	if profile == r.agent {
		used = append(used, r.selected...)
	}
	for _, other := range used {
		// The agent's profile is used once, above: not here again.
		if other == profile || other == r.agent && profile != r.agent {
			continue
		}
		if err := file.UseWith(profileGroup+other, r); err != nil {
			return nil, &filterError{fmt.Sprintf("profile %s uses profile %q: %v", profile, other, err)}
		}
	}
	return file, nil
}

// namedOnly is the names a `use` line of a filter text may hold.
type namedOnly []string

func (n namedOnly) Lookup(string) (*filterrules.File, error) { return nil, nil }
func (n namedOnly) Names() []string                          { return n }

// hasVersionLine reports whether the first line of text that is not a
// comment is a version line.
func hasVersionLine(text string) bool {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return line == "version" || strings.HasPrefix(line, "version ")
	}
	return false
}

// launchWords puts ateam's words for the library's: the root of a sandbox
// filter is the folder granted to the launch.
func launchWords(reason string) string {
	return strings.ReplaceAll(reason, "./ (the root)", "./ (the folder granted to the launch)")
}

// atLine is where with a line, when there is one.
func atLine(where string, line int) string {
	if line > 0 {
		return fmt.Sprintf("%s, line %d", where, line)
	}
	return where
}

// parse reads one filter text and keeps what a sandbox can enforce. See
// the table "What a sandbox filter may hold" in CONFIG.md.
func (r *filterResolver) parse(text, where string) (*filterrules.File, error) {
	fail := func(line int, format string, args ...any) (*filterrules.File, error) {
		return nil, &filterError{atLine(where, line) + ": " + fmt.Sprintf(format, args...)}
	}
	// A use line names one of ateam's filters, never a built-in group of
	// the backup filters.
	file, err := filterrules.Parse(strings.NewReader(text), filterrules.ParseOptions{Named: namedOnly(r.src.Named.Names()), DefaultVersion: 2, NoGroups: true})
	if err != nil {
		if all := filterrules.Errors(err); len(all) > 0 {
			e, hint := all[0], ""
			if _, ok := r.src.Profiles[e.Rule]; ok && e.Code == "unknown-rules" {
				hint = fmt.Sprintf(" (%s is a profile: a use line inside a filter names a filter, and a profile uses a profile with its `use` attribute)", e.Rule)
			}
			return fail(e.Line, "%s: %q: %s%s", e.Code, e.Rule, launchWords(e.Reason), hint)
		}
		return fail(0, "%v", err)
	}
	if file.Version < 2 {
		return fail(0, "version 1: %s", convertHint)
	}
	if file.Root != "" {
		return fail(0, "root %s: a sandbox filter has no root line: a rule starts with ./ (the folder granted to the launch), ~/ (the home) or / (the filesystem)", file.Root)
	}
	const backupOnly = "ignored: a setting for backups, which a sandbox does not apply"
	if file.Types != "" {
		r.warn(where, "types "+file.Types+": "+backupOnly)
		file.Types = ""
	}
	for _, size := range []string{file.MaxFileSize, file.OverrideMaxFileSize} {
		if size != "" {
			r.warn(where, "max-file-size "+size+": "+backupOnly)
		}
	}
	for _, limit := range file.SizeLimits {
		r.warn(where, limit.String()+": "+backupOnly)
	}
	file.MaxFileSize, file.OverrideMaxFileSize, file.SizeLimits = "", "", nil
	var kept []filterrules.Rule
	for _, rule := range file.Rules {
		switch {
		case rule.Marker != "":
			r.warn(atLine(where, rule.Line()), rule.String()+": ignored: a marker rule has no path, so it needs a walk of the whole tree; "+
				"a command can delete a marker in a folder it can write, and the folder is open at the next launch; "+
				"and the filter rules keep the marker file itself, one more rule per folder")
		case rule.Xattr != "":
			r.warn(atLine(where, rule.Line()), rule.String()+": ignored: an attribute rule needs a walk of the whole tree, "+
				"and the attribute in use means \"not backed up\", which says nothing about what a sandbox should hide")
		case !rule.Literal():
			// ateam expands a wildcard itself, at launch (expand.go). One
			// straight under the home or the filesystem would walk all of it.
			if rule.Anchor != filterrules.AnchorRoot && (strings.HasPrefix(rule.Text, "~/**/") || strings.HasPrefix(rule.Text, "/**/")) {
				return fail(rule.Line(), "%q: ** directly under ~ or / would walk the whole home or filesystem: write a literal folder first (~/projects/**/NAME)", rule.Written())
			}
			kept = append(kept, rule)
		case rule.Type != filterrules.TypeAny:
			return fail(rule.Line(), "%q: no f: or d: on a literal path: the rule would give nothing when the entry is absent at launch, and a literal path always holds", rule.Written())
		default:
			kept = append(kept, rule)
		}
	}
	file.Rules = kept
	return file, nil
}

// side is one combined filter of a launch, bound.
type side struct {
	name     string
	resolver *filterResolver
	set      *filterrules.Set
	rules    []FilterRule
	problems []filterrules.Problem
	replaced []Replacement
	// launch holds the rules of the launch by their text as written.
	launch map[string]LaunchRule
	// root is the rule on "/", nil without one; backendRules the rules
	// that describe the backend. expansions and walk: see expand.
	root         *FilterRule
	backendRules []FilterRule
	notes        []string // warnings of ateam's about the side
	expansions   []Expansion
	walk         *WalkStats
}

// injected reports whether a rule is the copy, in the read filter, of an
// override include of a write filter.
func (s *side) injected(src filterrules.RuleSource) bool {
	_, ok := s.resolver.injected[ruleKey{src.Group, src.Rule}]
	return ok && src.Line == 0 && s.name == readSide
}

// label is the side as a message names it.
func (s *side) label() string { return strings.ReplaceAll(s.name, "_", " ") }

// sourceOf names where a rule is written: a profile, a named filter, or
// for a rule of the launch itself the source of its LaunchRule.
func sourceOf(group string, own string) string {
	if group == "" {
		return own
	}
	if profile, ok := strings.CutPrefix(group, profileGroup); ok {
		return profile
	}
	return "filter " + group
}

// where says where a rule is written, for a message: its filter and its
// line. An override include a write filter gave to the read filter is
// shown where it is written.
func (s *side) where(src filterrules.RuleSource) string {
	if src.Group == "" {
		if rule, ok := s.launch[src.Rule]; ok {
			return rule.by()
		}
		return "the launch"
	}
	profile, ok := strings.CutPrefix(src.Group, profileGroup)
	if !ok {
		return atLine("filter "+src.Group, src.Line)
	}
	if line, injected := s.resolver.injected[ruleKey{src.Group, src.Rule}]; injected && src.Line == 0 && s.name == readSide {
		return atLine(writeSide+" of profile "+profile, line) + ", which counts in the read filter too"
	}
	return atLine(s.name+" of profile "+profile, src.Line)
}

// bindSide combines the filters named in groups (as the library names
// them) under a filter made of the launch rules, and binds the result.
func (f Filters) bindSide(name string, groups []string, l Launch, agent string, root, home string, warns *[]string, walk *WalkStats, stamps *[]BackendStamp) (*side, error) {
	goos := l.GOOS
	if goos == "" {
		goos = goruntime.GOOS
	}
	resolver := &filterResolver{src: f, side: name, warns: warns, agent: agent, agentDir: l.AgentDir, selected: l.Profiles,
		injected: map[ruleKey]int{}, goos: goos, backend: map[string]bool{}, stamps: stamps,
		root: root, home: home, user: map[writtenRule]filterrules.RuleSource{}}
	s := &side{name: name, resolver: resolver, launch: map[string]LaunchRule{}, walk: walk}
	file := &filterrules.File{Version: 2, NoGroups: true}
	for _, rule := range l.Extra {
		kind := filterrules.Include
		switch {
		case rule.Kind == LaunchExclude:
			kind = filterrules.Exclude
		case rule.Kind == LaunchRead && name == readSide, rule.Kind == LaunchWrite:
			// A write counts in the read filter too, as for a profile.
		case rule.Kind == LaunchRead:
			continue
		default:
			return nil, fmt.Errorf("%s: unknown kind %q", rule.by(), rule.Kind)
		}
		if !filepath.IsAbs(rule.Path) {
			return nil, fmt.Errorf("%s: %q is not an absolute path", rule.by(), rule.Path)
		}
		// An exact path: every character is taken as written.
		path := filepath.Clean(rule.Path)
		if path == "/" {
			path = ""
		}
		if err := file.AddOverridePath(kind, filterrules.AnchorFS, path); err != nil {
			return nil, fmt.Errorf("%s: %w", rule.by(), err)
		}
		written := file.Rules[len(file.Rules)-1].Written()
		key := ruleKey{"", written}
		if rule.Kind == LaunchWrite && name == readSide {
			if _, held := s.launch[written]; held {
				continue
			}
			resolver.injected[key] = 0
		} else {
			delete(resolver.injected, key)
		}
		s.launch[written] = rule
	}
	resolver.recordUser("", file)
	for _, group := range groups {
		if err := file.UseWith(group, resolver); err != nil {
			return nil, fmt.Errorf("unknown %s: %w", group, err)
		}
	}
	var err error
	if s.set, err = filterrules.Combine(file, resolver); err != nil {
		return nil, s.describe(err)
	}
	rules, problems, err := s.set.Bind(filterrules.BindOptions{Root: root, Home: home, Absolute: true})
	if err != nil {
		return nil, s.describe(err)
	}
	s.problems = problems
	var wild []*filterrules.Rule
	for _, rule := range rules.List() {
		src := rule.Source()
		// A write that counts in the read filter is a rule of the write
		// filter: it is not listed as a read.
		if s.injected(src) {
			if !rule.Literal() {
				wild = append(wild, rule)
			}
			continue
		}
		// Of equal rules the library keeps the first: one that a filter
		// which describes no backend writes too is that filter's, and it
		// reaches the backend.
		if resolver.backend[src.Group] {
			key := writtenRule{rule.Kind == filterrules.Include, src.Rule}
			if rule.Literal() {
				key.place = filepath.Clean(src.Path)
			}
			if user, held := resolver.user[key]; held {
				user.Path = src.Path
				src = user
			}
		}
		launch, isLaunch := s.launch[src.Rule]
		isLaunch = isLaunch && src.Group == ""
		by := s.where(src)
		if src.Group != "" {
			by = src.Rule + " (" + by + ")"
		}
		out := FilterRule{Include: rule.Kind == filterrules.Include, Path: filepath.Clean(src.Path), Written: src.Rule,
			Source: sourceOf(src.Group, launch.Source), Line: src.Line, Where: s.where(src),
			By: by, Launch: src.Group == "", Flag: isLaunch && launch.Flag != ""}
		if !rule.Literal() {
			out.Path, out.Pattern = "", true
		}
		out.Backend = resolver.backend[src.Group]
		switch {
		case rule.Literal() && out.Path == "/" && (name == readSide || !out.Include):
			// The rule on the whole filesystem: who decides by default. An
			// include of "/" in a write filter stays a rule, to be refused.
			s.root = &out
		case out.Backend:
			// Kept as it is written, a pattern too: it is what the sandbox
			// does, not a list for it.
			s.backendRules = append(s.backendRules, out)
		case !rule.Literal():
			wild = append(wild, rule)
		default:
			s.rules = append(s.rules, out)
		}
	}
	if name == readSide && s.root != nil {
		s.changesNothing(rules)
	}
	s.findReplaced(rules.Replacements())
	if len(wild) > 0 && !l.NoExpand {
		walks := f.Walks
		if walks == nil {
			walks = NewWalks()
		}
		maxEntries := l.MaxEntries
		if maxEntries <= 0 {
			maxEntries = DefaultMaxEntries
		}
		if err := s.expand(rules, wild, walks, maxEntries); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// findReplaced records what each override replaced, as the library
// reports it. A rule that several overrides reach is listed once, with
// the one written highest.
func (s *side) findReplaced(replacements []filterrules.Replacement) {
	injected := s.injected
	seen := map[filterrules.RuleSource]bool{}
	for _, r := range replacements {
		by := r.Override
		launch, isLaunch := s.launch[by.Rule]
		isLaunch = isLaunch && by.Group == ""
		text := s.where(by)
		if by.Group != "" {
			text = by.Rule + " (" + text + ")"
		}
		// An override include replaces excludes.
		line := strings.TrimPrefix(strings.TrimPrefix(by.Rule, "literal "), "override ")
		for _, src := range r.Replaced {
			// A write that counts in the read filter is listed with the
			// write filter when it is replaced.
			if seen[src] || injected(src) {
				continue
			}
			seen[src] = true
			s.replaced = append(s.replaced, Replacement{
				By: text, Launch: by.Group == "", Flag: isLaunch && launch.Flag != "",
				Rule: src.Rule, Where: s.label() + ", " + atLine(sourceOf(src.Group, "the launch"), src.Line),
				Path: filepath.Clean(src.Path), Exclude: strings.HasPrefix(line, "include "), InRead: s.name == readSide,
			})
		}
	}
}

// changesNothing adds the library's warning for a read include that
// changes nothing: nothing above it is excluded, so its path is readable
// without it. Only where the read filter has a rule on "/": without one
// the backend's own default decides, which the rules do not hold. Not for
// a rule that describes the backend, nor for a rule of the launch (a flag
// is not a line someone keeps).
func (s *side) changesNothing(rules *filterrules.Rules) {
	unknown := func(string) ([]string, error) { return nil, errors.New("not listed") }
	useless := map[string]bool{}
	all := false
	for _, p := range rules.Check(unknown) {
		if p.Code != "changes-nothing" {
			continue
		}
		if path, ok := strings.CutSuffix(strings.TrimPrefix(p.Message, "include "), " changes nothing"); ok {
			useless[filepath.Clean(path)] = true
		} else {
			all = true // the library's one line for "no include changes anything"
		}
	}
	for i := range s.rules {
		rule := &s.rules[i]
		// An override that replaces nothing has the library's own warning.
		if !rule.Include || rule.Launch || rule.Expanded || !all && !useless[rule.Path] || strings.HasPrefix(rule.Written, "override ") {
			continue
		}
		if s.resolver.src.Profiles[rule.Source].Builtin {
			// A built-in profile's include is for the launches where it
			// opens something (agent/claude's program under a closed
			// home). Inside a wider include of the launch it changes
			// nothing, and is not sent. One that only repeats what the
			// backend reads on its own is sent: the backend's lists are a
			// description, not what a grant should depend on.
			path := rule.Path
			rule.Inert = slices.ContainsFunc(s.rules, func(wider FilterRule) bool {
				return wider.Include && !wider.Pattern && wider.Path != path && Within(path, wider.Path)
			})
			continue
		}
		s.notes = append(s.notes, fmt.Sprintf("%s: changes-nothing: %s: nothing above it is excluded, so the path is readable without it", rule.Where, rule.Written))
	}
}

// writtenRule is what a rule says: its kind and its place, a pattern by
// the rule as written.
type writtenRule struct {
	include bool
	place   string
}

func (r *filterResolver) written(rule *filterrules.Rule) writtenRule {
	place := rule.Written()
	if rule.Literal() {
		place = rule.Text
		switch rule.Anchor {
		case filterrules.AnchorRoot:
			place = r.root + rule.Text[1:]
		case filterrules.AnchorHome:
			place = r.home + rule.Text[1:]
		}
		place = filepath.Clean(place)
	}
	return writtenRule{rule.Kind == filterrules.Include, place}
}

// recordUser notes the rules of a filter that describes no backend, under
// the name the library gives the filter.
func (r *filterResolver) recordUser(group string, file *filterrules.File) {
	for i := range file.Rules {
		rule := &file.Rules[i]
		key := r.written(rule)
		if _, held := r.user[key]; !held && r.user != nil {
			src := rule.Source()
			src.Group = group
			r.user[key] = src
		}
	}
}

// describe says an error of the library in ateam's words: the filter of a
// profile by its attribute and its profile, each rule as written with its
// line. The path a rule is bound to is left out: when the configuration
// loads it is a placeholder.
func (s *side) describe(err error) error {
	var own *filterError
	if errors.As(err, &own) {
		return own
	}
	var lines []string
	for _, e := range filterrules.Errors(err) {
		if e.Code == "contradiction" && len(e.Sides) == 2 {
			what, _, _ := strings.Cut(e.Reason, ": ")
			advice := "delete one"
			if strings.HasPrefix(what, "both excluded") {
				what = "an include and an exclude on one path"
				advice = "a longer path, or an `override` line in a profile that uses the other one, adjusts another profile's rule"
			}
			lines = append(lines, fmt.Sprintf("contradiction: %s (%s) against %s (%s): %s: %s",
				e.Sides[0].Rule, s.where(e.Sides[0]), e.Sides[1].Rule, s.where(e.Sides[1]), what, advice))
			continue
		}
		advice := ""
		if e.Code == "whole-root" {
			advice = ": \"exclude /\" closes everything, and a filter with no include would leave nothing to the command. Add what it may read or write, or use sandbox/nono or sandbox/ateam-fence, which hold this rule with the paths a program needs to run"
		}
		lines = append(lines, fmt.Sprintf("%s: %s: %q: %s%s", s.where(filterrules.RuleSource{Rule: e.Rule, Group: e.File, Line: e.Line}), e.Code, e.Rule, launchWords(e.Reason), advice))
	}
	if len(lines) == 0 {
		return err
	}
	return errors.New(strings.Join(sortedStrings(lines), "\n"))
}

// overridesNothing returns the override lines of the side that replaced
// nothing, by rule, without the rules of the launch: a flag or a path of
// ateam's configuration is not an explicit override line.
func (s *side) overridesNothing() map[ruleKey]filterrules.Problem {
	out := map[ruleKey]filterrules.Problem{}
	for _, p := range s.problems {
		if p.Code == "overrides-nothing" && p.Source.Group != "" {
			out[ruleKey{p.Source.Group, p.Source.Rule}] = p
		}
	}
	return out
}

// countOf writes a number of things: "1 link", "3 links", "2 matches".
// closedUnder notes, for each include the user wrote (not one of a
// built-in profile), the paths under it that a built-in profile excludes.
// The nearest rule decides, so they stay closed, which the include does
// not say: `ls` then fails on one entry with "Operation not permitted".
// One line per include, with the line that opens such a path. An exclude
// of the read filter closes writing too; one of the write filter does not
// close reading.
func (f Filters) closedUnder(read, write []FilterRule, home string) []string {
	builtin := func(r FilterRule) bool { return f.Profiles[r.Source].Builtin }
	var notes []string
	for _, side := range []struct {
		name, flag string
		includes   []FilterRule
		excludes   []FilterRule
	}{{"read filter", "--read", read, read}, {"write filter", "--write", write, slices.Concat(read, write)}} {
		for _, in := range side.includes {
			if !in.Include || in.Expanded || in.Backend || in.Inert || builtin(in) {
				continue
			}
			var closed []string
			for _, ex := range side.excludes {
				if ex.Include || ex.Backend || !builtin(ex) || ex.Path == in.Path || !Within(ex.Path, in.Path) {
					continue
				}
				if text := homeShort(ex.Path, home) + " (" + ex.Source + ")"; !slices.Contains(closed, text) {
					closed = append(closed, text)
				}
			}
			if len(closed) > 0 {
				open := "write `override include PATH` in that " + side.name
				if in.Flag {
					open = "add " + side.flag + " PATH"
				}
				notes = append(notes, fmt.Sprintf("%s (%s) holds %s that a built-in profile excludes, and they stay closed: %s; to open one, %s",
					in.Written, in.Where, countOf(len(closed), "path"), firstOf(closed), open))
			}
		}
	}
	return notes
}

// homeShort writes a path under home as ~/...
func homeShort(path, home string) string {
	if home != "" && Within(path, home) {
		return "~" + path[len(home):]
	}
	return path
}

func countOf(n int, what string) string {
	switch {
	case n == 1:
		return "1 " + what
	case strings.HasSuffix(what, "ch"):
		return fmt.Sprintf("%d %ses", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// firstOf lists the first paths of a list.
func firstOf(paths []string) string {
	const shown = 5
	if len(paths) <= shown {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:shown], ", ") + fmt.Sprintf(", and %d more", len(paths)-shown)
}

func profileGroups(profiles []string) []string {
	groups := make([]string, len(profiles))
	for i, name := range profiles {
		groups[i] = profileGroup + name
	}
	return groups
}

// usesProfile reports whether one of profiles is name or uses it.
func (f Filters) usesProfile(profiles []string, name string, seen map[string]bool) bool {
	for _, p := range profiles {
		if p == name {
			return true
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		if f.usesProfile(f.Profiles[p].Use, name, seen) {
			return true
		}
	}
	return false
}

// Resolve combines the filters of a launch and binds them: root is the
// folder granted to the launch (what "./x" is under), home the user's
// home.
//
// The library sees the two filters apart, so two things are ateam's:
//   - an `override include` of a write filter counts as the same line of
//     the read filter of the same profile (or of the launch): it opens the
//     path for reading too, by the library's rules for an override;
//   - a path the read filter excludes and the write filter includes
//     without an override is an error.
func (f Filters) Resolve(l Launch, root, home string) (*ResolvedFilters, error) {
	out := &ResolvedFilters{}
	agent, selected := "", l.Profiles
	if _, ok := f.Profiles[l.Agent]; ok && l.Agent != "" && (l.AddAgent || f.usesProfile(l.Profiles, l.Agent, map[string]bool{})) {
		agent = l.Agent
		selected = slices.DeleteFunc(slices.Clone(l.Profiles), func(name string) bool { return name == agent })
	}
	l.Profiles = selected
	groups := profileGroups(selected)
	if agent != "" {
		groups = []string{profileGroup + agent}
	}
	sides := map[string]*side{}
	for _, name := range []string{readSide, writeSide} {
		s, err := f.bindSide(name, groups, l, agent, root, home, &out.Warnings, &out.Walk, &out.Stamps)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", strings.ReplaceAll(name, "_", " "), err)
		}
		sides[name] = s
	}
	read, write := sides[readSide], sides[writeSide]
	// Who decides, and what the launch's folder gets, is read from the
	// rules as written: an include an override replaced still counts.
	replacedInclude := func(s *side, path string) bool {
		return slices.ContainsFunc(s.replaced, func(r Replacement) bool { return !r.Exclude && (path == "" || r.Path == path) })
	}
	names := func(s *side, path string) bool {
		return slices.ContainsFunc(s.rules, func(r FilterRule) bool { return r.Include && !r.Expanded && r.Path == path }) || replacedInclude(s, path)
	}
	out.ReadRoot, out.WriteRoot = read.root, write.root
	out.BackendRead, out.BackendWrite = read.backendRules, write.backendRules
	out.Warnings = append(out.Warnings, read.notes...)
	out.RootRead, out.RootWritten = names(read, filepath.Clean(root)), names(write, filepath.Clean(root))

	// Between the two filters. A rule written for a path wins over what a
	// wildcard matched there, as inside one filter: the match is dropped
	// and listed like a rule that was replaced.
	dropped := map[*FilterRule]bool{}
	for i := range read.rules {
		rule := &read.rules[i]
		if rule.Include || !rule.Expanded {
			continue
		}
		for j := range write.rules {
			if w := &write.rules[j]; w.Include && !w.Expanded && w.Path == rule.Path {
				dropped[rule] = true
				out.Replaced = append(out.Replaced, Replacement{By: w.By, Launch: w.Launch, Flag: w.Flag,
					Rule: rule.Written + " on " + rule.Path, Where: "read filter, " + atLine(rule.Source, rule.Line),
					Path: rule.Path, Exclude: true, InRead: true})
			}
		}
	}
	// What a wildcard include of the write filter matched at or under a
	// path the read filter excludes is skipped: a pattern must not reopen
	// a folder that is closed. (A literal write include there is a path
	// opened on purpose, or an error on exactly the excluded path.)
	closedBy := func(path string) *FilterRule {
		var nearest *FilterRule
		for i := range read.rules {
			r := &read.rules[i]
			if dropped[r] || !Within(path, r.Path) {
				continue
			}
			if nearest == nil || len(r.Path) > len(nearest.Path) || len(r.Path) == len(nearest.Path) && !r.Include {
				nearest = r
			}
		}
		if nearest == nil || nearest.Include {
			return nil
		}
		return nearest
	}
	closed := map[string][]string{} // per wildcard rule, the matches skipped
	for j := range write.rules {
		if w := &write.rules[j]; w.Include && w.Expanded && closedBy(w.Path) != nil {
			dropped[w] = true
			closed[w.Written+"\x00"+w.Where] = append(closed[w.Written+"\x00"+w.Where], w.Path)
		}
	}
	keep := func(rules []FilterRule) []FilterRule {
		var out []FilterRule
		for i := range rules {
			if !dropped[&rules[i]] {
				out = append(out, rules[i])
			}
		}
		return out
	}
	read.rules, write.rules = keep(read.rules), keep(write.rules)
	// What each wildcard rule became, after that: the counts are of the
	// paths the backend gets.
	out.Walk.Paths = 0
	for _, s := range []*side{read, write} {
		for _, e := range s.expansions {
			e.Paths = nil
			for _, r := range s.rules {
				if r.Expanded && r.Written == e.Rule && r.Where == e.Where {
					e.Paths = append(e.Paths, r.Path)
				}
			}
			if s == write {
				e.Closed = closed[e.Rule+"\x00"+e.Where]
			}
			out.Walk.Paths += len(e.Paths)
			out.Expansions = append(out.Expansions, e)
			if len(e.Links) > 0 {
				out.Warnings = append(out.Warnings, fmt.Sprintf("%s (%s): %s skipped: a wildcard include does not grant through a symbolic link; write the path it leads to if it is meant: %s",
					e.Rule, e.Where, countOf(len(e.Links), "link"), firstOf(e.Links)))
			}
			if len(e.Closed) > 0 {
				out.Warnings = append(out.Warnings, fmt.Sprintf("%s (%s): %s skipped, at or under a path the read filter excludes: a wildcard does not reopen it: %s",
					e.Rule, e.Where, countOf(len(e.Closed), "match"), firstOf(e.Closed)))
			}
		}
	}
	if err := out.checkWalk(l); err != nil {
		return nil, err
	}
	out.Read, out.Write = read.rules, write.rules
	for _, rule := range read.rules {
		if rule.Include {
			continue
		}
		if at := slices.IndexFunc(write.rules, func(w FilterRule) bool { return w.Include && w.Path == rule.Path }); at >= 0 {
			w := write.rules[at]
			return nil, fmt.Errorf("the read filter excludes a path that the write filter includes: %s (%s) against %s (%s): to open the path, write `override include` in that write filter (its profile is the same or uses the other one); else delete one",
				rule.Written, rule.Where, w.Written, w.Where)
		}
	}
	out.Replaced = slices.Concat(read.replaced, write.replaced, out.Replaced)
	out.Warnings = append(out.Warnings, f.closedUnder(read.rules, write.rules, home)...)

	// An override line that replaced nothing is a warning. One of a write
	// filter counts in both filters: it warns when it replaced nothing in
	// either.
	nothingRead, nothingWrite := read.overridesNothing(), write.overridesNothing()
	problem := func(s *side, p filterrules.Problem) {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s: %s: %s", s.where(p.Source), p.Code, p.Message))
	}
	for _, s := range []*side{read, write} {
		for _, p := range s.problems {
			key := ruleKey{p.Source.Group, p.Source.Rule}
			if p.Code == "overrides-nothing" {
				_, both := read.resolver.injected[key]
				_, inRead := nothingRead[key]
				_, inWrite := nothingWrite[key]
				switch {
				case p.Source.Group == "":
					continue
				case f.Profiles[sourceOf(p.Source.Group, "")].Builtin:
					// A built-in profile's override is for the profiles it
					// meets: under another set it has nothing to replace.
					continue
				case s == read && both && p.Source.Line == 0:
					continue // said with the write filter, where it is written
				case s == write && both && !inRead:
					continue // it replaced a rule of the read filter
				case s == read && !inRead, s == write && !inWrite:
					continue
				}
			}
			problem(s, p)
		}
	}

	for _, rule := range l.Extra {
		if rule.Flag == "" {
			continue
		}
		applied := AppliedFlag{Kind: rule.Kind, Flag: rule.Flag, Path: filepath.Clean(rule.Path)}
		for _, r := range out.Replaced {
			if !r.Flag || r.By != rule.Flag {
				continue
			}
			applied.Replaced = append(applied.Replaced, fmt.Sprintf("%s (%s)", r.Rule, r.Where))
			if r.InRead && rule.Kind != LaunchWrite {
				applied.InRead = true
			} else {
				applied.InWrite = true
			}
		}
		out.Flags = append(out.Flags, applied)
	}
	return out, nil
}

// checkRoot and checkHome stand for the folders of a launch when the
// filters are checked as the configuration loads.
const (
	checkRoot = "/ateam-check/work"
	checkHome = "/ateam-check/home"
)

// Check resolves every named filter and the filters of every profile, so a
// mistake shows when the configuration loads and not at the first launch
// that uses it. Warnings are not reported here.
func (f Filters) Check() error {
	for _, name := range f.Named.Names() {
		if strings.HasPrefix(name, profileGroup) {
			return fmt.Errorf("filter %q: a filter name does not start with %q", name, profileGroup)
		}
		if _, ok := f.Profiles[name]; ok {
			return fmt.Errorf("filter %q has the name of a profile: rename one; `use` in a profile names profiles, a use line inside a filter names filters", name)
		}
		if _, err := f.NamedRules(name, checkRoot, checkHome); err != nil {
			return err
		}
	}
	profiles := make([]string, 0, len(f.Profiles))
	for name := range f.Profiles {
		profiles = append(profiles, name)
	}
	sort.Strings(profiles)
	for _, name := range profiles {
		if _, err := f.Resolve(Launch{Profiles: []string{name}, NoExpand: true}, checkRoot, checkHome); err != nil {
			return fmt.Errorf("profile %q: %w", name, err)
		}
	}
	return nil
}

// NamedRules returns the rules of a named filter, the filters it uses
// included, bound to root and home.
func (f Filters) NamedRules(name, root, home string) ([]FilterRule, error) {
	if _, ok := f.Named[name]; !ok {
		return nil, fmt.Errorf("unknown filter %q (known: %s)", name, strings.Join(f.Named.Names(), ", "))
	}
	var warns []string
	s, err := f.bindSide(readSide, []string{name}, Launch{NoExpand: root == checkRoot}, "", root, home, &warns, &WalkStats{}, nil)
	if err != nil {
		return nil, fmt.Errorf("filter %q: %w", name, err)
	}
	return s.rules, nil
}
