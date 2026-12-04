# Plan: filter syntax version 2 and the sandbox changes that come with it

Status: plan, 2026-12-01, written from the autoversion side after a
walk-through with the owner. Nothing is built. The ateam code was read in
part only: every "to verify" below is a point for the review.

The syntax change itself is specified in
`~/projects/autoversion/plans/feature_filter_version_2.md` (a proposal to
the spec, `~/projects/targy/plans/spec_filter_syntax.md`). This file is
about what it means for ateam.

## How to read this file

It was written in three passes, and a later section replaces an earlier
one where they differ:
1. the first plan (down to "Open points");
2. "After the review (2026-12-02)": corrections from a review against
   the code;
3. "Filters inside profiles" and "Sandbox profiles: native and open"
   (2026-12-03): decisions that replace the `read`, `write` and
   `exclude` lists, the embedded filter files, the base profiles and
   the same-path rule applied by ateam.

No backward compatibility is needed: only test cases use the sandbox
profiles and filters so far.

## Summary of the syntax change

- Three anchors: `./x` under the root the caller gives, `~/x` under the
  home, `/x` from the filesystem root.
- Bare `.`, `~` and `/` are literal rules: the folder and everything in
  it.
- The new syntax is `version 2`. A `version 1` file keeps its meaning
  (`/x` relative to the root).
- A rule outside the caller's root: a setting per caller (`ok`,
  `warning`, `error`, for excludes and for includes). A sandbox sets both
  to `ok`.

## Decisions that concern ateam

1. ateam's root for relative rules is the working directory, not the
   home.
2. An ateam filter carries no `root` line: refused, used or not.
3. Home and system paths are written with `~/` and `/`.
4. The readable home and the writable working directory move from the
   code to built-in base profiles.
5. A wildcard rule is accepted and expanded once at launch, by ateam, on
   every backend.
6. A `max-file-size` line in a filter used by a sandbox gives a warning.
   Today it is ignored silently.

## Why

- Two roots exist today, `~` (the default) and `/` (`system/removable`,
  `system/sockets`). They only meet as absolute paths after each filter
  is resolved. A filter cannot mix home and system paths, and a rootless
  filter cannot `use` a rooted one.
- A profile cannot name the working directory, and cannot remove the
  home from what is readable. A closed home is an `exclude ~` with
  carve-outs, which fails with nono on macOS
  (`SANDBOX_DIFFERENCES.md`, row "The home closed as a whole").
- With `/x` relative, `exclude /Volumes` written for the absolute path
  would apply under the root, match nothing and report nothing. That is
  why v2 gives `/` its usual meaning.

## Impact

### Filters (`internal/sandboxpolicy/filters.go`)

- `FilterSet.Paths` resolves each rule by its anchor: `./x` under the
  working directory, `~/x` under the home, `/x` as it is. It takes the
  working directory beside the home.
- A `root` line is an error.
- `FilterSet.Check` resolves with placeholder folders: it needs one for
  the working directory too.
- The literal-only check (`"... is not one path"`) goes away for
  wildcards (see below). To decide: type prefixes (`f:`, `d:`) and
  `marker:` rules. With expansion by the filter matcher they can work;
  `xattr:` too. Proposed: accept what the matcher decides, since the
  backends only see the resulting paths.
- The outside-the-root setting is `ok` for both kinds.
- To verify: how the autoversion API exposes the anchor of a rule
  (`Rule.Text` holds a root-relative path today) and the setting.

### The embedded filters (`defaults/filters`)

Twelve files, all rewritten as `version 2`:
- The ten rootless ones are home-relative today: every rule gets `~`
  in front (`/go/pkg` becomes `~/go/pkg`).
- `system/removable` and `system/sockets` lose `root /`; their rules are
  already absolute paths.
- User filters in `~/.ateam/filters/` and in `filter` blocks need the
  same conversion. Decided: ateam refuses a `version 1` filter, with a
  message that says how to convert it. Read with the old meaning, its
  relative rules would apply under the working directory, not the home.

