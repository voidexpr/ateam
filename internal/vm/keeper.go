package vm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/vmproxy/daemon"
	"github.com/ateam/internal/vmproxy/proxy"
)

// A VM outlives the launch that started it: a start takes seconds, and
// the VM may hold what a session left running. What stops it is its
// keeper, a small process of its own, once nothing has used it for a
// while: no launch holds a lease on it, and nothing went through its
// proxy.

// KeeperCommand is the hidden ateam command that keeps a VM.
const KeeperCommand = "_vm-keeper"

func (m *Machines) leaseDir(name string) string { return filepath.Join(m.Dir(name), "leases") }

// Lease records that the process pid uses the VM, until it ends: a lease
// is a file named by the pid, and the lease of a process that is gone
// counts for nothing.
func (m *Machines) Lease(name string, pid int) error {
	if err := os.MkdirAll(m.leaseDir(name), 0o700); err != nil {
		return err
	}
	return WritePrivate(filepath.Join(m.leaseDir(name), strconv.Itoa(pid)), nil)
}

// release ends the lease of the process pid before the process does.
func (m *Machines) release(name string, pid int) {
	_ = os.Remove(filepath.Join(m.leaseDir(name), strconv.Itoa(pid)))
}

// leases counts the leases of processes that still run, and removes the
// others.
func (m *Machines) leases(name string) int {
	entries, _ := os.ReadDir(m.leaseDir(name))
	live := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err == nil && m.alive(pid) {
			live++
			continue
		}
		_ = os.Remove(filepath.Join(m.leaseDir(name), e.Name()))
	}
	return live
}

// OtherUsers counts the launches that use the VM besides the process
// pid: the leases of other processes that still run.
func (m *Machines) OtherUsers(name string, pid int) int {
	entries, _ := os.ReadDir(m.leaseDir(name))
	others := 0
	for _, e := range entries {
		if holder, err := strconv.Atoi(e.Name()); err == nil && holder != pid && m.alive(holder) {
			others++
		}
	}
	return others
}

func (m *Machines) alive(pid int) bool {
	if m.processAlive != nil {
		return m.processAlive(pid)
	}
	return daemon.Alive(pid)
}

// Keep starts the keeper of a running VM, detached, in place of the one
// it had: it stops the VM once it was unused for idle. A VM kept for ever
// (ever false) has none.
func (m *Machines) Keep(name string, idle time.Duration, ever bool) error {
	m.stopKeeper(name)
	if !ever {
		_ = os.Remove(m.idleFile(name))
		return nil
	}
	log, err := proxy.OpenLog(filepath.Join(LogDir(m.Dir(name)), "keeper.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	start := m.startKeeper
	if start == nil {
		start = func(name string, idle time.Duration, log *os.File) (int, error) {
			return daemon.Detach(daemon.Cmd{Path: m.Self, Args: []string{KeeperCommand, name, idle.String()}, Out: log})
		}
	}
	pid, err := start(name, idle, log)
	if err != nil {
		return fmt.Errorf("the keeper of the VM %s: %w", name, err)
	}
	// Kept for a start that is not a launch's (ateam vm up by hand, or
	// asked from inside a session): the VM is kept the same way.
	if err := WritePrivate(m.idleFile(name), []byte(idle.String()+"\n")); err != nil {
		return err
	}
	return WritePrivate(filepath.Join(m.Dir(name), "keeper.pid"), []byte(strconv.Itoa(pid)+"\n"))
}

func (m *Machines) idleFile(name string) string { return filepath.Join(m.Dir(name), "idle_stop") }

// keepAgain starts the keeper of a VM that had one at its last start.
func (m *Machines) keepAgain(name string) error {
	data, err := os.ReadFile(m.idleFile(name))
	if err != nil {
		return nil
	}
	idle, err := time.ParseDuration(strings.TrimSpace(string(data)))
	if err != nil {
		return nil
	}
	return m.Keep(name, idle, true)
}

func (m *Machines) stopKeeper(name string) {
	path := filepath.Join(m.Dir(name), "keeper.pid")
	if pid, err := ReadPID(path); err == nil && pid != os.Getpid() && m.alive(pid) {
		_ = daemon.Signal(pid, 15)
	}
	_ = os.Remove(path)
}

// Keeper watches one VM and stops it once it was unused for Idle.
type Keeper struct {
	M    *Machines
	Name string
	Idle time.Duration
	// Tick is how often it looks; 0 for a tenth of Idle, between two
	// seconds and thirty.
	Tick time.Duration
	// Log gets a line when it stops the VM or leaves; nil for none.
	Log io.Writer

	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// Run returns once the VM no longer runs as it did when Run started:
// stopped by the keeper after Idle with no lease and no request its
// proxy let through, or stopped or started again by someone else.
func (k *Keeper) Run(ctx context.Context) error {
	m, dir := k.M, k.M.Dir(k.Name)
	started, err := os.ReadFile(filepath.Join(dir, "started"))
	if err != nil || !m.startedByUs(k.Name) {
		return fmt.Errorf("the VM %s does not run as ateam started it", k.Name)
	}
	now, sleep := k.now, k.sleep
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}
	}
	tick := k.Tick
	if tick == 0 {
		tick = min(max(k.Idle/10, 2*time.Second), 30*time.Second)
	}
	say := func(format string, args ...any) {
		if k.Log != nil {
			fmt.Fprintf(k.Log, "ateam vm keeper: %s %s\n", now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
		}
	}
	log := filepath.Join(LogDir(dir), "network.jsonl")
	// What went through before this keeper is not its business.
	var offset int64
	if fi, err := os.Stat(log); err == nil {
		offset = fi.Size()
	}
	busy := now()
	for {
		if err := sleep(ctx, tick); err != nil {
			return nil
		}
		if again, err := os.ReadFile(filepath.Join(dir, "started")); err != nil || !bytes.Equal(again, started) || !m.startedByUs(k.Name) {
			say("the VM %s was stopped or started again: leaving", k.Name)
			return nil
		}
		leases := m.leases(k.Name)
		used := false
		used, offset = allowedSince(log, offset)
		if leases > 0 || used {
			busy = now()
			continue
		}
		if now().Sub(busy) >= k.Idle {
			say("the VM %s was unused for %s: stopping it", k.Name, k.Idle)
			_ = os.Remove(filepath.Join(dir, "keeper.pid"))
			return m.Stop(ctx, k.Name)
		}
	}
}

// allowedSince reports whether the proxy's log holds, from offset on, a
// request it let through, and where the log ends now. A request it
// blocked is no use of the VM: a guest asks for updates by itself, for
// ever.
func allowedSince(path string, offset int64) (bool, int64) {
	f, err := os.Open(path)
	if err != nil {
		return false, offset
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, offset
	}
	if fi.Size() < offset {
		offset = 0 // a new log
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false, offset
	}
	used := false
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			// A line still being written is read at the next look.
			return used, offset
		}
		offset += int64(len(line))
		var e proxy.Event
		if json.Unmarshal(line, &e) == nil && e.Event != "" && e.Event != "blocked" {
			used = true
		}
	}
}
