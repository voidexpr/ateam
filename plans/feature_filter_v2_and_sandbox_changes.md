# Plan: filter syntax version 2 and the sandbox changes that come with it

Status: plan, 2026-12-01, written from the autoversion side after a
walk-through with the owner. Nothing is built. The ateam code was read in
part only: every "to verify" below is a point for the review.

The syntax change itself is specified in
`~/projects/autoversion/plans/feature_filter_version_2.md` (a proposal to
the spec, `~/projects/targy/plans/spec_filter_syntax.md`). This file is
about what it means for ateam.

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
- The walk must not descend into a folder that is already excluded.
- The walk does not follow links: a match reached only through a link is
  not found.
- How many rules (Seatbelt) or mounts (bwrap) a backend tolerates. Each
  match is one. Not checked.
- nono on Linux lists the home entry by entry around each exclude: many
  expanded excludes multiply that list. ateam refuses nono on Linux for
  some cases already; to verify what applies.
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

- Wildcards: what each backend tolerates.
- Types and markers in a sandbox filter, now that the matcher expands.
- The git option: last stage.
- Two filters of one profile that disagree on a path; which exact reopenings become a longer path.
- The review of the special cases of `use`, in progress with the owner
  on the autoversion side: its result may change the points above.
