# Running ateam's own tests from `ateam chat`

Found on 2026-12-17, the first time ateam's tests were run by an agent started
with `ateam chat --profile ateam-dev` (`sandbox/ateam-fence/project`, `dev/go`).
Until these are fixed the agent is started with `claude-sandbox.sh` instead.

Decided on 2026-12-18: moving ateam's own development to `ateam chat
--profile ateam-dev` waits. Items 1 to 5 were done as refactoring of the
tests (low-hanging fruit); what is left for the move is under Open.

State of `make test` from that chat:

| When | Failing tests |
|---|---|
| Before any change | 33 |
| After the two fixes below | 26, in three packages |

## Done

### 1. Ctrl-C did not stop a command under `ateam run` (a bug of ateam, not of the tests)

Committed: a21b620 (2026-12-18).

- `runAttached` (`cmd/sandbox_launch.go`) called `signal.Ignore(SIGINT, SIGQUIT)` before it started the command.
- An ignored signal is inherited through `exec`. A command that installs no handler of its own could not be interrupted: `herdr-app check` hung and needed `kill -9`.
- Claude Code installs its own handler, which is why it never showed in a chat.
- Fix: ateam catches the two signals and drops them (`signal.Notify`), for the rest of its run. The command gets the default.
- Test: `TestRunAttachedLeavesInterruptToTheCommand` (`cmd/sandbox_launch_test.go`). Checked by hand under nono and ateam-fence (Ctrl-C at a terminal).

### 2. The `cmd` tests inherited the markers of the launch they ran in

Committed: 8b00442 (2026-12-18).

- `ATEAM_IN_SANDBOX=1`: no launch plans a sandbox (`plan.policy == nil`), and about 30 tests dereferenced it: nil pointer panics.
- `ATEAM_MODE=attended`: every agent resolves as attended.
- Fix: `TestMain` of `cmd/main_test.go` removed them; item 5 moved this into `internal/testenv`.

### 3. Tests that made their folders directly under `/tmp`

Items 3 to 5: committed together with this update of the plan (2026-12-18).

- `testenv.ShortTempDir(t, prefix)`: `/tmp` first, else `os.TempDir()`, resolved, removed with the test. It is the helper `cmd` and `internal/broker` each had a copy of.
- Used in every test that made a short folder for a socket: `cmd`, `broker`, `vm/lima`, `vmproxy/proxy` (which failed under `ateam-dev`), and `sandboxprobe`, `codex`, `tmuxctl` (which skipped).
- No test makes a folder under `/tmp` by name any more.

### 4. `TestFenceCommandLineDoesNotGrowWithThePaths` (`cmd/sandbox_fence_test.go`)

- fence writes its Seatbelt profiles under the per-user temporary folder (`getconf DARWIN_USER_TEMP_DIR`, `/var/folders/.../T/fence-profiles`), whatever `TMPDIR` says, and every fence sandbox denies writing there, so a sandboxed command cannot change another run's profile.
- The test starts no sandbox; it builds a command line, which writes a profile. Inside ateam-fence it cannot.
- Fix: the test skips, with the reason, when fence's error is a permission error. Opening the folder in `ateam-dev` would undo fence's protection.
- Not checked: the skip itself, which shows only inside a fence sandbox.

### 5. The launch variables, cleared for every package

- `testenv.LaunchEnv` and `testenv.ClearLaunchEnv()`: `ATEAM_IN_SANDBOX`, `ATEAM_IN_CONTAINER`, `ATEAM_MODE`, `ATEAM_BROKER`, `ATEAM_OUTSIDE_COMMAND`, `FENCE_SANDBOX`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME`. `TMPDIR` is kept: it is the sandbox's writable folder.
- `RunWithTempHome` clears them, so every `TestMain` that uses it does. New `TestMain` in `internal/agent`, `internal/container` and `internal/runner` (they read these variables); `internal/broker` calls `ClearLaunchEnv` in its own.
- `TestLaunchEnvNamesTheLaunchVariables` (`cmd/main_test.go`) checks the names against the constants of `sandboxpolicy`, `runtime`, `broker` and `agent`: `testenv` imports none of them.
- Preventive: with the variables set, `agent`, `container`, `runner` and `broker` passed before the change too.

### State on 2026-12-18

Run from Claude Code's own sandbox (Seatbelt, `TMPDIR=/tmp/claude-501`, `/tmp` writable), not from an ateam launch:

| Target | Result |
|---|---|
| `make test` | Passes; also with every variable of `LaunchEnv` set, to imitate a chat |
| `make test-race`, `fmt-check`, `check-tidy`, `check-docs`, `lint`, `deadcode` | Pass |
| `make test-cli` | Passes |
| `make test-sandbox-docker` | Passes (206 checks): Docker is reachable from that sandbox |
| `SANDBOX_PROBE_DRY_RUN=1 make test-sandbox` | Passes |
| `make vuln` | Could not run there until 2026-12-19: see "Go's TLS in Claude Code's sandbox" below. Passes since |

Not verified: `make test` from `ateam chat --profile ateam-dev`, where `/tmp` is not writable (item 3's fallback) and fence's profile folder is closed (item 4's skip).

### Found while doing items 3 to 5

- **The analysis tools must be built with the Go of `go.mod`.** `7adb9d3` moved `go.mod` to `go 1.27.5`; `golangci-lint` (Homebrew), `govulncheck` (`~/go/bin`) and `deadcode` (`.cache/bin`), built with go1.26, then refused the module ("package requires newer Go version"), and `make run-ci` stopped at `lint`. Rebuilt by the owner. Since 2026-12-19 `scripts/go-tool.sh` finds each tool for `lint`, `vuln` and `deadcode`: the first in `PATH`, `.cache/bin` or `$GOPATH/bin` built with a Go no older than `go.mod`'s, else one installed into `.cache/bin` (DEV.md).
- **Go's TLS in Claude Code's sandbox.** Every HTTPS request of a Go program failed there with `x509: OSStatus -26276`: on macOS Go verifies certificates through the system's trust service (`com.apple.trustd.agent`), which that sandbox refuses by default. So no `go install`, no module download, no `make vuln`. Fixed on 2026-12-19 by the owner: `"enableWeakerNetworkIsolation": true` in the `sandbox` block `claude-sandbox.sh` generates (a project's `.claude/settings.local.json` was not enough: the launcher's `--settings` file has its own `sandbox` block). `make vuln` and `go install` then work from that sandbox. Not checked under ateam-fence: if `ateam-dev` refuses the same service, `make vuln` needs an outside command there.
- **`make vuln` passed without checking.** When it could not install `govulncheck` or reach its database, it printed "skipping" and exited 0, so a `make run-ci` without network looked clean. Since 2026-12-19 both cases fail, with govulncheck's or go's own message; so does `deadcode` when it cannot install itself, which skipped the same way.
- **fence's profile folder.** See item 4: `/var/folders/.../T/fence-profiles`, chosen from `DARWIN_USER_TEMP_DIR` and not `TMPDIR`, and closed to writing in every fence sandbox. Any test that builds a fence command line inside a fence sandbox meets it.
- **Tests that skipped instead of failing.** `sandboxprobe`, `codex` and `tmuxctl` skipped their socket tests when `/tmp` could not be written, so a run under `ateam-dev` looked better than it was. With `ShortTempDir` they run.

## Open

### 6. Targets that cannot run from the chat at all

By design (a sandbox does not nest, Lima VMs), listed here so the profile is complete:

| Target | From `ateam chat --profile ateam-dev` |
|---|---|
| `make test`, `make test-race`, `make run-ci` | Should pass now that items 3 to 5 are done. Not verified from the chat; `make vuln` may need an outside command (Go's TLS, above) |
| `make test-docker` | Through the outside command of `ateam-dev` (`@ current,capability/docker`). Not run in this session |
| `make test-sandbox-docker`, `make test-probe PROBE_RUNS="plain json compare linux"` | Need Docker reachable from the session: `capability/docker` is commented out in `ateam-dev`. `test-sandbox-docker` passes from Claude Code's sandbox, which reaches Docker |
| `make test-sandbox`, `test-sandbox-live`, `test-probe` (full), `test-thorough` | Only as `@ unsandboxed` outside commands (commented out in `ateam-dev`), or by the owner |
| `make test-vm` | The owner |

- `log show` refuses to run in a sandbox (`log: Cannot run while sandboxed`): the agent cannot read the system's log of refusals, which ISOLATION.md gives as the way to find a refused service. An outside command for one fixed `log show` line would do.

## Found on the way, not about the tests

Kept here so they are not lost. Each is a question of documentation or of a clearer message, not a bug.

Assessed on 2026-12-18, the simplest first:

| Item | Size | Where |
|---|---|---|
| A profile named by its block, not its file | Done 2026-12-19 (36ba572) | Every "unknown profile" error (`--profile`, `use`, `domain_profiles`) names a loaded `profiles/NAME.hcl` and the profiles it defines (`Config.unknownProfileHint`, `internal/runtime/profile_compose.go`) |
| An outside command with further arguments | Done 2026-12-19 (464a881) | When an entry without `*` has the first words of the command line, the broker says so (`broker.List.Exact`): a shim prints it before running the real program in place, a refusal adds it. An entry stays exact by default (below) |
| A built-in exclude closer than the user's include | Done 2026-12-20 (a8d31a2) | `Filters.closedUnder` (`internal/sandboxpolicy/filters.go`): one warning per include of the user's that holds excludes of built-in profiles, with `override include PATH` (or `--read PATH` for a flag). Shown by the launch summary, `--dry-run`, `profile show` |
| Links out of an included folder | Done 2026-12-20 (a8d31a2) | `Policy.noteLinksOut` (`policy.go`): for a folder under the home the user included, the links directly in it whose target the launch does not open. One level, no walk; the system's folders left out (their links lead where the backend's own profiles open) |
| A group `audio` in `mac_services` | Done 2026-12-21 (3a6e4d2) | `com.apple.audio.*`, and the built-in `capability/audio`. Under nono these services were open before (no group): closed now unless listed. With `speech` and `extensions` (2026-12-21) for `say`: `capability/speech` |
| `launchctl bootstrap` | Nothing to do | Stays refused |
| `log show` (Open, item 6) | Done 2026-12-20 (acbafbd) | `capability/dev-logs` gives `sandbox-refusals` on macOS. See below |

## State on 2026-12-21 (latest)

- Committed since 2026-12-20: a8d31a2 (the two launch notes: built-in exclude under an include, links out of an included folder), 3a6e4d2 (groups `audio`, `speech`, `extensions`, `preferences`; `capability/audio`, `capability/speech`; profile attribute `mac_system_info`; fence fork 30c80d5). fence fork (`~/SyncDatabox/projects/fence`, branch `fork`, pushed by the owner): 99d1124 `macos.systemInfo`, 30c80d5 a `mach.lookup` entry also allows the XPC service of that name.
- Checked: `say` heard under ateam-fence with `capability/speech` and the released fence; `make run-ci`, `make test-cli`, `make test-sandbox-docker`, `make test-sandbox` (33 ok; `nono chrome` fails, not judged: Chrome cannot bind its socket under nono) and `make test-sandbox-live` pass.
- Claude Code's sandbox (the owner's `claude-sandbox.sh`) now lets the sandbox targets out: `make test-sandbox`, `test-sandbox-live`, `test-probe`, `test-docker`, `test-vm` run from an agent session when the Bash command is exactly the target (no `cd` prefix, no redirect, no `&&`), `enableWeakerNetworkIsolation` lets Go reach TLS (`make vuln`, `go install`). The "cannot run from an agent's sandbox" notes above describe the state before.
- Open, in order of value:
  1. `sandbox-refusals` is too noisy (thousands of lines of other sandboxes): keep the refusals of the caller's own process tree (the broker knows the launch's processes); and an `allow`-report mode for debugging, since several refusals are not logged at all (see `capability/speech` below).
  2. Move fence's built-in macOS rules (the hard-coded block in `internal/sandbox/macos.go`: process, preferences, Mach list, IPC, IOKit, sysctls, ioctls) into profile rules ateam gives: the owner wants it ("much cleaner"), to be proposed before doing it.
  3. `capability/dev-logs` on Linux (`journalctl`, the journal's paths to check).
  4. The move of ateam's own development to `ateam chat --profile ateam-dev` (deferred by the owner).
- Untracked, the owner's: `plans/feature_wrap_sandbox_outside_command_safely.md` (not to be committed by Claude).

## State on 2026-12-20

- Committed since the last state: c884087 (a configuration that does not load stops a launch), 4d400db (`.ateam/filters` closed), dce37a3 (`{{VAR}}` in `env` and `outside_commands`), 76ab257 (`scripts/go-tool.sh`), 0896d18 (docs), be39cb1 (entry quoting), b8a525a (`os`), d47d774 (a shim's name in `ateam run`), acbafbd (`capability/dev-logs`).
- Checked in the owner's terminal: `make test-sandbox test-sandbox-live`, and `ateam run --profile sandbox/ateam-fence/project,capability/dev-logs -- sandbox-refusals` (exit 0).
- Done, not committed: the three remaining items of the table above (built-in exclude under an include, links out of an included folder, the `audio` group). `make run-ci`, `make test-cli`, `make test-sandbox-docker` and `SANDBOX_PROBE_DRY_RUN=1 make test-sandbox` pass from Claude Code's sandbox.
- Checked in the owner's terminal (2026-12-21): `make test-sandbox` passed; `say hello` under ateam-fence and `afplay` under nono, both with `capability/audio`, exited 0; the two notes on the real Sublime Text folder: `Local` (sandbox/private-files) and three links to `~/Dropbox/Apps/Sublime/...`.
- Seen then: nono printed "Sandbox blocked system services: user-preference-read (kcfpreferencesanyapplication)" for `afplay` (global preferences, CFPreferences), with exit 0. ateam gives no rule for preference reads; nothing to do unless a tool fails on it.
- Without `capability/audio` under nono, nono reported `com.apple.audio.audiohald`, `AudioComponentRegistrar`, `ComponentTagHelper` and `SandboxHelper` blocked: the group closes them. `say` still exited 0: it exits 0 when it cannot reach the audio services, so an exit code proves nothing; the check is by ear. nono also listed preference reads `say` makes (`com.apple.speakselection`, `com.apple.voiceservices`, `com.apple.assistant.*`, `com.apple.triald`): no rule of ateam's covers them.
- With `capability/audio`, `say` was heard under nono, not under ateam-fence. The refusals of `say` (counted, 2026-12-21) showed ateam-fence refusing `mach-lookup` of `com.apple.accessibility.voices`, `com.apple.pluginkit.pkd`, `com.apple.CoreServices.coreservicesd`, `com.apple.tccd` and `com.apple.tccd.system` (nono reaches every service outside ateam's groups). The file reads refused (`~/Library/Accessibility/voicedb.sqlite`, preference plists, `/System/iOSSupport`) were refused under nono too, where `say` played: not needed. ateam-fence allows preference reads on its own.
- Decided (a), done: a group `speech` (`com.apple.accessibility.voices`), closed under both backends when unlisted; a group `extensions` (the other four), opened under ateam-fence when listed and never denied under nono (`openOnlyGroups`: much of macOS asks for them, and nono reaches them by default); `capability/speech` uses `capability/audio` and lists both. Option (b), these services in every ateam-fence launch, was not taken.
- Heard under ateam-fence with `capability/speech` (2026-12-21), after more than the logged refusals showed. What `say` needs there: the groups `audio` (`com.apple.audio.*`, `com.apple.audioanalyticsd`), `speech` (`com.apple.accessibility.voices`, `com.apple.ax.MauiTTSSupport.*`), `extensions` (+ `com.apple.runningboard`) and `preferences` (`com.apple.cfprefsd.daemon`, `.agent`; open-only like `extensions`), `mac_sysctls` `sysctl.proc_translated`, `kern.bootsessionuuid`, and `mac_system_info` `vfs.disk-space` (a new profile attribute).
- Found: several refusals leave no trace in the system's log: XPC service lookups (`com.apple.audio.ComponentTagHelper (xpc)`, the synthesizer `com.apple.ax.MauiTTSSupport.MauiAUSP (xpc)`), `cfprefsd`, `runningboard`. `say` then exits 0 and writes an empty AIFF (4 KB): the check is `say -o FILE` and the file's size, or the ear. How they were found: a debug build of fence whose wildcard rules carry `(with report)`, a run with every Mach service, sysctl and kind of system information open, then `log show --last 2m --predicate 'eventMessage CONTAINS "say("'` in the owner's terminal: `allow mach-lookup NAME` lines, without "(1)".
- fence (the fork, `~/SyncDatabox/projects/fence`), not committed: `macos.systemInfo` (`(allow system-info (info-type KIND))`), and a `mach.lookup` entry also allows the XPC service of that name (`xpc-service-name`, `-prefix`): a global-name rule does not match an XPC lookup. Unit tests pass; the 29 integration tests that start a real sandbox fail the same with and without the change in Claude Code's sandbox.
- ateam builds with the fork's working tree through a temporary `-modfile` (scratch), `go.mod` untouched: shipping needs a fence commit, a push to `github.com/voidexpr/fence`, and `go.mod` on that version. Until then the current fence ignores `systemInfo`, and XPC lookups stay refused.
- Decided: moving fence's built-in rules into profile rules waits (a separate, larger change).
- Follow-up: `sandbox-refusals` is too noisy to help an agent: 3,060 refusals in five minutes on the owner's machine, nearly all of other sandboxes (`statusline` 1,290, shells, Tailscale, bluetoothd, WireGuard, claude). `sender == "Sandbox"` takes every sandbox's. The broker knows the launch's processes: a small ateam command behind the entry could keep the refusals of the caller's own process tree. Not started.

## Decided and found on 2026-12-19

### Outside commands: exact by default

- An entry allows its words alone; `*` last allows any further arguments (an "open" entry). This stays the default: further arguments change what a command does (`make test V=1` is harmless, `make test SHELL=...` runs anything; `git push` and `git push --force`), and outside a sandbox that matters.
- What was missing was being told: now done (table above).

### `{{VAR}}` the same everywhere

- Decided: a `{{VAR}}` resolves the same in every configured line and every context, unless that is a clear security risk.
- Done: `ateam chat` resolves them in a profile's `agent_extra_args`, `ateam run` in its `command`. `{{ACTION}}` is `chat`, `run` or `shell`; what only an unattended run has (`ROLE`, `BATCH`, `EXEC_ID`, `CONTAINER_NAME`, `OUTPUT_*`) is empty. What is typed after `--` is used as it is.
- Also done: a profile's `env` and `outside_commands`, in every context. `env`: `chat`, `run`, `shell` and an outside command's own sandbox resolve it at the launch; an unattended run when it starts, on its clone of the container (`SandboxContainer.ResolveTemplates`), with its own values (`EXEC_ID`). `outside_commands`: at the launch; an unattended runner when it starts, as its broker serves all its runs (no role, exec id or output folder yet).
- Still different, on purpose: an agent's `config_dir` with a `{{VAR}}` is an error for `ateam chat` and `ateam login`: the folder depends on the run (`{{ROLE}}`), so there is no one folder to use.

### Go's TLS under ateam-fence

- Works: `ateam run --profile ateam-dev -- make vuln` ran the scan (owner, 2026-12-19). Nothing to add to `ateam-dev` for it.

### Read-only tools for agents (direction, not done)

- The owner's direction: opt-in capabilities for read-only tools that let an agent debug itself (logs, process lists, system state) instead of asking, the same on macOS and Linux where possible (`capability/dev-logs` rather than `capability/macos-log-show`), grouped later (`capability/dev`), maybe a default `sandbox/dev` the existing profiles move to. A sandbox that is a little wider on the read side for tools, against a strict line on secrets (encrypted at rest, masked in logs) and on capabilities, is the trade-off.
- `log show` refuses to run inside any sandbox (`log: Cannot run while sandboxed`): it can only be an outside command, and with `@ unsandboxed` it reads the whole unified log of the machine.
- Other programs write secrets into the system log (tokens in URLs, error messages with headers): ateam's masking does not cover what other programs log. A fixed line the agent cannot widen, for what it needs most (the sandbox's refusals), e.g. `"sandbox-refusals => log show --last 5m --style compact --predicate 'sender == \"Sandbox\"' @ unsandboxed"`, gives that without the rest of the log.
- On Linux, `journalctl` runs inside a sandbox when its files are readable: a read include, no outside command.

### Running `ateam run --profile NAME` as an outside command

The idea: an entry `"ateam run --profile NAME -- * @ unsandboxed"` lets an agent start a command under another fixed profile. ateam then runs outside any sandbox and loads its configuration itself, so the question is whether the agent can change that configuration. What holds:

- `~/.ateam` is closed as a whole; in the project's `.ateam/`, `ateam.hcl`, `profiles/` and every entry that exists at the launch are closed.
- The outside command's environment is the broker's, not the agent's: no `ATEAM_HOME` from the agent.
- An entry ending in `-- *` takes no flags from the agent (`--write`, `--home`, another `--profile`).

What does not hold, today:

1. **The broker runs a command in the caller's folder** (any folder below the launch's), and ateam finds its layers from the current folder upward: every `.ateam/` on the way is a layer, and the nearest that names a project is the project, above all others. The agent can write `sub/.ateam/ateam.hcl` with a `project` block and its own `profile "NAME"`, call from `sub/`, and get the profile it wants, unsandboxed. Pinning the discovery closes it: `ateam --project /abs/path/to/project run --profile NAME -- *` (`--project` makes the walk start there, not in the current folder). Documented in OUTSIDE_COMMANDS.md, "ateam as an outside command" (2026-12-19).
2. **`.ateam/filters/` was not closed when it did not exist at the launch** (not in `ateamClosed`, `internal/sandboxpolicy/policy.go`): a filter file there is a layer's named filter, and wins over one of the same name from the user's directory. Fixed 2026-12-19: `filters` is in `ateamClosed` (macOS; on Linux ateam-fence seals the whole `.ateam/`).
3. **A folder above the project that the sandbox can write** (a write include of a parent folder) could hold a `.ateam/` too: it would be an ancestor layer. Not the case with the built-in profiles. Documented with item 1.

Beyond this outside command, item 1 is also a way to persist past a launch: a `.ateam/` the agent leaves in a subfolder is loaded by the owner's next launch from that subfolder (`ateam chat --profile ateam-dev` from `sub/`), with its own definition of that profile. Decided 2026-12-19: documented, not refused (CONFIG.md, Directory Layout: start launches from the project's root, or pin `--project`).

