# Sandbox refusals of one launch, and fence's base profile as ateam rules

Written 2026-12-21. Two items, both across fence (the owner's fork,
`~/SyncDatabox/projects/fence`, branch `fork`) and ateam. Item 1, steps 1
to 3: built and merged (fence `1b8753d` pushed, in `go.mod`). The short
output of `sandbox-refusals`: built 2026-12-22 (below). Step 4, the report
mode: built 2026-12-22, waiting for the fence push ("Report mode" below).
Item 2: not started.
They come from the `say` work recorded in
`plans/fix_ateam_chat_for_ateam_tests.md` ("State on 2026-12-21").

Order: item 1 first. Its report mode is the tool that checks item 2.

## Item 1: `sandbox-refusals` shows the refusals of its own launch

### Problem

- `capability/dev-logs` gives an agent `sandbox-refusals`:
  `log show --last 5m --style compact --predicate 'sender == "Sandbox"'`.
- `sender == "Sandbox"` takes every sandbox of the machine: 3,060 lines in
  five minutes on the owner's machine, nearly all of other programs
  (`statusline`, shells, Tailscale, bluetoothd, WireGuard, claude).
- Several refusals are never logged: XPC service lookups, `cfprefsd`,
  `runningboard`. A tool then fails with nothing to read (`say` exits 0 and
  writes an empty file).

### What fence already has

- Every profile starts with `(deny default (with message TAG))`, and its
  explicit deny rules carry the same tag
  (`internal/sandbox/macos.go`, `GenerateSandboxProfile`).
- `TAG` is `CMD64_<the command, base64>_END<suffix>`. The suffix is made once
  per process (`sessionSuffix`), so it is the same for every launch of one
  ateam process.
- fence's own monitor filters with `eventMessage ENDSWITH "<suffix>"`
  (`internal/sandbox/monitor.go`).
- The suffix is not public: `pkg/fence` does not give it.

### State (2026-12-21): steps 1 to 3 built; merged since

- **fence**, branch `fork`, commit `1b8753d`, pushed:
  `fence.SessionSuffix()` and `fence.SetSessionSuffix(suffix)`, tests,
  `docs/library.md`.
- **ateam**: merged into main, `go.mod` on `1b8753d`.
- Step 1 grew a setter. The profile is not written by the ateam that
  resolves the entry: see "Found" below.
- Step 2: `{{SANDBOX_REFUSAL_TAG}}`, and `{{SANDBOX_REFUSALS_PREDICATE}}`
  for step 3.
- Step 3: the entry is `log show --last 5m --style compact --predicate
  '{{SANDBOX_REFUSALS_PREDICATE}}'`. Replaced on 2026-12-22: see "Short
  output".
