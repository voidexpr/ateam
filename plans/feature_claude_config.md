# Claude configuration with sandboxes managed outside Claude

Status, 2026-11-25: proposal. Nothing built. The Claude Code behaviors it relies on come from its documentation read on 2026-11-25; the ones that were not found there are listed under "To test first".

## Goal

- Sandboxing is decided outside Claude: by `ateam chat` and its profiles (nono, fence).
- Claude's own settings stay Claude's: it rewrites them (model, plugins, permission answers) and that must keep working.
- A `claude` started directly, by mistake, still runs under a tight default sandbox.
- One source for the path and host lists: ateam's filters and profiles.

Not a goal: stopping the owner, or a process already running as the owner, from starting `claude` another way. See "Limits".

## Summary

| Piece | Where | Owner | Changes when |
|---|---|---|---|
| Claude's own settings: model, plugins, hooks, status line, permission answers | `~/.claude/settings.json` | Claude and the user | Any time, by Claude itself |
| The guard: a shell prefix, a file-tool hook, the built-in sandbox pinned off, command denies | `managed-settings.d/50-ateam-guard.json`, root owned | ateam, installed once | An ateam upgrade |
| The default policy for a plain `claude` | An ateam profile, `guard/default` | ateam config | Edited like any profile |
| The policy for a session started on purpose | `ateam chat --profile ...` | ateam config | Per project |

- `~/.claude/settings.json` holds no sandbox block and no `Read`/`Edit` deny rules.
- The guard decides at each call whether it is inside an ateam launch. Inside: it does nothing. Outside: it enforces `guard/default`.
- `~/dotfiles/bin/claude-sandbox.sh` and its generated settings files are retired.

## Why this shape

Facts about Claude Code settings that drive it:

| Fact | Consequence |
|---|---|
| Precedence: managed, then `--settings`, then project local, project, user. Scalars: highest wins. | A user-level default can be switched off by a project's `.claude/settings.json`. |
| Lists (permission rules, sandbox paths, domains) are combined across sources. Nothing can remove an entry. | A `Read(...)` deny in the user file cannot be lifted for one launch. |
| A deny rule beats any allow, and applies under `--dangerously-skip-permissions`. | User-level file denies are a floor under every ateam profile. A profile that reopens `~/.ssh/config` would work for `cat` and fail for the Read tool. |
| The built-in sandbox covers Bash commands only. Read, Edit, Write, Glob, Grep follow permission rules. Hooks and MCP servers run outside it. | The built-in sandbox alone never restricted the file tools. |
| A managed `sandbox.enabled` beats `--settings`. | A managed default sandbox would lock ateam out. |
| `/model` and `/config` write `~/.claude/settings.json`. `--settings` files are never written. | ateam must not own or regenerate the user file. |
| No includes at user level. Only the root-owned `managed-settings.d/` composes fragments. | The one place for a fixed, composable piece is the managed directory. |
| `CLAUDE_CODE_SHELL_PREFIX` wraps Bash tool calls, hook commands, status line commands and stdio MCP server startup. The command arrives as one argument. | ateam code can sit in front of every Bash command without the built-in sandbox. |
| `PreToolUse` hooks see every Read, Edit, Write, Glob, Grep call with its path, and can block it. | ateam code can sit in front of the file tools too. |

So: put the enforcement in ateam's code, called through the prefix and a hook. Because that code decides for itself whether to enforce, it can be pinned in managed settings without locking ateam out. Managed settings are also out of reach of Claude's own rewrites and of project files.

## Settings layout

### `~/.claude/settings.json`

Stays Claude's. To remove from the current file:

- Every `Read(...)` and `Edit(...)` entry of `permissions.deny`. The guard hook replaces them.
- The `Bash(...)` entries of `permissions.deny`. They move to the managed fragment.
- No `sandbox` block is added.

Everything else is untouched: `model`, `effortLevel`, `hooks`, `statusLine`, `enabledPlugins`, the `WebFetch(domain:...)` allows, `defaultMode`.

### The managed fragment

`/Library/Application Support/ClaudeCode/managed-settings.d/50-ateam-guard.json` on macOS, `/etc/claude-code/managed-settings.d/50-ateam-guard.json` on Linux.

