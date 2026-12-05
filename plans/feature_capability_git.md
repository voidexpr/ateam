# Plan: git as a capability

Status: not started, to design with the owner. Written 2026-12-04 from
the discussions of 2026-12-03 and 2026-12-04. It was stage 6 of
`feature_filter_v2_and_sandbox_changes.md`, whose other stages are
built.

## Direction (owner, 2026-12-04)

- Start moving to a model of named capabilities. A capability is a
  higher level name for something that needs discovery at launch: git
  first, later a terminal multiplexer, Docker.
- Naming one sets up, together, the outside commands, the read and write
  filter rules and whatever special code the case needs. A profile lists
  capabilities for those, and filters for plain paths.
- The git capability is on by default.
- Attributes then make it smarter or more restricted.

## The aim for git

Hooks must not be planted: a sandboxed command writes nothing that git
runs later outside the sandbox. Hooks that exist may run inside the
sandbox: it limits what they can do.

## Today

With the `open` profiles, when `.git` is a folder directly in the folder
ateam grants to the launch (the project root inside a project, else the
launch folder). Run under nono and fence on macOS, 2026-12-04:
- `git status`, `git add`, `git commit` work;
- writing `.git/config` is refused, so `git config --local`,
  `git remote add` and setting an upstream fail;
- creating a hook is refused;
- renaming `.git` is refused;
- after the command, `.git/config` and `.git/hooks` are compared with
  what they were: a change is listed, the versions from before are kept,
  and the launch exits with code 3 (`internal/sandboxpolicy/gitguard.go`,
  `ISOLATION.md`).

Under `native`, ateam adds nothing. Under nono that is no working folder
at all: git does not work.

Where it does not work, read from the rules, no probe yet:

| Situation | What happens |
|---|---|
| The repository root is above the granted folder | `.git` is outside the writable folder: a commit fails. History is readable under `open` |
| A worktree | `.git` is a file pointing to a git folder elsewhere, not writable: a commit fails |
| A worktree or a submodule, for the protection | The protection looks for a `.git` folder only: nothing applies when `.git` is a file |
| Hooks kept in the working tree (`core.hooksPath`, husky) | The files are writable, and run at the next commit outside the sandbox |
| `config.worktree`, the `config` and `hooks` of a submodule under `modules`, a file the config includes | Not protected |

## Attributes proposed

From the owner:
1. Detect a git folder in a parent folder.
2. Handle a worktree as well as a repository.
3. Read-only operations, or writes allowed.
4. Restrict edits of hooks.
5. Allow or deny git config, denied by default (as today).

Added in discussion, each worth an attribute:
6. Remote operations. `fetch` and `push` need the network hosts and
   credentials: an SSH agent socket, the keychain, or
   `~/.git-credentials`. Today `dev/github` opens hosts only. Local work
   only, or remotes too, is the largest gap.
7. Hooks kept in the working tree: whether "restrict edits of hooks"
   covers the folder `core.hooksPath` names.
8. Running hooks: not letting hooks run inside the sandbox, as one more
   layer. File rules cannot enforce it; ateam can set git's environment
   so hooks are skipped, which a command can undo.
9. Submodules and nested repositories: they follow the main repository's
   settings, or are left alone.

## Always on, not a choice

- The `.git` entry itself, folder or file, is neither renamed nor
  replaced nor repointed. Without it every other protection is bypassed.
- The files that carry config get the rule of `.git/config`:
  `config.worktree`, a file the config includes.
- The comparison after the command, whenever git is writable.
- git is not an outside command with no sandbox: it would run
  unsandboxed with the arguments a command chooses.

## Limits to document, outside the capability

- Global config: `~/.gitconfig` and `~/.config/git` must be readable or
  git fails (fatal on macOS). Readable under `open`, not under a closed
  home.
- Signed commits need `~/.gnupg` or an SSH signing key, which
  `sandbox/secrets` closes.
- A repository created or cloned during the session: its config and
  hooks did not exist at launch, so no rule covers them. Only the
  comparison after the command can catch a change there.

## How it can be built