### Profile path entries (`isPathEntry`, `policy.go`)

- Today an entry of `read`, `write` or `exclude` that starts with `~` or
  `/` is a path, anything else a filter name.
- Proposed: `.` and `./x` are paths too, the working directory. The
  three anchors then read the same in a profile list and in a filter.
- To verify: no filter name starts with `.`.

### Base profiles

Today, in code:
- `Policy.Writable()` puts the working directory first (`policy.go`).
- `RenderFence` and `RenderNono` add the home to the readable paths
  (`fence.go`, `nono.go`).
- nono is launched with `--allow-cwd`.

The change:
- `base/open`: read `~`, write `.`. Today's behaviour.
- `base/closed`: the working directory only; the rest is opt-in.
- `sandbox/nono` and `sandbox/fence` name a base with `use`. No implied
  base: a sandbox profile without one grants nothing.
- The renderers render what the policy holds and add nothing.
- A closed home is then a policy without the home, not a deny of the
  home with carve-outs. `SANDBOX_DIFFERENCES.md` says Landlock and
  fence's `defaultDenyRead` can express that natively.

To verify in the code:
- Everything that assumes the home is readable or the working directory
  writable: `WritableRoot`, `PinnedDirs`, the `Reopens` logic, the
  `ReadOnly` list, the sealed `.ateam`, the multiplexer rules, the
  shims folder, nono's lifted groups (`nono.go`, "decide alone").
- What a command needs outside the home and the working directory when
  the home is closed: system paths, the agent's own files, `~/.gitconfig`
  (a refused read is fatal for git on macOS).
- `--allow-cwd` when the profile does not grant the working directory.

### Git protection

- Today: when `.git` is a folder in the working directory, the `guarded`
  names are read-only (`policy.go`).
- It depends on detection (a `.git` folder, a worktree's real git
  folder), which a filter cannot express.
- Proposed: a named profile attribute, set by the base profiles, so a
  less trusted profile can ask for more and a trusted one for less.
- Two needs (owner): a command working in a folder reaches the `.git`
  of a parent folder to commit, or a worktree reaches the repository it
  belongs to; and git hooks are kept from running or being written.
- Not crucial: the last stage of this work. Until then the behaviour of
  today stays.

### What stays in code

- The refusal to launch with the home or `/` as the working directory.
- The protection of ateam's own files (`ateamClosed`, the sealed
  project `.ateam`, the excluded `~/.ateam`), with the existing
  `ateam_files` opt-out.

### Wildcards

Decided: ateam expands, at launch, on every backend. The backends keep
receiving literal paths. To document clearly for users: a literal path
always holds; a wildcard covers what exists at launch.

How:
- The filter matcher of autoversion walks a folder and decides each entry
  (`filterrules`, the `Tree` API behind `autoversion filter scan`). ateam
  walks from the literal part of each wildcard rule and turns the result
  into paths.
- The result goes through the same `Read`, `Write` and `Exclude` lists as
  today, so reopenings and carve-outs work as they do for literal rules.
- `ateam filter show NAME --paths` and `profile show` print what each
  wildcard became.

Decided limits:
- A `**` directly under `~` or `/` is refused (`~/**/.env`): it would
  walk the whole home or filesystem at every launch, through
  `~/Library`, synced folders and network mounts. The message asks for a
  literal folder first (`~/projects/**/.env`).
- A filter whose wildcards expand to more than 100 paths gives a
  warning, more than 500 an error.
- A profile attribute raises the limits (name to choose, for example
  `max_expanded_paths`). It applies to every filter the profile uses.
  Nothing is added to the filter syntax.

Open:
- The walk descends into an excluded folder only where an include can
  match below it: a wildcard include may reopen a file there.
- The walk does not follow links: a match reached only through a link is
  not found.
- How many rules (Seatbelt) or mounts (bwrap) a backend tolerates. Each
  match is one. Not checked.
- nono on Linux: ateam refuses it outright (`nono.go`), so expansion
  does not apply there.
