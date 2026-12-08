# Agent settings management: drop, default, override

Status: exploration, started with the owner 2026-12-07. Nothing here is built. The current direction (below) is three config directories for Claude, each with its own settings; the syntax and the modes that follow are what would fill and check them.

Before this: `ISOLATION.md` ("Agent behavior inside vs outside containers", "Separate config directory for the coding agent"), `CONFIG.md` (Agents), `defaults/ateam.hcl` (`agent "claude"`, `local.claude_sandbox`). The code that passes settings to the agents was not read for this plan.

## Goal

ateam decides what the agent's settings are for a run, key by key, from three sources: the user's own agent settings, ateam's defaults, and what the context of the run requires.

The case that started it:

- Strict by default: Claude's sandbox on, and deny rules on the file tools (`Read`, `Edit`, `Write`, `Glob`, `Grep`) for sensitive paths.
- Loose when a better sandbox is around (nono, ateam-fence, a container): Claude's sandbox off, and those deny rules gone, since the outer sandbox is the boundary.
- Everything else of the user's configuration kept: model, hooks, plugins, skills, theme.

Claude Code cannot express this on its own. Deny rules merge across every settings source and a deny always wins, so no extra source can remove one.

The same concepts should work for Claude (`settings.json`, JSON) and Codex (`config.toml`, TOML).

## Current direction: three config directories

Owner's direction, 2026-12-07. The strict and the loose settings do not share a file: each use has its own config directory, so nothing has to be removed at launch.

| Directory | Used by | Settings |
|---|---|---|
| `~/.claude` | Plain `claude`, outside ateam | Strict defaults: Claude's sandbox on, deny rules on the file tools. Or it refuses to start |
| `~/.ateam/chat_claude/` | Attended launches (`ateam chat`) | Barely any. An outer sandbox or container is the boundary. Per-run values are added as today (the add mode) |
| `~/.ateam/exec_claude/` | Unattended runs (`exec`, `report`, `code`, ...) | Close to `chat_claude`, without what serves a person at the keyboard: tool-specific hooks, notifications |

- Each directory is logged in with `ateam login`.
- One command creates the directories that are missing, or checks the ones that exist.

What this changes in the rest of this plan:

- The goal's case is met without a drop at launch: the strict deny rules are in `~/.claude` only, and ateam's two directories never hold them.
- The modes needed are **write** (fill a directory's settings file from `ateam.hcl`) and **add** (per-run values, as today). **Replace and run**, and the generated config directory, are not needed for this and are kept below as explored, not pursued.
- `drop` matters less: it serves `write` on a directory that already has content (`~/.claude`), not every launch.
- `default` and `override` keep their meaning for `write`: a default leaves what the owner changed in the directory, an override puts it back.

### The bootstrap and check command

A first idea, names open:

```bash
ateam config check          # the three directories: exists, logged in, settings as ateam.hcl says. Exit code 1 on a difference
ateam config sync           # create what is missing, write the settings, then say which directory still needs `ateam login`
```

- `check` writes nothing. Per directory it reports: present or not, the login (`claude auth status`), each settings key that differs from what `ateam.hcl` computes, and what is linked or missing (skills, `CLAUDE.md`).
- `sync` is `ateam config write` for each directory ateam owns, plus creating it. It does not touch `~/.claude` unless asked by name.
- A launch that finds its directory missing or logged out says so with the one command to run, as `ateam login` is asked for today.

### Open questions, issues and possible improvements

Fail-open:

- **`chat_claude` without a sandbox.** Its settings are loose by design. A launch with no outer sandbox or container (a profile with `container = "none"`) would run with no boundary at all. Options: ateam refuses that launch; or the agent's `outside_container` block adds the strict settings for that run (add mode: Claude's sandbox on and the deny rules, which add mode can do since they are additions).
- **The directory used without ateam.** `CLAUDE_CONFIG_DIR=~/.ateam/chat_claude claude` is a loose Claude. Improvement: a `SessionStart` hook written into both directories that refuses to start unless `ATEAM_IN_SANDBOX=1` or `ATEAM_IN_CONTAINER=1` is set. To test: whether such a hook can stop a session, and in `-p` mode.
- **`~/.claude` "refuses to start".** How: the same kind of hook, a managed setting, or a shell wrapper. Not chosen. A wrapper does not cover launches from an IDE or the desktop app.

