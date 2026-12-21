package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ateam/internal/runtime"
	"github.com/ateam/internal/sandboxpolicy"
	"github.com/spf13/cobra"
)

var (
	profileShowFlags   launchFlags
	profileShowLaunch  string
	profileSaveFlags   launchFlags
	profileExportFlags launchFlags
	profileSaveProject bool
	profileSaveForce   bool
	profileSaveName    string
	profileExportOut   string
)

var profileCmd = &cobra.Command{
	Use:   "profile",
	Short: "List, inspect, save and export profiles",
}

var profileListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the profiles of every config layer",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		_, _, layers, err := launchPlaces()
		if err != nil {
			return err
		}
		cfg, err := runtime.Load(layers)
		if err != nil {
			return err
		}
		names := make([]string, 0, len(cfg.Profiles))
		for name := range cfg.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			p := cfg.Profiles[name]
			var parts []string
			if p.Agent != "" {
				parts = append(parts, "agent="+p.Agent)
			}
			if p.Container != "" {
				parts = append(parts, "container="+p.Container)
			}
			if len(p.Use) > 0 {
				parts = append(parts, "use="+strings.Join(p.Use, ","))
			}
			if p.HasPolicy() {
				parts = append(parts, fmt.Sprintf("rules=%d", p.FilterRules()+len(p.Domains)+len(p.DenyDomains)+len(p.Listen)))
			}
			fmt.Printf("%-24s %s\n", name, strings.Join(parts, " "))
		}
		return nil
	},
}

var profileShowCmd = &cobra.Command{
	Use:   "show [NAME|FILE]...",
	Short: "Show a composed profile and where each value comes from",
	Long: `Show what a launch with the same profiles and flags gets, in the same
sections every time, each value with the profile it comes from: the
profiles used, files, network, VM, outside commands, sockets and system
services, environment, what each kind of launch adds (chat, an unattended
run), and the warnings. More than a few paths of one profile are counted.

--launch run|shell|chat|exec shows exactly what that command gets, with
what it adds in its place in the sections: chat adds the agent's files
and hosts and the clipboard, exec (and every unattended run) the agent's
files and hosts and the run's output folder.

--full lists every rule instead: the read and the write filter combined
from every profile used (each rule as written), then the rules as the
sandbox backend gets them. The rules that describe what the sandbox does
on its own (the native profiles) are listed apart: they are not sent to
it. When the installed backend is not the version they were taken from, a
warning names both versions.

Example:
  ateam profile show sandbox/nono/open dev/go
  ateam profile show myproject --write ~/tmp/scratch
  ateam profile show myproject --launch chat
  ateam profile show myproject --full`,
	RunE: func(cmd *cobra.Command, args []string) error {
		profileShowFlags.profiles = append(args, profileShowFlags.profiles...)
		grantDir, _, layers, err := launchPlaces()
		if err != nil {
			return err
		}
		cfg, composed, _, err := composeLaunch(&profileShowFlags, layers)
		if err != nil {
			return err
		}
		prof, _, _, err := cfg.ResolveComposed(composed)
		if err != nil {
			return err
		}
		// The launch planned below loads the configuration again: it
		// reads the wildcard rules against the same listings.
		profileShowFlags.walks = cfg.Walks()
		// The backend view needs a command; the shell stands in for one.
		mode := modeShell
		if profileShowLaunch != "" {
			var ok bool
			if mode, ok = launchModes[profileShowLaunch]; !ok {
				return fmt.Errorf("--launch %q: want run, shell, chat or exec", profileShowLaunch)
			}
		}
		var command []string
		if mode == modeRun {
			command = []string{"true"}
		}
		plan, err := planLaunch(&profileShowFlags, mode, command)
		if err == nil {
			prof = plan.prof // with what this kind of launch adds
		}
		if err == nil && plan.policy != nil && !profileShowFlags.full {
			plan.summarize(os.Stdout)
			if profileShowLaunch == "" {
				var extra []string
				if env, _ := lookupEnv(); env != nil && env.Config != nil {
					extra = env.Config.SandboxExtra.AllowDomains
				}
				plan.summarizeByLaunch(os.Stdout, extra)
			}
			plan.summarizeWarnings(os.Stdout)
			fmt.Println("\n--full lists every rule, as written and as the sandbox gets it.")
			return nil
		}
		printComposedProfile(os.Stdout, prof)
		filters := printCombinedFilters(os.Stdout, cfg, prof, grantDir)
		if err != nil || plan.policy == nil {
			// The launch summary, which lists them, is not printed.
			if filters != nil && len(filters.Flags)+len(filters.Replaced)+len(filters.Warnings)+len(filters.Expansions) > 0 {
				fmt.Println()
				printWildcards(os.Stdout, filters.Expansions, filters.Walk, true)
				printFilterNotes(os.Stdout, filters.Flags, filters.Replaced, filters.Warnings)
			}
		}
		if err != nil {
			fmt.Printf("\nnot launchable: %v\n", err)
			return nil
		}
		fmt.Println()
		plan.print(os.Stdout, true)
		return nil
	},
}

