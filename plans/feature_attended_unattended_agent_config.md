# Attended and unattended agent config

Status: built 2026-12-09 (steps 1 to 9), not committed at the time of writing. `make test-docker` and `make test-docker-live` not run: the agent's sandbox refuses Docker's buildx folder.

Related: `plans/feature_agent_gate.md` (ateam's launches turn the gate off), `plans/feature_agent_settings_management.md` (earlier exploration: three config directories), `ISOLATION.md` ("Separate config directory for the coding agent", "Agent behavior inside vs outside containers").

## Goal

- Out of the box: ateam uses the local Claude as it is (`~/.claude`), for `chat` and for `exec`. One login, the user's own.
- Progressively: an agent gets its own config directory, sandbox and settings per mode, attended or unattended, so attended work (hooks, plugins for a person) and unattended runs do not share what they should not.
- One shape for Claude and Codex: `config_dir` is `CLAUDE_CONFIG_DIR` or `CODEX_HOME`.

## Config

```hcl
agent "claude" {
  sandbox  = local.claude_sandbox      # both modes, unchanged
  settings = <<-JSON                   # new: both modes
    {}
  JSON

  attended {                           # ateam chat
    config_dir = "~/.ateam/state/agents/claude_interactive"
    settings   = <<-JSON ... JSON
  }
  unattended {                         # exec, report, review, code...
    config_dir = "~/.ateam/state/agents/claude_unattended"
    sandbox    = local.claude_sandbox
    settings   = <<-JSON ... JSON
  }
}
```

| Attribute | On the agent | In `attended` / `unattended` | In `inside_container` / `outside_container` |
|---|---|---|---|
| `config_dir` | **Error**, with the fix in the message: move it into `attended` and/or `unattended` | Yes | **Error**, same message |
| `sandbox` | Yes, as today | Yes | Yes, as today |
| `settings` | Yes (new) | Yes | Yes |
| the others (`args`, `env`, `model`...) | As today | Not in this plan | As today |

- `config_dir` only per mode: no default that silently moves `chat` off `~/.claude`. Neither block, or a block without it: the CLI's own default (`~/.claude`, `~/.codex`).
- The blocks reuse the context blocks' machinery (`hclOverlay`, `AgentOverlay`, `internal/runtime/context.go`), with `settings` added to it.

## Order

Last wins, attribute by attribute:

1. The agent's own attributes.
2. `attended` or `unattended`, for the command.
3. `inside_container` or `outside_container`, for where the agent runs. After the mode, as built: an `unattended { sandbox = ... }` would otherwise turn Claude's sandbox back on inside a container.
4. What ateam forces: Claude's sandbox off under nono, ateam-fence or a container; the paths ateam merges into `sandbox`; `sandbox_extra`.

The built-in `claude` and `claude-auto` agents set `attended { sandbox = "" }`, so `ateam chat` without a sandbox profile runs Claude as before: no sandbox settings of ateam's. Adding these blocks to `defaults/ateam.hcl` makes `ateam setup --refresh-models` fail on binaries released before them (DEV.md, "Embedded defaults and the pricing refresh contract").

`sandbox` keeps its meaning and its code: empty is "Claude's own sandbox off", and ateam merges paths into it. `settings` is plain JSON, no paths merged. ateam merges both into the one `--settings` file it passes.

## Commands

| Command | Mode | What changes |
|---|---|---|
| `chat` | attended | Uses the attended `config_dir`: sets `CLAUDE_CONFIG_DIR` (`CODEX_HOME`) and opens it in the sandbox, inside `~/.ateam` too (as unattended runs do). Passes `settings` through `--settings`. Uses the attended `sandbox` only without an outer sandbox (container `none`) |
| `shell`, `run` | attended | Set and open the attended `config_dir`, so a `claude` typed inside uses it. No `--settings`: they do not start the agent |
| `exec`, `parallel`, `report`, `review`, `verify`, `code`, `run-all` | unattended, or attended inside an attended launch | As today, with `config_dir`, `sandbox` and `settings` from the mode's block |
| `login` | both | Logs into each distinct `config_dir` of the agent (one when they are the same or absent). `--config-dir PATH`: that one only |
| `resume` | the run's | The config dir the run used, as today (from the run's record) |

