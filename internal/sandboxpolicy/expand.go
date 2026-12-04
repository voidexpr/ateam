package sandboxpolicy

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/voidexpr/autoversion/filterrules"
)

// ateam expands every wildcard rule itself, once per launch, with the
// matcher of the filter library: the backends keep receiving literal
// paths. A literal path always holds, also for a path created later; a
// wildcard covers what exists at launch.

// The limits of the expansion of one launch, over both filters: above the
// first number a warning, above the second an error. A profile raises or
// lowers the second with wildcard_max_paths and wildcard_max_entries; the
// first follows in the same proportion.
const (
	DefaultMaxPaths   = 500
	DefaultMaxEntries = 100000
	warnPathsPer      = 5  // a warning above a fifth of the path limit
	warnEntriesPer    = 10 // and above a tenth of the entry limit
)

// Walks holds the folder listings read for one launch, so everything that
// builds a policy for it (the launch, each place of an outside command,
// the probe, profile show) walks the disk once.
type Walks struct {
	mu    sync.Mutex
	lists map[string][]walkEntry
	errs  map[string]error
}

type walkEntry struct {
	name string
	dir  bool // a folder; a link to a folder is not one: links are not followed
	link bool // a symbolic link
}

// NewWalks returns an empty set of listings.
func NewWalks() *Walks { return &Walks{lists: map[string][]walkEntry{}} }

// list returns the entries of dir, sorted by name; none for a folder that
// does not exist. A folder that is there and cannot be read is an error:
// a rule could match inside it, and a walk that skipped it would leave
// those paths uncovered without saying so.
func (w *Walks) list(dir string) ([]walkEntry, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entries, ok := w.lists[dir]; ok {
		return entries, w.errs[dir]
	}
	var entries []walkEntry
	read, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		err = nil
	}
	for _, e := range read {
		entries = append(entries, walkEntry{name: e.Name(), dir: e.IsDir(), link: e.Type()&os.ModeSymlink != 0})
	}
	w.lists[dir] = entries
	if err != nil {
		if w.errs == nil {
			w.errs = map[string]error{}
		}
		w.errs[dir] = err
	}
	return entries, err
}

// Expansion is what one wildcard rule became at a launch.
type Expansion struct {
	Rule    string // as written, with its keyword
	Where   string // its filter and line
	Source  string
	InRead  bool
	Include bool
	Paths   []string // what it matched, none when it matches nothing now
	// Links are the symbolic links an include matched: skipped. Closed
	// are its matches at or under a path the read filter excludes: skipped
	// too (a write include).
	Links  []string
	Closed []string
}

// WalkStats says what the expansion of a launch cost.
type WalkStats struct {
	Rules   int // wildcard rules
	Entries int // entries visited
	Paths   int // paths produced
	Elapsed time.Duration
}

