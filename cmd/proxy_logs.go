package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ateam/internal/vm"
	"github.com/ateam/internal/vmproxy/proxy"
	"github.com/spf13/cobra"
)

var proxyCmd = &cobra.Command{
	Use:   "proxy",
	Short: "The network proxies of sandboxed commands and VMs",
	Long: `Every sandboxed command and every VM has a proxy of its own, which
decides what it reaches (the profile's domains) and logs each decision.
The same proxy for both; a log file each.`,
}

var (
	proxyLogsBlocked bool
	proxyLogsJSON    bool
	proxyLogsAll     bool
	proxyLogsLast    int
	proxyLogsFollow  bool
)

var proxyLogsCmd = &cobra.Command{
	Use:   "logs [FOLDER]",
	Short: "What the proxies of a folder's commands and VMs allowed and blocked",
	Long: `Prints the decisions of the proxies of a folder, merged in the order they
were made: those of its sandboxed commands, one proxy a command, and
those of its VMs. Each line names its proxy: FOLDER-ID-sandbox, or the
VM. The folder is the current one (the project's root inside a project),
or FOLDER: the folder the commands were started in.

  ateam proxy logs --blocked     # the hosts to add to a profile's domains
  ateam proxy logs -n 50         # the last 50 decisions
  ateam proxy logs ~/projects/x  # another folder's, from anywhere
  ateam proxy logs --all         # every folder's

With -f it goes on as decisions are made, also by a command started
after. The logs
of the last ` + fmt.Sprint(sandboxProxyKept) + ` sandboxed commands of a folder are kept; a VM's log stays
with the VM. ` + "`ateam vm log NAME -f`" + ` follows one VM's.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		prefix, where := "", "any folder"
		switch {
		case proxyLogsAll && len(args) > 0:
			return fmt.Errorf("--all is every folder: give no FOLDER with it")
		case proxyLogsAll:
		case len(args) > 0:
			// As a launch started there names its folder: resolved.
			folder, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			if resolved, err := filepath.EvalSymlinks(folder); err == nil {
				folder = resolved
			}
			prefix, where = strings.TrimSuffix(launchVMName(folder, "x"), "x"), folder
		default:
			grantDir, _, _, err := launchPlaces()
			if err != nil {
				return err
			}
			prefix, where = strings.TrimSuffix(launchVMName(grantDir, "x"), "x"), grantDir
		}
		files := proxyLogFiles(homeDirFlag(), prefix)
		tail := &proxyLogTail{}
		lines := tail.read(files)
		if len(lines) == 0 && !proxyLogsFollow {
			// Said, not left as an empty output: a command that asked the
			// network for nothing has a proxy and an empty log.
			fmt.Fprintf(os.Stderr, "ateam: no decision logged for %s (%d proxy logs, all empty or none); --all lists every folder's\n", where, len(files))
			return nil
		}
		if n := proxyLogsLast; n > 0 {
			// Counted among the lines that will be shown.
			kept := lines[:0:0]
			for _, l := range lines {
				if !proxyLogsBlocked || l.event.Event == "blocked" {
					kept = append(kept, l)
				}
			}
			lines = kept[max(0, len(kept)-n):]
		}
		for _, l := range lines {
			printProxyEvent(os.Stdout, l.raw, l.event, proxyLogsBlocked, proxyLogsJSON, true)
		}
		if !proxyLogsFollow {
			return nil
		}
		// What is decided from now on, by these proxies and by the ones
		// started since: a command begun after this one is followed too.
		for {
			select {
			case <-cmd.Context().Done():
				return nil
			case <-time.After(400 * time.Millisecond):
			}
			for _, l := range tail.read(proxyLogFiles(homeDirFlag(), prefix)) {
				printProxyEvent(os.Stdout, l.raw, l.event, proxyLogsBlocked, proxyLogsJSON, true)
			}
		}
	},
}

// proxyLogFiles returns the logs of the proxies whose name starts with
// prefix ("" for all): those of sandboxed commands, a folder a command,
// and those of VMs.
func proxyLogFiles(ateamHome, prefix string) []string {
	var files []string
	for _, pattern := range []string{
		filepath.Join(ateamHome, "state", "proxy", prefix+"*", "*", "logs", "network.jsonl"),
		filepath.Join(ateamHome, "state", "vm", prefix+"*", "logs", "network.jsonl"),
	} {
		found, _ := filepath.Glob(pattern)
		files = append(files, found...)
	}
	return files
}

type proxyLogLine struct {
	raw   []byte
	event proxy.Event
}

// proxyLogTail reads log files as they grow: each read returns the
// decisions written since the one before.
type proxyLogTail struct {
	read0 map[string]int64 // how far each file was read
}

// read returns the decisions of the files not returned yet, in the order
// they were made. A line still being written is left for the next read.
func (t *proxyLogTail) read(files []string) []proxyLogLine {
	if t.read0 == nil {
		t.read0 = map[string]int64{}
	}
	var lines []proxyLogLine
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			continue // removed since it was listed
		}
		offset := t.read0[file]
		if fi, err := f.Stat(); err == nil && fi.Size() < offset {
			offset = 0 // a new log under the same name
		}
		if _, err := f.Seek(offset, io.SeekStart); err == nil {
			r := bufio.NewReader(f)
			for {
				raw, err := r.ReadBytes('\n')
				if err != nil {
					break
				}
				offset += int64(len(raw))
				var e proxy.Event
				if json.Unmarshal(raw, &e) == nil && e.Event != "" {
					lines = append(lines, proxyLogLine{raw: raw, event: e})
				}
			}
		}
		t.read0[file] = offset
		_ = f.Close()
	}
	slices.SortStableFunc(lines, func(a, b proxyLogLine) int { return strings.Compare(a.event.Time, b.event.Time) })
	return lines
}

// proxyLogLines reads the decisions of the log files, in the order they
// were made.
func proxyLogLines(files []string) ([]proxyLogLine, error) {
	return (&proxyLogTail{}).read(files), nil
}

// refusedHosts counts, by host and port, the requests a proxy's log says
// it blocked, from offset on; ateam's own start check is left out.
func refusedHosts(file string, offset int64) map[string]int {
	tail := &proxyLogTail{read0: map[string]int64{file: offset}}
	hosts := map[string]int{}
	for _, l := range tail.read([]string{file}) {
		if l.event.Event == "blocked" && l.event.Host != vm.SelfCheckHost {
			hosts[fmt.Sprintf("%s:%d", l.event.Host, l.event.Port)]++
		}
	}
	return hosts
}

// sayRefused prints, after a command, what a proxy refused it: one line,
// the hosts by how often they were asked for. Nothing when nothing was
// refused.
func sayRefused(w io.Writer, who string, hosts map[string]int, folder string) {
	if len(hosts) == 0 {
		return
	}
	names := slices.SortedFunc(maps.Keys(hosts), func(a, b string) int {
		if hosts[a] != hosts[b] {
			return hosts[b] - hosts[a]
		}
		return strings.Compare(a, b)
	})
	total := 0
	for _, n := range hosts {
		total += n
	}
	shown := names
	more := ""
	if len(shown) > 6 {
		shown, more = shown[:6], fmt.Sprintf(" and %d more", len(names)-6)
	}
	fmt.Fprintf(w, "ateam: %s was refused %d request(s) to %d host(s): %s%s (ateam proxy logs --blocked %s)\n",
		who, total, len(names), strings.Join(shown, ", "), more, folder)
}

// printProxyEvent prints one decision of a proxy: its own JSON line, or
// when it was made, by which proxy when named, what it was, for what, and
// why.
func printProxyEvent(w io.Writer, raw []byte, e proxy.Event, blockedOnly, asJSON, named bool) {
	if blockedOnly && e.Event != "blocked" {
		return
	}
	if asJSON {
		_, _ = w.Write(raw)
		return
	}
	// The check ateam makes at each start of a VM, not the VM's own
	// doing: in the log's own lines (--json) only.
	if e.Host == vm.SelfCheckHost {
		return
	}
	target := fmt.Sprintf("%s:%d", e.Host, e.Port)
	if e.Method != "" {
		target += " " + e.Method + " " + e.Path
	}
	why := e.Rule
	if e.Reason != "" {
		why = e.Reason
	}
	fmt.Fprintf(w, "%s  ", e.Time)
	if named {
		fmt.Fprintf(w, "%-28s ", string(e.VM))
	}
	fmt.Fprintf(w, "%-9s %s", e.Event, target)
	if why != "" {
		fmt.Fprintf(w, "  (%s)", why)
	}
	fmt.Fprintln(w)
}

func init() {
	proxyLogsCmd.Flags().BoolVar(&proxyLogsBlocked, "blocked", false, "only what was blocked")
	proxyLogsCmd.Flags().BoolVar(&proxyLogsJSON, "json", false, "the logs' own JSON lines")
	proxyLogsCmd.Flags().BoolVar(&proxyLogsAll, "all", false, "the proxies of every folder, not this one's alone")
	proxyLogsCmd.Flags().IntVarP(&proxyLogsLast, "last", "n", 0, "only the last N decisions")
	proxyLogsCmd.Flags().BoolVarP(&proxyLogsFollow, "follow", "f", false, "go on with the decisions made from now on, by these proxies and by the ones started since")
	proxyCmd.AddCommand(proxyLogsCmd)
	rootCmd.AddCommand(proxyCmd)
}
