# Agent gate: a default lockdown for plain `claude`

Status: spec, drafted with the owner 2026-12-09. Nothing here is built.

Related: `plans/feature_agent_settings_management.md` (config directories, settings layers), `ISOLATION.md` (nono and ateam-fence sandboxes), `OUTSIDE_COMMANDS.md`, `ateam filter access` (`cmd/filter.go`).

## Goal

Reduce the blast radius of a stray `claude` started outside ateam: a mistake, or a drive-by automated attack that starts it with the user's access. Without making plain `claude` unusable, and without editing the user's `settings.json`.

## Positioning

| | What it is | Strength |
|---|---|---|
| `ateam chat`, `ateam exec` | The whole Claude process under a sandbox (nono, ateam-fence) or a container | The boundary. What the owner should always use |
| `ateam agent-gate` | Hooks and a shell prefix installed in Claude's managed settings: Claude's tool calls and shell commands are checked against a profile | A default lockdown for any other `claude`. Cooperative: it relies on Claude running its hooks and its shell prefix |

Out of the box nothing is installed. The gate is opt-in, machine-wide.

## Threat model

Defended:

- A `claude` started by hand, outside ateam, in a folder where it should not touch the rest of the home.
- A prompt-injected session: its tools (`Read`, `Write`, `Edit`, `Bash`...) are held to the gate's profile.
- A session that tries to turn the gate off for the next one by writing `settings.json` (`env`, `disableAllHooks`).

Not defended:

- Code that already runs with the user's access outside any sandbox (an npm `postinstall` in the user's shell): it can do anything the gate prevents, without Claude.
- What Claude runs that is not a tool call or a shell command: MCP servers, plugins' processes, the status line, hooks of other settings files. They start as Claude's subprocesses, outside the gate's sandbox.
- The Claude process itself: its own file and network access (`WebFetch`, the API, auto-updates) is not sandboxed.

## Commands

```bash
sudo ateam agent-gate install --profile NAME     # the gate's profile; default: a built-in one
sudo ateam agent-gate uninstall
ateam agent-gate status                          # installed or not, its profile, whether this shell bypasses it
ateam agent-gate bypass -- claude [ARGS]         # one session without the gate (see Bypass)
```

- `install` and `uninstall` need root: managed settings are machine-wide and root-owned. They apply to every Claude of every user on the machine, under any config directory.
- `install` refuses when a `managed-settings.json` exists that ateam did not write, and says so. A merge with an organization's managed settings is out of scope for now.
- Each command works without a project and without ateam's other configuration.

## What `install` writes

macOS: `/Library/Application Support/ClaudeCode/`. Linux: `/etc/claude-code/`. Root-owned, mode 0644, folder 0755.

| File | Content |
|---|---|
| `managed-settings.json` | The hook and the shell prefix, below |
| `ateam-gate.hcl` | The gate's profile, composed and frozen at install: a session cannot change it, and a later change of `~/.ateam` does not change it either |

`managed-settings.json`, as a sketch:

```json
{
  "env": {
    "CLAUDE_CODE_SHELL_PREFIX": "/usr/local/bin/ateam agent-gate shell --"
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Read|Write|Edit|MultiEdit|NotebookEdit|Glob|Grep|WebFetch",
        "hooks": [{ "type": "command", "command": "/usr/local/bin/ateam agent-gate check" }]
      }
    ]
  }
}
```

- Absolute path to the ateam binary, copied by `install` to a root-owned place: a session must not be able to replace the program the gate runs. `install` refuses an ateam binary under the home.
- `agent-gate check` and `agent-gate shell` read `ateam-gate.hcl` only, never `~/.ateam` (which a session may write).
- Managed `env` wins over `env` of every other settings file for the same key: a session cannot remove the prefix through `settings.json`.

## The checks

**Tool calls** (`agent-gate check`, a PreToolUse hook): reads the tool call on stdin, maps it to paths and a mode, and asks the frozen profile, as `ateam filter access --mode read|write` does.

| Tool | Paths | Mode |
|---|---|---|
| `Read`, `NotebookRead` | `file_path` | read |
| `Write`, `Edit`, `MultiEdit`, `NotebookEdit` | `file_path`, `notebook_path` | write |
| `Glob`, `Grep` | `path`, else the working folder | read |
| `WebFetch` | the URL's host | the profile's `domains` |

