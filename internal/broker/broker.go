package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Environment variables of the broker.
const (
	// SocketEnv tells a sandboxed command where the broker listens. It
	// only locates the socket: the broker identifies every caller itself.
	SocketEnv = "ATEAM_BROKER"
	// OutsideEnv is set for a command the broker runs, so a script can
	// tell it is outside.
	OutsideEnv = "ATEAM_OUTSIDE_COMMAND"
	// inSandboxEnv is what ateam sets for every sandboxed command
	// (sandboxpolicy.InSandboxEnv); an outside command must not inherit it.
	inSandboxEnv = "ATEAM_IN_SANDBOX"
)

// RefusedExit is the exit code of a request the broker refuses.
const RefusedExit = 126

// maxSocketPath is the longest socket path every supported system takes
// (104 bytes on macOS, 108 on Linux, with the final NUL).
const maxSocketPath = 103

// defaultRequestWait is how long a caller has to send its request once
// connected. A client sends it at once; a connection that says nothing is
// refused and closed.
const defaultRequestWait = 10 * time.Second

// defaultGrace is how long an interrupted command gets between SIGTERM
// and SIGKILL.
const defaultGrace = 10 * time.Second

// request is what a caller sends, once per connection.
type request struct {
	// Op is "run" or "list".
	Op   string   `json:"op"`
	Argv []string `json:"argv,omitempty"`
	// Cwd is the caller's working folder.
	Cwd string `json:"cwd,omitempty"`
	// Shim marks a request from a shim: a command line that is no entry is
	// answered with NoEntry, for the shim to run the real program in place.
	Shim bool `json:"shim,omitempty"`
}

// frame is what the broker sends back: any number of output frames, then
// one that ends the request (Exit, Refused or Entries).
type frame struct {
	Stdout  []byte   `json:"stdout,omitempty"`
	Stderr  []byte   `json:"stderr,omitempty"`
	Exit    *int     `json:"exit,omitempty"`
	Refused string   `json:"refused,omitempty"`
	Entries []string `json:"entries,omitempty"`
	// Listed marks the answer to "list": Entries may be empty.
	Listed bool `json:"listed,omitempty"`
	// NoEntry answers a shim whose command line is not on the list.
	NoEntry bool `json:"no_entry,omitempty"`
	// Hint, with NoEntry, is why an entry close to it does not allow it.
	Hint string `json:"hint,omitempty"`
}

// Config is what a broker serves.
type Config struct {
	List List
	// WorkDir is the launch's working folder: a command runs there or
	// below, nowhere else.
	WorkDir string
	// Env is the environment of the commands the broker runs: the outer
	// ateam's, never the caller's (OutsideEnviron).
	Env []string
	// Run reports whether root, a direct child of this process, is a
	// sandboxed command of this broker, and names it for the log (an
	// exec id). A caller is served when its ancestors, or its session
	// leader's, lead to such a root.
	Run func(root int) (label string, ok bool)
	// Command returns the process to start for an entry asked from cwd,
	// when the entry does not run as it is: in a sandbox or a container of
	// its own. nil, or a nil result: entry.Run is started directly, in cwd.
	// An error is a place that could not be made ready: nothing runs.
	Command func(entry Entry, cwd string) (*exec.Cmd, error)
	// Log receives one JSON line per request; nil for none.
	Log io.Writer
	// Instance and Profile name the broker in the log.
	Instance string
	Profile  string
	// Grace is how long an interrupted command gets to stop; 0 for the
	// default.
	Grace time.Duration
	// RequestWait is how long a caller has to send its request; 0 for the
	// default.
	RequestWait time.Duration

	// lookup and self replace the kernel and this process in tests.
	lookup processes
	self   int
}

// Broker serves the allowed commands of one launch on a Unix socket.
type Broker struct {
	cfg      Config
	path     string
	listener net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
	conns    sync.WaitGroup

	mu      sync.Mutex // guards the log and the counters
	served  int
	refused int
}

// OutsideEnviron returns the environment of the commands a broker runs,
// from the environment of the process that holds it: the command is
// outside, and what it starts may start sandboxes.
func OutsideEnviron(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		if strings.HasPrefix(entry, inSandboxEnv+"=") || strings.HasPrefix(entry, SocketEnv+"=") || strings.HasPrefix(entry, OutsideEnv+"=") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, OutsideEnv+"=1")
}

// SocketPathError is a socket path the system cannot bind: too long.
type SocketPathError struct{ Path string }

func (e *SocketPathError) Error() string {
	return fmt.Sprintf("the command broker's socket path is %d bytes, more than the %d a Unix socket takes: %s", len(e.Path), maxSocketPath, e.Path)
}