```json
{
  "sandbox": { "enabled": false },
  "env": { "CLAUDE_CODE_SHELL_PREFIX": "/usr/local/bin/ateam-guard-shell" },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "^(Read|Edit|Write|Glob|Grep|NotebookEdit)$",
        "hooks": [
          { "type": "command", "command": ["/usr/local/bin/ateam", "guard", "hook"], "onFailure": "block" }
        ]
      }
    ]
  },
  "permissions": {
    "deny": [
      "Bash(rm -rf *)", "Bash(rm -fr *)", "Bash(sudo *)", "Bash(mkfs *)", "Bash(dd *)",
      "Bash(wget *|bash*)", "Bash(wget *| bash*)",
      "Bash(git push --force*)", "Bash(git push *--force*)",
      "Bash(ateam:init)", "Bash(ateam:install)"
    ]
  }
}
```

- The exec-form hook syntax (a command given as a list) is to be checked against the hooks reference.
- `sandbox.enabled: false` is pinned so no project file can wrap the guard in a built-in sandbox that only hides the canary.
- The hook is exec-form on purpose: the prefix wraps shell-form hooks, and a wrapped guard hook would run inside the per-command sandbox and conclude it is inside ateam.
- `onFailure: "block"`: hooks fail open by default.
- The command denies apply inside ateam launches too. They are a floor, kept from the current settings.
- Installed by `sudo ateam guard install`. `ateam guard install --print` shows the fragment and the files it would write.
- If another managed source exists (an MDM profile, server-managed settings), the file may be ignored. `/status` in Claude shows which source is active.

### Per launch

Nothing. With the built-in sandbox pinned off, `ateam chat` no longer needs `--settings '{"sandbox":{"enabled":false}}'`. Keep passing it until the fragment is installed.

## The guard

Two entry points in the ateam binary, one decision.

### Inside or outside an ateam launch

The guard is inside if either holds:

1. **The canary is denied.** A root-owned, world-readable file with known content, installed with ateam (for example `/usr/local/share/ateam/canary`). Every ateam profile denies reading it, as an implicit rule no profile setting lifts. The guard reads it: the expected content means no ateam sandbox is around it. An error or other content means inside.
2. **An ancestor is the ateam binary.** For `container = "none"`, and for nono on Linux, where Landlock cannot deny one file inside a grant. The guard walks its parent processes and compares their executable with its own root-owned path.

- Content is compared, not just success: fence on Linux masks a file so it reads as empty.
- Root ownership matters: a process of the same user cannot remove the canary to fake "inside".
- The ancestor check cannot replace the canary: inside a sandbox the launcher is usually not inspectable.

### `ateam guard hook` (file tools)

- Reads the hook input: `tool_name`, `cwd`, and `tool_input.file_path`, or `path` and `pattern` for Glob and Grep.
- Inside: exits 0.
- Outside: resolves symlinks, then asks the same policy check ateam already uses for fence (`CheckReadPath`, `CheckWritePath`) against `guard/default` with `cwd` as the working folder. A refusal exits 2 with the rule that matched.

### `ateam-guard-shell` (Bash)

- Receives the full command line as `$1`.
- Inside: `exec` the shell on `$1`.
- Outside: runs `$1` under the embedded fence with `guard/default`, the same path as `ateam fence-exec`.
- Outside, on the first call of a session, prints one line: "not started through ateam: default sandbox applied (profile guard/default)".

### What the prefix also wraps

The prefix wraps more than Bash tool calls. In a plain session these also run inside the default sandbox:

| Wrapped | In the current settings | Effect |
|---|---|---|
| Shell-form hooks | `say ...` / `afplay` notifications, `herdr-agent-state.sh`, `rex __internal session-start` | May fail under the sandbox (audio services, their own state files). Convert to exec-form, which skips the prefix, or open what they need in `guard/default`. |
| Status line command | `~/.claude/statusline/target/release/statusline` | Runs sandboxed. Needs read access to what it shows. |
| stdio MCP servers | None configured at user level; plugins may add some | Run sandboxed. A server that needs the keychain or open network breaks. |

