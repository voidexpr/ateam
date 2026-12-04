package cmd

import (
	"fmt"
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

func init() {
	filterShowCmd.Flags().BoolVar(&filterShowPaths, "paths", false, "print the absolute paths the filter resolves to")
	filterCmd.AddCommand(filterListCmd, filterShowCmd)
	rootCmd.AddCommand(filterCmd)
}
