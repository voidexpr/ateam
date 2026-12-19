// Package broker runs commands outside a sandbox for the sandboxed
// commands of one ateam launch: the commands a profile lists in
// outside_commands, and no other.
//
// The broker is in the outer ateam process and listens on a Unix socket
// that the launch's sandbox may connect to. A request names a command
// line; the broker checks who is calling (identity.go), that the command
// line is on the list and that its working folder is the launch's, runs
// what the entry says, and sends back the output and the exit code.
//
// It is a hole in the sandbox by design, a last resort for a command that
// cannot run in a sandbox of its own: plans/feature_command_broker.md.
package broker

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// The words of an entry that are not part of a command line.
const (
	// remapWord separates what is asked from what runs.
	remapWord = "=>"
	// whereWord comes before where the command runs.
	whereWord = "@"
	// openWord, last in what is asked, stands for any further arguments.
	openWord = "*"
	// Unsandboxed, after whereWord, is a command run with no sandbox.
	Unsandboxed = "unsandboxed"
)

// Entry is one allowed command: Asked is the command line a sandboxed
// command asks for, word for word; Run is what the broker starts for it,
// the same words unless the entry remaps them.
type Entry struct {
	Text  string // as written in the profile or on the command line
	Asked []string
	Run   []string
	// Open: Asked is the start of the command line; any arguments may
	// follow, and are added to Run.
	Open bool
	// Where the command runs: Unsandboxed, or the profiles of its own
	// sandbox or container ("tools/gh", "sandbox/ateam-fence/open,dev/go"),
	// with the flags that add to them ("current --domain api.github.com").
	Where  string
	Source string // the profile the entry comes from
}

// Place splits Where into the profiles and the flags after them.
func (e Entry) Place() (profiles string, flags []string) {
	words := strings.Fields(e.Where)
	return words[0], words[1:]
}

// ParseEntry reads "ASKED @ WHERE" or "ASKED => RUN @ WHERE", split into
// words on spaces. WHERE is required: a command runs with no sandbox only
// when its entry says so. It is one word, then flags, which the caller
// reads.
func ParseEntry(text string) (Entry, error) {
	words := strings.Fields(text)
	at := slices.Index(words, whereWord)
	if at < 0 || at == len(words)-1 || strings.HasPrefix(words[at+1], "--") || len(words) > at+2 && !strings.HasPrefix(words[at+2], "--") {
		return Entry{}, fmt.Errorf("outside command %q: it must end with where it runs: %q for a sandbox or container of its own, or %q for none",
			text, whereWord+" PROFILE [--FLAG VALUE]...", whereWord+" "+Unsandboxed)
	}
	e := Entry{Text: text, Where: strings.Join(words[at+1:], " ")}
	profiles, flags := e.Place()
	if profiles == Unsandboxed && len(flags) > 0 {
		return Entry{}, fmt.Errorf("outside command %q: %s has no rule to add to: flags follow a profile", text, Unsandboxed)
	}
	words = words[:at]
	e.Asked, e.Run = words, words
	remapped := false
	if i := slices.Index(words, remapWord); i >= 0 {
		remapped = true
		e.Asked, e.Run = words[:i], words[i+1:]
		if slices.Contains(e.Run, remapWord) {
			return Entry{}, fmt.Errorf("outside command %q: %s twice", text, remapWord)
		}
	}
	if n := len(e.Asked); n > 0 && e.Asked[n-1] == openWord {
		e.Open = true
		e.Asked = e.Asked[:n-1]
		if !remapped {
			e.Run = e.Asked
		}
	}
	if len(e.Asked) == 0 || len(e.Run) == 0 {
		return Entry{}, fmt.Errorf("outside command %q: want COMMAND %s WHERE, or ASKED %s COMMAND %s WHERE", text, whereWord, remapWord, whereWord)
	}
	// "*" is the last asked word and nothing else; "{{...}}" is reserved
	// for a secret the broker fills in.
	for _, word := range flags {
		if strings.Contains(word, "{{") || word == whereWord {
			return Entry{}, fmt.Errorf("outside command %q: %q is not supported there", text, word)
		}
	}
	for _, word := range slices.Concat(e.Asked, e.Run, []string{profiles}) {
		if strings.Contains(word, openWord) || strings.Contains(word, "{{") || word == whereWord {
			return Entry{}, fmt.Errorf("outside command %q: %q is not supported there: %s is the last word of what is asked, for any further arguments", text, word, openWord)
		}
	}
	return e, nil
}

// List is the allowed commands of one launch.
type List []Entry

// allows reports whether e allows argv.
func (e Entry) allows(argv []string) bool {
	if e.Open {
		return len(argv) >= len(e.Asked) && slices.Equal(e.Asked, argv[:len(e.Asked)])
	}
	return slices.Equal(e.Asked, argv)
}

