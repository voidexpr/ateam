package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/spf13/cobra"
)

var filterShowPaths bool

var filterCmd = &cobra.Command{
	Use:   "filter",
	Short: "List and inspect the named filters a `use NAME` line of a profile's filter names",
	Long: `A profile holds its rules itself, in read_filter and write_filter: see
` + "`ateam profile show NAME`" + ` for the combined filters of a profile. A named
filter (a filter block of ateam.hcl, a file under filters/ of ~/.ateam or
of a project's .ateam) is for rules several filters share: a line
` + "`use NAME`" + ` inside a filter names one. ateam has no built-in one.`,
}

func loadFilters() (*runtime.Config, string, error) {
	grantDir, _, layers, err := launchPlaces()
	if err != nil {
		return nil, "", err
	}
	cfg, err := runtime.Load(layers)
	return cfg, grantDir, err
}

var filterListCmd = &cobra.Command{
	Use:   "list",
	Short: "List every named filter and where it is defined",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, _, err := loadFilters()
		if err != nil {
			return err
		}
		names := sandboxpolicy.FilterSet(cfg.Filters).Names()
		for _, name := range names {
			src, _ := cfg.Source("filter." + name + ".name")
			fmt.Printf("%-24s %s\n", name, src.Layer)
		}
		return nil
	},
}

var filterShowCmd = &cobra.Command{
	Use:   "show NAME",
	Short: "Print a named filter as written, or with --paths the paths it resolves to",
	Long: `Print a named filter in the shared filter syntax, as written. With
--paths, print the absolute paths it includes and excludes here, the
filters it uses included: what a filter using it gets.

Example:
  ateam filter show shared/caches
  ateam filter show shared/caches --paths`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, grantDir, err := loadFilters()
		if err != nil {
			return err
		}
		filters := sandboxpolicy.FilterSet(cfg.Filters)
		text, ok := filters[args[0]]
		if !ok {
			return fmt.Errorf("unknown filter %q (known: %s)", args[0], strings.Join(filters.Names(), ", "))
		}
		if !filterShowPaths {
			fmt.Print(text)
			if !strings.HasSuffix(text, "\n") {
				fmt.Println()
			}
			return nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		rules, err := cfg.FilterSource().NamedRules(args[0], grantDir, home)
		if err != nil {
			return err
		}
		// Includes first, each kind sorted.
		for _, include := range []bool{true, false} {
			keyword := map[bool]string{true: "include", false: "exclude"}[include]
			var paths []string
			for _, rule := range rules {
				if rule.Include == include {
					paths = append(paths, rule.Path)
				}
			}
			sort.Strings(paths)
			for _, path := range paths {
				fmt.Printf("%s  %s\n", keyword, path)
			}
		}
		return nil
	},
}

type filterAccessOptions struct {
	launch launchFlags
	mode   string
	why    bool
}

var filterAccessOpts filterAccessOptions

var filterAccessCmd = &cobra.Command{
	Use:   "access [flags] PATH...",
	Short: "Tell what a profile's rules give on each PATH: write, read or denied",
	Long: `Print "PATH: write", "PATH: read" or "PATH: denied" for each PATH, as the
rules of the profiles and of the path flags decide it. Nothing is started
and no PATH is opened: the answer is read from the rules a launch would
give its sandbox, here and now (a wildcard rule covers what exists now).
A writable path is readable too. A relative PATH is under the current
folder; a link is decided as the path it leads to as well.

--mode sets what every PATH must get: read (the default) or write. Exit
code: 0 when every PATH gets it, 1 when one does not, 2 for a usage error.
--why adds the rule that decides and where it is written.

Example:
  ateam filter access --profile dev/go ~/.ssh ./go.mod
  ateam filter access --profile dev/go --mode write ./build
  ateam filter access --profile dev/go --exclude ./secrets --why ./secrets/key`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		err := runFilterAccess(os.Stdout, &filterAccessOpts, args)
		var exit *ExitError
		if err == nil || errors.As(err, &exit) {
			return err
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return &ExitError{Code: 2}
	},
}

func runFilterAccess(w io.Writer, o *filterAccessOptions, paths []string) error {
	if o.mode != sandboxpolicy.AccessRead && o.mode != sandboxpolicy.AccessWrite {
		return fmt.Errorf("--mode %s: expected read or write", o.mode)
	}
	policy, err := probePolicy(&o.launch)
	if err != nil {
		return err
	}
	if !policy.Sandboxed() {
		fmt.Fprintln(os.Stderr, "ateam filter access: these profiles start no sandbox, so nothing enforces the answers below; add --profile sandbox/nono/open or sandbox/ateam-fence/open")
	}
	refused := false
	for _, path := range paths {
		access, rule := policy.Access(flagPath(path))
		line := path + ": " + access
		if o.why {
			line += "  (" + accessWhy(policy, rule) + ")"
		}
		fmt.Fprintln(w, line)
		refused = refused || access == sandboxpolicy.AccessDenied || o.mode == sandboxpolicy.AccessWrite && access != sandboxpolicy.AccessWrite
	}
	if refused {
		return &ExitError{Code: 1}
	}
	return nil
}

// accessWhy names the rule that decided an access: its path and where it
// is written, or for no rule what decides without one.
func accessWhy(p *sandboxpolicy.Policy, rule sandboxpolicy.Rule) string {
	switch {
	case rule.Path != "":
		why := rule.Path + ", " + rule.Source
		if rule.Reason != "" {
			why += ": " + rule.Reason
		}
		return why
	case p.ReadRoot != "":
		return "no rule names it, reading is " + p.ReadRoot + " by default, " + p.ReadRootBy
	}
	return "no rule names it"
}

func init() {
	addLaunchFlags(filterAccessCmd, &filterAccessOpts.launch)
	filterAccessCmd.Flags().StringVar(&filterAccessOpts.mode, "mode", sandboxpolicy.AccessRead, "what every PATH must get for exit code 0: read or write")
	filterAccessCmd.Flags().BoolVar(&filterAccessOpts.why, "why", false, "add the rule that decides each PATH")
	filterCmd.AddCommand(filterAccessCmd)
	filterShowCmd.Flags().BoolVar(&filterShowPaths, "paths", false, "print the absolute paths the filter resolves to")
	filterCmd.AddCommand(filterListCmd, filterShowCmd)
	rootCmd.AddCommand(filterCmd)
}