func printComposedProfile(w io.Writer, p *runtime.ProfileConfig) {
	fmt.Fprintf(w, "profile %s\n", p.Name)
	scalar := func(attr, value string) {
		if value != "" {
			fmt.Fprintf(w, "  %-10s %s  (%s)\n", attr, value, p.Origin(attr))
		}
	}
	if len(p.Use) > 1 {
		fmt.Fprintf(w, "  %-10s %s\n", "composes", strings.Join(p.Use, ", "))
	}
	if len(p.LeftOut) > 0 {
		fmt.Fprintf(w, "  %-10s %s  (for another system than %s)\n", "left out", strings.Join(p.LeftOut, ", "), runtime.HostOS)
	}
	scalar("agent", p.Agent)
	scalar("container", p.Container)
	scalar("model", p.Model)
	scalar("effort", p.Effort)
	scalar("max_budget_usd", p.MaxBudgetUSD)
	scalar("ateam_files", p.AteamFiles)
	if len(p.Command) > 0 {
		fmt.Fprintf(w, "  %-10s %s  (%s)\n", "command", shellJoin(p.Command), p.Origin("command"))
	}
	list := func(attr string, entries []string) {
		for _, entry := range entries {
			fmt.Fprintf(w, "  %-10s %s  (%s)\n", attr, entry, p.EntryOrigin(attr, entry))
		}
	}
	list("domains", p.Domains)
	list("deny_domains", p.DenyDomains)
	list("listen", p.Listen)
	list("mac_services", p.Services)
	list("mac_sysctls", p.Sysctls)
	list("mac_system_info", p.SystemInfo)
	list("sockets", p.Sockets)
	list("env", p.Env)
	for _, v := range p.VMs {
		fmt.Fprintf(w, "  %-10s %s  (%s)\n", "vm", v.Name, p.Origin("vm."+v.Name))
		for _, attr := range []struct {
			name    string
			entries []string
		}{{"mounts", v.Mounts}, {"domains", v.Domains}, {"deny_domains", v.DenyDomains}, {"domain_profiles", v.DomainProfiles}, {"ports", v.Ports}} {
			for _, entry := range attr.entries {
				fmt.Fprintf(w, "  %-10s   %s %s\n", "", attr.name, entry)
			}
		}
	}
	list("outside_commands", p.OutsideCommands)
}

// stampsText names the backends the native rules of a launch were taken
// from: "nono 0.82.0 on darwin".
func stampsText(stamps []sandboxpolicy.BackendStamp) string {
	var out []string
	for _, s := range stamps {
		if text := s.Software + " " + s.Version + " on " + s.System; !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return strings.Join(out, ", ")
}

// printCombinedFilters prints the read and the write filter of a profile,
// combined from every profile it uses and the launch's own rules: each
// rule as written, with where it is written. The lines are filter syntax.
// It returns the filters, nil when they do not resolve.
func printCombinedFilters(w io.Writer, cfg *runtime.Config, p *runtime.ProfileConfig, grantDir string) *sandboxpolicy.ResolvedFilters {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(w, "\nfilters: %v\n", err)
		return nil
	}
	filters, err := cfg.FilterSource().Resolve(launchFilters(p), grantDir, home)
	if err != nil {
		fmt.Fprintf(w, "\nfilters: %v\n", err)
		return nil
	}
	for _, side := range []struct {
		name    string
		root    *sandboxpolicy.FilterRule
		rules   []sandboxpolicy.FilterRule
		backend []sandboxpolicy.FilterRule
	}{{"read_filter", filters.ReadRoot, filters.Read, filters.BackendRead}, {"write_filter", filters.WriteRoot, filters.Write, filters.BackendWrite}} {
		// The rule on "/" first: it says what holds where no other rule does.
		if side.root != nil {
			side.rules = append([]sandboxpolicy.FilterRule{*side.root}, side.rules...)
		}
		if len(side.rules)+len(side.backend) == 0 {
			continue
		}
		width := 0
		for _, rule := range slices.Concat(side.rules, side.backend) {
			width = max(width, len(rule.Written))
		}
		fmt.Fprintf(w, "\n%s, combined (./ is %s)\n", side.name, grantDir)
		for _, rule := range side.rules {
			// What a wildcard matched is listed with the launch summary.
			if !rule.Expanded {
				fmt.Fprintf(w, "  %-*s  # %s\n", width, rule.Written, rule.Source)
			}
		}
		for _, e := range filters.Expansions {
			if e.InRead == (side.name == "read_filter") {
				fmt.Fprintf(w, "  %-*s  # %s, expanded at launch: %d paths now\n", width, e.Rule, e.Source, len(e.Paths))
			}
		}
		if len(side.backend) > 0 {
			fmt.Fprintf(w, "  # what the sandbox does on its own (%s): not sent to it\n", stampsText(filters.Stamps))
			for _, rule := range side.backend {
				fmt.Fprintf(w, "  %-*s  # %s\n", width, rule.Written, rule.Source)
			}
		}
	}
	return filters
}

