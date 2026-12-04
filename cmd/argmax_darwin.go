package cmd

import "golang.org/x/sys/unix"

// argMax returns what this system accepts for the arguments and the
// environment of one program, in bytes (kern.argmax); 0 when unknown.
func argMax() int {
	n, err := unix.SysctlUint32("kern.argmax")
	if err != nil {
		return 0
	}
	return int(n)
}
