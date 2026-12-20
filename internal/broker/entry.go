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
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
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

// ParseEntry reads "ASKED @ WHERE" or "ASKED => RUN @ WHERE". The words
// are split as a shell splits them, without a shell: quotes group words
// ('sender == "Sandbox"' is one argument) and nothing is expanded. WHERE,
// after the last unquoted @, is required: a command runs with no sandbox
// only when its entry says so. It is one word, then flags, which the
// caller reads. A quoted "@", "=>" or "*" is a plain word.
func ParseEntry(text string) (Entry, error) {
	toks, err := splitWords(text)
	if err != nil {
		return Entry{}, fmt.Errorf("outside command %q: %v", text, err)
	}
	at := -1
	for i, t := range toks {
		if t.is(whereWord) {
			at = i
		}
	}
	where := wordsOf(toks[at+1:])
	if at < 0 || len(where) == 0 || strings.HasPrefix(where[0], "--") || len(where) > 1 && !strings.HasPrefix(where[1], "--") ||
		slices.ContainsFunc(where, func(w string) bool { return strings.ContainsFunc(w, unicode.IsSpace) }) {
		return Entry{}, fmt.Errorf("outside command %q: it must end with where it runs: %q for a sandbox or container of its own, or %q for none",
			text, whereWord+" PROFILE [--FLAG VALUE]...", whereWord+" "+Unsandboxed)
	}
	e := Entry{Text: text, Where: strings.Join(where, " ")}
	profiles, flags := e.Place()
	if profiles == Unsandboxed && len(flags) > 0 {
		return Entry{}, fmt.Errorf("outside command %q: %s has no rule to add to: flags follow a profile", text, Unsandboxed)
	}
	asked, run := toks[:at], toks[:at]
	remapped := false
	for i, t := range toks[:at] {
		if !t.is(remapWord) {
			continue
		}
		if remapped {
			return Entry{}, fmt.Errorf("outside command %q: %s twice", text, remapWord)
		}
		remapped = true
		asked, run = toks[:i], toks[i+1:at]
	}
	if n := len(asked); n > 0 && asked[n-1].is(openWord) {
		e.Open = true
		asked = asked[:n-1]
		if !remapped {
			run = asked
		}
	}
	if len(asked) == 0 || len(run) == 0 {
		return Entry{}, fmt.Errorf("outside command %q: want COMMAND %s WHERE, or ASKED %s COMMAND %s WHERE", text, whereWord, remapWord, whereWord)
	}
	// "*" is the last asked word and nothing else; "{{...}}" is reserved
	// for a secret the broker fills in.
	for _, word := range flags {
		if strings.Contains(word, "{{") || word == whereWord {
			return Entry{}, fmt.Errorf("outside command %q: %q is not supported there", text, word)
		}
	}
	for _, t := range slices.Concat(asked, run, []word{{text: profiles}}) {
		if strings.Contains(t.text, "{{") || !t.quoted && (strings.Contains(t.text, openWord) || t.text == whereWord) {
			return Entry{}, fmt.Errorf("outside command %q: %q is not supported there: %s is the last word of what is asked, for any further arguments (quote it for a plain %s)", text, t.text, openWord, openWord)
		}
	}
	e.Asked, e.Run = wordsOf(asked), wordsOf(run)
	return e, nil
}

// word is a word of an entry; quoted when a quote or a backslash took
// part in it, which makes "@", "=>" and "*" plain words.
type word struct {
	text   string
	quoted bool
}

// is reports whether w is the unquoted word s.
func (w word) is(s string) bool { return !w.quoted && w.text == s }

func wordsOf(words []word) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w.text
	}
	return out
}

// splitWords splits text into words as a shell does, expanding nothing:
// '...' keeps every character, "..." every one but \" and \\, which give "
// and \, and \ outside quotes keeps the next character.
func splitWords(text string) ([]word, error) {
	var out []word
	var cur strings.Builder
	inWord, quoted := false, false
	rs := []rune(text)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case r == '\'':
			end := slices.Index(rs[i+1:], '\'')
			if end < 0 {
				return nil, errors.New("a ' is not closed")
			}
			cur.WriteString(string(rs[i+1 : i+1+end]))
			i += 1 + end
			inWord, quoted = true, true
		case r == '"':
			inWord, quoted = true, true
			for i++; i < len(rs) && rs[i] != '"'; i++ {
				if rs[i] == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\') {
					i++
				}
				cur.WriteRune(rs[i])
			}
			if i >= len(rs) {
				return nil, errors.New(`a " is not closed`)
			}
		case r == '\\':
			if i+1 >= len(rs) {
				return nil, errors.New(`a \ ends the entry`)
			}
			i++
			cur.WriteRune(rs[i])
			inWord, quoted = true, true
		case unicode.IsSpace(r):
			if inWord {
				out = append(out, word{cur.String(), quoted})
				cur.Reset()
				inWord, quoted = false, false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		out = append(out, word{cur.String(), quoted})
	}
	return out, nil
}

// quoteWord is w as an entry writes it: in single quotes when a shell
// would not read it back as one plain word.
func quoteWord(w string) string {
	if w != "" && w != whereWord && w != remapWord && !strings.ContainsFunc(w, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(`'"\*`, r)
	}) {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

func joinWords(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = quoteWord(w)
	}
	return strings.Join(quoted, " ")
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
		out[i] = joinWords(e.Asked)
		if e.Open {
			out[i] += " " + openWord
		}
	}
	return out
}