// CheckSocketPath refuses a socket path the system cannot bind.
func CheckSocketPath(path string) error {
	if len(path) > maxSocketPath {
		return &SocketPathError{Path: path}
	}
	return nil
}

// Listen starts a broker on a new socket at path. Its folder must exist
// and be closed to the sandbox but for the socket.
func Listen(path string, cfg Config) (*Broker, error) {
	if err := CheckSocketPath(path); err != nil {
		return nil, err
	}
	if cfg.Run == nil {
		return nil, errors.New("command broker: no way to tell which processes are its launch's")
	}
	if cfg.lookup == nil {
		cfg.lookup, cfg.self = kernelProcess, os.Getpid()
	}
	if cfg.Grace == 0 {
		cfg.Grace = defaultGrace
	}
	if cfg.RequestWait == 0 {
		cfg.RequestWait = defaultRequestWait
	}
	workDir, err := filepath.EvalSymlinks(cfg.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("command broker: working folder: %w", err)
	}
	cfg.WorkDir = workDir
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("command broker: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, fmt.Errorf("command broker: %w", err)
	}
	b := &Broker{cfg: cfg, path: path, listener: listener}
	b.ctx, b.cancel = context.WithCancel(context.Background())
	go b.accept()
	return b, nil
}

// Path returns the socket the broker listens on.
func (b *Broker) Path() string { return b.path }

// Close stops the broker: no new request is taken, the commands still
// running are interrupted, and the socket is removed.
func (b *Broker) Close() {
	b.cancel()
	b.listener.Close()
	b.conns.Wait()
	_ = os.Remove(b.path)
}

// Counts returns how many requests were served and how many refused.
func (b *Broker) Counts() (served, refused int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.served, b.refused
}

func (b *Broker) accept() {
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		b.conns.Add(1)
		go func() {
			defer b.conns.Done()
			defer conn.Close()
			b.serve(conn)
		}()
	}
}

// record is one line of the log.
type record struct {
	Time     string   `json:"time"`
	Instance string   `json:"instance,omitempty"`
	Profile  string   `json:"profile,omitempty"`
	Run      string   `json:"run,omitempty"`
	Caller   int      `json:"caller,omitempty"`
	By       string   `json:"by,omitempty"`
	WorkDir  string   `json:"workdir,omitempty"`
	Cwd      string   `json:"cwd,omitempty"`
	Asked    []string `json:"asked,omitempty"`
	Ran      []string `json:"ran,omitempty"`
	Entry    string   `json:"entry,omitempty"`
	Where    string   `json:"where,omitempty"`
	Decision string   `json:"decision"`
	Exit     *int     `json:"exit,omitempty"`
	Seconds  float64  `json:"seconds,omitempty"`
}

func (b *Broker) log(rec record, refused bool) {
	rec.Time = time.Now().UTC().Format(time.RFC3339)
	rec.Instance, rec.Profile, rec.WorkDir = b.cfg.Instance, b.cfg.Profile, b.cfg.WorkDir
	b.mu.Lock()
	defer b.mu.Unlock()
	if refused {
		b.refused++
	} else {
		b.served++
	}
	if b.cfg.Log == nil {
		return
	}
	// One whole line per write: the log is shared by the brokers of a
	// project.
	if line, err := json.Marshal(rec); err == nil {
		_, _ = b.cfg.Log.Write(append(line, '\n'))
	}
}