var profileSaveCmd = &cobra.Command{
	Use:   "save NAME|FILE.hcl [flags] [-- AGENT_ARG...]",
	Short: "Save a profile built from flags",
	Long: `Write a profile that uses the profiles given with --profile and adds the
agent, model, paths, domains and command given, and the agent's arguments
after -- as its agent_extra_args. Nothing is launched. A path flag becomes
a line of the profile's read_filter or write_filter, with its absolute
path: an override line when it replaces a rule of the profiles used.

The file goes to the user's ateam directory (profiles/NAME.hcl), which a
sandboxed command cannot reach, or with --in-project to the project's
.ateam/profiles/. A target ending in .hcl is the file itself, its profile
named after the file or --name: load it with --profile FILE.hcl.

Replace "chat" in a chat command line with "profile save TARGET" to save it:
  ateam profile save myproject --profile sandbox/nono/open,dev/go --write ~/SyncDatabox/dotfiles
  ateam chat --profile myproject
  ateam profile save ../myproject.hcl --profile sandbox/nono/open,dev/go -- --name foobar
  ateam chat --profile ../myproject.hcl`,
	Args: func(cmd *cobra.Command, args []string) error {
		dash := cmd.ArgsLenAtDash()
		if dash == -1 {
			return cobra.ExactArgs(1)(cmd, args)
		}
		if dash != 1 {
			return fmt.Errorf("save takes one NAME or FILE.hcl, then the agent's arguments after --")
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		profileSaveFlags.agentArgs = args[1:]
		return saveProfile(args[0], &profileSaveFlags)
	},
}

func hclList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// filterLines returns the path flags as the lines of a saved profile's
// read filter and write filter. A flag that replaced a rule of the
// profiles used is an override line; another is a plain rule, so the
// profile draws no "overrides nothing" warning.
func filterLines(flags []sandboxpolicy.AppliedFlag) (read, write []string) {
	home, _ := os.UserHomeDir()
	line := func(override bool, keyword, path string) string {
		if home != "" && sandboxpolicy.Within(path, home) {
			path = "~" + path[len(home):]
		}
		if override {
			keyword = "override " + keyword
		}
		return keyword + " " + path
	}
	for _, flag := range flags {
		switch flag.Kind {
		case sandboxpolicy.LaunchRead:
			read = append(read, line(flag.InRead, "include", flag.Path))
		case sandboxpolicy.LaunchWrite:
			write = append(write, line(flag.InWrite, "include", flag.Path))
		case sandboxpolicy.LaunchExclude:
			read = append(read, line(flag.InRead, "exclude", flag.Path))
			if flag.InWrite {
				write = append(write, line(true, "exclude", flag.Path))
			}
		}
	}
	return read, write
}

// profileHCL renders one profile block from launch flags. flags are the
// path flags as the filters of the launch resolved them.
func profileHCL(name, ref string, f *launchFlags, flags []sandboxpolicy.AppliedFlag) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// Saved by `ateam profile save`. Edit freely: see `ateam profile show %s`.\n", ref)
	fmt.Fprintf(&b, "profile %s {\n", strconv.Quote(name))
	attr := func(key string, items []string) {
		if len(items) > 0 {
			fmt.Fprintf(&b, "  %-7s = %s\n", key, hclList(items))
		}
	}
	scalar := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "  %-7s = %s\n", key, strconv.Quote(value))
		}
	}
	filter := func(key string, lines []string) {
		if len(lines) > 0 {
			fmt.Fprintf(&b, "  %s = <<-EOF\n    %s\n  EOF\n", key, strings.Join(lines, "\n    "))
		}
	}
	attr("use", f.profiles)
	scalar("agent", f.agent)
	scalar("model", f.model)
	attr("agent_extra_args", f.agentArgs)
	read, write := filterLines(flags)
	filter("read_filter", read)
	filter("write_filter", write)
	attr("domains", f.domains)
	attr("deny_domains", f.denied)
	attr("listen", f.listen)
	attr("sockets", f.sockets)
	attr("outside_commands", f.outside)
	attr("command", strings.Fields(f.command))
	b.WriteString("}\n")
	return b.String()
}

