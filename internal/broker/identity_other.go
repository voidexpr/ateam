//go:build !linux && !darwin

package broker

import "fmt"

func peerPID(int) (int, error) {
	return 0, fmt.Errorf("the command broker is not supported on this system")
}

func kernelProcess(int) (process, bool) { return process{}, false }