- Denied: the hook answers with a deny and the reason (the rule and the profile), which Claude shows.
- A tool it does not know: allowed, and listed by `agent-gate status` (a later version may refuse unknown tools).

**Shell commands** (`agent-gate shell`, the shell prefix): runs the command under the frozen profile, as `ateam run --profile ... --` does, with the backend of the profile (ateam-fence needs nothing installed). Each command gets its own sandbox.

**The config directory's `settings.json`**: the frozen profile excludes it from writing, for the tools and the shell. Claude's own screens (`/config`, `/model`, `/permissions`) still write it: those are not tool calls. A session can then not add `env` or `disableAllHooks` for the next one.

## Bypass

ateam's own launches (`ateam chat`, `ateam exec`) run Claude under a stronger sandbox already: the gate would only get in the way (a sandbox per shell command inside a sandbox cannot start on macOS). So they turn it off, and the owner needs a quick way to do the same for one session.

The value of `ATEAM_AGENT_GATE` turns the gate off when the check accepts it. A plain `disabled` is too easy to leave in a shell profile or in `settings.json` `env`.

### Scheme proposed by the owner

- `T`: the time the agent is started.
- Value: `sha256("disabled-HOSTNAME-T")` and `T`: `ATEAM_AGENT_GATE=HASH-T`.
- The check refuses a value whose `T` is more recent than its parent process (Claude), or older than X minutes.
- A value written once into a file stops working: its `T` no longer matches a new session's start.

### A variant: bind the value to a process, not to a time

- Value: `ATEAM_AGENT_GATE=off:PID:START`, where PID is the process that set it (ateam's launcher, or `agent-gate bypass`) and START that process's start time.
- The check accepts it only when PID is an ancestor of the checking process (or the process itself) and its start time is START. A reused PID has another start time.
- Why it may be better:
  - No clock window to choose: a long session does not lose its bypass after X minutes, and a slow start is not refused.
  - A value copied into `settings.json` or a shell profile names a process that is no ancestor of the next session: refused.
  - No hostname, no hash. The inputs of the hash are not secret (the code is public), so the hash adds no protection; the freshness check is what does.
- ateam already finds a caller's ancestors for the command broker (`internal/broker`, "by ancestors"): the same code, on macOS and Linux.
- `agent-gate bypass -- claude`: sets the value to its own PID and start time, then execs `claude`, which keeps the PID.
- Same limit as the owner's scheme: a program written to set it on purpose passes. The gate holds against mistakes and against what does not know about it, not against code made for it.

### Where the value comes from

- Process environment only. Managed `env` cannot set it (it would bypass every session), and a value from `settings.json` `env` is refused by both schemes (wrong time, or not an ancestor).
- `agent-gate check` and `agent-gate shell` read it from their own environment: Claude passes its environment to hooks and to shell commands. To verify.
- In `ateam.hcl`: ateam sets it for its launches by default; an agent's `env` can unset it to keep the gate on inside ateam too (for a profile without a sandbox).

## ateam integration

- `ateam chat`, `exec` and related: set the bypass, as above.
- Agents get optional `attended` and `unattended` blocks, each with its own `config_dir` (and `settings`). Out of the box: neither, `~/.claude` for everything.
- `ateam login [--config-dir PATH]`: logs into each distinct config dir of the agent, or the one given.
- The agent's `sandbox` attribute keeps its meaning (Claude's own sandbox, with paths merged by ateam). The gate is separate from it.

## Open questions

1. How `CLAUDE_CODE_SHELL_PREFIX` passes the command: one string to wrap, or the shell and its arguments. Does it also wrap hook commands and the status line?
2. Does Claude pass its environment (including `ATEAM_AGENT_GATE`) to hooks and to the shell prefix?
3. Are managed hooks run when `settings.json` sets `disableAllHooks`? (`allowManagedHooksOnly` exists for the other direction.)
4. Does managed `env` win over `settings.json` `env` for the same key, and over the process environment?
5. `Grep` and `Glob` with a pattern that reaches outside `path` (`../**`): how to map them to paths.
6. A shell command in the background (`run_in_background`): does the prefix apply, and does each still get its own sandbox?
7. The cost of a sandbox per shell command, and of a hook per tool call.
8. Can managed settings restrict MCP servers and plugins (`allowedMcpServers`, `deniedMcpServers`, marketplaces)?

## Review findings (2026-12-09)

