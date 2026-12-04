//go:build !darwin

package cmd

// argMax is the limit of a command line where ateam checks it: macOS only.
// On Linux fence passes its plan another way and has a limit of its own.
func argMax() int { return 0 }
