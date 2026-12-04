package sandboxpolicy

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A terminal multiplexer serves a control socket: a process that reaches
// it types into a terminal outside the sandbox. The known folders are
// closed by the profile sandbox/secrets; here are the places only the
// environment of a launch names, and the variables that locate them.

// multiplexer is one terminal multiplexer as a launch's environment shows
// it.
type multiplexer struct {
	name string
	// places are the variables that hold the path of its socket or of the
	// folder of its sockets.
	places []string
	// with are the variables that go with them: an id, a token.
	with []string
}

var multiplexers = []multiplexer{
	{name: "tmux", places: []string{"TMUX", "TMUX_TMPDIR"}, with: []string{"TMUX_PANE"}},
	{name: "Herdr", places: []string{"HC_TERMINAL_SOCKET", "HERDR_SOCKET_PATH", "HERDR_CLIENT_SOCKET_PATH"}, with: []string{"HC_SCOPE", "HC_TERMINAL_ID"}},
	// OSC7577_TOKEN is Rex's resume token: authority, not a location.
	{name: "Rex", places: []string{"REX_SERVER", "REX_RUNTIME_DIR"}, with: []string{"OSC7577_TOKEN"}},
}

// multiplexerPlace is one path a launch's environment names.
type multiplexerPlace struct {
	// path is what is closed: the socket, or the folder of the sockets.
	path string
	// socket is the socket itself when the variable names one.
	socket string
	// named: the environment names it. Not so for tmux's default folder.
	named bool
}

// MultiplexerEnv lists the variables a launch's environment is read for.
func MultiplexerEnv() []string {
	var names []string
	for _, m := range multiplexers {
		names = append(names, m.places...)
		names = append(names, m.with...)
	}
	return names
}

// tmuxDir is where tmux keeps a user's sockets under base.
func tmuxDir(base string) string {
	return filepath.Join(base, fmt.Sprintf("tmux-%d", os.Getuid()))
}

// placesIn returns the paths the environment names for m. tmux's default
// folder is one of them whatever the environment says: a server may run
// there without this launch being in it.
func (m multiplexer) placesIn(environ func(string) string) []multiplexerPlace {
	var out []multiplexerPlace
	named := true
	add := func(path, socket string) {
		if !filepath.IsAbs(path) {
			return
		}
		path = filepath.Clean(path)
		if !slices.ContainsFunc(out, func(p multiplexerPlace) bool { return p.path == path }) {
			out = append(out, multiplexerPlace{path: path, socket: socket, named: named})
		}
	}
	for _, name := range m.places {
		value := environ(name)
		switch {
		case value == "":
		case name == "TMUX":
			// "SOCKET,PID,SESSION"
			socket, _, _ := strings.Cut(value, ",")
			if dir := filepath.Dir(socket); filepath.Base(dir) == filepath.Base(tmuxDir("/")) {
				add(dir, socket)
			} else {
				add(socket, socket)
			}
		case name == "TMUX_TMPDIR":
			add(tmuxDir(value), "")
		case strings.HasSuffix(name, "_DIR"):
			add(value, "")
		default:
			add(value, value)
		}
	}
	if m.name == "tmux" {
		named = false
		add(tmuxDir("/tmp"), "")
	}
	return out
}

// set returns the variables of m the environment has.
func (m multiplexer) set(environ func(string) string) []string {
	var names []string
	for _, name := range slices.Concat(m.places, m.with) {
		if environ(name) != "" {
			names = append(names, name)
		}
	}
	return names
}

// multiplexerExcludes returns the places of the launch's multiplexers to
// close. A place inside a path that is excluded already (by a filter, or
// as another place of the same multiplexer) follows that exclude:
// reopening the folder reopens it. excluded holds the excludes of the
// filters, with those an override line replaced.
func multiplexerExcludes(environ func(string) string, excluded []Rule) []Rule {
	var rules []Rule
	for _, m := range multiplexers {
		places := m.placesIn(environ)
		for _, place := range places {
			inside := slices.ContainsFunc(places, func(o multiplexerPlace) bool {
				return o.path != place.path && Within(place.path, o.path)
			})
			if inside || covered(excluded, place.path) {
				continue
			}
			rules = append(rules, Rule{Path: place.path, Source: ateamSource, Own: true,
				Reason: m.name + ": a command that reaches its socket types into a terminal outside the sandbox"})
		}
	}
	return rules
}

// covered reports whether path is, or lies below, one of rules.
func covered(rules []Rule, path string) bool {
	real := RealPath(path)
	return slices.ContainsFunc(rules, func(r Rule) bool {
		return Within(path, r.Path) || Within(real, r.Path) || Within(path, RealPath(r.Path))
	})
}

// closeMultiplexers settles, once the excludes of p are final, what the
// command keeps of each multiplexer the environment shows. Closed, the
// default: its variables are removed. Reopened by the profile (a read or
// write of exactly the place ateam excludes, or an override of the filter
// rule that closes its folder): the variables stay and the sockets they
// name can be connected to.
func (p *Policy) closeMultiplexers(environ func(string) string) {
	for _, m := range multiplexers {
		places := m.placesIn(environ)
		// Open: every place the environment names is reachable.
		named, closed := false, false
		for _, place := range places {
			if place.named {
				named = true
				closed = closed || !p.Readable(place.path)
			}
		}
		if !named || closed {
			p.DropEnv = append(p.DropEnv, m.set(environ)...)
			continue
		}
		for _, place := range places {
			if place.socket != "" {
				p.Sockets = append(p.Sockets, Rule{Path: RealPath(place.socket), Source: ateamSource, Own: true, Reason: m.name + " of this session, reopened by the profile"})
			}
		}
	}
}
