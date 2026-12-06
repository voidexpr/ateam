# Plan: filter syntax version 2 and the sandbox changes that come with it

Status: stages 1 to 5 built on 2026-12-03 and 2026-12-04 (see "As built"
at the end); stage 6, git, is not started. Decided with the owner between
2026-12-01 and 2026-12-03.
Written from the autoversion side, then checked by a read-only review
against ateam's code. Nothing is built, and no sandbox was run for it.

The syntax is specified in
`~/projects/autoversion/plans/feature_filter_version_2.md`, a proposal
to the shared spec (`~/projects/targy/plans/spec_filter_syntax.md`).
This file is what it means for ateam.

No backward compatibility is needed: only test cases use the sandbox
profiles and filters so far.

## The syntax, in short

- Three anchors: `./x` under the folder ateam grants to the launch,
  `~/x` under the home, `/x` from the filesystem root.
- Bare `.`, `~` and `/` are literal rules: the folder and everything in
  it.
- `override include X` and `override exclude X` replace the opposite
  rule on exactly the same path. An override only reaches down: it
  replaces rules of its own filter and of the filters that one uses.
- A literal include and a literal exclude on one path are a
  `contradiction`, wherever they are written. A longer path, or an
  override, adjusts what another filter does.
- The syntax is `version 2`. ateam refuses a `version 1` filter, with a
  message that says how to convert it.

## Why

- Two roots exist today, `~` (the default) and `/` (`system/removable`,
  `system/sockets`). A filter cannot mix home and system paths.
- With `/x` relative, `exclude /Volumes` written for the absolute path
  would match nothing and report nothing.
- A profile cannot name the working directory and cannot leave the home
  out of what is readable: the code adds both. A closed home is an
  `exclude ~` with carve-outs, which fails with nono on macOS
  (`SANDBOX_DIFFERENCES.md`, "The home closed as a whole").
- `use` exists twice with names of the same shape: in a profile it names
  profiles, in a filter it names filters. `agent/secrets` is both.
- Most ateam filters are one or two lines, and the filter hierarchy
  repeats the profile hierarchy.
- The same pair of rules means two things: inside a filter a grant and
  an exclude on one path are an error, across the entries of a profile
  the grant wins silently (`policy.go:285-305`).

## Filters inside profiles

```hcl
profile "dev/go" {
  read_filter  = "~/Library/Application Support/go"
  write_filter = <<-EOF
    ~/go/pkg
    ~/{Library/Caches,.cache}/go-build
  EOF
}
```

- A profile has at most two filters, as text: `read_filter` and
  `write_filter`. The `read`, `write` and `exclude` lists go, and so do
  the twelve embedded filter files (`defaults/filters`).
- A block has no version line and is version 2. No `root` line.
- `read_filter`: an include is readable, an exclude is not.
- `write_filter`: an include is writable, an exclude is not writable. It
  has no effect on reads. (Today an exclude of a filter named in `write`
  closes reads too.) A writable folder with a part that must not be
  written can then be written in a profile.
- A path no rule matches gets nothing from ateam: the backend's own
  behaviour applies (see `native` below).
- `use` in a profile names profiles. A `use NAME` line inside a block
  names a filter, for the rare shared one (`filter` blocks, files under
  `filters/` of a layer). The place says which. No filter has the name
  of a profile: refused. The built-in profiles use no named filter.
- Profile A uses profile B: A's read filter is treated as using B's
  read filter, and the same for the write filters. The library applies
  its own rules: closest match, `contradiction`, overrides that only
  reach down. ateam has no copy of those rules.
- `--read PATH` and `--write PATH` are `override include` lines, and
  `--exclude PATH` an `override exclude` line, of the launch's own
  filters, which use the profile's. The launch summary says what each
  replaced.
- One check stays in ateam: a path the read filter excludes and the
  write filter includes. The library sees the two filters apart. It is
  an error unless the write filter says `override include`.

### Relative paths

The folder ateam grants to a launch is the project root when inside a
project, not the current folder (`sandbox_launch.go`). A place of an
outside command has its own.

- In a profile's filter, `./x` is under the granted folder: a profile is
  written once and used from anywhere in the project.
- On the command line, a relative path is under the current folder, as
  in a shell.
- The docs state both, and the launch summary prints the absolute path
  each flag resolved to.

### What a sandbox filter may hold