A review against Claude Code's documentation (code.claude.com/docs: env-vars, hooks, settings, settings-reference, permissions, managed-settings, tools-reference). "Docs" is verified there; "inferred" is not.

Answers to the open questions:

1. `CLAUDE_CODE_SHELL_PREFIX` wraps Bash tool calls, shell-form hook commands, the status line and stdio MCP servers' startup. A bare path runs as `PREFIX '<command>'`: the wrapper runs `bash -c "$1"`, and `$1` holds Claude's environment setup too. Exec-form hooks are not wrapped (docs).
2. Hooks get Claude's environment (docs); the shell prefix too (inferred).
3. `disableAllHooks` in user, project or local settings does not turn off managed hooks; `allowManagedHooksOnly` turns off every other hook, plugins' included (docs).
4. Managed `env` wins over the same key in other files, and a settings file's `env` replaces the process's value (docs). Settings `env` is reapplied to running sessions (docs).
5. `Glob` and `Grep` search under the directory `path` resolves to; whether a `../**` pattern is held to it is unknown.
6. `run_in_background`: not documented; the prefix likely applies (inferred). Test.
7. Cost: not documented. Command hooks time out after 600 s by default.
8. Managed `allowManagedMcpServersOnly`, `strictKnownMarketplaces`; `allowedMcpServers`, `deniedMcpServers`, `enabledPlugins`; a deny of `mcp__*` removes every MCP tool (docs).

What this changes, most severe first:

- **Both bypass schemes can be forged from a settings file.** Settings `env` replaces the process's value and reaches a running session. A session that writes `ATEAM_AGENT_GATE` into `<project>/.claude/settings.local.json` with a value it computed (the time scheme: its own start time; the PID scheme: `off:1:START`, launchd being every process's ancestor) bypasses the gate. Fixes, both needed:
  - The gate's profile refuses writes to every Claude settings file, not only the config directory's: `**/.claude/settings*.json` too.
  - PID scheme: the named ancestor must also run the installed, root-owned ateam binary. A value naming launchd or a shell is refused.
- **Fail open.** A hook that crashes or times out lets the tool call through; only exit code 2 (or a deny in JSON) blocks. The check must deny on any error of its own, and the hook must set its failure to block (`onFailure`, per the review; verify the key).
- **Silent non-enforcement.** Managed sources are first-wins: a server-managed or MDM policy makes `managed-settings.json` ignored, and `managed-settings.d/` drop-ins can override keys. `agent-gate status` must check which managed source Claude really uses.
- **Tools not matched.** The matcher misses `WebSearch`, `LSP`, `Monitor`, `REPL` (experimental Code Mode), `Artifact`, `SendUserFile`, `Workflow`, `ReadMcpResourceTool`, `mcp__*`, `SendMessage`/`ListAgents`; `MultiEdit`, `NotebookRead`, `LS` no longer exist. Match `*` and decide per tool from an allowlist; unknown tools are denied.
- **Project and plugin hooks run with full access** (a cloned repository's `.claude/settings.json`, also under `-p`): set `allowManagedHooksOnly: true`.
- **Paths:** resolve `file_path` and `notebook_path` to their real path, relative to the call's `cwd`, before asking the profile.
- **Also lock in managed settings:** `permissions.disableBypassPermissionsMode`, `disableAutoMode`, `sandbox.allowUnsandboxedCommands: false`, the helpers that run commands with full access (`apiKeyHelper`, `awsAuthRefresh`, `awsCredentialExport`, `otelHeadersHelper`), `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE: "0"`, `crossSessionInbound: "refuse"`.
- **Flags to test:** whether managed hooks survive `--bare`, `--setting-sources` and `--safe-mode`.
- **Network:** state in the threat model whether the gate's profile closes the network (shell commands, `WebSearch`).
- **Correction to "Not defended":** the prefix does wrap stdio MCP servers, the status line and shell-form hooks. The gate's own hook must be exec-form, or it is wrapped too.

## Tests

- Unit: the tool-to-path mapping; the bypass value (accepted from an ancestor, refused from a copy, refused with a reused PID).
- Real, macOS and Linux, owner's terminal: install, a `claude -p` that reads `~/.ssh/config` (refused), writes `settings.json` with its `Edit` tool (refused), runs `cat ~/.aws/config` in its shell (refused); the same under `agent-gate bypass` (allowed); uninstall.
