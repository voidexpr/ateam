package broker

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func peerPID(fd int) (int, error) {
	cred, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(cred.Pid), nil
}

// kernelProcess reads /proc/PID/stat. The broker is outside the sandbox's
// process namespace: the PIDs it gets and reads are its own namespace's.
func kernelProcess(pid int) (process, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return process{}, false
	}
	// "PID (COMMAND) STATE PPID PGRP SESSION ...": the command may hold
	// spaces and parentheses, so the fields are counted after the last ")".
	stat := string(data)
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return process{}, false
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 4 {
		return process{}, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	sid, err2 := strconv.Atoi(fields[3])
	if err1 != nil || err2 != nil {
		return process{}, false
	}
	return process{pid: pid, ppid: ppid, sid: sid}, true
}