This is the main practical cost of the scheme. It is also a gain: MCP servers are not covered by Claude's built-in sandbox at all.

### Telling a hook from a Bash command

No documented marker says what the prefix is wrapping. The wrapper gets the command text in `$1` and the harness's stdin. Three ways to treat some commands differently:

| Way | How | Limits |
|---|---|---|
| Exec-form hooks | A hook written as a list skips the prefix and runs unsandboxed. Documented. | Hooks only. No exec form is documented for the status line or MCP servers. |
| Exact-match table | ateam's config maps a command text to `unsandboxed` or to a named profile. The wrapper compares `$1` with the table. | The table must come from a file the model cannot write: the user layer of ateam's config, never the project. Whether `$1` equals the text in the settings file, byte for byte, is to test. |
| Hook input on stdin | A hook gets JSON with `hook_event_name` on stdin; a Bash tool call does not. The model controls `$1`, not the wrapper's stdin. | It tells "a hook", not "which hook". A project file can define hooks and the model can write project files, so this alone grants nothing. Usable as a second condition beside the table. |

Proposal: the exact-match table, with a profile per entry rather than a plain exemption where one is enough.

```hcl
guard {
  command "notify" {
    match   = ["dir=$(jq -r 'if .agent_id then empty else .cwd | split(\"/\") | last end'); ..."]
    profile = "unsandboxed"
  }
  command "statusline" {
    match   = ["~/.claude/statusline/target/release/statusline"]
    profile = "guard/statusline"       # reads ~/.claude and the working folder, no network
  }
}
```

- Matching is on the whole text. A prefix or a pattern would let a Bash command ride on an entry.
- An entry trusts the programs its text names. Those must not be writable under the default profile: `~/.claude/hooks/` and the status line binary are outside the working folder, except in a session started inside that very folder.
- `ateam guard commands` could list the hook, status line and MCP commands found in the settings files with the entry each one matches, so a missing entry is visible before it fails.

## The default profile, derived from the current setup

Sources: `~/dotfiles/bin/claude-sandbox.sh` (the settings file it generates) and `~/.claude/settings.json`.

### What the current setup does

- **Reads:** open, except the `Read(...)` denies (keys, credentials, browsers, password managers, mail, messages, personal folders). The script's `allowRead` list reopens some denied paths for Bash commands.
- **Writes:** the current folder, `~/.ateamorg`, `/tmp`, `/var/folders`, and a list of toolchain caches and state folders.
- **Network:** an 11-host allowlist, all of localhost, all unix sockets.
- **Escapes:** `ateam:*` runs outside the sandbox; `allowUnsandboxedCommands` is off.
- **File tools:** covered only by the `Read`/`Edit` deny rules, not by the sandbox.

### Mapping

