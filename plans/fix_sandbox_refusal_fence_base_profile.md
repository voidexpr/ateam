# Sandbox refusals of one launch, and fence's base profile as ateam rules

Written 2026-12-21. Two items, both across fence (the owner's fork,
`~/SyncDatabox/projects/fence`, branch `fork`) and ateam. Nothing is built.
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

### Steps

1. **fence**: `pkg/fence` gives the session suffix. Small, with a test.
2. **ateam**: a launch variable for it, usable in `outside_commands` like any
   `{{VAR}}` (they are resolved at the launch).
3. **ateam**: the entry of `capability/dev-logs/macos` filters on it.
4. **Report mode** (after 1 to 3): a way to log what was allowed, to find
   the refusals that are never logged.
   - fence: an option that adds `(with report)` to its allow rules with a
     wildcard, and to a run with everything open.
   - ateam: how it is asked for (a flag of `ateam run`, or a profile).
   - This is the method that found the needs of `say`, done by hand in a
     scratch copy of fence.

### To check before building

- A refusal of the default deny ends with the tag in `log show` for every
  kind of operation (`mach-lookup`, `sysctl-read`, `file-read*`), in a real
  run. fence's monitor relies on it; ateam has not seen it.
- Which process makes the profile for each kind of launch: `chat`, `run`,
  `shell`, an outside command's own place, an unattended runner. One suffix
  per ateam process means an unattended runner's runs share one.
- Whether `(with report)` lines can carry the tag too.
- nono: whether its refusals can be told apart from other sandboxes'.

### To decide

- **The entry under nono.** An empty variable would make
  `ENDSWITH ""` match every line. Options:
  - a variable that holds the whole predicate, with today's unfiltered one
    under nono;
  - a small hidden ateam command behind the entry, which builds the predicate
    for the backend of the launch;
  - the entry is for ateam-fence alone, and nono keeps today's line.
- **The variable's name** (`{{SANDBOX_TAG}}` is a placeholder).
- **A longer window** than five minutes, as an argument or a second entry.
  An exact entry takes no argument today on purpose: a second `--predicate`
  would open the whole log.

### Limits

- The refusals that are never logged stay invisible without step 4.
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
