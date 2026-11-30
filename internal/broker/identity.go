package broker

import (
	"fmt"
	"net"
)

// The broker asks the kernel who is on the other end of a connection and
// trusts nothing the caller says about itself.
//
// A caller belongs to a run when its ancestors lead to the run's root:
// the direct child of the ateam process that started the sandboxed
// command. Agents start their tools in sessions of their own, so the
// session is no shortcut; it is the fallback for a caller whose parents
// have exited: a session can be created, never joined, so a caller whose
// session leader still lives under a run was started inside that run.
//
// A caller that lost its parents and whose session leader is gone has
// nothing left that links it to a run, and is refused. On Linux under
// fence this does not happen: an orphan is re-parented inside the
// sandbox's process namespace, which is under the run.

// process is what the kernel says about one process.
type process struct {
	pid, ppid, sid int
}

// processes looks a process up; ok is false when it does not exist. The
// real one asks the kernel (identity_*.go).
type processes func(pid int) (p process, ok bool)

// maxAncestors bounds a walk up the process tree.
const maxAncestors = 64

// rootOf walks up from pid to the direct child of self and returns it, 0
// when the ancestors of pid do not lead to self.
func rootOf(lookup processes, self, pid int) int {
	for range maxAncestors {
		p, ok := lookup(pid)
		if !ok || p.ppid <= 0 {
			return 0
		}
		if p.ppid == self {
			return p.pid
		}
		pid = p.ppid
	}
	return 0
}

// identify finds the run a caller belongs to: the root its ancestors lead
// to, or the one its session leader's do. how says which, for the log.
func identify(lookup processes, self, caller int) (root int, how string, err error) {
	p, ok := lookup(caller)
	if !ok {
		return 0, "", fmt.Errorf("the caller (pid %d) is gone", caller)
	}
	if root := rootOf(lookup, self, caller); root != 0 {
		return root, "ancestors", nil
	}
	if p.sid > 0 && p.sid != caller {
		if root := rootOf(lookup, self, p.sid); root != 0 {
			return root, "session leader", nil
		}
	}
	return 0, "", fmt.Errorf("the caller (pid %d, session %d) is not a process of this launch: its parents have exited and its session leader is gone or was never under it. "+
		"A command put in the background by a tool that has returned cannot be recognised; run it in the foreground", caller, p.sid)
}

// peer returns the PID of the process on the other end of conn, from the
// kernel.
func peer(conn net.Conn) (int, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, fmt.Errorf("not a Unix socket connection")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return 0, err
	}
	pid, perr := 0, error(nil)
	if err := raw.Control(func(fd uintptr) { pid, perr = peerPID(int(fd)) }); err != nil {
		return 0, err
	}
	if perr != nil {
		return 0, perr
	}
	if pid <= 0 {
		return 0, fmt.Errorf("the kernel gave no PID for the caller")
	}
	return pid, nil
}
