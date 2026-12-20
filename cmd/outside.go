package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/ateam/internal/broker"
	"github.com/ateam/internal/runner"
	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/spf13/cobra"
)

// psProfile is the built-in profile that sends ps outside the sandbox.
const psProfile = "tools/ps"

// psOutside: the entries of psProfile are used. ps is setuid root on
// macOS, which no sandbox there runs; on Linux it runs in the sandbox and
// the entries are left out. A variable for the tests, whose launches
// would otherwise all carry a broker.
var psOutside = goruntime.GOOS == "darwin"

// outsideCommands reads the outside_commands of a composed profile: the
// command lines its sandboxed command may have run with no sandbox, with
// their {{VAR}} resolved. An entry that cannot be read, or whose program
// is not found, is an error that names it.
func outsideCommands(prof *runtime.ProfileConfig, vars runner.TemplateVars) (broker.List, error) {
	written := make(map[string]string, len(prof.OutsideCommands))
	texts := make([]string, len(prof.OutsideCommands))
	for i, text := range prof.OutsideCommands {
		texts[i] = runner.ResolveTemplateString(text, vars)
		written[texts[i]] = text
	}
	list, err := broker.ParseList(texts, func(text string) string {
		return prof.EntryOrigin("outside_commands", written[text])
	})
	if err != nil {
		return nil, err
	}
	if !psOutside {
		list = slices.DeleteFunc(list, func(e broker.Entry) bool { return e.Source == psProfile })
	}
	for _, entry := range list {
		if _, err := exec.LookPath(entry.Run[0]); err != nil && !strings.ContainsRune(entry.Run[0], filepath.Separator) {
			return nil, fmt.Errorf("outside command %q (%s): %s is not a program in PATH", entry.Text, entry.Source, entry.Run[0])
		}
	}
	return list, nil
}

// outsideWarnings is what a launch says about its outside commands before
// it starts: the ones that give more than their text suggests.
func outsideWarnings(list broker.List, policy *sandboxpolicy.Policy) []string {
	var warnings []string
	for _, entry := range list {
		// Not said for the built-in ps: every launch has it, and the broker
		// refuses the arguments that would give more than a process list.
		builtinPs := entry.Source == psProfile && entry.Guarded()
		// Nor for the one ateam adds for a launch's VM: what follows it runs
		// in the VM, not with the user's access.
		if entry.Open && entry.Where == broker.Unsandboxed && !builtinPs && !isVMExec(entry) {
			warnings = append(warnings, fmt.Sprintf(
				"outside command %q runs %s with any arguments and no sandbox:\n"+
					"  the sandboxed command has all of that program, with your access.\n"+
					"  To narrow it: list the exact command lines, or give it a sandbox (@ PROFILE).",
				entry.Text, entry.Run[0]))
		}
	}
	return append(warnings, replaceableWarnings(list, policy)...)
}

// replaceableWarnings names the outside commands whose program the
// sandboxed command can write, outside the working folder: it could
// replace the program and have it run outside the sandbox. A program of
// the working folder is the project's own and always replaceable.
func replaceableWarnings(list broker.List, policy *sandboxpolicy.Policy) []string {
	var warnings []string
	for _, entry := range list {
		program, err := exec.LookPath(entry.Run[0])
		if err != nil {
			continue
		}
		if program, err = filepath.Abs(program); err != nil {
			continue
		}
		program = sandboxpolicy.RealPath(program)
		if sandboxpolicy.Within(program, policy.WorkDir) {
			continue
		}
		for _, grant := range policy.Write {
			if !sandboxpolicy.Within(program, grant.Path) {
				continue
			}
			warnings = append(warnings, fmt.Sprintf(
				"outside command %q runs %s,\n"+
					"  which this launch can write (write %s, from %s).\n"+
					"  The sandboxed command can replace that program and have it run outside the sandbox.\n"+
					"  Unlike a change to a project file, this shows in no diff.\n"+
					"  To avoid it: drop the write rule, or name a program the launch cannot write.",
				entry.Text, program, grant.Path, grant.Source))
			break
		}
	}
	return warnings
}

var outsideCwd string

var outsideCmd = &cobra.Command{
	Use:   "outside-command [--cwd DIR] [-- COMMAND [ARG]...]",
	Short: "Run an allowed command outside the sandbox, or list what is allowed",
	Long: `Inside a sandbox ateam started, ask the launch's command broker to run a
command with no sandbox. Only the command lines the profile lists in
outside_commands (or --outside-command) are run, word for word; the command's
output and exit code come back. Without a command, list what the launch
allows.

A listed command line typed as it is (make test-sandbox) is the same
request: the first word of each entry is first in the sandboxed command's
PATH.

Outside an ateam sandbox the command is run in place: one instruction
works with and without the sandbox.

Exit code 126: the broker refused the request.`,
	Example: `  ateam outside-command                          # what this launch allows
  ateam outside-command -- make test-sandbox     # run it outside the sandbox`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOutside(args)
	},
}

func init() {
	outsideCmd.Flags().StringVar(&outsideCwd, "cwd", "", "folder to run the command in (default: the current folder); it must be the launch's working folder or below")
	// What follows the command name is the command's, flags included.
	outsideCmd.Flags().SetInterspersed(false)
	rootCmd.AddCommand(outsideCmd)
}

func runOutside(argv []string) error {
	socket := os.Getenv(broker.SocketEnv)
	sandboxed := os.Getenv(sandboxpolicy.InSandboxEnv) == "1"
	cwd := outsideCwd
	if cwd == "" {
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		cwd = dir
	} else if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	switch {
	case socket == "" && sandboxed:
		return fmt.Errorf("this launch allows no outside command: its profile lists none (outside_commands, or --outside-command)")
	case socket == "" && len(argv) == 0:
		fmt.Println("Not inside an ateam sandbox: `ateam outside-command -- COMMAND` runs the command in place.")
		return nil
	case socket == "":
		// Said every time: a caller whose environment was emptied inside a
		// sandbox ends up here too, and the command then fails for a reason
		// that has nothing to do with it.
		fmt.Fprintf(os.Stderr, "ateam: no command broker here (%s is not set): running %s in place\n", broker.SocketEnv, argv[0])
		program, err := exec.LookPath(argv[0])
		if err != nil {
			return err
		}
		if err := os.Chdir(cwd); err != nil {
			return err
		}
		return syscall.Exec(program, argv, os.Environ())
	case len(argv) == 0:
		allowed, err := broker.Allowed(socket)
		if err != nil {
			return refusal(err)
		}
		for _, line := range allowed {
			fmt.Println(line)
		}
		return nil
	}
	code, err := broker.Run(socket, argv, cwd, os.Stdout, os.Stderr)
	if err != nil {
		return refusal(err)
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// refusal prints the broker's refusal with what is allowed, and returns
// the exit code for it; any other error is returned as it is.
func refusal(err error) error {
	var refused *broker.Refused
	if !errors.As(err, &refused) {
		return err
	}
	fmt.Fprintf(os.Stderr, "ateam: refused: %s\n", refused.Reason)
	if len(refused.Allowed) > 0 {
		fmt.Fprintln(os.Stderr, "Allowed outside commands:")
		for _, line := range refused.Allowed {
			fmt.Fprintf(os.Stderr, "  %s\n", line)
		}
	}
	return &ExitError{Code: broker.RefusedExit}
}