| In a filter | What ateam does |
|---|---|
| A literal path | Always holds, also for a path created later |
| A wildcard rule | Expanded once at launch (below) |
| `f:` or `d:` on a wildcard rule | Accepted |
| `f:` or `d:` on a literal path | Refused, an error when the profile loads |
| `marker:` rule | Ignored, with a warning that says why |
| `xattr:` rule | Ignored, with a warning that says why |
| `max-file-size`, `types` lines | Ignored, with a warning |
| `root` line | Refused |

- A type on a literal path is refused: `exclude f:./.env` gives nothing
  when the file is absent at launch, which breaks "a literal path always
  holds".
- Markers, the reasons the warning gives: a marker rule has no path, so
  it needs a walk of the whole tree; a command can delete a marker in a
  folder it can write, and the folder is open at the next launch; the
  filter rules keep the marker file itself, one more carve-out per
  folder.
- Attributes, the reasons the warning gives: the same walk, and the
  attribute in use means "not backed up", which says nothing about what
  a sandbox should hide.
- Warnings and not errors, so a filter shared with a backup still loads.
- There is no warning channel today: `Paths` and `Check` return errors
  only. One is needed, to the launch summary and `profile show`.

## Built-in profiles

### `native` and `open`

```hcl
profile "sandbox/nono/native" {
  container = "nono"
}

profile "sandbox/nono/open" {
  use          = ["sandbox/nono/native", "sandbox/secrets", "sandbox/private-files"]
  read_filter  = "~"
  write_filter = "."
}
```

The same pair for fence. `sandbox/nono` and `sandbox/fence`, today's
names, go.

- `native`: the sandbox as it comes. ateam adds no file rule of its own.
  Not the same under nono and under fence: that is its purpose. The docs
  say what each one gives.
- `open`: today's behaviour, forced. The home readable except secrets
  and private files, the working directory writable. The same under
  both backends, so one can switch.
- A profile tuned for one workplace starts from `native` and adds what
  it needs.
- Why this shape: filters only add, so the smallest profile is the
  starting point and the others build on it. No override and no
  attribute is needed to choose between a closed and an open home.
- Why "native" and not "default": "default" does not say whose, ateam's
  or the sandbox's.

What the code adds today, and has to move into `open` or go:
- the working directory first among the writable paths
  (`Policy.Writable`), and under nono both `--allow-cwd` and
  `workdir.access` in the profile;
- the home among the readable paths (`fence.go:149`, `nono.go:110`),
  with `AllowParentOfProtected` under nono;
- nono: the lifting of nono's own blocks that the profile does not
  exclude (`nono.go:93-97`);
- fence: `DefaultDenyRead`, which ateam turns on.

Open, to answer with the first probes: how `open` gives the same result
under both backends for a path no rule matches, if their native
behaviour differs there (fence without `DefaultDenyRead` was not
checked).

### Secrets and private files

`agent/` is for an agent's own files (`agent/claude`, `agent/codex`,
`agent/ateam`). What a sandbox closes is under `sandbox/`:

- `sandbox/secrets`, what nearly everyone closes:
  - keys and credentials, as in `agent/secrets` today;
  - shell histories: they often hold tokens typed on a command line;
  - app data that holds logins: browsers, password managers, and on
    macOS `~/Library/{Application Support,Containers,Group Containers,
    Preferences,Cookies,Safari,Accounts,Keychains}`; the Linux
    equivalents of today's list;
  - the external volumes, control sockets and multiplexer folders that
    the `agent/secrets` profile holds today.
- `sandbox/private-files`, personal content, a personal choice. The
  default list:
  - `~/Documents`, `~/Desktop`, `~/Downloads`;
  - `~/Pictures`, `~/Movies`, `~/Music` (new: not closed today);
  - cloud folders: `~/Dropbox`, `~/.dropbox`, `~/Library/CloudStorage`,
    `~/Library/Mobile Documents`;
  - `~/Library/{Mail,Messages,Calendars}`, and Thunderbird's folders.
- A project that lives under one of these folders still works: the
  granted folder is a longer path than the exclude.