// serve answers the one request of a connection.
func (b *Broker) serve(conn net.Conn) {
	out := json.NewEncoder(conn)
	refuse := func(rec record, reason string) {
		rec.Decision = "refused: " + reason
		b.log(rec, true)
		_ = out.Encode(frame{Refused: reason, Entries: b.cfg.List.Asked()})
	}

	var req request
	_ = conn.SetReadDeadline(time.Now().Add(b.cfg.RequestWait))
	unreadable := json.NewDecoder(conn).Decode(&req) != nil
	// Only the request is timed: a command runs as long as it takes, and
	// the caller going away is seen by a read that must not time out.
	_ = conn.SetReadDeadline(time.Time{})
	// A shim asks for every call of its name. One that is no entry is not
	// a request to run outside: it is answered whoever asks (the caller
	// then runs the real program, in its sandbox) and not logged.
	if !unreadable && req.Op == "run" && req.Shim {
		if _, ok := b.cfg.List.Match(req.Argv); !ok {
			_ = out.Encode(frame{NoEntry: true, Hint: b.cfg.List.Exact(req.Argv)})
			return
		}
	}

	var rec record
	caller, err := peer(conn)
	if err != nil {
		refuse(rec, "the caller cannot be identified: "+err.Error())
		return
	}
	rec.Caller = caller
	root, how, err := identify(b.cfg.lookup, b.cfg.self, caller)
	if err != nil {
		refuse(rec, err.Error())
		return
	}
	label, ok := b.cfg.Run(root)
	if !ok {
		refuse(rec, fmt.Sprintf("the caller (pid %d) belongs to another sandboxed command of this ateam, with its own list of outside commands", caller))
		return
	}
	rec.Run, rec.By = label, how

	if unreadable {
		refuse(rec, "unreadable request")
		return
	}
	if req.Op == "list" {
		_ = out.Encode(frame{Listed: true, Entries: b.cfg.List.Asked()})
		return
	}
	rec.Asked, rec.Cwd = req.Argv, req.Cwd
	if req.Op != "run" || len(req.Argv) == 0 {
		refuse(rec, "unknown request")
		return
	}
	cwd, err := b.workingFolder(req.Cwd)
	if err != nil {
		refuse(rec, err.Error())
		return
	}
	entry, ok := b.cfg.List.Match(req.Argv)
	if !ok {
		reason := "not an allowed outside command: " + strings.Join(req.Argv, " ")
		if hint := b.cfg.List.Exact(req.Argv); hint != "" {
			reason += ": " + hint
		}
		refuse(rec, reason)
		return
	}
	rec.Entry, rec.Ran, rec.Where = entry.Text, entry.Run, entry.Where
	if reason := refuses(entry.Run); reason != "" {
		refuse(rec, reason)
		return
	}

	started := time.Now()
	code := b.run(conn, out, entry, cwd)
	rec.Decision, rec.Exit, rec.Seconds = "allowed", &code, time.Since(started).Seconds()
	b.log(rec, false)
	_ = out.Encode(frame{Exit: &code})
}

// workingFolder returns where a request runs: the launch's working folder
// or a folder below it, compared by where it really is.
func (b *Broker) workingFolder(cwd string) (string, error) {
	if cwd == "" {
		return b.cfg.WorkDir, nil
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil || !filepath.IsAbs(real) {
		return "", fmt.Errorf("the working folder %s cannot be resolved", cwd)
	}
	if real != b.cfg.WorkDir && !strings.HasPrefix(real, b.cfg.WorkDir+string(filepath.Separator)) {
		return "", fmt.Errorf("the working folder %s is outside the launch's (%s)", cwd, b.cfg.WorkDir)
	}
	return real, nil
}

// frameWriter sends what a command writes as output frames.
type frameWriter struct {
	mu     *sync.Mutex
	out    *json.Encoder
	stderr bool
}

func (w frameWriter) Write(p []byte) (int, error) {
	f := frame{Stdout: p}
	if w.stderr {
		f = frame{Stderr: p}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.out.Encode(f); err != nil {
		return 0, err
	}
	return len(p), nil
}

// run starts what the entry says, outside the sandbox, sends its output
// to the caller and returns its exit code. The command gets no input. It
// is stopped when the caller goes away or the broker closes: SIGTERM to
// its process group, SIGKILL after the grace.
func (b *Broker) run(conn net.Conn, out *json.Encoder, entry Entry, cwd string) int {
	var mu sync.Mutex
	stderr := frameWriter{mu: &mu, out: out, stderr: true}
	var cmd *exec.Cmd
	if b.cfg.Command != nil {
		var err error
		if cmd, err = b.cfg.Command(entry, cwd); err != nil {
			fmt.Fprintf(stderr, "ateam: cannot start %s: %v\n", entry.Run[0], err)
			return 127
		}
	}
	if cmd == nil {
		cmd = exec.Command(entry.Run[0], entry.Run[1:]...)
		cmd.Dir = cwd
	}
	// Never the caller's environment, whatever starts the command.
	cmd.Env = b.cfg.Env
	cmd.Stdout, cmd.Stderr = frameWriter{mu: &mu, out: out}, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "ateam: cannot start %s: %v\n", entry.Run[0], err)
		return 127
	}

	// The caller sends nothing more: a read that returns means it is gone.
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, conn)
		close(gone)
	}()
	done := make(chan struct{})
	go func() {
		select {
		case <-gone:
		case <-b.ctx.Done():
		case <-done:
			return
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(b.cfg.Grace):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}()
	err := cmd.Wait()
	close(done)
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code := exit.ExitCode(); code >= 0 {
			return code
		}
		return 128 + int(exit.Sys().(syscall.WaitStatus).Signal())
	}
	return 1
}