// checkWalk applies the limits of the expansion over both filters: an
// error above each limit, a warning above its share.
func (out *ResolvedFilters) checkWalk(l Launch) error {
	maxPaths, maxEntries := l.MaxPaths, l.MaxEntries
	if maxPaths <= 0 {
		maxPaths = DefaultMaxPaths
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	walk := out.Walk
	if walk.Paths > maxPaths {
		return fmt.Errorf("the wildcard rules match %d paths, more than %d: write narrower rules, or raise wildcard_max_paths in the profile", walk.Paths, maxPaths)
	}
	if warn := maxPaths / warnPathsPer; walk.Paths > warn {
		out.Warnings = append(out.Warnings, fmt.Sprintf("the wildcard rules match %d paths, more than %d (the limit is %d, wildcard_max_paths): each one is a rule for the backend", walk.Paths, warn, maxPaths))
	}
	if warn := maxEntries / warnEntriesPer; walk.Entries > warn {
		out.Warnings = append(out.Warnings, fmt.Sprintf("the wildcard rules visit %d entries, more than %d (the limit is %d, wildcard_max_entries): a narrower folder in front of the wildcard makes the launch faster", walk.Entries, warn, maxEntries))
	}
	return nil
}

// depth counts the names of an entry path.
func depth(rel string) int {
	if rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// expand walks the disk for the wildcard rules of a side and adds, for
// each entry one of them decides at its own level, a rule on that path.
//
//   - The walk starts from the literal folder in front of the first
//     wildcard of each rule.
//   - The matcher decides each entry as it does for a backup: the closest
//     match wins, a literal rule over a wildcard on one path. A path is
//     produced only where the deciding rule is a wildcard that matched the
//     entry itself: the matcher's answer for an entry no rule matches
//     ("kept") says nothing here.
//   - A folder that is left out is entered only where an include can
//     match below it.
//   - Links are not followed: a link is an entry, matched by its name. An
//     exclude closes a matched link and where it leads. An include never
//     grants through a link: a matched link is skipped and said, or a
//     command that can write the folder would plant a link to ~/.ssh for
//     the next launch.
//   - A folder the walk cannot read refuses the launch: what is in it
//     would be left uncovered, and the command could open it again.
//   - A matched name with a control character (a newline) is refused: it
//     would break the lines that list it.
func (s *side) expand(rules *filterrules.Rules, wild []*filterrules.Rule, walks *Walks, maxEntries int) error {
	started := time.Now()
	tree := rules.BindWith(filterrules.NoLookups)
	found := map[*filterrules.Rule]*Expansion{}
	for _, w := range wild {
		src := w.Source()
		if s.injected(src) {
			continue
		}
		e := &Expansion{Rule: src.Rule, Where: s.where(src), Source: sourceOf(src.Group, ""), InRead: s.name == readSide, Include: w.Kind == filterrules.Include}
		found[w] = e
	}
	var bases []string
	for _, w := range wild {
		bases = append(bases, w.Base())
	}
	slices.Sort(bases)
	bases = slices.Compact(bases)
	var tops []string
	for _, base := range bases {
		if !slices.ContainsFunc(tops, func(top string) bool { return top == "" || base == top || strings.HasPrefix(base, top+"/") }) {
			tops = append(tops, base)
		}
	}
	var visit func(rel string, dir *filterrules.Dir) error
	visit = func(rel string, dir *filterrules.Dir) error {
		entries, err := walks.list("/" + rel)
		if err != nil {
			rule := wild[0]
			if at := slices.IndexFunc(wild, func(w *filterrules.Rule) bool { return w.CanMatchBelow(rel) }); at >= 0 {
				rule = wild[at]
			}
			src := rule.Source()
			cause := err
			if inner := errors.Unwrap(err); inner != nil {
				cause = inner
			}
			return fmt.Errorf("%s (%s): the folder /%s cannot be read (%v): what the rule matches inside it would not be covered. Make it readable, or write a rule that does not look into it", src.Rule, s.where(src), rel, cause)
		}
		for _, entry := range entries {
			if s.walk.Entries++; s.walk.Entries > maxEntries {
				return fmt.Errorf("the wildcard rules visit more than %d entries (under /%s): write a narrower folder in front of the wildcard, or raise wildcard_max_entries in the profile", maxEntries, rel)
			}
			child := entry.name
			if rel != "" {
				child = rel + "/" + entry.name
			}
			var decision filterrules.Decision
			var below *filterrules.Dir
			if entry.dir {
				below = dir.Child(entry.name, nil)
				decision = below.Decision()
			} else {
				decision = dir.File(entry.name)
			}
			if rule := decision.Rule; rule != nil && !rule.Literal() && decision.Level == depth(child) {
				if e, ok := found[rule]; ok {
					src := rule.Source()
					if strings.ContainsFunc(entry.name, func(c rune) bool { return c < 32 || c == 0x7f }) {
						return fmt.Errorf("%s (%s): it matches %q, a name with a control character: rename the entry, or write a narrower rule", src.Rule, e.Where, "/"+child)
					}
					if entry.link && e.Include {
						e.Links = append(e.Links, "/"+child)
						continue
					}
					e.Paths = append(e.Paths, "/"+child)
					s.rules = append(s.rules, FilterRule{Include: e.Include, Path: "/" + child, Written: src.Rule, Source: e.Source,
						Line: src.Line, Where: e.Where, Expanded: true})
				}
			}
			// An override include of the write filter (a --write) counts in
			// the read filter: on the path of a match it wins, as a rule
			// written for the path does, and that is listed.
			if rule := decision.Rule; rule != nil && rule.Literal() && rule.Kind == filterrules.Include && decision.Level == depth(child) && s.injected(rule.Source()) {
				by := rule.Source()
				launch, isLaunch := s.launch[by.Rule]
				text := s.where(by)
				if by.Group != "" {
					text = by.Rule + " (" + text + ")"
				}
				for _, w := range wild {
					if _, ok := found[w]; ok && w.Kind == filterrules.Exclude && w.Matches(child, entry.dir) {
						src := w.Source()
						s.replaced = append(s.replaced, Replacement{By: text, Launch: by.Group == "", Flag: by.Group == "" && isLaunch && launch.Flag != "",
							Rule: src.Rule + " on /" + child, Where: s.label() + ", " + atLine(sourceOf(src.Group, "the launch"), src.Line),
							Path: "/" + child, Exclude: true, InRead: true})
					}
				}
			}
			if !entry.dir {
				continue
			}
			enter := slices.ContainsFunc(wild, func(w *filterrules.Rule) bool {
				return (decision.Kept || w.Kind == filterrules.Include) && w.CanMatchBelow(child)
			})
			if enter {
				if err := visit(child, below); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, top := range tops {
		if err := visit(top, tree.Node(top)); err != nil {
			return err
		}
	}
	for _, w := range wild {
		if e, ok := found[w]; ok {
			s.expansions = append(s.expansions, *e)
			s.walk.Paths += len(e.Paths)
		}
	}
	s.walk.Rules += len(found)
	s.walk.Elapsed += time.Since(started)
	return nil
}
