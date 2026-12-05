# Fix: a grant written through a link, under ateam-fence on Linux

Status: deferred by the owner on 2026-12-04. Not needed today: on the
owner's Linux machines `~/.claude` is a real folder. To fix when a case
comes up.

## The problem

A profile grants a path that is, or passes through, a symbolic link, and
the folder that holds the link is not readable.

The case that showed it: `agent/claude` makes `~/.claude` writable, and
on the owner's Mac `~/.claude` is a link to `~/SyncDatabox/nicmac/.claude`.
Under `sandbox/BACKEND/project` the home is closed.

- ateam resolves a grant to the link's target. The backend holds the
  grant at the target.
- A command still opens `~/.claude/...`, by the link's name. With the
  home closed nothing can read the link entry, so the name leads
  nowhere.

Run on macOS, 2026-12-04, under nono with `native` plus `agent/claude`:
`~/.claude` was not writable although nono listed
`r+w /Users/nicolas/SyncDatabox/nicmac/.claude`.

## What is fixed

On macOS, both backends (`46692d6`): ateam makes each link entry on the
way to a granted path readable, the entry only, where the name is not
already readable and no exclude covers it.
- nono: a raw Seatbelt rule on the literal name.
- ateam-fence: an `allowRead` of the name.

Not yet run on macOS when this was written: the `project` probe suite
checks it.

## What is not fixed: ateam-fence on Linux

The fence fork builds the sandbox's filesystem from mounts (`bwrap`),
and mounts every path at its real location:
- `internal/sandbox/linux.go`, `resolvePathForMount`: a path is resolved
  with `filepath.EvalSymlinks` before it is mounted, "even when only an
  ancestor is a symlink". Its comment gives the reason: bubblewrap can
  fail when a destination path has a link in it (`/bin -> /usr/bin` on
  merged-usr systems).
- `NormalizePath` does the same for the entries of the configuration.

So inside the sandbox the target exists and the link's name does not.
Listing both the link and the target in the profile changes nothing:
both resolve to the same mount.

Seen in a container (Docker, the fork at `302a52b`): the granted folder
is reachable by its real path only.

What ateam does today: a warning at launch, naming the path, the link
and the target (`internal/sandboxpolicy/policy.go`, the warning that
ends "ateam-fence on Linux cannot make the link lead there"). The launch
is not refused.

## Who is affected

A launch under ateam-fence on Linux, with a closed home
(`sandbox/ateam-fence` or `sandbox/ateam-fence/project`), whose profile
grants a path through a link. With `open` the home is readable, the
link entry with it, and nothing is lost.

A program that only knows the link's name (`~/.claude`) then fails. One
that is given the real path works.

## Possible fix, in the fork

bubblewrap can create a link inside the sandbox: `--symlink TARGET
NAME`. For each link entry on the way to a granted path, the fork would
add one, after the mount of the target, so the name leads to the mount.

To settle then:
- Order: the folder that holds the link must exist in the sandbox (a
  `--dir` or a tmpfs for a closed home) before the link is created.
- A link whose target is not granted must not be created: it would name
  a path that is not there, which is harmless, but it tells a command
  where the target is.
- The link is the one seen at launch. One made or redirected during the
  session is not followed, as on macOS.
- How ateam tells the fork: a new list in the configuration (the names
  of the links), or the fork works them out from the unresolved paths
  it is given. The second needs `NormalizePath` to keep the path as
  written beside the resolved one.
- Upstream fence has the same behaviour: a change to offer there, or to
  keep in the fork.

## Steps, when resumed

1. In `~/projects/fence`, branch `fork`: the `--symlink` entries, tests
   in a container. Commit; the owner pushes.
2. In ateam: `make update-fence`, restamp the `native` profiles of
   ateam-fence (`TestNativeStamps`), pass the link names if the fork
   needs them, drop the warning.
3. A probe in the `project` suite for Linux: a linked folder granted for
   writing with the home closed, reached by the link's name. Run it with
   `make test-sandbox-docker`.
4. Record the result in `SANDBOX_DIFFERENCES.md`.

See also `fix_ateam_fence_cli_limits.md`, the other change waiting in
the fork.