- A file created during the session is not covered: a `.env` in a
  repository cloned after launch stays readable. This is the documented
  limit, not a bug.
- fence on macOS could compare a pattern at each access. Not used, so one
  profile means the same thing on every backend. A possible opt-in later.

### How a filter is read by each list

Unchanged, but worth a look in the review, since it is where a filter's
meaning depends on the list that names it (`CONFIG.md`, "Filters"):
- in `read`: excludes are unreadable, includes reopen;
- in `write`: includes are writable, excludes unreadable;
- in `exclude`: every path the filter names is excluded, includes too.

### A grant of exactly an excluded path

Decided: the library and ateam follow one rule. A literal include and a
literal exclude on the same path are a `contradiction`, wherever they are
written. What a filter closes is adjusted with a longer path, or with an
explicit `override include PATH` / `override exclude PATH` line, new in
version 2: it replaces the opposite rule on that same path and nothing
else (a longer exclude below it still applies). An override that
replaces nothing is a warning.

A path written in a profile list (`read`, `write`, `exclude`) is an
override by default, and so are `--read` and `--write` on the command
line. No marker is needed. The launch and `profile show` report what
each one replaced.

To confirm with the owner: two filters named in the lists of one profile
that disagree on a path (the Keychains case below) are a
`contradiction`, unless one of them says `override`.

