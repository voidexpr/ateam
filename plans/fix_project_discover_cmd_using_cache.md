# `project.discover_cmd` and `.ateam/cache/`: investigation

Status, 2026-11-25: notes for later. Nothing is changed. Written while specifying the command broker (`plans/feature_command_broker.md`), when the question came up why a sandboxed agent can write `.ateam/cache/`.

"Found" below means read in the code or the git history on `6ccb776`. "Not known" means no record was found; the owner may remember.

## The question

A sandboxed launch closes the project's `.ateam/` except `runtime/`, `shared/`, `prompts/`, `cache/` and `.gitignore` (`ateamOpen` in `internal/sandboxpolicy/policy.go`). The comment there gives one reason for `cache/`: "the test scripts a role generates". That role is `project.discover_cmd`.

- Why does that role write to `cache/` and not to `runtime/`?
- Why does it produce shell scripts?
- Who runs those scripts: an agent during its run, or ateam before or after a run?
- If ateam runs them: what sandbox policy applies to scripts ateam runs around an agent?

## What was found

### The role

- `defaults/prompts/report/project.discover_cmd.prompt.md`. Added in `456dc30` (2026-05-15), "off" in `defaults/ateam.hcl`, and `auto_setup` leaves it off unless asked.
- It is a report role that also writes two files: `.ateam/cache/test_quick.sh` and `.ateam/cache/tests_all.sh`. The prompt says so itself: "This role is **active**: it writes files. That overrides the default read-only posture".
- The agent must also run both scripts once before it writes its report ("Verify both run").
- The report has a "Command Guide" table that tells readers which script to run for which change.

### Who runs the scripts

- **No Go code names them.** `test_quick` and `tests_all` appear in no file under `cmd/` or `internal/`. ateam never runs them, never reads them, never passes them to an agent.
- **No other prompt names them.** Only the role's own prompt, `ROLES.md` (generated from its description) and the sandboxing design file.
- So today they run in two cases only: the discover agent itself, to verify them, and whoever reads the report and follows its table (a person, or an agent that was given the report).
- The sandboxing design file says "later runs execute" them (`plans/feature_sandboxing_and_attended_agents.md`, "Where profiles live"). That describes the intent of the prompt, not something the code does.

They are not pre or post scripts. ateam has no such mechanism for agents:

- The only script ateam runs around a run is `precheck`, for `docker` and `docker-exec` containers (`ContainerConfig.Precheck`, `ISOLATION.md` "Precheck scripts"). It runs on the host, outside any sandbox, before the agent, and its purpose is to start the container.
- There is no post-run script.

### Why `cache/` and not `runtime/`

Not known: the commit message says what the role writes, not why there. What the code suggests:

- `runtime/<exec_id>/` is per run. On success the runner copies its files to the action's canonical folder (`promoteRuntimeFiles`, DEV.md "runner contract"). A report role's files land beside its report, under a path that depends on the role.
- The scripts are meant to be called by later agents at a fixed path, and to `cd "$(dirname "$0")/../.."` to the project root. A per-run folder gives neither.
- The plan written two days earlier, `plans/feature_test_auto_discovery.md` (2026-05-13), puts its own outputs in `.ateam/cache/test_discovery/` (`commands.md`, `detector.sh`, a baseline hash). The role looks like a first, smaller version of that plan, and took the folder from it.
- `cache/` is in `.ateam/.gitignore`, so the scripts are local to one checkout and can be regenerated.

### Why shell scripts

Not known either. The plan above asks for a `commands.md` (text fed to coding tasks) and a detector script. The role instead writes two runnable scripts. Possible reasons, to confirm:

- One fixed command for every project: an agent is told "run `.ateam/cache/test_quick.sh`" whatever the project's tooling is.
- The agent can verify a script by running it; it cannot verify a paragraph of advice.
- A script can take a path argument and hide the framework's own flags.

What a script adds over a line in a report: nothing ateam uses today. The same content as data (a `commands` table in the report, or `test_quick = ["make", "test"]` in `ateam.hcl`) would need no writable folder.

### What else is in `.ateam/cache/`

