package sandboxpolicy

import (
	"path/filepath"
	"slices"
	"testing"
)

func environOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// The multiplexers a launch's environment names are closed: their places
// excluded, their variables removed. tmux's default folder is closed
// whatever the environment says.
func TestMultiplexersClosedByDefault(t *testing.T) {
	in := testInput(t)
	herdr := filepath.Join(in.Home, "sockets", "herdr.sock")
	custom := filepath.Join(in.Home, "sockets", "my-tmux")
	in.Environ = environOf(map[string]string{
		"TMUX": custom + ",4242,0", "TMUX_PANE": "%1",
		"HC_TERMINAL_SOCKET": herdr, "HC_SCOPE": "default",
		"REX_RUNTIME_DIR": filepath.Join(in.Home, "rexrun"), "OSC7577_TOKEN": "t",
	})
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{herdr, custom, filepath.Join(in.Home, "rexrun"), tmuxDir("/tmp")} {
		if !containsPath(p.Exclude, path) {
			t.Errorf("%s is not excluded: %v", path, pathsOf(p.Exclude))
		}
	}
	want := []string{"TMUX", "TMUX_PANE", "HC_TERMINAL_SOCKET", "HC_SCOPE", "REX_RUNTIME_DIR", "OSC7577_TOKEN"}
	if !slices.Equal(p.DropEnv, want) {
		t.Errorf("DropEnv = %v, want %v", p.DropEnv, want)
	}
	if len(p.Sockets) != 0 {
		t.Errorf("a closed multiplexer has a socket rule: %v", p.Sockets)
	}

	// Without an environment nothing is added: a policy built to be shown
	// or compared.
	in.Environ = nil
	if p, err = in.build(); err != nil || containsPath(p.Exclude, tmuxDir("/tmp")) || len(p.DropEnv) != 0 {
		t.Errorf("no environment: excludes %v, DropEnv %v, %v", pathsOf(p.Exclude), p.DropEnv, err)
	}
}

// tmux in its default folder: the folder is closed, not the socket alone.
func TestTmuxDefaultFolder(t *testing.T) {
	in := testInput(t)
	dir := tmuxDir(filepath.Join(in.Home, "tmp"))
	in.Environ = environOf(map[string]string{"TMUX": filepath.Join(dir, "default") + ",1,0", "TMUX_TMPDIR": filepath.Join(in.Home, "tmp")})
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(p.Exclude, dir) || containsPath(p.Exclude, filepath.Join(dir, "default")) {
		t.Errorf("excludes = %v", pathsOf(p.Exclude))
	}
}

// A profile reopens a multiplexer by naming its place in read: the
// variables stay and the socket can be connected to. The others stay
// closed.
func TestMultiplexerReopened(t *testing.T) {
	in := testInput(t)
	herdr := filepath.Join(in.Home, "sockets", "herdr.sock")
	custom := filepath.Join(in.Home, "sockets", "my-tmux")
	in.Environ = environOf(map[string]string{"TMUX": custom + ",4242,0", "TMUX_PANE": "%1", "HC_TERMINAL_SOCKET": herdr, "HC_TERMINAL_ID": "7"})
	in.Read = []string{herdr}
	p, err := in.build()
	if err != nil {
		t.Fatal(err)
	}
	if containsPath(p.Exclude, herdr) || !containsPath(p.Exclude, custom) {
		t.Errorf("excludes = %v", pathsOf(p.Exclude))
	}
	if want := []string{"TMUX", "TMUX_PANE"}; !slices.Equal(p.DropEnv, want) {
		t.Errorf("DropEnv = %v, want %v", p.DropEnv, want)
	}
	if len(p.Sockets) != 1 || p.Sockets[0].Path != herdr {
		t.Errorf("Sockets = %v", p.Sockets)
	}

	// A wider grant is not a reopening.
	in.Read = []string{filepath.Join(in.Home, "sockets")}
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, herdr) || !slices.Contains(p.DropEnv, "HC_TERMINAL_SOCKET") {
		t.Errorf("a wider read reopened Herdr: excludes %v, DropEnv %v, %v", pathsOf(p.Exclude), p.DropEnv, err)
	}

	// A folder the environment names, reopened: its variables stay.
	rex := filepath.Join(in.Home, "rexrun")
	in.Environ = environOf(map[string]string{"REX_RUNTIME_DIR": rex, "OSC7577_TOKEN": "t"})
	in.Read = []string{rex}
	if p, err = in.build(); err != nil || containsPath(p.Exclude, rex) || len(p.DropEnv) != 0 {
		t.Errorf("a reopened folder: excludes %v, DropEnv %v, %v", pathsOf(p.Exclude), p.DropEnv, err)
	}

	// A socket the environment names inside a folder it names too follows
	// that folder.
	server := filepath.Join(rex, "server.sock")
	in.Environ = environOf(map[string]string{"REX_SERVER": server, "REX_RUNTIME_DIR": rex})
	if p, err = in.build(); err != nil || containsPath(p.Exclude, rex) || containsPath(p.Exclude, server) || len(p.DropEnv) != 0 || len(p.Sockets) != 1 {
		t.Errorf("a reopened folder with its socket named: excludes %v, DropEnv %v, sockets %v, %v", pathsOf(p.Exclude), p.DropEnv, p.Sockets, err)
	}
	in.Read = nil
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, rex) || containsPath(p.Exclude, server) || len(p.DropEnv) != 2 {
		t.Errorf("a folder with its socket named: excludes %v, DropEnv %v, %v", pathsOf(p.Exclude), p.DropEnv, err)
	}

	// A socket in a folder a filter closes follows that folder.
	folder := filepath.Join(in.Home, "state", "herdr-core")
	inside := filepath.Join(folder, "default", "default.sock")
	in.Environ = environOf(map[string]string{"HC_TERMINAL_SOCKET": inside})
	in.Read, in.Exclude = nil, []string{folder}
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, folder) || containsPath(p.Exclude, inside) || !slices.Equal(p.DropEnv, []string{"HC_TERMINAL_SOCKET"}) {
		t.Errorf("closed by its folder: excludes %v, DropEnv %v, %v", pathsOf(p.Exclude), p.DropEnv, err)
	}
	// An override of the filter's rule reopens the folder, and the socket
	// in it with it: ateam adds no exclude of its own for the socket.
	// A read grant of a longer path inside the excluded folder: the place
	// below it is readable, so the multiplexer is open. Readable says so,
	// where "an exclude covers it" would not.
	in.Read = []string{filepath.Join(folder, "default")}
	if p, err = in.build(); err != nil || !containsPath(p.Exclude, folder) || !p.Readable(inside) || p.Readable(filepath.Join(folder, "other.sock")) || len(p.DropEnv) != 0 || len(p.Sockets) != 1 {
		t.Errorf("a read inside the closed folder: excludes %v, readable %v, DropEnv %v, sockets %v, %v", pathsOf(p.Exclude), p.Readable(inside), p.DropEnv, p.Sockets, err)
	}
	in.Read = nil
	in.Extra = []LaunchRule{flag(LaunchRead, folder)}
	if p, err = in.build(); err != nil || containsPath(p.Exclude, folder) || containsPath(p.Exclude, inside) || len(p.DropEnv) != 0 || len(p.Sockets) != 1 {
		t.Errorf("folder reopened: excludes %v, DropEnv %v, sockets %v, %v", pathsOf(p.Exclude), p.DropEnv, p.Sockets, err)
	}
}