What is not shared between the directories:

- **Skills, `CLAUDE.md`, subagents, commands.** They live in the config directory, so ateam's two directories start without the owner's. Options per item: a link to `~/.claude`, a copy at `sync`, or nothing. A link means a skill written for interactive use reaches unattended runs; `exec_claude` may want a shorter list. To decide per directory, in `ateam.hcl`.
- **Plugins.** Installed per config directory. Whether `enabledPlugins` in the settings is enough, or each directory needs its own install, was not checked.
- **`.claude.json`.** One per directory: onboarding flags, folder trust, user-scope MCP servers. `sync` has to write the onboarding flags so a first launch does not start the setup screens; trust prompts come once per directory and folder; MCP servers have to be listed again or copied. Which keys: to test.
- **Sessions.** `projects/` is per directory. A run of `exec_claude` is resumed (`ateam resume`) with that directory, so the interactive session that follows has no hooks or notifications. Whether a resume should switch to `chat_claude` (linking or copying the session) is open.
- **Logins.** Two more logins to keep alive, on top of `~/.claude`. Each is its own login, not a copy, so token rotation is not a problem. On macOS, whether the Keychain entry is per config directory: ateam's existing `config_dir` already depends on the answer; to confirm from the code.

Fit with what exists:

- **`ateam setup` and `config_dir`.** Today one separate directory for unattended agents (`state/agents/claude` under `~/.ateam`), chosen by `ateam setup`. The direction has two, at other paths. To decide: the paths (under `state/agents/` or at the top of `~/.ateam`), the migration of an existing directory and its login, and whether `ateam setup` becomes the `sync` command.
- **Which directory a launch uses.** `config_dir` is one attribute of an agent. Options: a second attribute for attended launches (`chat_config_dir`), or two agents (`claude`, `claude-chat`) and `ateam chat` picks the second.
- **Sandbox profiles.** `agent/claude` opens the agent's files inside a sandbox. It has to follow the directory of the launch, and both directories are inside `~/.ateam`, which stays closed as a whole (already handled for `config_dir`; to confirm for the attended path).
- **Docker modes.** `mount_claude_config` mounts `~/.claude/.credentials.json`. Which directory's credentials go into a container is open.
- **Per-project directories.** `claude-isolated` (`.ateam/.claude`) and `ateam setup`'s per-project choice: kept, or replaced by the two home-wide directories.

Drift:

- **A session writes its settings.** `/config` and `/permissions` in an attended session land in `chat_claude/settings.json`. `check` reports it. Whether `sync` resets it depends on the operation: an `override` key is put back, a `default` key is left. A rule added with `/permissions` is in neither: kept, reported, or removed is open.
- **Read-only settings under a sandbox.** The sandbox could keep the settings file read-only during the session, so nothing drifts. Claude's reaction to a refused write: to test.
- **`~/.claude` managed by ateam.** `sync` leaves it alone by default. If the owner wants its strict settings kept from `ateam.hcl` too, `drop` and `override` apply to a file with years of content: the diff and the kept copy matter most there.

Codex:

- The same three directories (`~/.codex`, `chat_codex`, `exec_codex`) with `CODEX_HOME`. Nothing tested.

## Today