- Ran, with a scratch modfile on the fork's folder: `make test-race` (all
  pass but `TestNativeStamps`, which compares the fence version of the
  build with `go.mod` and fails on any local replace), `fmt-check`,
  `check-docs`, `lint`, `deadcode`, `vuln`, `check-tidy` (the last four in
  a scratch copy of the tree with the replace in its `go.mod`). `ateam
  fence-exec --refusal-tag 'bad tag'` is refused; with a good tag it
  reaches `sandbox-exec` (which cannot nest in the session's sandbox).
- **Verified since** (2026-12-22, the suite `refusals` of
  `make test-sandbox`, see "Short output"): the tag ends a real refusal's
  line for `file-read-data`, `sysctl-read`, `system-info` and
  `mach-lookup`, and the filter keeps the launch's own refusals alone.
  Under nono the entry prints every sandbox's.
- **Not run**: `make test-sandbox-live`.

### Short output (2026-12-22): built

- **Problem.** A refusal under ateam-fence is two lines in `log show`: the
  kernel's line, then the tag (`CMD64_<base64 of the command>_END<suffix>`).
  The entry ran `log show` itself, with no place to shorten anything.
- **Taken.** The entry runs ateam, which runs `log`:
  `sandbox-refusals => ateam _sandbox-refusals --tag '{{SANDBOX_REFUSAL_TAG}}' @ unsandboxed`.
  - `ateam _sandbox-refusals [--tag TAG] [--last 5m]`, hidden
    (`cmd/sandbox_refusals.go`). It builds the predicate itself
    (`TemplateVars.SandboxRefusalsPredicate`, as before: no tag, every
    sandbox, never `ENDSWITH ""`) and runs `/usr/bin/log show --last ...
    --style compact --predicate ...`.
  - It takes no predicate. `--tag` is letters, digits and `_`; `--last` a
    number then `s`, `m`, `h` or `d`. So an entry, even a wrong one of a
    user, cannot make it read anything but sandbox refusals. Stricter than
    before, where the safety was the exact entry alone.
  - Output: `21:50:30 cat(44507) file-read-metadata /Users/x/.ssh`.
    `deny(1)` and the heading are dropped. So are the lines that follow
    a refusal with no time of their own: the message of its rule (fence's
    tag; `syscall-unix-denied` of another sandbox under nono). The log
    folds repeats into "N duplicate reports for Sandbox: ...": printed as
    the refusal with `(N more)`. A line of a form it does not know is
    printed whole (nothing is hidden by a change of the log's format). No
    refusal: one line on stderr saying so.
  - `log`'s exit code is passed on.
- **New rule of outside commands**: `ateam` as the program of an
  `@ unsandboxed` entry is the ateam that started the launch
  (`outsideCommands`), not one found in `PATH`. Needed for a profile's
  entry to name ateam; `ateam-vm-up` did it in code. In a place of its own
  (`@ PROFILE`) `ateam` is still the place's program.
- **Variables.** Nothing removed. `{{SANDBOX_REFUSALS_PREDICATE}}` is no
  longer used by a built-in profile; it stays for a user's entry that runs
  `log` itself (documented with the raw form). To decide: keep it or
  retire it.
- **Not taken**:
  - A filter inside the broker for one entry (as `ps` is guarded): the
    broker would know of `log`'s format.
  - `sed` or `grep` behind the entry: needs a shell and a pipe, which an
    entry does not have.
  - Identical refusals folded into one line with a count: not asked for;
    easy to add in `trimRefusals`.
- **Tested**: the trimming on recorded lines (the owner's
  `file-read-metadata`; real `sysctl-read`, `system-info`, `mach-lookup`,
  a folded repeat, another sandbox's message line and an `allow` line,
  read in the run below), the `log` command line and what it refuses, the
  entry under ateam-fence and nono, the `ateam` rule.
- **Verified in a real run** (2026-12-22): a suite `refusals` added to
  `make test-sandbox` (macOS, both backends; `test/sandbox/`). A launch
  with `capability/dev-logs` is refused a read, runs `sandbox-refusals`
  and must find that read in one short line, with no `CMD64_` line.
  - ateam-fence: 8 lines, all of the launch's own three commands (`cat`,
    `sysctl -n kern.bootsessionuuid`, `pbpaste`): `file-read-data`,
    `sysctl-read sysctl.name.1.173`, `system-info vfs.disk-space`,
    `mach-lookup com.apple.pasteboard.1`. So **the tag ends a refusal of
    each of these kinds of operation, and the filter holds** (the two
    points "not verified" of steps 1 to 3). The machine had 47,339 lines
    of every sandbox in the same five minutes (the nono run).
  - nono: every sandbox's, short, as decided.
  - That run found the two forms the first version let through: the
    folded repeats, and other sandboxes' message lines (12,042 lines
    `syscall-unix-denied`). Both handled since; the suite passed before
    and after.
- **Left**: identical refusals are not folded beyond what the log folds.

### Report mode (step 4, 2026-12-22): built, waiting for the fence push

- **fence**, branch `fork`, commit `c162059`, not pushed:
  `macos.reportAllowed` (default off). Each rule written for a wildcard
  entry of `mach.lookup`, `mach.register`, `sysctl.read` or `systemInfo`
  (`*`, or a prefix) ends with `(with report) (with message TAG)`. Config,
  merge, schema (`make schema`), `docs/configuration.md`, tests on the
  generated text.
