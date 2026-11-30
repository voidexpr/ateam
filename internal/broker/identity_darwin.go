package broker

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// SOL_LOCAL and LOCAL_PEERPID of <sys/un.h>.
const (
	solLocal     = 0
	localPeerPID = 0x002
)

func peerPID(fd int) (int, error) {
	return syscall.GetsockoptInt(fd, solLocal, localPeerPID)
}

func kernelProcess(pid int) (process, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(info.Proc.P_pid) != pid {
		return process{}, false
	}
	sid, err := unix.Getsid(pid)
	if err != nil {
		return process{}, false
	}
	return process{pid: pid, ppid: int(info.Eproc.Ppid), sid: sid}, true
}