### A project file that does not load (fixed 2026-12-19)

- `ateam chat` (and `run`, `shell`, `profile show/save/export`) ignored the error of the environment lookup (`launchPlaces`, `cmd/sandbox_launch.go`): a project `ateam.hcl` that did not load was dropped, and the launch said "unknown profile" for the profiles it defined. Only `ateam env` showed the real error. Found by the owner in `~/projects/ops/.ateam/ateam.hcl`.
- Fix: the launch stops with the file and its error. Test: `TestLaunchReportsAProjectThatDoesNotLoad`.

### Read-only tools: `capability/dev-logs` (done 2026-12-20, macOS)

- A profile has an `os` now (decided 2026-12-20): `"macos"` or `"linux"`, one value, the system it is for. Another value is an error at load, with a hint for `darwin`, so a typo never leaves a profile out silently. On another system, a profile that uses it gets nothing from it (filters, outside commands, all of it; out of `Use`, which the filters follow), and `ateam profile show` lists it as left out; selected directly there, it is an error. Not passed on through `use`. The value is the system ateam runs on (`runtime.HostOS`).
- Chosen over a line prefix or a `switch` block: one mechanism for every attribute, and each part has a name `profile show` lists. Conditions on the environment (a variable, a container, attended or not) may come later as more attributes, all of which must hold; none yet.
- `tools/ps` has `os = "macos"`: the Go switch `psOutside` is gone. Tests leave `ps` out by setting `runtime.HostOS` to `"linux"`.
- `capability/dev-logs` uses `capability/dev-logs/macos`: `sandbox-refusals => log show --last 5m --style compact --predicate 'sender == "Sandbox"' @ unsandboxed`. Opt-in, exact (no `*`: a second `--predicate` would open the whole log). Linux: nothing yet; `journalctl` runs inside a sandbox where the journal is readable, its paths are to be checked.
- `make test-sandbox test-sandbox-live` passed in the owner's terminal (2026-12-20).
- Found then: `ateam run --profile ...,capability/dev-logs -- sandbox-refusals` failed with "sandbox-refusals not found in PATH". `ateam run` looked its command up on this machine before checking whether it is one of the launch's shims; `ps` exists here, a name only an entry gives does not. Fixed: a shim's name is not looked up (`launchPlan.wrapped`). Test: `TestRunAnOutsideCommandByItsName`.
- Not checked yet: a real `sandbox-refusals` run (`log` refuses to run in the session's sandbox).

### Outside command entries: words split as a shell splits them (done 2026-12-20)

- Decided: a space in an entry is not acceptable as a limit. An entry is split like a shell splits words, without running a shell: `'...'`, `"..."` and `\` group words, nothing is expanded. `WHERE` follows the last unquoted `@`; `=>` is the first unquoted one; a quoted `@`, `=>` or `*` is a plain word. The arguments a `*` lets through stay plain arguments: no shell ever reads them.
- `ateam outside-command` lists and refusals show an entry's words quoted where a shell would need it (`say 'a b' *`).
