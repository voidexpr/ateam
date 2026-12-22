package cmd

import (
	"github.com/spf13/cobra"
)

var (
	runFlags   launchFlags
	shellFlags launchFlags
	chatFlags  launchFlags
)

var runCmd = &cobra.Command{
	Use:   "run [flags] [-- COMMAND [ARG]...]",
	Short: "Run a command under a profile's sandbox",
	Long: `Run a command with the file and network access of the composed profile.

The command is the profile's saved 'command' with the arguments after --
appended, or, when the profile saves none, the command given after --.
--command replaces the saved command for this launch.

--read, --write and --exclude add a path to the profile's filters for this
launch, replacing the opposite rule on exactly that path. A relative path
is under the current folder. --dry-run prints what the launch gets, by
sections; with --full, every rule, the absolute path each flag resolved
to and the rules it replaced.

Four sandbox profiles per backend (BACKEND is nono or ateam-fence):
  sandbox/BACKEND/native   the sandbox as it comes, no file rule of ateam's
  sandbox/BACKEND          the closed starting point: reading closed by
                           default, nothing writable
  sandbox/BACKEND/project  built on it: the folder of the launch readable
                           and writable, git's configuration readable,
                           nothing else of the home. Add dev/go and the
                           like for a toolchain
  sandbox/BACKEND/open     built on it: the home readable except secrets
                           and private files, the folder of the launch
                           writable
"Closed by default" is the rule 'exclude /' of the read filter: with it,
only what a rule includes is readable. A read include alone closes nothing.

A profile whose rules its container cannot enforce is refused.

Example:
  ateam run --profile sandbox/nono/open,dev/go -- make test
  ateam run --profile sandbox/nono/project,dev/go -- go test ./...
  ateam run --profile build -- -run TestFoo
  ateam run --profile build --command "make lint"
  ateam run --profile sandbox/nono/open --dry-run -- true`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLaunch(&runFlags, modeRun, args)
	},
}

var shellCmd = &cobra.Command{
	Use:   "shell [flags] [-- ARG]...",
	Short: "Open your shell under a profile's sandbox",
	Long: `Open $SHELL with the file and network access of the composed profile:
what an agent started with the same profile could reach.

Example:
  ateam shell --profile sandbox/nono/open,dev/go`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLaunch(&shellFlags, modeShell, args)
	},
}

var chatCmd = &cobra.Command{
	Use:   "chat [flags] [-- AGENT_ARG...]",
	Short: "Start an attended agent session under a profile",
	Long: `Start the profile's agent (the default agent when it names none, --agent
to pick another) in this terminal, with your own agent configuration.
--model, or the profile's model, is passed to the agent. Arguments after -- go to the
agent.

Under a sandbox backend the agent/<type> profile is added (the agent's own
files and API hosts), and Claude's own sandbox is turned off for the launch.
On macOS the clipboard is open too (--no-clipboard closes it).

Example:
  ateam chat --profile sandbox/nono/open,dev/go
  ateam chat --profile myproject -- --continue
  ateam chat --profile sandbox/ateam-fence/open --agent codex --model gpt-6-astra`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLaunch(&chatFlags, modeChat, args)
	},
}

func init() {
	for cmd, flags := range map[*cobra.Command]*launchFlags{runCmd: &runFlags, shellCmd: &shellFlags, chatCmd: &chatFlags} {
		addLaunchFlags(cmd, flags)
		cmd.Flags().BoolVar(&flags.dryRun, "dry-run", false, "print what the launch gets and its command line, run nothing")
		addFullFlag(cmd, flags, "with --dry-run, ")
		cmd.Flags().BoolVar(&flags.reportAllowed, "report-allowed", false, "debugging, macOS under ateam-fence: open every system service (Mach), system value and kind of system information for this launch, and have macOS log each one used; to find what a tool asks for when its refusal is not logged")
		// Everything after the first argument belongs to the command.
		cmd.Flags().SetInterspersed(false)
		rootCmd.AddCommand(cmd)
	}
	chatCmd.Flags().BoolVar(&chatFlags.noClipboard, "no-clipboard", false, "macOS: keep the clipboard closed, which a chat opens by default")
	runCmd.Flags().StringVar(&runFlags.command, "command", "", "command to run instead of the profile's saved one (split on spaces)")
}