- `CLAUDE_CONFIG_DIR` (`CODEX_HOME`) in the environment: used only when the mode sets no `config_dir`. When it sets one and the environment differs, one notice line: which is used and why.
- An ateam started inside an attended launch (`ateam exec` typed in a chat, a `code` supervisor in a shell) is attended too: the config dir does not change between the chat and what runs in it. The attended launch sets `ATEAM_MODE=attended` for its command; an inner ateam that sees it uses the attended block. Owner's decision, 2026-12-09.
- Every ateam launch sets `ATEAM_AGENT_GATE` (`plans/feature_agent_gate.md`): a constant for the first version, a value bound to ateam's process later.

## Docker

- Today `mount_claude_config` mounts `~/.claude/.credentials.json` (`cmd/docker.go`), whatever the `config_dir`. On macOS that file does not exist: the login is in the keychain.
- Containers authenticate with `CLAUDE_CODE_OAUTH_TOKEN` (or `ANTHROPIC_API_KEY`) from `ateam secret`, a requirement when ateam starts a container.
- Plan: remove `mount_claude_config` and its mount, if `make test-docker-live` passes without it. If a case needs it, mount the mode's `config_dir` instead.

## Codex

- `config_dir` is `CODEX_HOME`: the same rules, now.
- `settings` for Codex (TOML, through `-c` or a file in `CODEX_HOME`): later. Until then `settings` on a Codex agent is an error.

## Migration

- An agent-level `config_dir` (the owner's `~/.ateam/ateam.hcl`: `config_dir = "~/.ateam/state/agents/claude_macos_shared"`) is a load error that prints the replacement:
  ```
  agent "claude": config_dir moved to a mode block. To keep today's behavior (exec uses it, chat uses ~/.claude):
    unattended { config_dir = "~/.ateam/state/agents/claude_macos_shared" }
  ```
- `ateam setup` writes `unattended { config_dir = ... }`, and asks about `attended`.
- Pre-v1: no alias, no compatibility shim.

## Steps

1. Config: `attended` / `unattended` blocks, `settings` attribute everywhere, `config_dir` refused outside the mode blocks. Provenance (`ateam profile show`, `ateam env`) names the block.
2. Resolution: one function that gives the agent for a command and a context (mode, then container side), used by the runner and by the attended launches.
3. Unattended runs: read the unattended block; merge `settings` into the settings file.
4. `chat`, `shell`, `run`: set and open the attended `config_dir`; `chat` passes `settings`.
5. `login`: each distinct dir; `--config-dir`.
6. The environment notice.
7. `setup`: writes the blocks.
8. Docker: remove the credentials mount, check with `make test-docker-live`.
9. Docs: `CONFIG.md` (Agents), `ISOLATION.md` (config directory, inside vs outside containers), `COMMANDS.md` (`login`, `setup`, `chat`).

## Tests

- Unit: the order (agent, container side, mode, forced); the errors and their messages; `login` picks the distinct dirs; `chat` plans `CLAUDE_CONFIG_DIR` and opens it.
- `make test-cli`; `make test-docker` (runner and container code); `make test-docker-live` for the mount removal.
- By hand, owner's terminal: two config dirs, `ateam login`, then `ateam chat` and `ateam exec` each start logged in.

## Decided

1. `shell` and `run` set the attended `config_dir`.
2. Runs started inside an attended launch are attended (`ATEAM_MODE`, above).
3. Two logins coexist in the macOS keychain, one per config dir: assumed. The owner's `~/.claude` and `claude_macos_shared` work side by side today. Not verified otherwise.
