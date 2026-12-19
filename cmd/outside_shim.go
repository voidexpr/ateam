package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/sandboxpolicy"
)

// A shim is a link to ateam, named after the first word of an outside
// command (make, for "make test-sandbox") and put first in the PATH of a
// sandboxed command. ateam started under such a name asks the launch's
// broker to run the command line: an entry is run outside the sandbox;
// any other is the real program's, run in place.

// shimFolder is the folder of a launch's shims, beside its socket.
const shimFolder = "shims"

func shimDir(socket string) string {
	return filepath.Join(filepath.Dir(socket), shimFolder)
}

// shimNames returns the names a launch gets a shim for: the first words of
// its outside commands. A path is not a name PATH resolves, and ateam
// itself must stay ateam.
func shimNames(list broker.List) []string {
	var names []string
	for _, name := range list.Names() {
		if strings.ContainsRune(name, filepath.Separator) || name == "ateam" {
			continue
		}
		names = append(names, name)
	}
	return names
}

// ownExecutable returns this ateam's binary, where it really is. A
// variable, so a test can place it.
var ownExecutable = func() (string, error) {
	ateam, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(ateam)
}

// shimTarget is the binary the shims of a launch are links to, "" for a
// launch without shims.
func shimTarget(outside *outsideBroker) string {
	if outside.shimDir() == "" {
		return ""
	}
	ateam, err := ownExecutable()
	if err != nil {
		return "" // checkShimTarget reports it
	}
	return ateam
}

// checkShimTarget refuses a launch whose shims could not run: a shim is a
// link to this ateam, started inside the sandbox, which must be able to
// read it. The policy grants that one file where no rule reads it
// (Input.ShimTarget), so what is left to refuse is an exclude over it.
func checkShimTarget(policy *sandboxpolicy.Policy, outside *outsideBroker) error {
	if outside.shimDir() == "" {
		return nil
	}
	ateam, err := ownExecutable()
	if err != nil {
		return err
	}
	if policy.Readable(ateam) {
		return nil
	}
	why := "no rule of the profile makes it readable"
	if rule, excluded := policy.Excluded(ateam); excluded {
		why = fmt.Sprintf("it is excluded by %s (%s)", rule.Path, rule.Source)
	}
	return fmt.Errorf("the outside commands of this launch (%s) are started through ateam, at %s,\n"+
		"which the sandbox cannot read: %s.\n"+
		"Add the line %q to the profile's read_filter (or --read), or install ateam outside that folder",
		strings.Join(outside.names, ", "), ateam, why, "include "+ateam)
}

// RunShim acts as a shim when this process was started under the name of
// one (args[0]) inside a launch that has it. handled is false for ateam
// under its own name, with no exit code. An outside command returns its
// exit code; any other command line replaces this process with the real
// program and does not return.
func RunShim(args []string) (code int, handled bool) {
	socket := os.Getenv(broker.SocketEnv)
	if socket == "" || len(args) == 0 {
		return 0, false
	}
	name, dir := filepath.Base(args[0]), shimDir(socket)
	if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return 0, false
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ateam: %v\n", err)
		return 1, true
	}
	code, err = broker.RunShim(socket, append([]string{name}, args[1:]...), cwd, os.Stdout, os.Stderr)
	var refused *broker.Refused
	switch {
	case err == nil:
		return code, true
	case !errors.As(err, &refused):
		// Said every time: what follows fails for a reason that is not the
		// command's.
		fmt.Fprintf(os.Stderr, "ateam: %v: running %s in place\n", err, name)
	case !refused.NoEntry:
		_ = refusal(err)
		return broker.RefusedExit, true
	case refused.Hint != "":
		// Said before the real program runs: it then fails in the sandbox
		// for a reason that looks unrelated.
		fmt.Fprintf(os.Stderr, "ateam: not an outside command: %s: running %s in place\n", refused.Hint, name)
	}
	program := realProgram(name, dir)
	if program == "" {
		fmt.Fprintf(os.Stderr, "ateam: %s is not a program here: it is an outside command of this launch, with the arguments `ateam outside-command` lists\n", name)
		return 127, true
	}
	err = syscall.Exec(program, args, os.Environ())
	fmt.Fprintf(os.Stderr, "ateam: %s: %v\n", program, err)
	return 126, true
}

// realProgram returns the program a shim stands in front of: the first
// one of that name in PATH that is not a shim, "" without one. A shim of
// another launch is a link to ateam too, and is passed over.
func realProgram(name, shims string) string {
	own, _ := ownExecutable()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || filepath.Clean(dir) == shims {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		if real, err := filepath.EvalSymlinks(candidate); err == nil && real == own {
			continue
		}
		return candidate
	}
	return ""
}