The one place to set one's own list: a profile `sandbox/private-files`
in `~/.ateam/ateam.hcl`. A profile redeclared in a later layer overrides
only the attributes it writes (`CONFIG.md`, "the nearer layer wins per
attribute"), so its `read_filter` replaces the built-in list as a whole.
Every launch through the sandbox profiles picks it up.

An `override` line is for an exception (one project that needs
`~/Documents/specs`, a command that drives a terminal multiplexer), not
for defaults: an override only reaches down, so no single place could
reach every launch with one.

### Exact reopenings that exist today

- `agent/claude-write` includes `~/Library/Keychains`, which
  `agent/secrets` excludes by the same path: the one case in the
  built-in profiles. An `override include`, or better the longer path
  Claude needs (the login keychain); to find which.
- In tests: `policy_test.go`, `multiplexers_test.go`, `fence_test.go`,
  `cmd/outside_shim_test.go`.

## What stays in code

Rules ateam adds itself, outside the filters:
- the refusal to launch with the home or `/` as the working directory
  (`write_filter` of `~` is accepted today: to refuse too);
- the protection of ateam's own files (`ateamClosed`, the sealed project
  `.ateam`, the excluded `~/.ateam`), with the `ateam_files` opt-out;
  a grant of a folder of ateam's opens ateam's own excludes below it
  (`opensAteam`);
- the profile files of a launch are excluded;
- the places a terminal multiplexer names in the environment, and the
  variables removed (`DropEnv`);
- an exclude covers a link and its target;
- a reopened read inside a writable folder stays read-only;
- every writable path is readable under fence;
- no sandbox inside a sandbox.

`Policy.Readable(path)`, new: several places take "not excluded" as
"readable", which is wrong when the home is not granted:
`checkShimTarget` (`cmd/outside_shim.go`), nono's lifting
(`nono.go:93-97`), `closeMultiplexers`, `Policy.Excluded`, the probe's
`coverPath`, `sandboxprobe/defaults.go`.

Git: see "Git" below.

## Wildcards

ateam expands every wildcard rule itself, once at launch, on every
backend, with the filter matcher of autoversion. The backends keep
receiving literal paths.

The promise to users, to document clearly: a literal path always holds;
a wildcard covers what exists at launch. A `.env` in a repository cloned
during the session is not covered.

How:
- The walk starts from the literal folder in front of the first
  wildcard of a rule, and uses the library's walking API (`Rules.Bind`,
  `Tree`, `Dir`). What the API lacks is in autoversion's plan.
- A path is produced only for an entry a rule matched at its own level.
  The matcher's default answer, "kept", says nothing here.
- The walk descends into an excluded folder only where an include can
  match below it.
- The walk does not follow links.
- An expanded exclude and a literal grant on one path: the literal wins
  in the filter rules, the deny wins in the backends. ateam decides
  before the backend, and keeps where each path came from.
- The walk runs once per launch and is shared (`Build` runs for the
  launch, each outside place, `probe` and `profile show`).
- `FilterSet.Check` runs when the config loads, with placeholder
  folders: it does not expand.
- An exported `fence.json` holds the expansion of that moment; the
  export says so.
- `profile show` prints what each wildcard became.

Limits:
- A `**` directly under `~` or `/` is refused (`~/**/.env`): it would
  walk the whole home or filesystem. The message asks for a literal
  folder first (`~/projects/**/.env`).
- Paths produced, over the whole policy: a warning above 100, an error
  above 500.
- Entries visited by the walk: a warning above 10,000, an error above
  100,000. A count and not a time, so the result is the same on every
  run.
- Profile attributes raise both. Nothing is added to the filter syntax.
- The launch summary prints the entries visited and the time the walk
  took.

Not used: fence on macOS could compare a pattern at each access. One
profile then means the same on every backend. A possible opt-in later.

nono on Linux is refused outright (`nono.go`), so none of this applies
there.

## Git

Moved to `feature_capability_git.md` (2026-12-04): git becomes a
capability, on by default, with attributes. It holds today's behaviour,
the gaps, the attributes proposed, what is always on, the earlier
designs and what is left to decide. Until it is built, today's
behaviour stays.

## targy

- targy gets out of configuring sandboxes: its `nono_profile` step and
  the sandbox filter blocks of `~/dotfiles/agents/agents.targy` go.
- Where targy needs the rules, it reads them from ateam
  (`ateam profile show`). The rules have one copy, here.
- How Claude Code and Codex are configured, with ateam or without it,
  is a next step after this work. Not part of this plan.

## Stages

1. autoversion ships version 2 and the API ateam needs. ateam pins it
   (`make update-autoversion`).
