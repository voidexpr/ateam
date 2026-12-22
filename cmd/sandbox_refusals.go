package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/ateam/internal/runtime"
	"github.com/spf13/cobra"
)

// sandboxRefusalsCommand is what the entry of capability/dev-logs runs,
// outside the sandbox: `log show` held to the sandbox's refusals, each
// printed as one short line.
const sandboxRefusalsCommand = "_sandbox-refusals"

var (
	sandboxRefusalsTag  string
	sandboxRefusalsLast string
)

var sandboxRefusalsCmd = &cobra.Command{
	Use:    sandboxRefusalsCommand + " [--tag TAG] [--last 5m]",
	Short:  "Print the sandbox refusals of macOS's log, one short line each (run by capability/dev-logs)",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if runtime.HostOS != "macos" {
			return errors.New("the log of sandbox refusals is macOS's")
		}
		argv, err := sandboxRefusalsLog(sandboxRefusalsTag, sandboxRefusalsLast)
		if err != nil {
			return err
		}
		log := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
		log.Stderr = os.Stderr
		out, err := log.StdoutPipe()
		if err != nil {
			return err
		}
		if err := log.Start(); err != nil {
			return err
		}
		n, err := trimRefusals(out, os.Stdout)
		if waitErr := log.Wait(); waitErr != nil {
			var exit *exec.ExitError
			if errors.As(waitErr, &exit) {
				return &ExitError{Code: exit.ExitCode()}
			}
			return waitErr
		}
		if err == nil && n == 0 {
			fmt.Fprintf(os.Stderr, "no sandbox refusal in the log of the last %s\n", sandboxRefusalsLast)
		}
		return err
	},
}

func init() {
	sandboxRefusalsCmd.Flags().StringVar(&sandboxRefusalsTag, "tag", "", "what ends the message of the refusals to print ({{SANDBOX_REFUSAL_TAG}}); empty: the refusals of every sandbox")
	sandboxRefusalsCmd.Flags().StringVar(&sandboxRefusalsLast, "last", "5m", "how far back to read: a number, then s, m, h or d")
	rootCmd.AddCommand(sandboxRefusalsCmd)
}

var (
	refusalTagForm  = regexp.MustCompile(`^[A-Za-z0-9_]*$`)
	refusalLastForm = regexp.MustCompile(`^[0-9]+[smhd]$`)
)

// sandboxRefusalsLog is the `log show` that reads the sandbox refusals of
// the last while: those whose message ends with tag, every sandbox's
// without one. tag and last are held to forms that cannot widen the
// predicate, which is never the caller's.
func sandboxRefusalsLog(tag, last string) ([]string, error) {
	if !refusalTagForm.MatchString(tag) {
		return nil, fmt.Errorf("--tag %q: letters, digits and _ only", tag)
	}
	if !refusalLastForm.MatchString(last) {
		return nil, fmt.Errorf("--last %q: a number, then s, m, h or d (5m)", last)
	}
	// The refusals of this process's launches when the backend tags
	// them, every sandbox refusal of the machine when it does not: never
	// a comparison with an empty tag.
	predicate := `sender == "Sandbox"`
	if tag != "" {
		predicate += ` AND eventMessage ENDSWITH "` + tag + `"`
	}
	return []string{"/usr/bin/log", "show", "--last", last, "--style", "compact", "--predicate", predicate}, nil
}

var (
	logLineStart = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d`)
	// 2026-12-21 21:50:30.407 E  kernel[0:1c99418] (Sandbox) Sandbox: cat(44507) deny(1) file-read-metadata /Users/x/.ssh
	// 2026-12-22 14:22:24.460 E  kernel[0:2806] (Sandbox) 1 duplicate report for Sandbox: pbpaste(24053) deny(1) system-info vfs.disk-space
	refusalLine = regexp.MustCompile(`^\d{4}-\d\d-\d\d (\d\d:\d\d:\d\d)\.\d+\s+\S+\s+kernel\[[^\]]*\] \(Sandbox\) (?:(\d+) duplicate reports? for )?Sandbox: (.*)$`)
	// cat(44507) deny(1) file-read-metadata /Users/x/.ssh
	refusalVerdict = regexp.MustCompile(`^(.+?\(\d+\)) deny\(\d+\) (.*)$`)
)

// trimRefusal is one line of `log show --style compact` as an agent reads
// it: "TIME PROCESS(PID) OPERATION TARGET" for a refusal, with "(N more)"
// where the log folded N repeats of it; "" for a line to leave out. A line
// of another form is given as it is, so that a form this does not know is
// still shown. known says the line is a refusal: the lines that follow it
// without a time of their own are the message of its rule (under
// ateam-fence the tag: the launch's command in base64), left out.
func trimRefusal(line string) (short string, known bool) {
	m := refusalLine.FindStringSubmatch(line)
	if m == nil {
		if strings.HasPrefix(line, "Timestamp ") {
			return "", false
		}
		return line, false
	}
	message := m[3]
	if v := refusalVerdict.FindStringSubmatch(message); v != nil {
		message = v[1] + " " + v[2]
	}
	if m[2] != "" {
		message += " (" + m[2] + " more)"
	}
	return m[1] + " " + message, true
}

// trimRefusals copies the log's lines to out, trimmed, and returns how
// many it wrote.
func trimRefusals(log io.Reader, out io.Writer) (int, error) {
	n := 0
	inRefusal := false
	r := bufio.NewReader(log)
	for {
		line, err := r.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if !inRefusal || logLineStart.MatchString(line) {
			var short string
			if short, inRefusal = trimRefusal(line); short != "" {
				if _, werr := fmt.Fprintln(out, short); werr != nil {
					return n, werr
				}
				n++
			}
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}
