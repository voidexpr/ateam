package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"syscall"
	"time"

	"github.com/ateam/internal/vm"
	"github.com/ateam/internal/vmproxy/proxy"
	"github.com/spf13/cobra"
)

var vmCmd = &cobra.Command{
	Use:   "vm",
	Short: "The Linux VM of a project, and its network proxy",
	Long: `The Linux VM ateam gives a project beside a launch, and the proxy that
holds its network to an allow list.

This is being built (plans/feature_vm_lima_build_spec.md). What works
today is the proxy alone: ` + "`ateam vm proxy`" + ` runs one in the foreground to try
an allow list, and ` + "`ateam vm log`" + ` reads a proxy's log of decisions.`,
}

var (
	vmProxyDomains []string
	vmProxyDenied  []string
	vmProxyListen  string
)

var vmProxyCmd = &cobra.Command{
	Use:   "proxy --domain HOST [--domain HOST]...",
	Short: "Run a filtering proxy in the foreground, to try an allow list",
	Long: `Runs the proxy a VM's network goes through, alone and in the
foreground, until Ctrl-C. It prints its URL, with its password, then one
JSON line per decision: allowed (tunnel, forward) or blocked.

An entry is a host (example.com), its subdomains (*.example.com), or
either with a port (example.com:22); without a port, 443 and 80.

Try it from another terminal:

  curl -x "$URL" https://example.com/      # allowed when listed
  curl -x "$URL" https://www.google.com/   # 403 from the proxy otherwise`,
	Args: cobra.NoArgs,
	RunE: runVMProxy,
}

func runVMProxy(cmd *cobra.Command, _ []string) error {
	listen := vmProxyListen
	if listen == "" {
		var err error
		if listen, err = vm.FreeLoopbackPort(); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "ateam-vmproxy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	files, err := vm.WriteProxy(vm.ProxySpec{
		Name: "ateam-try", Dir: dir, Listen: listen,
		Allow: vmProxyDomains, Deny: vmProxyDenied, Foreground: true,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "ateam: proxy on %s, %d allow and %d deny entries; Ctrl-C stops it\n", listen, len(vmProxyDomains), len(vmProxyDenied))
	fmt.Fprintf(os.Stderr, "ateam: URL=%s\n", files.URL)
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return proxy.Main(ctx, []string{"-config", files.Config}, vmProxyIO())
}

// vmProxyIO is what a proxy's two processes are given of ateam: their
// output, no built-in policy, no secret and no login store (those parts
// of the proxy are not configured), and on macOS the sandbox its child
// starts under.
func vmProxyIO() proxy.IO {
	std := proxy.IO{
		Stdout: os.Stdout, Stderr: os.Stderr, OutFile: os.Stdout, ErrFile: os.Stderr,
		FS: noFiles{},
	}
	if goruntime.GOOS == "darwin" {
		std.Seatbelt = vm.ProxyChildSandbox
	}
	return std
}

// noFiles is the proxy's built-in policies: ateam has none, every rule
// comes from a profile.
type noFiles struct{}

func (noFiles) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// vmProxyChildCmd is the child of a proxy's broker: the process that reads
// the VM's traffic, started by the broker alone, with its socket and its
// listener, under a sandbox. Its name is the proxy package's.
var vmProxyChildCmd = &cobra.Command{
	Use:                proxy.ChildCommand + " [flags]",
	Short:              "Run a VM proxy's child (started by the proxy itself)",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE: func(_ *cobra.Command, args []string) error {
		return proxy.ChildMain(args, vmProxyIO())
	},
}

var (
	vmLogFollow  bool
	vmLogBlocked bool
	vmLogJSON    bool
)

var vmLogCmd = &cobra.Command{
	Use:   "log NAME|FILE",
	Short: "Print a VM proxy's log of decisions",
	Long: `Prints what a VM's proxy allowed and blocked, a line per decision.
NAME is a VM's name; FILE is a log file (network.jsonl) by its path.

  ateam vm log NAME --blocked    # the hosts to add to the profile's domains`,
	Args: cobra.ExactArgs(1),
	RunE: runVMLog,
}

// vmStateDir is where ateam keeps what it writes for a VM: its proxy's
// config, policy and logs.
func vmStateDir(name string) string {
	return filepath.Join(homeDirFlag(), "state", "vm", name)
}

func runVMLog(cmd *cobra.Command, args []string) error {
	path := args[0]
	if filepath.Base(path) == path {
		path = filepath.Join(vmStateDir(args[0]), "network.jsonl")
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && filepath.Base(args[0]) == args[0] {
			return fmt.Errorf("no log for a VM named %q (%s)", args[0], path)
		}
		return err
	}
	defer f.Close()
	return printVMLog(cmd.Context().Done(), f, os.Stdout, vmLogBlocked, vmLogJSON, vmLogFollow)
}

// printVMLog prints the events of a proxy's log, read from r. With follow
// it goes on with the lines written after the end, until done closes.
func printVMLog(done <-chan struct{}, r io.Reader, w io.Writer, blockedOnly, asJSON, follow bool) error {
	br := bufio.NewReader(r)
	var partial []byte
	for {
		line, err := br.ReadBytes('\n')
		if err == nil {
			printVMEvent(w, append(partial, line...), blockedOnly, asJSON)
			partial = nil
			continue
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
		// A line the proxy has not finished writing is kept for the next read.
		partial = append(partial, line...)
		if !follow {
			return nil
		}
		select {
		case <-done:
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func printVMEvent(w io.Writer, line []byte, blockedOnly, asJSON bool) {
	var e proxy.Event
	if json.Unmarshal(line, &e) != nil || e.Event == "" {
		return
	}
	if blockedOnly && e.Event != "blocked" {
		return
	}
	if asJSON {
		_, _ = w.Write(line)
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
	fmt.Fprintf(w, "%s  %-9s %s", e.Time, e.Event, target)
	if why != "" {
		fmt.Fprintf(w, "  (%s)", why)
	}
	fmt.Fprintln(w)
}

func init() {
	vmProxyCmd.Flags().StringArrayVar(&vmProxyDomains, "domain", nil, "host the proxy allows: HOST, *.HOST, or either with :PORT (repeatable)")
	vmProxyCmd.Flags().StringArrayVar(&vmProxyDenied, "deny-domain", nil, "host the proxy refuses, even when a --domain covers it (repeatable)")
	vmProxyCmd.Flags().StringVar(&vmProxyListen, "listen", "", "loopback address and port to listen on (default: 127.0.0.1 and a free port)")
	vmLogCmd.Flags().BoolVarP(&vmLogFollow, "follow", "f", false, "go on with the decisions made after the end of the log")
	vmLogCmd.Flags().BoolVar(&vmLogBlocked, "blocked", false, "only what was blocked")
	vmLogCmd.Flags().BoolVar(&vmLogJSON, "json", false, "the log's own JSON lines")
	vmCmd.AddCommand(vmProxyCmd, vmLogCmd)
	rootCmd.AddCommand(vmCmd, vmProxyChildCmd)
}