2. Filters inside profiles:
   - `read_filter` and `write_filter`, combined through the library;
   - the lists and the embedded filter files go;
   - command-line flags as overrides; the read-against-write check;
   - `Policy.Readable`;
   - `sandbox/secrets` and `sandbox/private-files`;
   - test fixtures rewritten.
3. `native` and `open`. First the probes below, then the code: the
   renderers add nothing of their own.
4. Warnings: the channel, then markers, attributes, `max-file-size`,
   `types`.
5. Wildcard expansion. First the probes below.
6. The git option.

Stage 2 comes before stage 3: today a grant of exactly an excluded path
drops the exclude, in no order. With the home as a rule of `open`, an
`--exclude ~` would be dropped silently. The `closed-home` probe suite
does exactly that (`test/sandbox/run-probes.sh`): it moves to `native`.

## Probes

Measurements on real backends, run from a normal terminal with ateam's
probe commands. Each is added to the probe suite, so it can be repeated
after a nono or fence upgrade, and its result goes into
`SANDBOX_DIFFERENCES.md`.

At the start of stage 3:
- what nono and fence grant with nothing added by ateam: what nono's
  `default` profile opens in the home, what fence does without
  `DefaultDenyRead`, whether the fence fork grants its working folder;
- whether Claude starts from `native` plus `agent/claude`, and what else
  it needs readable: its binary (`~/.local/bin`, `~/.local/share/claude`),
  toolchains and PATH folders under the home, `~/.gitconfig` (a refused
  read is fatal for git on macOS), the ateam binary for shims, shell
  startup files for `ateam shell`;
- the home as an ordinary read rule under nono: it lands in
  `bypass_protection`, effect unknown.

At the start of stage 5:
- how many rules (macOS) or mounts (Linux) a backend accepts: runs with
  500 and 5,000 paths;
- whether renaming a folder above a closed path moves it out from under
  its rule, on nono macOS (`mv sub sub2` for `./**/.env`). If it does,
  ateam pins the folders above each expanded exclude, as it does for
  read-only paths. fence on macOS refuses the rename.

## What the change touches

Code:
- `internal/sandboxpolicy`: `filters.go` (`FilterSet.Paths`, `Check`,
  `isPathEntry`), `policy.go` (`Build`, `Writable` and what goes
  through it: `WritableRoot`, `PinnedDirs`, `Sealed`, `ReadOnly`),
  `fence.go`, `nono.go`, `multiplexers.go`.
- `internal/runtime`: `profile_compose.go`, `config.go`.
- `cmd`: `filter.go` (`filter list` and `filter show` shrink or go),
  `profile.go` (`profile show` prints the combined filters), `probe.go`,
  `sandbox_launch.go`, `sandbox_fence.go`, `outside_shim.go`,
  `outside_launch.go`, `runner_setup.go`.
- `internal/sandboxprobe`: `defaults.go`, `policy.go`.
- `defaults/ateam.hcl` and the comment above its sandbox profiles;
  `defaults/filters` goes.

Version 1 text: 12 embedded filters, 14 test fixtures
(`sandboxpolicy/filters_test.go`, `runtime/profile_compose_test.go`),
one example in `CONFIG.md`. `~/.ateam/filters` does not exist on the
owner's machine; `~/.ateam/ateam.hcl` was not read.

Docs: `CONFIG.md` (Filters, profiles), `ISOLATION.md`,
`SANDBOX_DIFFERENCES.md` (the "An ateam profile" column), `COMMANDS.md`,
`OUTSIDE_COMMANDS.md`, `DEV.md`, the built-in help.

Tests and probes: the unit tests of `internal/sandboxpolicy` and
`internal/runtime`, `make test-sandbox`, `make test-sandbox-docker`,
`make test-probe`, `test/sandbox/sandbox-probe.sh` and `run-probes.sh`.
A probe for a wildcard: a file that exists at launch is covered, one
created later is not.

Plans to bring in line: `feature_sandboxing_and_attended_agents.md` (the
Filters section).

## Open

- How `open` gives the same result under both backends for a path no
  rule matches (first probes).
- Claude's keychain rule: see "As built", "Left".
- Git: `feature_capability_git.md`.

## As built (2026-12-04)

Stages 2 to 5 are committed. What differs from the plan above, or was
decided while building because the plan was silent.

### Decided while building

