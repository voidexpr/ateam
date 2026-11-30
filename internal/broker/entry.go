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
	"slices"
	"strings"
)

// remapWord separates, in an entry, what is asked from what runs.
const remapWord = "=>"

// Entry is one allowed command: Asked is the command line a sandboxed
// command asks for, word for word; Run is what the broker starts for it,
// the same words unless the entry remaps them.
type Entry struct {
	Text   string // as written in the profile or on the command line
	Asked  []string
	Run    []string
	Source string // the profile the entry comes from
}

// ParseEntry reads "ASKED" or "ASKED => RUN", split into words on spaces.
func ParseEntry(text string) (Entry, error) {
	words := strings.Fields(text)
	e := Entry{Text: text, Asked: words, Run: words}
	if i := slices.Index(words, remapWord); i >= 0 {
		e.Asked, e.Run = words[:i], words[i+1:]
		if slices.Contains(e.Run, remapWord) {
			return Entry{}, fmt.Errorf("outside command %q: %s twice", text, remapWord)
		}
	}
	if len(e.Asked) == 0 || len(e.Run) == 0 {
		return Entry{}, fmt.Errorf("outside command %q: want COMMAND, or ASKED %s COMMAND", text, remapWord)
	}
	// Reserved for later: "*" for further arguments, "{{...}}" for a
	// secret the broker fills in. Refused now so their meaning stays free.
	for _, word := range words {
		if strings.Contains(word, "*") || strings.Contains(word, "{{") {
			return Entry{}, fmt.Errorf("outside command %q: %q is not supported: an entry is matched word for word", text, word)
		}
	}
	return e, nil
}

// List is the allowed commands of one launch.
type List []Entry

// ParseList reads the entries of a profile. source names the profile an
// entry comes from. The same ASKED with two different RUN is an error;
// the same entry twice is one.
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
		if prev, ok := list.Match(e.Asked); ok {
			if !slices.Equal(prev.Run, e.Run) {
				return nil, fmt.Errorf("outside command %q is listed twice with different commands to run: %q and %q",
					strings.Join(e.Asked, " "), prev.Text, e.Text)
			}
			continue
		}
		list = append(list, e)
	}
	return list, nil
}

// Match returns the entry that allows argv: the one whose Asked is argv,
// word for word.
func (l List) Match(argv []string) (Entry, bool) {
	for _, e := range l {
		if slices.Equal(e.Asked, argv) {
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
	}
	return out
}