| Current rule | In ateam | Note |
|---|---|---|
| `Read(...)` denies for keys and credentials | `agent/secrets` | Already covered, and wider: the whole of `Library/{Application Support,Containers,Group Containers,Preferences}`. |
| `Read(~/SyncDatabox/nicmac/.ssh/**)`, `.wireguard`, `~/Data` | A user-layer filter, `local/secrets` | Machine specific. |
| `Read(/Volumes/safe2023/**)` | `system/removable` | Covers all of `/Volumes`. |
| `Read(~/.npmrc)`, `Read(~/.npm/**)` | Not in `agent/secrets` | To add to `local/secrets`, or to `agent/secrets` if general. |
| `Edit(~/.bashrc*)` | fence's own protected paths | Shell startup files are never writable under fence. |
| `allowWrite`: Go, Rust, Python, Node, Deno caches | `dev/go`, `dev/rust`, `dev/python`, `dev/node`, `dev/deno` | Covered, when the language profile is added. Not in the base. |
| `allowWrite`: `~/.claude`, Claude caches | `agent/claude` | Covered. |
| `allowWrite`: `~/.gradle`, `~/.m2`, `~/.cache/gradle` | None | No `dev/java` profile exists. |
| `allowWrite`: `~/.docker/*`, `~/Library/Containers/com.docker.docker`, `~/Library/Group Containers/group.com.docker` | None | See "Docker" below. |
| `allowWrite`: `~/Library/Application Support/Google/Chrome for Testing` | None | For Playwright. Belongs to a browser capability later. |
| `allowWrite`: all of `~/.cache`, all of `~/Library/Caches`, `~/.cargo`, `~/go`, `~/.local/bin`, `~/.config/git` | Narrower in `dev/*` | The current grants are wider than the filters. Keep the narrow ones; add back what breaks. |
| `allowWrite`: `/tmp`, `/var/folders` | fence: `/tmp/fence` and the per-user temporary folder | Narrower. |
| `allowWrite` / `additionalDirectories`: `~/.ateamorg` | None | Old layout. ateam's own files are closed by default now; `agent/ateam` opens them. |
| `allowRead`: `~/.git-credentials`, `~/.npmrc` | A decision | These reopen two denied secrets so `git` and `npm` can authenticate. See open question 2. |
| `allowRead`: system folders | fence defaults | Covered. |
| `allowRead`: toolchain and config paths in the home | Read lists of `dev/git` and `dev/*` | Needed now that the base excludes the home. See "The profile". |
| Domains: `github.com`, `*.github.com`, `*.githubusercontent.com` | `dev/github` | |
| Domains: `registry.npmjs.org`, `pypi.org`, `crates.io`, `proxy.golang.org`, `vuln.go.dev` | `dev/node`, `dev/python`, `dev/rust`, `dev/go` | The profiles add the hosts these tools also need (`files.pythonhosted.org`, `sum.golang.org`, ...). |
| Domains: `api.anthropic.com`, `claude.ai` | `agent/claude` | |
| `localhost`, `allowLocalBinding` | All of localhost | ateam opens it whenever a host is listed, on macOS. |
| `allowAllUnixSockets` | Dropped | `system/sockets` closes the Docker and system sockets. |
| `excludedCommands: ateam:*` | Dropped | See open question 3. |
| `Bash(...)` denies | Managed fragment | Not a sandbox rule. |
| `permissions.allow`, `defaultMode` | `~/.claude/settings.json` | Claude's behavior, not a sandbox rule. |
| `--path DIR`, `--cmd`, `--always-approve`, `--one-shot`, `--remote` | `ateam chat --write DIR`, arguments after `--`, `ateam exec` | The script's wrapper options. |

### The profile

```hcl
filter "local/secrets" {
  rules = <<-EOF
    version 1
    exclude /SyncDatabox/nicmac/{.ssh,.wireguard}
    exclude /Data
    exclude /.npmrc
  EOF
}

# The base: nothing of the home but the working folder. The secrets and
# personal folders stay excluded by name, so a profile that reopens a wide
# area (the home, a parent of projects) does not reopen them.
profile "base/workdir" {
  home = "closed"            # proposed attribute: nothing below the home is readable unless listed
  use  = ["agent/secrets"]
  read = ["local/secrets"]
}

profile "dev/git" {
  read = ["~/.gitconfig", "~/.config/git"]
}

profile "guard/default" {
  container = "fence"
  use       = ["base/workdir", "agent/claude", "dev/git"]
}
```

Decided 2026-11-25: the base is tighter than today's setup. It reads and writes the working folder only. Language profiles extend it. The secrets and personal-folder excludes are kept as well, for safety.

What it gives:

- **Writing:** the working folder, and what `agent/claude` needs. Nothing else.
- **Reading:** the working folder, Claude's own files, the git configuration, and the system folders fence leaves readable. Sibling folders and the rest of the home are neither readable nor writable.
- **Git:** `.git/config` and `.git/hooks` of the working folder are read-only.
- **Network:** the hosts of `agent/claude`, and localhost.
- **No toolchain.** `go test` or `npm install` fail in a plain session until a language profile is added to `guard/default` in the user's config (`use = [..., "dev/go"]`). The line printed on first use says so.
- **Home or `/` as the working folder:** ateam refuses to run there today. For the guard, a refusal would make a plain `claude` in the home unusable; the proposal is to enforce with no writable working folder instead.

What this base needs from ateam, not there today:

- **Read lists in the `dev/*` profiles.** They assume the home is readable and list write paths only (`dev/go-read` is the one exception). With the home excluded, each needs what its toolchain reads there. The script's `allowRead` list is a start:

  | Profile | Read paths to add (from the script; to complete by running the tools) |
  |---|---|
  | `dev/go` | `~/go/bin` and the module cache when not under `~/go/pkg` |
  | `dev/rust` | `~/.cargo/bin`, `~/.cargo/config`, `~/.cargo/config.toml`; `~/.rustup` is not in the script and is likely needed |
  | `dev/python` | `~/.config/pip`, `~/.pip`, `~/.poetry`, `~/.config/pypoetry`, `~/.local/share/{uv,pypoetry}` |
  | `dev/node` | `~/.local/share/pnpm`, `~/.yarnrc`, `~/.yarnrc.yml`; a version manager's folder (`~/.nvm`, ...) if one is used |
  | all | `~/.local/bin` |

- **A closed home as a profile attribute**, not as `exclude = ["~"]` with reopened paths. Today a profile reads everything below the home except its excludes. Writing the base as an exclude would turn every `read` entry into a carve-out, which depends on the fence fork and cannot be rendered for Landlock. As an attribute, each backend maps it natively:

  | Backend | `home = "closed"` |
  |---|---|
  | fence | Its `defaultDenyRead` mode. `read` entries are plain allows. Upstream fence is enough. |
  | nono, macOS | No grant of the home in the Seatbelt profile. |
  | nono, Linux | No grant of the home in the Landlock rules. Landlock only allows, so a short list of grants is what it expresses best. |

  State of the code on 2026-11-25 (`internal/sandboxpolicy/`, read, not run):

  - Writing is already opt-in: the working folder plus `write`.
  - Reading is not: both renderers grant the home unconditionally (`AllowRead: [Home, ...]` in `RenderFence`, `Read: [Home, ...]` in `RenderNono`). A profile can only subtract with `exclude`.
  - fence: the renderer already sets `DefaultDenyRead: true`. A closed home means leaving the home out of `AllowRead`.
  - nono, macOS: leave the home out of `Read`. The code that lifts nono's own blocked paths assumes the home grant covers them; to review.
  - nono, Linux: refused outright today. With a closed home it could be enabled for a profile with no exclude inside a grant and no read-only path in the working folder.
  - `--exclude ~` is accepted today and reaches the backend as a deny of the home with carve-outs. Run on 2026-11-25 with the new `closed-home` probe suite:
    - fence fork, Linux (Debian container, as root): works.
    - fence fork, macOS: works. `git status` fails with "unable to access ~/.gitconfig: Operation not permitted", so `dev/git` is needed, not optional.
    - nono, macOS: does not start. The working folder is writable and not readable; ateam reopens the listed paths and not the working folder.
    - See the "home closed as a whole" row of `SANDBOX_DIFFERENCES.md`.
- **What a closed home does not fix on nono Linux:** a named exclude inside a wider grant that a profile adds later (`~/.config` reopened, `~/.config/gh` excluded) still needs listing entry by entry or a refusal; and `.git/hooks`, `.git/config` stay writable inside the working folder. Both are a deny inside a grant.
- **`ateam probe`** is the tool to find what a toolchain reads: compare a run in place with a run under the profile.

`~/.npm` is left out of the filter: the current `Read(~/.npm/**)` deny closes a folder that `dev/node` needs writable. The two rules conflict today as well; the script reopens it for Bash through `allowWrite`.

## What changes for the user

| Today | After |
|---|---|
| `claude-sandbox.sh` generates a settings file per launch | `ateam chat --profile ...` |
| Plain `claude`: no sandbox, file denies from the user file | Plain `claude`: `guard/default`, enforced by ateam code, one line printed |
| Two copies of the secrets list (script and user file), plus ateam's filter | One: ateam's filters |
| A profile cannot reopen a path for the Read tool | It can: no file denies left in Claude's settings |
| `/model` and plugin toggles rewrite a file that also holds policy | They rewrite a file that holds none |

## Limits