- **ateam**: `--report-allowed`, a flag of `run`, `shell` and `chat`
  (`launchFlags.reportAllowed`, `Policy.ReportAllowed`, `FenceConfig`).
  - It opens and reports: fence gets `mach.lookup`, `sysctl.read` and
    `systemInfo` `["*"]` with `reportAllowed`, whatever the profile
    lists. Reporting alone would list what the profile already opens;
    the refusals that are never logged are found only with everything
    open (the method that found the needs of `say`). `mac_services` has
    groups and no `*`, so a profile could not open everything itself.
  - A flag only: no profile attribute, so it cannot be left on. An error
    under nono, on Linux and without a sandbox. `--dry-run` shows a
    `report allowed` line; the launch prints a warning (it is wider than
    its profile).
  - Files and the network are as the profile says. The outside commands'
    own places (`@ PROFILE`, `@ current`) are not changed.
  - It needs the fence commit: with the committed `go.mod` ateam builds
    (it writes fence's JSON itself), its test does not (it reads the
    config back with fence), and the fence of `go.mod` does not know the
    setting.
- **Which rules report, and why not more.**
  - Reported: the wildcard rules of the four `macos` settings. Those are
    the kinds whose refusals are not logged, or far from their cause.
  - Not reported: fence's built-in block (process, IPC, the fixed Mach
    and sysctl lists), the file rules, the network rules, the PTY rules.
    A file read is refused with a log line already, and `(allow
    file-read*)` reported would be a line per file opened.
  - With `*` on a kind, the built-in names of that kind are expected to
    be logged too (the later rule wins in Seatbelt): not checked.
- **Checked: what the profile compiler accepts.** `sandbox-exec -f FILE`
  compiles a profile before it applies it, and only the second step fails
  in an agent's sandbox ("sandbox_apply: Operation not permitted"; a
  wrong profile says "unbound variable ..." instead). On macOS 27.2:
  - `(with report)` after the filters, alone or followed by `(with
    message "...")`: accepted for `mach-lookup` (no filter,
    `global-name`, `global-name-regex`, `xpc-service-name-prefix`),
    `sysctl-read`, `system-info`, `file-read*`, `file-write*`,
    `network*`, `process-exec`, `iokit-get-properties`, `ipc-posix-shm`,
    `file-ioctl`, `user-preference-read`, `pseudo-tty`.
  - `(deny ... (with report))` is refused: "report modifier does not
    apply to deny action".
  - The two whole profiles fence writes with the option (all `*`, and
    prefixes) compile; so does the profile of a real
    `ateam run --report-allowed` (it stops at `sandbox_apply`).
  - Apple's own profiles on this machine use the same forms:
    `(allow mach-lookup (with report))`, `(allow mach-lookup
    (xpc-service-name-prefix "") (with report) (with telemetry))`,
    `(allow syscall-mig (with report) (with message "..."))`.