// saveProfile writes the profile of a launch's flags to target: a profile
// name, saved under a layer's profiles/, or a FILE.hcl, the profile named
// after the file.
func saveProfile(target string, f *launchFlags) error {
	name, file := target, ""
	if strings.HasSuffix(target, ".hcl") {
		if profileSaveProject {
			return fmt.Errorf("--in-project saves by name, not to a file: %s", target)
		}
		abs, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		name, file = strings.TrimSuffix(filepath.Base(abs), ".hcl"), abs
	}
	if profileSaveName != "" {
		if file == "" {
			return fmt.Errorf("--name names the profile of a FILE.hcl target; %s is already a name", target)
		}
		name = profileSaveName
	}
	if name == "" || strings.ContainsAny(name, " \t\n\"") {
		return fmt.Errorf("profile name %q: no spaces or quotes", name)
	}
	if _, files, err := splitProfileArgs(f.profiles); err != nil {
		return err
	} else if len(files) > 0 {
		return fmt.Errorf("a saved profile uses profiles by name, not by file: %s", files[0])
	}
	grantDir, projectDir, layers, err := launchPlaces()
	if err != nil {
		return err
	}
	// The path flags against the filters of the profiles used: what each
	// replaces decides how it is written.
	cfg, composed, _, err := composeLaunch(f, layers)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	filters, err := cfg.FilterSource().Resolve(launchFilters(&composed), grantDir, home)
	if err != nil {
		return err
	}
	dir := filepath.Join(homeDirFlag(), runtime.ProfilesSubdir)
	if profileSaveProject {
		if projectDir == "" {
			return fmt.Errorf("--in-project: no project here")
		}
		dir = filepath.Join(projectDir, runtime.ProfilesSubdir)
	}
	dest, ref := filepath.Join(dir, strings.ReplaceAll(name, "/", "_")+".hcl"), name
	if file != "" {
		dir, dest, ref = filepath.Dir(file), file, file
	}
	if _, err := os.Stat(dest); err == nil && !profileSaveForce {
		return fmt.Errorf("%s exists; --force replaces it", dest)
	}
	// Check the profile in a scratch file before it lands where every
	// later launch loads it.
	tmp := dest + ".part"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, []byte(profileHCL(name, ref, f, filters.Flags)), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if cfg, err = loadProfileFile(layers, tmp, name); err != nil {
		return err
	}
	if file != "" {
		warnProfileOverrides(cfg, tmp, dest)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	fmt.Printf("saved %s\n", dest)
	return nil
}

var profileExportCmd = &cobra.Command{
	Use:   "export [NAME|FILE]... --out DIR",
	Short: "Write a profile as its sandbox backend's own config, usable without ateam",
	Long: `Write the backend profile of a launch, a script with the command line and
a list of every rule with its origin. The files reference nothing of
ateam: edit them, or run ateam itself under them.

Example:
  ateam profile export myproject --out ~/sandboxes/myproject
  ~/sandboxes/myproject/run.sh make test
  ateam profile export myproject --backend ateam-fence --out ~/sandboxes/myproject-fence`,
	RunE: func(cmd *cobra.Command, args []string) error {
		profileExportFlags.profiles = append(args, profileExportFlags.profiles...)
		return exportProfile(&profileExportFlags, profileExportOut)
	},
}

func exportProfile(f *launchFlags, out string) error {
	if out == "" {
		return fmt.Errorf("--out DIR is required")
	}
	out, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	plan, err := planLaunch(f, modeShell, nil)
	if err != nil {
		return err
	}
	if plan.policy == nil {
		return fmt.Errorf("profile %q has no sandbox backend to export (container %q)", plan.prof.Name, plan.container.Name)
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	fence := plan.container.Type == runtime.ContainerTypeFence
	if only := plan.policy.ProxyOnly(); fence && len(only) > 0 {
		fmt.Fprintf(os.Stderr, "ateam: run.sh does not reach %s: the fence command's own proxy takes no port and no address, only ateam's does (the ateam fence-exec command printed below)\n", strings.Join(only, ", "))
	}
	profileName := "profile.json"
	if fence {
		profileName = "fence.json"
	}
	profileFile := filepath.Join(out, profileName)
	plan.argv = []string{"true"}
	argv, err := plan.wrapped(context.Background(), profileFile)
	if err != nil {
		return err
	}
	prefix := argv[:len(argv)-1] // without the stand-in command
	run := "exec " + shellJoin(prefix)
	if fence {
		// Without ateam the file is run by the fence command; the prefix
		// printed below runs it with the fence built into ateam.
		run = "cd " + shellJoin([]string{plan.policy.WorkDir}) + " && exec " + shellJoin(sandboxpolicy.FenceCLIPrefix(profileFile, sandboxpolicy.FenceExposures(plan.policy, goruntime.GOOS)))
	}
	script := "#!/bin/sh\n# Runs a command under " + profileFile + ", without ateam.\n# Usage: run.sh COMMAND [ARG]...\n" + run + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(out, "run.sh"), []byte(script), 0o700); err != nil {
		return err
	}
	var rules strings.Builder
	fmt.Fprintf(&rules, "# Rules of profile %s\n\nGenerated by `ateam profile export`. Rules marked `ateam` protect ateam's own files; remove or add entries in %s by hand.\n\n```\n", plan.prof.Name, profileName)
	plan.showPaths = true
	plan.describe(&rules)
	rules.WriteString("```\n")
	if len(plan.policy.Expansions) > 0 {
		fmt.Fprintf(&rules, "\nThe profile has wildcard rules. %s holds what they matched when it was exported (%s): a path created since is not covered. Export again to refresh it.\n",
			profileName, time.Now().Format("2006-01-02 15:04"))
		fmt.Printf("note: %s holds the expansion of the profile's wildcard rules at this moment (%d paths): a path created later is not covered\n", profileName, plan.policy.Walk.Paths)
	}
	if err := os.WriteFile(filepath.Join(out, "RULES.md"), []byte(rules.String()), 0o600); err != nil {
		return err
	}
	fmt.Printf("wrote %s: %s, run.sh, RULES.md\n\n%s COMMAND [ARG]...\n", out, profileName, shellJoin(prefix))
	return nil
}

func init() {
	addLaunchFlags(profileShowCmd, &profileShowFlags)
	addFullFlag(profileShowCmd, &profileShowFlags, "")
	profileShowCmd.Flags().StringVar(&profileShowLaunch, "launch", "", "show exactly what one kind of launch gets: run, shell, chat or exec (an unattended run)")
	addLaunchFlags(profileSaveCmd, &profileSaveFlags)
	profileSaveCmd.Flags().StringVar(&profileSaveFlags.command, "command", "", "command the profile saves for `ateam run` (split on spaces)")
	profileSaveCmd.Flags().BoolVar(&profileSaveProject, "in-project", false, "save into the project's .ateam/profiles/ instead of the user's")
	profileSaveCmd.Flags().BoolVar(&profileSaveForce, "force", false, "replace an existing file")
	profileSaveCmd.Flags().StringVar(&profileSaveName, "name", "", "name of the profile saved to a FILE.hcl, instead of the file's base name")
	addLaunchFlags(profileExportCmd, &profileExportFlags)
	profileExportCmd.Flags().StringVar(&profileExportOut, "out", "", "directory to write into")
	profileExportCmd.Flags().StringVar(&profileExportFlags.backend, "backend", "", "sandbox backend to export for, instead of the profile's: nono or ateam-fence")
	profileCmd.AddCommand(profileListCmd, profileShowCmd, profileSaveCmd, profileExportCmd)
	rootCmd.AddCommand(profileCmd)
}
