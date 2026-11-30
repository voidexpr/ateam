package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/root"
)

// outsideBroker is the command broker of one sandboxed launch: the
// outside commands of its profile, where the broker listens and which
// processes it serves. It is planned with the launch, which has no side
// effect (a dry run plans one too), and started when a command starts.
//
// One per rendered sandbox profile: an attended launch has one; an
// unattended command has one per runner, shared by that runner's runs.
// A nil *outsideBroker is a launch without outside commands.
type outsideBroker struct {
	list     broker.List
	stateDir string // the state folder of the launch, closed to the sandbox
	dir      string // this broker's folder in it
	socket   string
	// shims is the folder put first in the sandboxed command's PATH, with
	// one link to ateam per name in names; "" without any name.
	shims    string
	names    []string
	instance string
	profile  string
	workDir  string
	// owns reports whether a direct child of this process is a sandboxed
	// command of this broker, and names it for the log.
	owns func(pid int) (label string, ok bool)

	start sync.Once
	err   error
	b     *broker.Broker
	log   *os.File

	mu       sync.Mutex
	children map[int]string // attended: the commands this launch started
}

// outsideSeq numbers the brokers one process plans.
var outsideSeq atomic.Int64

// outsideStateDir is where a launch keeps what only ateam uses: the
// project's .ateam/state, else the user directory's sandbox state. Both
// are closed to a sandboxed command.
func outsideStateDir(ateamHome, projectDir string) string {
	if projectDir != "" {
		return filepath.Join(projectDir, "state")
	}
	return sandboxStateDir(ateamHome)
}

// planOutsideBroker returns the broker of a launch with these outside
// commands, nil without any. Nothing is created.
//
// A Unix socket path is short (about 100 bytes): for a project deep in
// the tree the broker's files go to the user directory instead.
func planOutsideBroker(list broker.List, ateamHome, projectDir, workDir, profile string) (*outsideBroker, error) {
	if len(list) == 0 {
		return nil, nil
	}
	o := &outsideBroker{list: list, profile: profile, workDir: workDir, names: shimNames(list)}
	o.instance = fmt.Sprintf("%d.%d", os.Getpid(), outsideSeq.Add(1))
	var err error
	for _, stateDir := range []string{outsideStateDir(ateamHome, projectDir), sandboxStateDir(ateamHome)} {
		o.stateDir = stateDir
		o.dir = filepath.Join(stateDir, o.instance)
		o.socket = filepath.Join(o.dir, "broker.sock")
		if err = broker.CheckSocketPath(o.socket); err == nil {
			if len(o.names) > 0 {
				o.shims = shimDir(o.socket)
			}
			o.owns = o.started
			return o, nil
		}
	}
	return nil, err
}

// sockets returns what the sandbox must let the command connect to.
func (o *outsideBroker) sockets() []string {
	if o == nil {
		return nil
	}
	return []string{o.socket}
}

// shimDir returns the folder put first in the sandboxed command's PATH.
// "" without any shim.
func (o *outsideBroker) shimDir() string {
	if o == nil {
		return ""
	}
	return o.shims
}

// makeShims creates the shim folder: one link to this ateam per name.
func (o *outsideBroker) makeShims() error {
	if o.shims == "" {
		return nil
	}
	ateam, err := ownExecutable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.shims, 0o700); err != nil {
		return err
	}
	for _, name := range o.names {
		if err := os.Symlink(ateam, filepath.Join(o.shims, name)); err != nil {
			return err
		}
	}
	return nil
}

// env returns what the sandboxed command needs in its environment to find
// the broker.
func (o *outsideBroker) env() []string {
	if o == nil {
		return nil
	}
	return []string{broker.SocketEnv + "=" + o.socket}
}

// register records a command this launch started as one of the broker's.
func (o *outsideBroker) register(pid int, label string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.children == nil {
		o.children = map[int]string{}
	}
	o.children[pid] = label
}

func (o *outsideBroker) started(pid int) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	label, ok := o.children[pid]
	return label, ok
}

// pruneOutsideDirs removes the folders of brokers whose ateam process is
// gone.
func pruneOutsideDirs(stateDir string) {
	entries, _ := os.ReadDir(stateDir)
	for _, entry := range entries {
		pidText, _, ok := strings.Cut(entry.Name(), ".")
		pid, err := strconv.Atoi(pidText)
		if !ok || err != nil || !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(stateDir, entry.Name(), "broker.sock")); err != nil {
			continue
		}
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			_ = os.RemoveAll(filepath.Join(stateDir, entry.Name()))
		}
	}
}

// begin starts the broker unless it runs already. Safe to call from
// several runs at once, and on a nil broker.
func (o *outsideBroker) begin() error {
	if o == nil {
		return nil
	}
	o.start.Do(func() {
		if o.err = os.MkdirAll(o.dir, 0o700); o.err != nil {
			return
		}
		if o.err = o.makeShims(); o.err != nil {
			return
		}
		pruneOutsideDirs(o.stateDir)
		if o.log, o.err = os.OpenFile(filepath.Join(o.stateDir, "broker.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); o.err != nil {
			return
		}
		o.b, o.err = broker.Listen(o.socket, broker.Config{
			List: o.list, WorkDir: o.workDir, Env: broker.OutsideEnviron(os.Environ()),
			Run: o.owns, Log: o.log, Instance: o.instance, Profile: o.profile,
		})
	})
	return o.err
}

// end stops the broker and removes its folder. With w, it says how many
// outside commands ran and were refused, when there were any.
func (o *outsideBroker) end(w io.Writer) {
	if o == nil || o.b == nil {
		return
	}
	served, refused := o.b.Counts()
	o.b.Close()
	_ = o.log.Close()
	_ = os.RemoveAll(o.dir)
	if w != nil && served+refused > 0 {
		fmt.Fprintf(w, "ateam: outside commands: %d ran, %d refused (log: %s)\n", served, refused, filepath.Join(o.stateDir, "broker.log"))
	}
}

// outsideBrokers holds the brokers of the unattended runs of one ateam
// command, stopped when the command ends. Runs are prepared from pool
// workers: every access takes the mutex.
type outsideBrokers struct {
	mu   sync.Mutex
	list []*outsideBroker
}

// runOutsideBrokers is the registry of this process. The pointer never
// changes.
var runOutsideBrokers = &outsideBrokers{}

func (r *outsideBrokers) add(o *outsideBroker) {
	if o == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, o)
}

func (r *outsideBrokers) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.list {
		o.end(nil)
	}
	r.list = nil
}

// runOwner returns, for the unattended runs of one runner, the check that
// a direct child of this process is one of them: the runner stores the
// PID of every agent it starts with the run, under the runner's profile.
// Without a call database a run cannot be told from another runner's, and
// nothing is served.
func runOwner(env *root.ResolvedEnv, profile string) func(pid int) (string, bool) {
	var once sync.Once
	var lookup func(pid int, profile string) (int64, bool)
	return func(pid int) (string, bool) {
		once.Do(func() {
			db, err := openStateDB(env)
			if err != nil {
				return
			}
			lookup = func(pid int, profile string) (int64, bool) {
				id, ok, err := db.RunningExecByPID(pid, profile)
				return id, ok && err == nil
			}
		})
		if lookup == nil {
			return "", false
		}
		id, ok := lookup(pid, profile)
		return "exec " + strconv.FormatInt(id, 10), ok
	}
}
