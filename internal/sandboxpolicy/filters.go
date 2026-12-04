package sandboxpolicy

import (
	"bufio"
	"errors"
	"fmt"
	"path/filepath"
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
}

// Filters is every filter of a configuration.
type Filters struct {
	Named    FilterSet
	Profiles map[string]ProfileFilters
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
	Extra    []LaunchRule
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
	selected []string
	// uses records, per filter as the library names it ("" for the
	// launch), the filters it uses: who reaches whom.
	uses map[string][]string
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
		r.uses[name] = slices.Clone(file.Uses)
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
	file, err := r.parse(text, r.side+" of profile "+profile)
	if err != nil {
		return nil, err
	}
	if r.side == readSide {
		// An override include of the profile's write filter counts as the
		// same line of its read filter: the library then applies to it
		// what it applies to any override (reach, contradiction,
		// overrides-nothing). A text that does not parse is reported by
		// the write side.
		quiet := &filterResolver{src: r.src, side: writeSide}
		if write, err := quiet.parse(p.Write, ""); err == nil {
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
	r.uses[name] = slices.Clone(file.Uses)
	return file, nil
}

// reach returns the filters whose rules an override of group may replace:
// its own and the ones it uses.
func (r *filterResolver) reach(group string) map[string]bool {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(g string) {
		if seen[g] {
			return
		}
		seen[g] = true
		for _, used := range r.uses[g] {
			walk(used)
		}
	}
	walk(group)
	return seen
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
			return fail(rule.Line(), "%q has a wildcard: a sandbox rule names one path for now", rule.Written())
		case rule.Type != filterrules.TypeAny:
			return fail(rule.Line(), "%q: no f: or d: on a literal path: the rule would give nothing when the entry is absent at launch, and a literal path always holds", rule.Written())
		default:
			kept = append(kept, rule)
		}
	}
	file.Rules = kept
	return file, nil
}

// boundPath returns the absolute path a literal rule names. The library
// gives it for a rule it has bound (RuleSource.Path); this is for a rule
// an override replaced, which is not among the bound ones.
func boundPath(rule *filterrules.Rule, root, home string) string {
	switch rule.Anchor {
	case filterrules.AnchorRoot:
		return filepath.Clean(root + rule.Text[1:])
	case filterrules.AnchorHome:
		return filepath.Clean(home + rule.Text[1:])
	}
	return filepath.Clean(rule.Text)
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
func (f Filters) bindSide(name string, groups []string, l Launch, agent string, root, home string, warns *[]string) (*side, error) {
	resolver := &filterResolver{src: f, side: name, warns: warns, agent: agent, selected: l.Profiles,
		uses: map[string][]string{}, injected: map[ruleKey]int{}}
	s := &side{name: name, resolver: resolver, launch: map[string]LaunchRule{}}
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
		before := len(file.Rules)
		if err := file.AddOverride(kind, filepath.Clean(rule.Path)); err != nil {
			return nil, fmt.Errorf("%s: the path cannot be written as a filter rule: %w", rule.by(), err)
		}
		// The syntax may read a path as several ({a,b}) or as a pattern (*).
		added := file.Rules[before:]
		if len(added) != 1 || !added[0].Literal() {
			return nil, fmt.Errorf("%s: %q cannot be written as a filter rule: the filter syntax reads { } and * as several paths, not as characters of one", rule.by(), rule.Path)
		}
		written := added[0].Written()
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
	for _, group := range groups {
		if err := file.UseWith(group, resolver); err != nil {
			return nil, fmt.Errorf("unknown %s: %w", group, err)
		}
	}
	resolver.uses[""] = groups
	var err error
	if s.set, err = filterrules.Combine(file, resolver); err != nil {
		return nil, s.describe(err)
	}
	rules, problems, err := s.set.Bind(filterrules.BindOptions{Root: root, Home: home, Absolute: true})
	if err != nil {
		return nil, s.describe(err)
	}
	s.problems = problems
	for _, rule := range rules.List() {
		src := rule.Source()
		// A write that counts in the read filter is a rule of the write
		// filter: it is not listed as a read.
		if _, injected := resolver.injected[ruleKey{src.Group, src.Rule}]; injected && src.Line == 0 && name == readSide {
			continue
		}
		s.rules = append(s.rules, FilterRule{Include: rule.Kind == filterrules.Include, Path: filepath.Clean(src.Path), Written: src.Rule,
			Source: sourceOf(src.Group, s.launch[src.Rule].Source), Line: src.Line, Where: s.where(src)})
	}
	s.findReplaced(root, home)
	return s, nil
}

// findReplaced lists what each override replaced, after a bind without
// error: the library has decided, this says it. An override replaces the
// opposite rules on its path written in a filter its own reaches; of
// several overrides that reach a rule, the first is named, the one
// written highest.
func (s *side) findReplaced(root, home string) {
	all := s.set.List()
	paths := make([]string, len(all))
	for i, rule := range all {
		paths[i] = boundPath(rule, root, home)
	}
	for i, rule := range all {
		src := rule.Source()
		// A write that counts in the read filter is listed with the write
		// filter when it is replaced.
		if _, injected := s.resolver.injected[ruleKey{src.Group, src.Rule}]; injected && src.Line == 0 && s.name == readSide {
			continue
		}
		for j, o := range all {
			if i == j || !o.Override || o.Kind == rule.Kind || paths[i] != paths[j] || rule.Override && rule.Group == o.Group || !s.resolver.reach(o.Group)[rule.Group] {
				continue
			}
			by := o.Source()
			_, flag := s.launch[by.Rule]
			text := s.where(by)
			if by.Group != "" {
				text = by.Rule + " (" + text + ")"
			}
			s.replaced = append(s.replaced, Replacement{
				By: text, Launch: by.Group == "", Flag: by.Group == "" && flag && s.launch[by.Rule].Flag != "",
				Rule: src.Rule, Where: s.label() + ", " + atLine(sourceOf(src.Group, "the launch"), src.Line),
				Path: paths[i], Exclude: rule.Kind == filterrules.Exclude, InRead: s.name == readSide,
			})
			break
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
		lines = append(lines, fmt.Sprintf("%s: %s: %q: %s", s.where(filterrules.RuleSource{Rule: e.Rule, Group: e.File, Line: e.Line}), e.Code, e.Rule, launchWords(e.Reason)))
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
		s, err := f.bindSide(name, groups, l, agent, root, home, &out.Warnings)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", strings.ReplaceAll(name, "_", " "), err)
		}
		sides[name] = s
	}
	read, write := sides[readSide], sides[writeSide]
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
	out.Replaced = slices.Concat(read.replaced, write.replaced)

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
		if _, err := f.Resolve(Launch{Profiles: []string{name}}, checkRoot, checkHome); err != nil {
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
	s, err := f.bindSide(readSide, []string{name}, Launch{}, "", root, home, &warns)
	if err != nil {
		return nil, fmt.Errorf("filter %q: %w", name, err)
	}
	return s.rules, nil
}