// same reports whether two entries are one: the same request, answered
// the same way.
func (e Entry) same(o Entry) bool {
	return e.Open == o.Open && slices.Equal(e.Asked, o.Asked) && e.answersLike(o, e.Asked)
}

// answersLike reports whether e and o start the same thing, in the same
// place, for argv, which both allow.
func (e Entry) answersLike(o Entry, argv []string) bool {
	return e.Where == o.Where && slices.Equal(e.runFor(argv), o.runFor(argv))
}

// runFor returns what e starts for argv: the arguments after an open
// entry's words follow its Run.
func (e Entry) runFor(argv []string) []string {
	return slices.Concat(e.Run, argv[len(e.Asked):])
}

// Guarded reports whether the broker checks the arguments of what e runs
// itself (refuses): an entry that runs ps.
func (e Entry) Guarded() bool {
	return filepath.Base(e.Run[0]) == "ps"
}

// refuses returns why the broker will not run run, the command line of a
// matched entry, "" when it will. ps run outside a sandbox prints the
// environment of the user's other processes with -E or -e, tokens
// included: those are refused whatever the entry allows.
func refuses(run []string) string {
	if filepath.Base(run[0]) == "ps" && psShowsEnvironment(run[1:]) {
		return "ps with an option that prints the environment of processes (-E, -e, e) is not run outside the sandbox"
	}
	return ""
}

// psShowsEnvironment reports whether the arguments of ps hold the option
// E or e. Options come in groups ("-axE"), the first argument is one
// without its dash ("aux"), and G, g, O, o, p, t, U and u take a value:
// the rest of the group or the next argument, which is not looked at.
// It errs on the side of refusing: the first argument without a dash is
// read as options only, and what follows u in a group is read as options
// too, since ps takes "aux" for the options a, u and x.
func psShowsEnvironment(args []string) bool {
	for i := 0; i < len(args); i++ {
		group, dashed := args[i], strings.HasPrefix(args[i], "-")
		switch {
		case group == "--":
			return false
		case dashed:
			group = group[1:]
		case i > 0:
			continue
		}
		for j, option := range group {
			if option == 'e' || option == 'E' {
				return true
			}
			if !dashed || !strings.ContainsRune("GgOoptUu", option) {
				continue
			}
			if j == len(group)-1 {
				i++
			}
			if option != 'u' && option != 'U' {
				break
			}
		}
	}
	return false
}

// ParseList reads the entries of a profile. source names the profile an
// entry comes from. Two entries that allow the same command line and
// answer it differently are an error; the same entry twice is one.
func ParseList(texts []string, source func(text string) string) (List, error) {
	var list List
	for _, text := range texts {
		e, err := ParseEntry(text)
		if err != nil {
			return nil, err
		}
		if source != nil {
			e.Source = source(text)
		}
		known := false
		for _, prev := range list {
			// The command line both allow, when there is one: the longer
			// of the two.
			both := e.Asked
			if len(prev.Asked) > len(both) {
				both = prev.Asked
			}
			switch {
			case prev.same(e):
				known = true
			case prev.allows(both) && e.allows(both) && !prev.answersLike(e, both):
				return nil, fmt.Errorf("outside commands %q and %q both allow %q and answer it differently",
					prev.Text, e.Text, strings.Join(both, " "))
			}
		}
		if !known {
			list = append(list, e)
		}
	}
	return list, nil
}

// Exact returns the hint for argv that no entry allows when an exact
// entry has its first words: it would allow argv if it ended with the open
// word. "" otherwise.
func (l List) Exact(argv []string) string {
	for _, e := range l {
		if !e.Open && len(argv) > len(e.Asked) && slices.Equal(e.Asked, argv[:len(e.Asked)]) {
			return fmt.Sprintf("the entry %q allows these words alone; end them with %s for further arguments", e.Text, openWord)
		}
	}
	return ""
}

// Match returns the entry that allows argv, with what it runs for argv:
// the arguments after an open entry's words follow its Run.
func (l List) Match(argv []string) (Entry, bool) {
	for _, e := range l {
		if e.allows(argv) {
			e.Run = e.runFor(argv)
			return e, true
		}
	}
	return Entry{}, false
}

// Names lists the first words of what a sandboxed command may ask for,
// once each, in order: the commands a launch puts in front of PATH.
func (l List) Names() []string {
	var names []string
	for _, e := range l {
		if !slices.Contains(names, e.Asked[0]) {
			names = append(names, e.Asked[0])
		}
	}
	return names
}

// Asked lists what a sandboxed command may ask for, one command line per
// entry. The Run side is not for the sandboxed command to see.
func (l List) Asked() []string {
	out := make([]string, len(l))
	for i, e := range l {
		out[i] = strings.Join(e.Asked, " ")
		if e.Open {
			out[i] += " " + openWord
		}
	}
	return out
}