- **Tier 1 only.** The detection proves "something hides the canary" or "ateam is an ancestor". Whoever chooses how `claude` is started can defeat it: an outer sandbox that hides only the canary, `--bare`, another binary. That is the owner, or a process already running as the owner. It holds against a cloned repository's settings and against a prompt-injected model in a plain session, which is the case to cover.
- **A wide ateam profile is allowed on purpose.** A debug profile that denies only the canary is a valid launch.
- **Stronger tiers**, not planned here: the guard asks the launcher over the per-sandbox socket; then signed profiles. See `research/ResearchNetworkSandboxing.md` §3.3 and §3.4.
- **Not covered by a hook or the prefix:** the `!` prompt and files attached with `@`, both typed by the user; whether Monitor commands are wrapped is not documented.
- **Linux:** fence on Linux is experimental in ateam, and needs `bwrap` and `socat`.

## To test first

Each of these decides whether the scheme holds. None is documented.

1. Hooks run, and a hook's refusal holds, under `--dangerously-skip-permissions` and in auto mode.
2. A managed `env` block may set `CLAUDE_CODE_SHELL_PREFIX`, and a project `env` block cannot override it.
3. A managed `sandbox.enabled: false` holds against a project file that sets `true`.
4. Exec-form hooks skip the prefix, and their exact JSON form.
5. `NotebookEdit` is a valid hook tool name; the field names of its input.
6. The prefix accepts a bare executable path only, or also a command with arguments.
7. Start-up cost of the embedded fence per Bash command.
8. The current hooks and status line under the default sandbox.
9. The ancestor check on macOS and Linux, from inside and outside a sandbox.
10. A subagent's tool calls reach the same hook.
11. For a hook and for the status line, `$1` equals the command text of the settings file, and the hook input is still on the wrapper's stdin.
12. `home = "closed"` on each backend: the working folder readable and writable, a listed path readable, a sibling folder not.
13. Claude itself starts and works under `base/workdir` plus `agent/claude`: its shell snapshot, its temporary files, its update check.

## Phases

| Phase | Content |
|---|---|
| 0 | The tests above, by hand, with a throwaway fragment. |
| 1 | `base/workdir`, `dev/git`, `guard/default` and the `local/secrets` filter. Read lists for the `dev/*` profiles, found with `ateam probe`. Run `ateam chat --profile guard/default,dev/go` daily to tune them. No Claude settings change yet. |
| 2 | Canary file and its implicit deny in every profile. `ateam guard hook`, `ateam-guard-shell`, the `guard` command table, `ateam guard install`. |
| 3 | Install the fragment. Remove the `Read`/`Edit`/`Bash` denies from `~/.claude/settings.json`. Retire `claude-sandbox.sh`. |
| 4 | The same for Codex, if its configuration offers equivalent entry points. Not looked at. |

## Open questions

1. **Choosing language profiles for a plain session.** `guard/default` is one profile for every folder. Options: the user adds the languages they use everywhere; or a user-layer table maps a folder to a profile. A project file must not choose: the model can write it.
2. **`~/.git-credentials` and `~/.npmrc`.** Today Bash commands can read them. Keeping that lets `git push` over HTTPS and private `npm` installs work, and exposes two tokens to every command. The alternative is secret injection (phase 3 of the sandboxing plan).
3. **`ateam` from a plain session.** Today `ateam:*` runs unsandboxed. Under the guard an inner `ateam` would see a sandbox and share it. An exemption would be a way out of the default sandbox for any command (`ateam run -- ...`).
4. **Docker.** Access to the Docker socket lets a command mount any host path, which defeats the file rules. The derived profile drops it. A session that needs Docker would use a named profile.
5. **Java.** Whether to add a `dev/java` profile for the Gradle and Maven folders.
6. **Naming:** `guard/default`, and `ateam guard` as the command.
7. **Where the canary lives** on Linux, and for a per-user install without root.
8. **Managed fragment without root.** If root is not available, the fragment could go in the user file, where a project file can switch the built-in sandbox on. Accept, or refuse to install.
9. **The first-run line:** stderr of the first Bash command, or a `SessionStart` hook.