This matters more than the role: the folder is open to every sandboxed session, read and write, and holds things ateam itself relies on.

| Entry | Written by | Read or run by | Concern when a session can write it |
|---|---|---|---|
| `bin/ateam` | ateam (`root.EnsureCLIShim`): a link to the running binary | Agents, through `PATH`, to call `ateam` | A session can replace the link. The next run of any agent in the project, sandboxed or not, then runs the replacement as `ateam` |
| `tmux/exec-N.sock` | ateam, for the `codex-tmux` agent | ateam and the agent | Another run's socket is reachable |
| `serve.port` | `ateam serve` | `ateam serve` | Low: a port number |
| `migrated/` | The migration script | Nobody | Old configuration files, readable |
| `test_quick.sh`, `tests_all.sh` | The discover agent | Agents and people | A session can rewrite a script that a later, less restricted run executes |

Not checked: whether `EnsureCLIShim` repairs a replaced link at the next launch (it compares the link's target, so probably yes for a link, not for a regular file put in its place), and whether an unsandboxed run in the same project puts that folder first in `PATH`.

## What this means for sandboxing

- `cache/` mixes three kinds of content: what ateam keeps for itself (`serve.port`, `migrated/`, the tmux sockets), what agents execute (`bin/ateam`), and what one role produces for other agents (the scripts). Only the last needs a session to write there, and only for one role that is off by default.
- An agent-writable file that other runs execute is the same shape as a git hook: planted in a restricted run, executed in a wider one. `.git/hooks` is read-only for that reason.
- The scripts are the reason `cache/` is open as a whole. Without them, `cache/` could be closed and `bin/` opened read-only.

## Options, not decided

For the role:

1. **Data, not scripts.** The role reports the commands (a table in its report, or a block ateam writes into `ateam.hcl` after review). ateam passes them to coding prompts. No writable folder, nothing executable. Closest to the auto-discovery plan's `commands.md`.
2. **Scripts through `runtime/`.** The role writes them to its `runtime/<exec_id>/`; ateam promotes them, outside the sandbox, to a fixed place that sessions can read and run but not write.
3. **Keep the scripts where they are**, and give write access to `cache/` only to that role (a profile for the role), read-only for everyone else.

For the folder, whatever the role does:

4. Split it: `state/` for what only ateam uses (also where the command broker wants its socket and log), a read-only place for `bin/ateam`, and `cache/` for what is safe to lose.
5. Or keep one folder and open it entry by entry in the policy, as `.ateam/` itself is.

## Pre and post scripts, if ateam supports them

Nothing exists beyond `precheck`. If scripts around a run are added (set up a database before, collect results after, run the discovered tests as a gate), the questions to settle first:

- **Who wrote the script.** One from the user's configuration is as trusted as the profile. One an agent wrote (the discover scripts, a detector script) is the agent's code and must not run with more access than the agent had.
- **Where it runs.** Three choices: inside the same sandbox as the agent (the rules already cover it, and it cannot do what the agent could not); in a sandbox of its own with its own profile (a pre script that starts a service needs more than the agent, a post script that only reads results needs less); or outside, like `precheck` today.
- **Outside is the command broker's case.** A script ateam runs unsandboxed around a sandboxed run is an outside command that ateam calls instead of the agent. It should come from the same list (`outside_commands`), be logged the same way, and carry the same warning when the session can write the script.
- **Fail closed.** A script that cannot run under the profile it is given is an error that names it, not a silent skip, as for every other rule.
- **The detector of the auto-discovery plan** is an agent-written script that ateam would run before every command. Under the points above it runs inside a sandbox, read-only on the project, with no network: it only hashes files.

## To find out

- From the owner: why scripts instead of a commands file, and whether any project uses the role today.
- Whether `.ateam/cache/bin` is in the `PATH` of unsandboxed runs, and what `EnsureCLIShim` does with a regular file at the link's place.
- Which agents need `cache/tmux/` reachable from inside a sandbox (`codex-tmux` under nono or fence is not known to have been run).
- Whether closing `cache/` breaks anything else: run the probes and an unattended run with `cache` removed from `ateamOpen`.
