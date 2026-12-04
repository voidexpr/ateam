package sandboxpolicy

import (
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
}

type walkEntry struct {
	name string
	dir  bool // a folder; a link to a folder is not one: links are not followed
}

// NewWalks returns an empty set of listings.
func NewWalks() *Walks { return &Walks{lists: map[string][]walkEntry{}} }

// list returns the entries of dir, sorted by name; none for a folder that
// cannot be read.
func (w *Walks) list(dir string) []walkEntry {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entries, ok := w.lists[dir]; ok {
		return entries
	}
	var entries []walkEntry
	if read, err := os.ReadDir(dir); err == nil {
		for _, e := range read {
			entries = append(entries, walkEntry{name: e.Name(), dir: e.IsDir()})
		}
	}
	w.lists[dir] = entries
	return entries
}

// Expansion is what one wildcard rule became at a launch.
type Expansion struct {
	Rule    string // as written, with its keyword
	Where   string // its filter and line
	Source  string
	InRead  bool
	Include bool
	Paths   []string // what it matched, none when it matches nothing now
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
//   - Links are not followed: a link is an entry, matched by its name.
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
		for _, entry := range walks.list("/" + rel) {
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
					e.Paths = append(e.Paths, "/"+child)
					s.rules = append(s.rules, FilterRule{Include: e.Include, Path: "/" + child, Written: src.Rule, Source: e.Source,
						Line: src.Line, Where: e.Where, Expanded: true})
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