- `agent "claude"` has `sandbox = local.claude_sandbox`: a settings JSON passed to Claude on top of its own files.
- `inside_container { sandbox = "" }`: no settings file, and ateam passes `--settings '{"sandbox":{"enabled":false}}'`.
- `sandbox_extra` adds paths and hosts to the sandbox lists.
- All of it adds to what Claude loads. Nothing can be removed, and a value is either always set or never set: there is no "only if the user did not set it".

## The three operations

| Operation | Meaning |
|---|---|
| `drop` | Remove a key, or entries of an array, from what the agent's own settings hold |
| `default` | Set a key only where it is missing after the drops |
| `override` | Set a key always |

Applied in that order: drop, default, override.

- A key that was dropped counts as missing, so a default can fill it.
- A drop and an override on one key path in the same layer are an error: the override alone says the same thing.

## Syntax

A `settings` block in an agent, and in its `inside_container` and `outside_container` blocks. Values are HCL, so one syntax renders to JSON or TOML.

```hcl
agent "claude" {
  settings {
    default = {
      cleanupPeriodDays = 30
      permissions = { defaultMode = "acceptEdits" }
    }
    override = {
      sandbox = local.claude_sandbox
    }
  }

  inside_container {                 # a container or an outer sandbox is the boundary
    settings {
      drop = [
        "sandbox",
        "permissions.allow",
        "permissions.ask",
        "permissions.deny[Read(*)]",
        "permissions.deny[Edit(*)]",
        "permissions.deny[Write(*)]",
        "permissions.deny[Glob(*)]",
        "permissions.deny[Grep(*)]",
      ]
      override = {
        sandbox = { enabled = false }
      }
    }
  }
}

agent "codex" {
  settings {
    default  = { model_reasoning_effort = "medium" }
    override = { sandbox_mode = "workspace-write" }
  }
  inside_container {
    settings {
      override = { sandbox_mode = "danger-full-access" }
    }
  }
}
```

### Key paths

- `default` and `override` are nested objects. Each leaf is one key path. An object given as a value is walked down to its leaves: `override = { sandbox = { enabled = false } }` sets `sandbox.enabled` and leaves the other `sandbox.*` keys alone.
- To replace a whole object, drop it and set it: `drop = ["sandbox"]` in a lower layer or the same context, then the keys wanted. (To check: whether a "replace this object whole" marker is needed.)
- An array is one leaf. `override` replaces it whole. `default` sets it only when the key is absent; an empty array is present.
- `drop` is a list of key paths as strings, dotted: `"permissions.allow"`.
- A key that holds a dot (an environment variable name, an MCP server name) is quoted inside the path: `"env.\"MY.VAR\""`. Not pretty; see the open questions.

### Array entries

`"PATH[PATTERN]"` drops the entries of the array at `PATH` that match `PATTERN`.

