package broker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
)

// Refused is the broker's refusal of a request.
type Refused struct {
	Reason string
	// Allowed lists what the launch may ask for.
	Allowed []string
	// NoEntry: the command line of a shim is not on the list. Nothing was
	// refused; the shim runs the real program.
	NoEntry bool
	// Hint, with NoEntry: why an entry close to the command line does not
	// allow it.
	Hint string
}

func (r *Refused) Error() string { return r.Reason }

func call(socket string, req request, each func(frame) (done bool)) error {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return fmt.Errorf("cannot reach the command broker at %s: %w", socket, err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return fmt.Errorf("command broker: %w", err)
	}
	in := json.NewDecoder(conn)
	for {
		var f frame
		if err := in.Decode(&f); err != nil {
			if errors.Is(err, io.EOF) {
				return errors.New("the command broker closed the connection before the command ended")
			}
			return fmt.Errorf("command broker: %w", err)
		}
		if f.NoEntry {
			return &Refused{Reason: "not an outside command", NoEntry: true, Hint: f.Hint}
		}
		if f.Refused != "" {
			return &Refused{Reason: f.Refused, Allowed: f.Entries}
		}
		if each(f) {
			return nil
		}
	}
}

// Run asks the broker at socket to run argv from cwd, copies the
// command's output to stdout and stderr as it comes, and returns its exit
// code. A refusal is a *Refused error.
func Run(socket string, argv []string, cwd string, stdout, stderr io.Writer) (int, error) {
	return run(socket, request{Op: "run", Argv: argv, Cwd: cwd}, stdout, stderr)
}

// RunShim is Run for a shim: argv is every call of a shimmed name, and
// one that is no entry comes back as a *Refused with NoEntry.
func RunShim(socket string, argv []string, cwd string, stdout, stderr io.Writer) (int, error) {
	return run(socket, request{Op: "run", Argv: argv, Cwd: cwd, Shim: true}, stdout, stderr)
}

func run(socket string, req request, stdout, stderr io.Writer) (int, error) {
	code := 0
	err := call(socket, req, func(f frame) bool {
		_, _ = stdout.Write(f.Stdout)
		_, _ = stderr.Write(f.Stderr)
		if f.Exit != nil {
			code = *f.Exit
			return true
		}
		return false
	})
	return code, err
}

// Allowed asks the broker at socket what the launch may ask for.
func Allowed(socket string) ([]string, error) {
	var entries []string
	err := call(socket, request{Op: "list"}, func(f frame) bool {
		entries = f.Entries
		return f.Listed
	})
	return entries, err
}