Today ateam does the opposite across the entries of a profile: a read or
write of exactly an excluded path reopens it (`policy.go`, "A read or
write of exactly an excluded path reopens it"). What relies on it, found
so far:
- `agent/claude-write` includes `~/Library/Keychains`, which
  `agent/secrets` excludes by the same path. An `override include`, or
  better the longer path Claude needs (the login keychain); to verify
  which.
- Terminal multiplexers: the documented way to let a command drive one is
  to name its excluded folder in `read` (`system/multiplexers`,
  `closeMultiplexers`). It becomes an override.
- User profiles naming in `read` or `write` a path a built-in filter
  excludes: an override, as today.

To verify: every other exact reopening in the built-in profiles and in
the tests, and which of them a longer path serves better.

Also decided: a filter named like a built-in group of autoversion is an
error. ateam's own layers still replace an ateam filter of the same name.

### `max-file-size` and `types`

- A sandbox has no size limit. A filter with a `max-file-size` line gets
  a warning that the line does nothing here.
- To decide: the same for a `types` line.

### Dependencies and docs

- `go.mod` pins an autoversion commit: a new pin once v2 is there
  (`make update-autoversion`).
- Docs: `CONFIG.md` (Filters, profile lists, base profiles),
  `ISOLATION.md`, `SANDBOX_DIFFERENCES.md` (the "An ateam profile"
  column: wildcards, relative paths), the built-in help.
- Plans to bring in line: `feature_sandboxing_and_attended_agents.md`
  (the Filters section).

### Tests

- `internal/sandboxpolicy` unit tests: anchors, the `root` refusal, base
  profiles, expansion.
- `make test-sandbox`, `make test-sandbox-docker`, `make test-probe`: the
  probe suites run against real backends. The `closed-home` suite should
  pass on nono macOS once the home is no longer a grant; today it is
  reported and not judged.
- A probe for a wildcard: a file that exists at launch is covered, one
  created later is not.

## Order

Revised after the review: see "After the review" at the end.

1. autoversion ships `version 2` (parser, anchors, the setting). ateam
   pins it.
2. Filters: anchors, no `root`, the embedded filters rewritten, path
   entries with `.`. No behaviour change for the built-in profiles.
3. Base profiles; the renderers stop adding the home and the working
   directory.
4. The size-limit warning.
5. Wildcard expansion.
6. The git option.

targy and the built-in groups of autoversion migrate after ateam.
`~/dotfiles/agents/agents.targy` holds a copy of `agent-read`: it moves
with targy.

## Open points

See "Still to settle" at the end: the list there is the current one.

## After the review (2026-12-02)

A read-only review against the code. Nothing was run. What it found and
how this plan answers. The syntax side is in autoversion's plan, same
heading.

### Order of the stages, revised

1. autoversion ships version 2 and the API ateam needs. ateam pins it.
2. Filters: anchors, no `root`, version 1 refused, the embedded filters
   and the test fixtures rewritten.
3. The override and contradiction rule at the policy level, and
   `Policy.Readable`.
4. Base profiles.
5. Warnings (`max-file-size`, `types`).
6. Wildcard expansion.
7. The git option.

Stage 3 comes before base profiles: today a grant of exactly an excluded
path drops the exclude, in no order (`policy.go:285-305`). With the home
as a `read` entry of a base profile, `--exclude ~` would be dropped
silently. The `closed-home` suite does exactly that
(`test/sandbox/run-probes.sh`): it moves to `base/closed`.

### Choosing a base

Profile lists only add up (`profile_compose.go`). If `sandbox/nono` uses
`base/open`, adding `base/closed` changes nothing.

Proposed: a scalar profile attribute, `base`, where the nearest profile
wins like other scalars. `sandbox/nono` and `sandbox/fence` set
`base = "open"`; a user profile sets `base = "closed"`. A sandbox launch
with no base is refused. To confirm with the owner.

### One rule for same-path conflicts, at the policy level

ateam compiles each filter alone, and the library's check sees one
filter and what it uses. The Keychains case is across two filters and
two lists: the library cannot see it. So ateam applies the rule itself,
on absolute paths, over everything a profile names, with the override
flag the library gives per rule.

As the code is today (`policy.go:196-229`):
- `read`: a filter's includes are read grants, its excludes go to one
  pool of excludes;
- `write`: includes are write grants, excludes go to the same pool;
- `exclude`: everything the filter names goes to the pool, includes too;
- order is never used. The comment "the nearer profile decides" matches
  no code.

The rule: a grant (read or write) and an exclude on exactly one path are
a `contradiction`, unless one side is an override. Overrides: an
`override` line of a filter, a path written in a profile list, a
command-line flag.

To decide with the owner:
- Two overrides on one path, one a grant and one an exclude (a path in
  `read` of one profile, the same in `exclude` of another). Proposed: a
  command-line flag wins over a profile; between two profiles, an error.
- A filter with includes named in `exclude`, where its includes become
  excludes. An `override include` has no meaning there. Proposed: a
  filter named in `exclude` may hold excludes only.
- Only an explicit `override` line warns when it replaces nothing. A
  path entry and a rule ateam adds itself do not.

Kept as ateam's own, outside this rule: an exclude covers a link and its
target, and a grant of either reopens both; a grant of a folder of
ateam's opens ateam's own excludes below it (`opensAteam`). These concern
rules ateam adds, not rules a user writes.

Exact reopenings that exist today: `~/Library/Keychains` is the only one
in the built-in filters and profiles. In tests: `policy_test.go`,
`multiplexers_test.go`, `fence_test.go`, `cmd/outside_shim_test.go`.

### "Not excluded" is not "readable"

Several places take a path that is not excluded as readable. With a
closed home they give wrong answers: `checkShimTarget`
(`cmd/outside_shim.go`), nono's lifting of blocked home paths
(`nono.go:93-97`), `closeMultiplexers`, `Policy.Excluded`, the probe's
`coverPath`, `sandboxprobe/defaults.go`.

Fix: a `Policy.Readable(path)` used in those places.

### Base profiles, corrections

- The code that assumes the working folder is writable goes through
  `Writable()` (`WritableRoot`, `PinnedDirs`, `Sealed`, `ReadOnly`,
  `FenceGaps`, `RenderFence`, `checkFenceConfig`, the probe's policy).
  It degrades to nothing when no folder is writable.
- nono: the writable working folder is also in the profile
  (`workdir.access`), beside `--allow-cwd`. `AllowParentOfProtected`
  exists for the home grant only.
- The home as an ordinary read grant would land in nono's
  `bypass_protection`: effect unknown.
- The nono closed-home failure: the working folder is not among the
  paths ateam reopens. With the working folder as an ordinary write
  entry it likely works (inference), and so would a project under a
  folder `agent/secrets` excludes.
- fence, both systems: a closed home is one entry less in `AllowRead`;
  `DefaultDenyRead` is already set.
- `base/closed` with `agent/claude` probably cannot start Claude: no
  filter grants its binary. Also needed, to find with probes: toolchains
  and PATH folders under the home, `~/.gitconfig`, the ateam binary for
  shims, shell startup files for `ateam shell`.
- `write = ["~"]` is accepted today; only the working folder is checked
  against the home and `/`.

### What `.` is

The granted folder of a launch is the project root when inside a
project, not the current folder (`sandbox_launch.go`). A place of an
outside command has its own. So `./x` in a filter is under the project
root. Decided:
- on the command line (`--read`, `--write`), a relative path is under
  the current folder, as in a shell;
- in a profile's `read_filter` or `write_filter`, `./x` is under the
  granted folder: a profile is written once and used from anywhere in
  the project;
- the docs state both, and the launch summary prints the absolute path
  each flag resolved to.

### Wildcards, corrections

- The library's walking API fits one root (`Rules.Bind`, `Tree`, `Dir`).
  Missing pieces are listed in autoversion's plan.
- A path is emitted only for an entry a rule matched at its own level:
  the default decision is "kept", which says nothing.
- An expanded exclude and a literal grant on one path: the literal wins
  in the filter rules, the deny wins in the backends. ateam decides
  before the backend, and keeps where each path came from.
- The limits count results, not the cost of the walk: `./**` walks
  `node_modules`, `~/Library/**` passes the `**` check. Decided
  2026-12-03, a second limit, on the entries a walk visits:
  - a warning above 10,000 entries visited, an error above 100,000;
  - a count and not a time: the same on every run for the same tree;
  - one profile attribute raises it, like the one for results;
  - the launch summary prints the entries visited and the time the walk
    took.
- The count is over the whole policy, not per filter: that is what the
  backend receives.
- `Build` runs for the launch, each outside place, `probe` and
  `profile show`: the walk runs once per launch and is shared. An
  exported `fence.json` holds the expansion of that moment; the export
  says so.
- `FilterSet.Check` runs when the config loads, with placeholder
  folders: it does not expand.
- A rename can move an expanded exclude out from under its rule
  (`mv sub sub2` for `./**/.env`): only read-only paths get pinned
  folders today. To probe on nono macOS; fence on macOS refuses the
  rename.

### Types and markers in a sandbox filter

Decided 2026-12-03:

| In a sandbox filter | What ateam does |
|---|---|
| `f:` or `d:` on a wildcard rule | accepted |
| `f:` or `d:` on a literal path | refused, an error when the profile loads |
| `marker:` rule | ignored, with a warning that says why |
| `xattr:` rule | ignored, with a warning that says why |

- A type on a wildcard rule works: the entry exists at launch and its
  type is known.
- A type on a literal path is refused: `exclude f:./.env` gives nothing
  when the file is absent at launch, which breaks "a literal path always
  holds".
- Markers, the reasons the warning gives:
  - a marker rule has no path, so it needs a walk of the whole tree;
  - a command can delete a marker in a folder it can write, and the
    folder is open at the next launch;
  - the filter rules keep the marker file itself, one more carve-out per
    folder.
- Attributes, the reasons the warning gives: the same walk, and the
  attribute in use means "not backed up", which says nothing about what
  a sandbox should hide.
- A warning and not an error, so a filter shared with a backup still
  loads.

### Smaller points

- No warning channel exists: `Paths` and `Check` return errors only. The
  `max-file-size` and `types` warnings need one, to the launch summary
  and `filter show`.
- Callers of `Paths` that need the granted folder: `cmd/filter.go`
  (`filter show --paths`), `cmd/probe.go`.
- Version 1 text to convert: 12 embedded filters, 14 test fixtures
  (`sandboxpolicy/filters_test.go`, `runtime/profile_compose_test.go`),
  one example in `CONFIG.md`. `~/.ateam/filters` does not exist on the
  owner's machine; `~/.ateam/ateam.hcl` was not read.
- Other invariants that stay in code: the profile files of a launch are
  excluded; a reopened read stays read-only; every writable path is
  readable under fence; no sandbox inside a sandbox.
- Docs and tests the plan did not name: `COMMANDS.md`,
  `OUTSIDE_COMMANDS.md`, `DEV.md`, the comment above the sandbox
  profiles in `defaults/ateam.hcl`, the help of `filter show`,
  `test/sandbox/sandbox-probe.sh` and `run-probes.sh`,
  `sandboxprobe/defaults.go`.

### Probes to run

- Does nono refuse the rename of a folder above a denied path?
- What nono's `default` profile grants in the home, and what a bypass on
  the home does (`nono why`, a `base/closed` suite).
- Rule and mount limits: 500 and 5000 paths under Seatbelt and bwrap.
- Does the fence fork grant its working folder on its own?

## Filters inside profiles (decided 2026-12-03)

This replaces parts of the sections above: the embedded filter files,
the `read`, `write` and `exclude` lists, the same-path rule applied by
ateam itself, and the two open cases of that rule (two profiles that
disagree, a filter named in `exclude`).

### Why

- `use` exists twice: in a profile it names profiles, in a filter it
  names filters. Both use names of the same shape (`a/b`), and
  `agent/secrets` is a profile and a filter.
- Most ateam filters are one or two lines, and the filter hierarchy
  repeats the profile hierarchy.

### The change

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
  `write_filter`. No `read`, `write` or `exclude` list.
- A block has no version line and is version 2.
- `read_filter`: an include is readable, an exclude is not.
- `write_filter`: an include is writable, an exclude is not writable.
  It has no effect on reads. (Today an exclude of a filter named in
  `write` closes reads too.) A writable folder with a part that must
  not be written can then be written in a profile; today that is a list
  in the code, for the git files.
- `use` in a profile names profiles. A `use NAME` line inside a filter
  block names a filter, for the rare shared one. The place says which.
  No filter has the name of a profile: refused.
- Profile A uses profile B: A's read filter is treated as using B's
  read filter, and the same for the write filters. The library then
  applies its own rules: closest match, `contradiction`, overrides that
  only reach down. ateam has no copy of the same-path rule.
- `--read PATH` and `--write PATH` are `override include` lines of the
  launch's own filters, which use the profile's.
- One check stays in ateam: a path excluded by the read filter and
  included by the write filter (the Keychains case). The library sees
  the two filters apart.

### Secrets and private files

`agent/` is for an agent's own files (`agent/claude`, `agent/codex`,
`agent/ateam`). What a sandbox closes moves to `sandbox/`:

- `sandbox/secrets`, what nearly everyone closes:
  - keys and credentials, as in `agent/secrets` today;
  - shell histories: they often hold tokens typed on a command line;
  - app data that holds logins: browsers, password managers, and on
    macOS `~/Library/{Application Support,Containers,Group Containers,
    Preferences,Cookies,Safari,Accounts,Keychains}`; the Linux
    equivalents of today's list;
  - the external volumes, control sockets and multiplexer folders that
    the `agent/secrets` profile holds today, unless they get a profile
    of their own.
- `sandbox/private-files`, personal content, a personal choice. The
  default list (decided 2026-12-03):
  - `~/Documents`, `~/Desktop`, `~/Downloads`;
  - `~/Pictures`, `~/Movies`, `~/Music` (new: not closed today);
  - cloud folders: `~/Dropbox`, `~/.dropbox`, `~/Library/CloudStorage`,
    `~/Library/Mobile Documents`;
  - `~/Library/{Mail,Messages,Calendars}`, and Thunderbird's folders.
- A project that lives under one of these folders still works: the
  granted folder is a longer path than the exclude.
- `sandbox/nono` and `sandbox/fence` use both.

The one place to set one's own list: a profile `sandbox/private-files`
in `~/.ateam/ateam.hcl`, which replaces the built-in one as a whole.
Every launch through the sandbox profiles picks it up. An `override`
line is for an exception (one project that needs `~/Documents/specs`),
not for defaults: an override only reaches down, so no single place
could reach every launch with one.

Checked in `CONFIG.md` ("the nearer layer wins per attribute"): a
profile redeclared in a later layer overrides only the attributes it
writes. A `sandbox/private-files` in `~/.ateam/ateam.hcl` that sets
`read_filter` replaces the built-in list as a whole and changes nothing
else of the profile. That is the behaviour wanted.

### What it costs

- The twelve embedded filter files fold into `defaults/ateam.hcl`.
- `ateam filter list` and `filter show` shrink or go; `profile show`
  prints the combined read and write filters.
- A filter file of the same name in `~/.ateam/filters/` no longer
  replaces a built-in list: a profile of the same name does, or an
  override.
- targy keeps a copy of the agent read rules: it compares with the
  output of `profile show`, not with a filter file.

### Still to settle

- The git option: the last stage. Two needs: reach the `.git` of a
  parent folder or of a worktree's repository; keep hooks from running
  or being written.

## Sandbox profiles: native and open (decided 2026-12-03)

This replaces "Base profiles" and "Choosing a base" above: no
`base/open`, no `base/closed`, no `base` attribute.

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

The same pair for fence.

- `native`: the sandbox as it comes. ateam adds no file rule of its own.
  Not the same under nono and under fence: that is its purpose. The
  docs say what each one gives.
- `open`: today's behaviour, forced. The home readable except secrets
  and private files, the working directory writable. The same under
  both backends, so one can switch.
- A profile tuned for one workplace starts from `native` and adds what
  it needs.
- Why this shape: profile lists and filters only add, so the smallest
  profile is the starting point and the others build on it. No override
  and no attribute is needed to choose between a closed and an open
  home.
- Why "native" and not "default": "default" does not say whose, ateam's
  or the sandbox's.
- In every case ateam keeps its fixed protections: its own files, and
  the refusal of the home or `/` as working directory.
- `sandbox/nono` and `sandbox/fence`, today's names, go. No backward
  compatibility is needed anywhere in this work (owner): only test
  cases use the sandbox profiles and filters so far.

To do before the docs can say what `native` gives:
- Today the code shapes both backends before any profile applies. nono:
  the home is granted, nono's own blocks that the profile does not
  exclude are lifted, a flag grants the working directory. fence: reads
  are denied by default by a setting ateam turns on, then the home is
  granted. All of that moves into `open`, or goes.
- Measure what each backend grants with nothing added (the probes
  listed above). What fence does without the deny-reads setting was not
  checked.

## When the probes run (decided 2026-12-03)

They are measurements on real backends, run from a normal terminal with
ateam's probe commands. Each is added to the probe suite, so it can be
repeated after a nono or fence upgrade, and its result goes into
`SANDBOX_DIFFERENCES.md`.

At the start of the stage that introduces `native` and `open`, before
its code is written:
- what nono and fence grant with nothing added by ateam. It decides what
  the docs of `native` say and what `open` has to add;
- whether Claude starts from `native` plus `agent/claude`, and what else
  it needs readable (its binary, toolchains, `~/.gitconfig`).

At the start of the wildcard stage:
- how many rules (macOS) or mounts (Linux) a backend accepts: runs with
  500 and 5,000 paths. The result limits (100, 500) are below that; the
  run confirms they are safe;
- whether renaming a folder above a closed path moves it out from under
  its rule, on nono macOS. If it does, ateam pins the folders above each
  expanded exclude, as it does for read-only paths.

## targy (decided 2026-12-03)

- targy gets out of configuring sandboxes: its `nono_profile` step and
  the sandbox filter blocks of `~/dotfiles/agents/agents.targy` go.
  Sandboxes are configured through ateam.
- Where targy needs the rules, it reads them from ateam
  (`ateam profile show`). The rules have one copy, here.
- How Claude Code and Codex are configured, with ateam or without it,
  is a next step after this work. Not part of this plan.