- The pattern is a glob on string entries: `permissions.deny[Read(*)]` drops every `Read(...)` rule and keeps `Bash(git push:*)`.
- `*` matches any characters, parentheses and slashes included. No other wildcard.
- An array of objects (Claude's hooks) is not covered by this form. See the open questions.

### Layers and contexts

- Config layers (project, ancestors, `~/.ateam`, built-in) and `base` agents combine per key path: the nearest layer that names a path decides for it, as for other attributes.
- `drop` lists add up across layers.
- A context block (`inside_container`, `outside_container`) is applied after the agent's own block, with the same three steps. So a context can drop what the agent's block left, and override what it set.
- `ateam env` and `--dry-run` list each key path of the result with its origin: the user's file, dropped (by which layer), default, override.

### Mapping to today's attributes

- `sandbox = JSON` becomes `settings { override = { sandbox = ... } }`.
- `inside_container { sandbox = "" }` becomes the `drop` and `override` of the example above.
- `sandbox_extra` adds entries to arrays. None of the three operations adds to an array: see "append" in the open questions.

## What each agent's own rules allow

### Claude

Sources, weakest first: user (`<config dir>/settings.json`), project, local, the `--settings` file, managed. Managed settings always apply and are ignored by this plan.

- Scalars: the strongest source wins.
- Arrays (`permissions.allow`, `permissions.deny`, hooks): merged across sources. A deny always wins.
- So through `--settings`: `override` works for scalars and objects, `default` works if ateam reads the files first, `drop` does not work for anything merged.

Run by the owner, 2026-12-07, Claude Code 2.1.x:

| Tested | Result |
|---|---|
| `--setting-sources local --settings FILE`: is the user file read | No (`/status` shows nothing loaded) |
| Same launch: is the user file written | Yes. `/config` changes and `/permissions` rules with the User destination land in `~/.claude/settings.json` |
| The `--settings` file | Never written |
| `~/.claude.json` | Changes at every launch (caches, counters, per-project state). Useless to diff whole |
| Folder trust | Shared: `hasTrustDialogAccepted` is per path in `~/.claude.json`, whatever the sources |
| `--setting-sources project,local`: `~/.claude/CLAUDE.md` | Still loaded |
| `--setting-sources project,local`: user skills | Lost (`grill-me` not available) |
| `--setting-sources project,local`: plugin subagents | Not listed. Probably because `enabledPlugins` was not read; not checked |

Consequence: leaving `user` out of `--setting-sources` and passing a rewritten copy through `--settings` loses the user's skills. It is not a way to get real drops.

### Codex

Not tested. From memory of its documentation:

- `$CODEX_HOME/config.toml`, then `-c key.path=value` flags on top.
- No way to leave `config.toml` out, and `-c` cannot remove a key.
- Arrays given with `-c` probably replace the file's array; not checked.
- So through flags: `override` works, `default` works if ateam reads the file first, `drop` works only for a key that has a neutral value to set instead.

## Modes

How the result of the three operations reaches the agent. The operations and their syntax are the same in every mode; what a mode can honour differs.

| Mode | The agent's own files | drop | default | override | Several ateam at once |
|---|---|---|---|---|---|
| add (today) | Untouched, loaded as they are | No for merged arrays (Claude); neutral values only (Codex) | Yes, ateam reads the files first | Yes | Fine |
| write | Rewritten in place, once, by a command | Yes | Yes | Yes | Not concerned: no run |
| replace and run | The run sees exactly the computed settings | Yes | Yes | Yes | The problem to solve |

### add

- Claude: `--settings FILE`, the file written under `runtime/` for the run. Codex: `-c` flags.
- A `drop` the mode cannot honour is an error that names the key path and the mode, at planning time. Not a silent no-op.
- Enough for: sandbox on or off, defaults, any scalar. Not enough for the goal's deny rules.

### write: `ateam config write`

Applies the operations to the settings file of an agent's config directory and stops. No agent run.

```bash
ateam config write --agent claude --dry-run     # the diff, nothing written
ateam config write --agent claude               # write, keep the previous file beside it
ateam config write --agent claude --context inside_container
```

- For a config directory ateam owns (`config_dir`, `ateam setup`): the natural way to keep it in line with `ateam.hcl`.
- For the default installation (`~/.claude`, `~/.codex`): manages it from `ateam.hcl`, on request only.
- Written once, for one context. It cannot follow the context of each run, so it does not give "strict by default, loose under a sandbox" on its own. It pairs with add: write the stable part, add the per-run part.
- A `drop` here is permanent: the rule is gone from the file. The previous file is kept, and the diff is shown before writing.
- Idempotent: a second run changes nothing.
- The command name is a first idea. (To check: whether `ateam setup` should carry it.)

### replace and run

Explored, not pursued: the three config directories of the current direction make it unnecessary. Kept for the findings.

The run gets exactly the computed settings: the user's file through drop, default, override, and nothing else from that source. Three ways, none chosen:

| Way | How | Problem |
|---|---|---|
| In place | Rewrite the config directory's settings file before the run, restore it after | Two ateam runs with different parameters, or a run and the owner's own session, share one file. A crash leaves the rewritten file |
| Source left out | `--setting-sources project,local` and the rewritten copy as `--settings` | Loses user skills (tested). Claude only |
| Generated config directory | A folder built by ateam: the rewritten settings file, the rest linked to the real config directory. `CLAUDE_CONFIG_DIR` or `CODEX_HOME` points to it | A login for the folder; `~/.claude.json` is separate. Details below |

The generated config directory is the only one that works with several ateam at once, if runs with different results do not share a folder:

- One folder per distinct result, named by a hash of the computed settings: `state/agents/claude-derived/HASH/`. Runs with the same parameters share it; runs with different parameters do not meet.
- The settings file is written when the folder is created and checked (same hash) at each launch.
- Linked to the real directory: `CLAUDE.md`, `skills/`, `agents/`, `commands/`, `plugins/`, `projects/` (the sessions, for `ateam resume`).
- What a session writes to its settings (`/config`, `/permissions` with the User destination) lands in the generated file, not in the owner's. ateam compares on exit and reports the change; the next launch starts from the owner's file again.
- Costs, to measure:
  - Login. On macOS the Keychain entry may be tied to the config directory, so each folder may need its own login. One folder per hash makes that worse. If so: one stable folder per agent and context (`claude-derived/inside_container`) instead of per hash, which brings back sharing between runs of that context.
  - `~/.claude.json` is separate: trust prompts come again, user-scope MCP servers are not there. ateam would copy chosen keys when it builds the folder.
- Codex: the same shape, `config.toml` rewritten and `auth.json` linked. Whether Codex accepts a linked `auth.json`, or replaces the link when it refreshes the token, is not known.

Project and local settings files (Claude) are not rewritten by any of this: Claude still loads them. An `override` prevails over them; a `drop` does not reach their arrays. To reach them the generated directory would have to come with `--setting-sources user` and ateam would merge the three files itself.

## To test

- A deny rule under `--dangerously-skip-permissions`: is `Read(~/.ssh/config)` still refused. If it is not, the goal needs no drop of deny rules for unattended runs.
- Where "Yes, and don't ask again" writes when `local` is left out (with a command that has to ask, like `touch`).
- The `--setting-sources user` run.
- Hooks and `enabledPlugins` given through `--settings`: do they behave as from the user file.
- Paths in permission rules and sandbox settings moved from the user file to another file: do they resolve to the same place.
- A generated config directory: do skills, agents and plugins load through links; does `--resume` work with a linked `projects/`; is the login shared with `~/.claude` on macOS; which keys of `~/.claude.json` are needed.
- Claude's reaction when its settings file is read-only (a way to stop write-back in add mode under a sandbox).
- Codex: arrays with `-c`, a project's `.codex/config.toml`, a linked `auth.json`.

## Open questions

- **append.** A fourth operation that adds entries to an array (`permissions.deny`, the sandbox lists), which is what `sandbox_extra` does today. Without it, adding one deny rule means overriding the whole array.
- **Key paths with dots.** The quoted form, or a list form (`["env", "MY.VAR"]`) for the rare case.
- **Arrays of objects.** Dropping one hook: a selector on a field (`hooks.PreToolUse[matcher=Bash]`), or only the whole array.
- **Undoing a drop.** How a nearer layer cancels a drop of a farther one. An `override` line in the style of the profile filters, or not at all.
- **Which mode is the default**, and where it is set: on the agent (`settings_mode`), on the profile, or implied (replace only where a `drop` needs it).
- **Attended launches.** `ateam chat` uses the owner's own configuration today. Whether the settings block applies there, and with which mode.
- **Write-back in add mode.** Read-only settings file under a sandbox; a comparison of the `permissions` key on exit without one (exit code 3, as for `.git/hooks`).
- **The separate config directory** (`ateam setup`) and the generated one: whether they are one concept. A directory ateam owns could be the generated directory with nothing linked.