- **Seen in a real log** (the nono run of the suite `refusals`, other
  programs' sandboxes): an allowed operation reads
  `ContextStoreAgent(702) allow file-read-data /path`, sender Sandbox.
  `ateam _sandbox-refusals` prints it as `TIME PROCESS(PID) allow
  OPERATION TARGET`.
- **Not verified** (needs a real sandbox with the new fence):
  - Whether the log line of an allowed operation carries the rule's
    message, the tag. If it does, `sandbox-refusals` shows the allowed
    operations of the launch; if not, they are missing there and are
    read with a plain `log show` (ISOLATION.md says how).
  - Whether XPC lookups, `cfprefsd` and `runningboard` show as allowed.
  - How noisy a real launch is.
  - Commands, after "Shipping a fence change":
    - `make test-sandbox-ateam-fence`: the suite `report` runs `pbpaste`
      and `sysctl -n kern.bootsessionuuid` under `--report-allowed`,
      then `sandbox-refusals`, and prints what it got (INFO lines: "of
      allowed operations: N", and the lines). N > 0 with `pbpaste(...)
      allow mach-lookup com.apple.pasteboard.1` among them: the tag is
      carried. Then make that line a check of the suite.
    - N = 0: in a plain terminal,
      `log show --last 5m --style compact --predicate 'sender == "Sandbox" AND eventMessage CONTAINS "pbpaste("'`.
      Lines with `allow` and no second line: the report works and the
      message is not logged for an allow. No line: `(with report)` with
      a message is not reported; drop `(with message ...)` from
      `reportModifier` in fence (`internal/sandbox/macos.go`) and try
      again.
    - `ateam run --report-allowed --profile sandbox/ateam-fence/project,capability/speech,capability/dev-logs -- sh -c 'say -o out.aiff hello; sleep 2; sandbox-refusals'`:
      the services `say` uses, the XPC ones among them.
- **Ran**, with a scratch modfile on the fork's folder: `make test-race`
  (all pass but `TestNativeStamps`, expected with a local replace),
  `fmt-check`, `check-docs`; `lint`, `deadcode`, `vuln` in a scratch copy
  of the tree with the replace in its `go.mod` (`check-tidy` there
  differs by the two `go.sum` lines of the replaced fence only). fence:
  its unit tests pass; the 29 tests that start a real sandbox fail in an
  agent's sandbox as before, and `make lint` has the 4 findings it had.
  The suite `report` in a dry run.
- **To finish after the push of fence** (`c162059`):
  `go mod edit -replace github.com/fencesandbox/fence=github.com/voidexpr/fence@c162059 && go mod tidy`,
  then the fence version in `defaults/ateam.hcl` (`backend_defaults` of
  `sandbox/ateam-fence/native/darwin` and `/linux`) and in
  SANDBOX_DIFFERENCES.md, then `make run-ci`, `make test-sandbox`.
- **To decide**: the flag's name; whether `sandbox-refusals` should keep
  the allowed lines apart from the refusals (today one list, told apart
  by the word `allow`).

### Found (2026-12-21)

- **Which process writes the profile.** ateam writes fence's JSON
  configuration; the Seatbelt profile, with the tag, is written by fence
  inside `ateam fence-exec`, a child process, one per sandboxed command
  (`runFenceExec`, `cmd/sandbox_fence.go`). fence's suffix is random per
  process, so each child had its own, which nobody else knew.

  | Launch | Resolves `outside_commands`, runs the broker | Starts `ateam fence-exec` |
  |---|---|---|
  | `chat`, `run`, `shell` | the `ateam` typed (`planLaunch`) | the same process (`runGuarded`) |
  | an outside command's own place (`@ PROFILE`, `@ current`) | the same `ateam` (its broker) | the broker, per command (`preparePlaces`, `sandboxPrefix`) |
  | an unattended runner | the runner's `ateam` (`buildSandboxContainerFrom`) | the runner, per run (`SandboxContainer`) |

- So the broker and the variables are always in one process, the profile
  never. Fix: that process takes its own `fence.SessionSuffix()` as the
  launch's tag and hands it to every `ateam fence-exec` it starts
  (`--refusal-tag`, `FenceStart.RefusalTag`), which calls
  `fence.SetSessionSuffix` before it wraps the command. Hence the setter
  in fence. It accepts letters, digits and `_` only: the suffix lands in a
  Seatbelt string and in a log predicate.
- One tag per ateam process, as the spec expected: a launch's command and
  its outside commands with a sandbox of their own share it; the runs of
  one unattended runner share it (the runner's entry is resolved once,
  before any run). A place under nono, in Docker or in a VM is not tagged.
- An unattended run resolves a profile's `env` when each run starts, with
  the runner's values: `AgentExecutor.SandboxRefusalTag` carries the tag
  there, so the variable is the same in `env` and in `outside_commands`.
- **How the entry differs by backend.** Profiles have `os` and nothing
  for the backend. Taken: a second variable that holds the whole
  predicate, `sender == "Sandbox" AND eventMessage ENDSWITH "<tag>"` with
  a tag, `sender == "Sandbox"` without (nono, and anywhere the tag is
  empty). One entry, no new profile mechanism, never `ENDSWITH ""`
  (`TemplateVars.SandboxRefusalsPredicate`, tested). Not taken:
  - `eventMessage LIKE "*{{SANDBOX_REFUSAL_TAG}}"`: one variable, and an
    empty tag gives `LIKE "*"`, every line. Relies on `log`'s `LIKE`,
    which could not be run here, and on an empty value opening the filter.
  - A profile attribute for the backend (`backend = "ateam-fence"`, as
    `os`): two child profiles. A new mechanism; `os` was said to be the
    first of such conditions.
  - An entry dropped when one of its variables is empty: a new rule of
    outside commands, and two entries of one name.
- The variables have no dotted form (`{{sandbox.refusal_tag}}`): the
  dotted namespaces are also the prompt engine's (`internal/root`), where
  a new one needs its own entry. To add if prompts should use them.
- `ateam profile export` prints its `ateam fence-exec` command with the
  tag of the exporting process, and `--dry-run` with its own: harmless (a
  tag only marks log lines), not removed.
- **Checked since** (2026-12-22): the tag at the end of a real refusal,
  for four kinds of operation ("Short output"). **Not checked**: what the
  log holds for a `(with report)` rule ("Report mode"); nono's refusals
  (nono writes its own Seatbelt profile, ateam gives it no message: left
  unfiltered, as decided).

### Steps

1. **fence**: `pkg/fence` gives the session suffix. Small, with a test.
   Done, with a setter (see "Found").
2. **ateam**: a launch variable for it, usable in `outside_commands` like any
   `{{VAR}}` (they are resolved at the launch). Done.
3. **ateam**: the entry of `capability/dev-logs/macos` filters on it. Done.
4. **Report mode** (after 1 to 3): a way to log what was allowed, to find
   the refusals that are never logged. Built, see "Report mode".
   - fence: an option that adds `(with report)` to its allow rules with a
     wildcard, and to a run with everything open.
   - ateam: how it is asked for (a flag of `ateam run`, or a profile).
   - This is the method that found the needs of `say`, done by hand in a
     scratch copy of fence.

### To check before building

- A refusal of the default deny ends with the tag in `log show` for every
  kind of operation (`mach-lookup`, `sysctl-read`, `file-read*`), in a real
  run. Seen 2026-12-22 for `file-read-data`, `sysctl-read`, `system-info`
  and `mach-lookup` ("Short output").
- Which process makes the profile for each kind of launch: `chat`, `run`,
  `shell`, an outside command's own place, an unattended runner. One suffix
  per ateam process means an unattended runner's runs share one.
- Whether `(with report)` lines can carry the tag too. The profile takes
  both modifiers on one rule; what the log holds is not verified ("Report
  mode").
- nono: whether its refusals can be told apart from other sandboxes'.

### To decide

- **The entry under nono: decided (owner, 2026-12-21).** nono keeps
  today's unfiltered line; the filter is for ateam-fence alone. How the
  entry differs by backend is left to the build (an empty variable would
  make `ENDSWITH ""` match every line).
- **The variable's name**: `{{SANDBOX_REFUSAL_TAG}}` and
  `{{SANDBOX_REFUSALS_PREDICATE}}`, chosen at the build, for the owner to
  confirm.
- **A longer window** than five minutes, as an argument or a second entry.
  Not built as an argument of the entry; a user's own entry with
  `ateam _sandbox-refusals --last 1h` does it (OUTSIDE_COMMANDS.md,
  "Sandbox refusals").

### Limits

- The refusals that are never logged stay invisible without
  `--report-allowed` (step 4).
- The filter is by ateam process, not by process tree: two commands of one
  launch are not told apart.

### Checks

- `make run-ci`, `make test-sandbox`, `make test-sandbox-live`.
- By hand: a refused read in a launch shows in `sandbox-refusals`; a refusal
  of another sandbox does not.

## Item 2: fence's built-in macOS rules become profile rules of ateam

### Problem

- fence writes a fixed block into every macOS profile
  (`GenerateSandboxProfile`, "Essential permissions - based on Chrome
  sandbox policy"). ateam's profiles add to it and cannot see or change it.
- `ateam profile show` does not list it. A need like `say`'s is found only
  by reading fence's source.
- Decided by the owner (2026-12-21): move it into rules ateam gives ("much
  cleaner"). It was put off as a separate, larger change.

### What the block holds today

| Part | Rules |
|---|---|
| Process | `process-exec`, `process-fork`; `process-info*`, `signal`, `mach-priv-task-port` for the same sandbox |
| Preferences | `user-preference-read` |
| Mach services | 21 global names (fonts, logd, lsd.mapdb, trustd.agent, opendirectoryd, launchservicesd, FSEvents, configd, SecurityServer...) |
| POSIX IPC | `ipc-posix-shm`, `ipc-posix-sem` |
| IOKit | `iokit-open` for three classes, `iokit-get-properties` |
| System socket | `AF_SYSTEM`, protocol 2 |
| sysctl | about 100 names and 12 prefixes to read; `kern.tcsm_enable` to write |
| Notifications | `distributed-notification-post` |
| Device I/O | `file-ioctl` on `/dev/null`, `zero`, `random`, `urandom`, `dtracehelper`, `tty`, `/dev/ttys*` |

Outside the block and not part of this item: the network rules, the file
read and write rules, the PTY rules.

### Steps

1. **fence**: an option that leaves the block out. Default unchanged, so
   fence's own users see no difference.
2. **fence**: a way to give each kind of rule that has no setting today
   (process, preferences, POSIX IPC, IOKit, system socket, sysctl write,
   notifications, ioctl). `mach.lookup`, `sysctlRead` and `systemInfo` exist.
3. **ateam**: a built-in profile with the same rules, `os = "macos"`, used by
   the ateam-fence sandbox profiles. Shown by `ateam profile show`.
4. **A test that the two are equal**: for each built-in sandbox profile, the
   profile text fence writes with the option and ateam's rules has the same
   rules as without, order aside.
5. Switch the built-in profiles over. Remove nothing from the rules yet.
6. Later, each on its own: narrow the base (for instance `kern.proc.all` only
   with `tools/ps`), and move a rule into a capability where it fits.

### To decide

- **How fence takes the rules of step 2.**
  - A setting per kind of rule: more fence code and config, each checked.
  - Or one list of raw Seatbelt rules: little code, and ateam owns the text.
    A raw rule can be `(allow default)`, so ateam would have to keep it to
    its built-in profiles.
- **nono.** nono has its own base rules. ateam's groups of `mac_services` are
  closed under nono when unlisted: the base group must not close anything
  there (the `openOnlyGroups` pattern).
- **The fork's distance from upstream fence** grows with this change. To
  weigh before starting: a merge from upstream gets harder.

### Risks

- Every ateam-fence launch on macOS goes through the changed path.
- A rule lost in the move fails silently where the refusal is not logged.
  Step 4 is the guard; item 1's report mode is the second.

### Checks

- `make run-ci`, `make test-sandbox`, `make test-sandbox-live`,
  `make test-probe`.
- By hand: `say` with `capability/speech`, a browser launch, an agent chat.

## Shipping a fence change (both items)

1. Commit in the fork; the owner pushes.
2. In ateam: `go mod edit -replace github.com/fencesandbox/fence=github.com/voidexpr/fence@<commit>`, then `go mod tidy`.
3. The version in `defaults/ateam.hcl` (`backend_defaults` of
   `sandbox/ateam-fence/native/darwin` and `/linux`) and in
   SANDBOX_DIFFERENCES.md.
4. Before the push: build ateam with a scratch `-modfile` whose replace
   points at the fork's folder; `go.mod` stays as it is.

## Decided on 2026-12-22 (owner)

- `--report-allowed` opens Mach lookups, sysctl reads and system
  information for its launch, with a warning: accepted. The name stays.
- `ateam` as the program of an `@ unsandboxed` entry is the ateam that
  started the launch: accepted.
- `{{SANDBOX_REFUSALS_PREDICATE}}` is removed: nothing built in used it.
  `{{SANDBOX_REFUSAL_TAG}}` stays.
- Checked for real (`make test-sandbox`, fence c162059): an allowed
  operation's line carries the tag (8 of 8, `cfprefsd` among them), so
  `sandbox-refusals` shows them under `--report-allowed`.
