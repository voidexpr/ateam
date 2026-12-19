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

- **The analysis tools must be built with the Go of `go.mod`.** `7adb9d3` moved `go.mod` to `go 1.27.5`; `golangci-lint` (Homebrew), `govulncheck` (`~/go/bin`) and `deadcode` (`.cache/bin`), built with go1.26, then refused the module ("package requires newer Go version"), and `make run-ci` stopped at `lint`. Rebuilt by the owner: `brew upgrade golangci-lint` and `GOBIN=$PWD/.cache/bin go install` of `govulncheck` and `deadcode`. The Makefile installs a tool only when none is found, so a stale one stays until someone rebuilds it. The next Go bump will do it again.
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
| A profile named by its block, not its file | Done 2026-12-19 | Every "unknown profile" error (`--profile`, `use`, `domain_profiles`) names a loaded `profiles/NAME.hcl` and the profiles it defines (`Config.unknownProfileHint`, `internal/runtime/profile_compose.go`) |
| An outside command with further arguments | Small | One place matches a command line against the list (`broker.List.Match`, `internal/broker/entry.go`): print a line when an entry's words are a prefix of the command line but the entry does not take further arguments |
| A built-in exclude closer than the user's include | Medium | Has to come out of the filter resolution, for the launch summary |
| Links out of an included folder | Medium | The launch would have to walk the included folders |
| A group `audio` in `mac_services` | Small to write | Needs real sandbox runs in the owner's terminal |
| `launchctl bootstrap` | Nothing to do | Stays refused |
| `log show` (Open, item 6) | No code | An outside command for one fixed `log show` line, in `ateam-dev` |


- **A built-in exclude closer than the user's include.** `write_filter: include ~/Library/Application Support/Sublime Text` leaves `.../Sublime Text/Local` closed (`sandbox/private-files`), and `ls` prints `Operation not permitted` on one entry. The launch summary could say that an include holds a path a built-in profile excludes, with the `override include` line to write.
- **Links out of an included folder.** `Packages -> ~/Dropbox/...` under an included folder is listed and cannot be read. Same idea: a note at launch.
- **A profile is named by its block, not by its file.** `targy_sandbox.hcl` holding `profile "targy"`: `--profile targy_sandbox` is "unknown profile". Done: `unknown profile "targy_sandbox": ~/.ateam/profiles/targy_sandbox.hcl defines profile "targy" (a profile is named by its block, not by its file)`.
- **An outside command with further arguments.** `"herdr-app do layout.switch @ unsandboxed"` does not match `herdr-app do layout.switch --name mine`; the command then runs inside the sandbox and fails with an unrelated error (a socket refused). When the first words match an entry and the rest does not, a line on stderr would save the search.
- **`mac_services` has no group for a GUI program or for audio.** `herdr-app check` (AppKit, a hidden window) hangs under ateam-fence at `com.apple.hiservices-xpcservice`; `say` is refused `com.apple.audio.*`. Decided for now: an outside command for `herdr-app`. A group `audio` is small; a group for AppKit opens the window server and was not looked at.
- **`launchctl bootstrap` from a sandbox** is refused, and should stay so: a job of launchd runs outside the sandbox.