The paths are only known at launch, so they cannot be written in a
profile's filter. ateam finds them and generates the rules.

1. Detection at launch: the git folder and the shared git folder of the
   granted folder, asked from git (already done for the Docker mounts,
   `cmd/runner_setup.go`). One step for a `.git` folder, a worktree and
   a `.git` in a parent folder.
2. Generated rules, added to the launch's filters as ateam's own. Not
   writable and still readable (a `write_filter` exclude):
   - the `.git` entry itself;
   - `config` and `config.worktree`;
   - `hooks`;
   - the `config` and `hooks` of each submodule under `modules`;
   - the folder `core.hooksPath` names, when it is in a writable place;
   - a file the config includes.
   Already built, for reading and for the global configuration only
   (2026-12-04, `internal/sandboxpolicy/gitincludes.go`): a launch that
   reads `~/.gitconfig` or `~/.config/git/config` also reads the files
   their `include` and `includeIf` lines name. A stopgap: the capability
   finds these files in its own discovery, and that code goes then. The
   owner is wary of following references found in files; see "As built"
   in `feature_filter_v2_and_sandbox_changes.md` for the limits.
3. Kept from today: the refusal to rename a folder above a protected
   path (now also above every excluded path under nono), and the
   comparison after the command.

Later, as one more layer and not in place of the rules: git as an
outside command with a sandbox of its own (`@ PROFILE`), so only git
writes the git folder. A command chooses git's arguments
(`rebase --exec`, `bisect run`, `submodule foreach` run any program), so
that sandbox needs the same protected paths.

## Earlier designs, kept for the record

Two attributes (owner, 2026-12-03):

| `git_restriction` | Meaning |
|---|---|
| `none` | ateam adds no git rule: the git folder follows the profile's filters |
| `read-only` | The git folder is readable and not writable |
| `hook-planting-protection` | Commits work; what can make git run a program stays read-only |

- `git_restriction_allow_worktree`, true or false: whether a git folder
  outside the granted folder is opened.
- A fourth value, `hook-disallowed`, was an idea: now attribute 8.
- Defaults decided then: `native` sets `none`, `open` sets
  `hook-planting-protection`, the second attribute is false in both.

A list of capabilities (owner, 2026-12-03):

| Capability | Reach |
|---|---|
| `git-read`, `git-write` | The repository or the worktree, whichever the granted folder is in |
| `git-repo-read`, `git-repo-write` | A repository only |
| `git-worktree-read`, `git-worktree-write` | A worktree only |

The direction above replaces the choice between the two: one git
capability, on by default, with attributes.

## To decide

- How a capability is written in a profile, and its attributes: a block,
  a list with settings, names with a suffix.
- How capabilities combine when a profile uses another: whether they add
  up like filters, and how one is turned off or narrowed.
- What "on by default" means for `native`, where ateam adds nothing
  today.
- The default of each attribute. Today's behaviour is: writes allowed,
  hooks and config not editable, no parent folder, no worktree, no
  remote.
- With attribute 1 or 2 off, a launch from a worktree or a subfolder of
  a repository reads and writes the working files and cannot commit: the
  launch summary should say so.
- Remotes: what the capability sets up (hosts, an agent socket, a
  credential helper), and how that meets `dev/github` and
  `sandbox/secrets`.
- Whether the comparison after the command also covers repositories
  created during the session.
- Probes to add: a worktree, a `.git` in a parent folder, a submodule,
  hooks in the working tree.

## Reference

nono issue 2157, "`.git` directory protection (especially
`.git/hooks`)", open, read on 2026-12-03. Claims of its commenters, not
verified here:
- A plain deny blocks reads too, and git fails without `.git/config`.
  What is needed is readable and not writable.
- `.git/config` matters as much as the hooks: `core.fsmonitor`, filter
  drivers and `core.hooksPath` name programs that ordinary git commands
  run. A shell prompt that shows git status runs them with no commit.
- Renaming `.git` and creating a new one, or rewriting a `.git` file,
  goes around a protection of the hooks.
- git run outside the sandbox for the agent runs what the agent asks.