- Order of use for a launch: command-line flags, then the profile of the
  agent it runs (`agent/<type>`), then the selected profiles. So the
  agent's own override (`agent/claude` opens `~/Library/Keychains`)
  reaches `sandbox/secrets` by the ordinary rule. An agent profile that
  is also listed explicitly counts once, at the agent's level.
- A write filter's `override include P` counts as the same line in that
  profile's read filter. It follows reach like any override.
- An override replaces an override of a profile it uses (a change of the
  filter rules, in autoversion's plan). So `--exclude X` closes a path a
  profile opened with an override.
- Configuration paths (`rw_paths`, `ro_paths`, `config_dir`,
  `sandbox_extra`, the run folder) are override lines, like flags. Every
  replaced rule is listed in the launch summary and in `profile show`.
- Who decides what is readable (decided with the owner on 2026-12-04,
  in place of the first build, which read it from the presence of a read
  include):
  - "Closed by default" is a rule: `exclude /` in the read filter. With
    it, only what a rule includes is readable. Under nono that is nono's
    own default; ateam-fence is told to deny reading by default. Without
    it, reading is as the backend leaves it.
  - It is a rule like another: `override include /` above it reopens
    reading, `--exclude /` adds it, and both are listed.
  - Nothing is inferred from the presence of an include any more. The
    working folder under nono still follows from the rules that name `.`.
  - An include that changes nothing, because nothing above it is
    excluded, draws the library's "changes nothing" warning in the launch
    summary. For a user's rule: not for the built-in profiles, nor for
    the rules that describe a backend.
  - Three profiles per backend. `sandbox/BACKEND/native`: the sandbox as
    it comes. `sandbox/BACKEND`: the same closed starting point under
    both (native plus `exclude /`; under ateam-fence an
    `override exclude /` over native's `include /`). `sandbox/BACKEND/open`
    is built on it. The backend's profile and the command line of the two
    `open` profiles are the same bytes as before, in the 36 macOS and 18
    Linux cases compared, the backend's new name apart.
  - `native` describes its backend with real rules (`backend_defaults =
    "SOFTWARE VERSION SYSTEM"`, in `sandbox/BACKEND/native/SYSTEM`):
    whether reading is open or closed, the system paths, the temporary
    folders, the blocked paths. They are in the combined filters, an
    override replaces one, `profile show` prints them, and they are never
    sent to the backend: the rendering of `native` is the same with them
    and with no rule. A rule of the launch wins over them (nono's blocks
    are lifted under a grant, as before); a rule a user's profile writes
    too is the user's.
  - The lists: nono 0.82.0 from its own commands (`nono profile show
    default --json`, `nono profile groups NAME --json`); the fence fork
    from its source. Upstream fence v0.1.67 has the same defaults. The
    lists nono printed in the macOS run are the profile's, path for path.
    nono's "N sensitive paths kept blocked" is not a list of its own: the
    run prints 125, 124, 123 and up to 5,123 with the excludes of the
    launch, so the earlier 138 was its 58 blocks plus that launch's
    excludes.
  - An `overrides-nothing` of a built-in profile's own line draws no
    warning (`agent/claude` over a `native` profile); a user's does.
  - A drift warning, never an error, when the installed backend is not
    the version the rules were taken from: both versions and the profile,
    and for nono the first differences of its lists.
  - The fence backend is named `ateam-fence` wherever a user sees it:
    container and type, `sandbox/ateam-fence/...`, `--backend`, messages,
    probes. The upstream project and the fork are still called fence. No
    backward compatibility. Kept: the hidden command `ateam fence-exec`,
    the exported `fence.json`, and `fence` as the name of a detected
    outer sandbox (`FENCE_SANDBOX`).
  - A filter that is `exclude /` and nothing else is refused by the
    library (`whole-root`); ateam's message says what to add. The
    built-in profiles never hit it, because `native` holds includes. An
    option of the library to allow it would let a user's profile be
    fully closed without naming a backend's paths.
- Under ateam-fence, a launch whose reading is open prints a warning:
  every file is readable except what the profile and ateam close. On
  Linux a second one when the control sockets are not closed.
- A wildcard include never grants through a symbolic link: the entry is
  skipped with a warning. A literal include that leads through a link
  into the home, `/` or an excluded path is refused.
- A folder the walk cannot read refuses the launch.
- A write wildcard match at or under a read-excluded path is skipped,
  with a warning. A literal wins over a wildcard match and is listed as
  a replacement.
- A wildcard that matches nothing is not an error; the summary says so.
- Matching is case-sensitive, also on a case-insensitive volume: a
  stated limit.
- Attributes: `wildcard_max_paths` and `wildcard_max_entries` set the
  error limits (500 and 100,000); the warnings are at a fifth and a
  tenth of them.

### Measured

On macOS from the owner's terminal, 2026-12-04, nono 0.82.0 and the
fence fork, twice: at `d4abf23`, then at `4dceced` with the pins.

- Every judged suite passes under both backends at `4dceced`: base 27,
  carve 8, carve-write 3, outside 34, multiplexers 6, closed-home 9
  (it starts under nono now), native 5, wildcard 8, guards 5,
  unreadable-folder.
- Wildcards: a file matched at launch is closed, one created later is
  readable, under both backends.
- Renames. First run, nono: renaming the folder above a match was
  allowed and the file was then readable. nono closes a path by its
  name. Second run, with the pins: every rename is refused under nono
  and under fence: above a literal exclude, two levels above it, the
  project's `.ateam`, above a wildcard match, two levels above it.
- nono `native`: 38 system paths and `/tmp` writable, nothing else. The
  working folder and the home are not readable, listable or writable;
  `~/.ssh` and `~/.gitconfig` are not readable; `git status` fails.
  ateam's own protections hold.
- nono `native` plus `agent/claude`: not enough for Claude. `~/.claude`
  is not writable (a link in a home that is not readable), the ateam
  binary and the shell startup files are not readable, `claude` is not
  found in `PATH`.
- fence `native`: every file is readable, the home and `~/.ssh`
  included; nothing is writable, `/tmp` neither. With `agent/claude`,
  `~/.claude` is writable. `claude --version` started in the first run
  and not in the second, with nothing printed.
- Many expanded paths. nono: 1,000 start, 5,000 fail ("data object
  length 95042 exceeds maximum (65535)"). fence on macOS: 300 start, 500
  are refused by ateam's planning check, in under a second: the fork
  passes the profile as one command-line argument. fence on Linux: 500
  start, 1,000 fail.
- Planning time under fence grows with the square of the paths: ateam
  asks fence about each rule, and fence re-reads every rule at each call.
- `ateam probe --start-sandbox --profile sandbox/nono/native` exits with
  ateam's message: the ateam binary is not readable there.
- Linux, fence, in Docker: `native` reads everything and writes only a
  private `/tmp`. Renaming a folder above a match is allowed and the
  file stays unreadable.
- For the `open` profiles the rendered backend profile and command line
  are identical to the commit before stage 3, but for the pins below
  under nono: fence 18 of 18 on macOS and 18 of 18 on Linux.

### Decided after the macOS run

- nono: ateam pins every folder above an excluded path that lies inside
  a writable folder, with the raw Seatbelt rule it already uses above a
  read-only path (`PinnedAboveExcludes`). For a literal exclude, a
  wildcard match and ateam's own files in the project's `.ateam` alike:
  all three reach nono as the same deny. Each folder once. So the nono
  profile of a launch inside a project now holds one more rule, on
  `.ateam`.
- The probe's checks go to the sandbox as an argument of `/bin/sh`: a
  profile that grants no folder can be measured.
- `ateam probe --start-sandbox` refuses, with a message, a profile that
  does not make the ateam binary readable.
- nono's limit is not computed: what counts toward the 65,535 bytes is
  not known. ateam warns above 1,000 matched paths.
- The size of fence's command line is computed before the questions to
  fence: a refusal no longer waits for them.

### Third macOS run (2026-12-04, at `ffea8cf`, nono 0.82.0)

- Every suite passes under both backends: base 27, carve 8, carve-write
  3, outside 34, multiplexers 6, closed 11 (its first run on macOS),
  closed-home 9, native 5, native-agent 1, wildcard 8, guards 5,
  unreadable-folder.
- `many`: nono starts 1,000 and fails at 5,000 (54 s); ateam-fence
  starts 300 and is refused at 500, at once.
- `native-agent`, ateam-fence: Claude starts (`2.1.337`), `~/.claude`
  writable. nono: `~/.claude` not writable, `claude` not in `PATH`;
  nono's denial names `~/.config/git` and `~/.local/share/claude`.

### `project` (2026-12-04, after the third run)

- A fourth level per backend, `sandbox/BACKEND/project`: the closed
  starting point, the folder of the launch readable and writable, git's
  configuration readable. It uses `sandbox/secrets` and
  `sandbox/private-files` so a rule added on top does not open them.
- The agent's and the toolchains' needs are read rules of `agent/claude`
  and `dev/*`. Inside a wider include of the launch a built-in profile's
  include is not sent to the backend, so `open` renders the same bytes.
- A grant written through a symbolic link: the launch lets a command read
  each link entry on the way, where the name is not readable already. On
  macOS under both backends. Not on Linux under ateam-fence: fence mounts
  a path where it really is. It would need the fork to create the link
  in the sandbox (bwrap `--symlink`).
- Probes: `project` (judged) and `project-agent` (not judged; prints the
  refused paths).

### Fifth macOS run (2026-12-05, at `897d262`)

Every suite passes under nono and ateam-fence. `project`: 25 of 25 under
both; nono lists the two files the owner's `~/.gitconfig` includes as
readable. The rule for git's includes, below, is run.

### Fourth macOS run (2026-12-04, at `a344d1c`) and git's includes

- `project` and `project-agent`, both backends: the link fix works
  (`~/.claude` writable through its link, the linked `--read` and
  `--write` checks pass), Claude starts (2.1.337), `claude doctor` exits
  0, Codex starts.
- One failure: nono `project`, 22 passed and 3 failed, all git:
  `unable to access '~/.gitconfig-...'`. The owner's `~/.gitconfig` has
  `includeIf` lines naming two files, each a link. Under ateam-fence git
  passed: metadata reads are allowed everywhere there.
- Built for it, as a stopgap until git is a capability
  (`feature_capability_git.md`): when a launch reads the global git
  configuration, ateam reads its `include.path` and `includeIf.*.path`
  lines and makes each named file readable, as an exact path, listed at
  launch.
  - The owner's concern: following references found in files, like
    following links, is a cheap way out of a sandbox when a sandboxed
    command can choose the reference. Here it cannot: no built-in
    profile makes `~/.gitconfig` or `~/.config/git` writable, fence
    refuses writes to `~/.gitconfig` on its own, and a configuration
    file a launch does make writable is not followed, with a warning.
    The limit that stays: a file made writable in one launch is followed
    in a later launch that does not make it writable.
  - Kept narrow: reading only; only `~/.gitconfig` and
    `~/.config/git/config`; three levels; a plain grant, so an exclude
    (or a block of nono's own) keeps the file closed, with a warning;
    ateam parses the files itself and runs nothing.

### Not run

- The git include rule on macOS.

- A profile tuned from `sandbox/nono` or `sandbox/ateam-fence` with an
  agent.

- Whether a profile built on `sandbox/nono/native` with the working
  folder, `~/.claude` and the Claude binary lets Claude start.
- nono on Linux: its lists there were read on macOS.

### Left

- The fence fork: `sandbox-exec -f FILE` in place of `-p`, and a path
  check that builds its policy once. Both lift the limits above.
  Deferred: `fix_ateam_fence_cli_limits.md`.
- nono's ceiling (1,000 expanded paths start, 5,000 do not) stays a
  warning above 1,000 (owner, 2026-12-05). The default limit, 500 paths,
  is under it, so only a raised `wildcard_max_paths` can reach it. What
  counts toward nono's 65,535 bytes is not known; to find out only if a
  profile needs that many paths.
- A profile that is only `exclude /` is refused by the filter library
  ("excludes everything"), with a message that says what to add
  (owner, 2026-12-05: leave it). `sandbox/BACKEND` is that starting
  point. Allowing it needs an option in autoversion.
- A grant written through a link under ateam-fence on Linux: deferred,
  `fix_fence_link_handling_linux.md`.
- Why Claude did not start under ateam-fence `native` plus
  `agent/claude` in the second run: no reason was printed. It starts in
  the third.
- Claude's keychain rule stays the folder `~/Library/Keychains`
  (owner, 2026-12-04: Claude works, leave it). Narrowing it to one file
  may not be possible: macOS saves a keychain through a temporary file
  beside it, and items are handed out by a system service, whatever the
  file rules say. Neither was verified in a sandbox. To know which paths
  Claude touches: one live run with the folder closed, reading what the
  sandbox reports as refused. A probe to add to the live tests.
- Stage 6, git: `feature_capability_git.md`.
