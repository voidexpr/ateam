# ATeam Commands

Full command reference for the `ateam` CLI. See [README.md](README.md) for an overview and quick start, [CONFIG.md](CONFIG.md) for configuration files and runtime config, and [ISOLATION.md](ISOLATION.md) for sandbox and container setup.

## Global Flags

All commands accept:

| Flag | Short | Description |
|------|-------|-------------|
| `--home DIR` |      | The user-wide ateam directory (default `$ATEAM_HOME`, else `~/.ateam`): lowest config layer and user state. With either set, `~/.ateam` is not loaded. When `~/.ateam` itself names a project, the default is `~/.config/ateam` |
| `--project PATH` | `-p` | Project path override: the project root, its `.ateam/`, or any path inside it (walks up from there instead of cwd) |
| `--work-dir PATH` |       | Agent working directory (overrides the project-aware default). |
| `--sandbox-detection true\|false` |       | Toggle auto-detection of an outer non-container sandbox. Signal-driven: macOS Seatbelt (sandbox-exec probe), Linux user namespace / Seccomp / NoNewPrivs (/proc), cooperative env vars (`FENCE_SANDBOX`, `FIREJAIL_NAME`, `container=…`). Built-in default `false` — opt in when knowingly running ateam under any outer sandbox. Overrides `ateam.hcl` `sandbox_detection`. See [ISOLATION.md](ISOLATION.md#detection-of-an-outer-sandbox-or-container). |
| `--docker-detection true\|false` |       | Toggle auto-detection of `/.dockerenv` / `/run/.containerenv`. Built-in default `true`. Overrides `ateam.hcl` `docker_detection`. |
| `--skip-model-name-check` |       | Run even when the model id is neither in the agent's `pricing` table nor matches its `model_pattern`; the refusal becomes a warning. See [CONFIG.md → Agents](CONFIG.md#agents). |

`report`, `code`, `review`, `verify`, and `run-all` require their work-dir to be inside a git repo or worktree; `exec` and `parallel` work in any directory.

### `--project` and `--work-dir` together

The agent's working directory is decided in this order:

1. `--work-dir PATH` if set — always wins.
2. Otherwise, when cwd is inside the project tree (parent of `.ateam/`): agent runs at the **project root**, regardless of which subdir you invoked from. This is the git-style default — `cd subdir && ateam report` operates on the whole project, just like `git status` does.
3. Otherwise (cwd is outside the project tree, e.g. `--project ../other`): agent runs in **cwd**.

Common patterns:

```bash
# From any subdir of the project: agent runs at the project root.
cd ~/work/myproj/some/subdir
ateam report                                      # → agent cwd = ~/work/myproj

# Worktree: cwd is outside the project tree, so agent runs in the worktree.
cd ~/work/myproj-feat-foo
ateam --project ~/work/myproj report              # → agent cwd = ~/work/myproj-feat-foo

# Explicit override.
ateam report --work-dir ~/work/myproj/services/billing
```

### Ad-hoc prompt wrap (`--pre-prompt` / `--post-prompt`)

Every prompt-taking command (`exec`, `parallel`, `report`, `review`, `verify`, `code`, `auto-setup`, `run-all`, `inspect`, `prompt`) accepts the same wrap flags with identical semantics:

- `--pre-prompt TEXT` (or `@filepath`) — wrapped at the very front of the assembled prompt.
- `--post-prompt TEXT` — wrapped at the very end.

Wrap order, outermost first: `--pre-prompt` → anchors → dir-level `_pre`/`_post` fragments → role-level `pre`/`post` → main body → `--post-prompt`.

To tack on "Additional Instructions" the way the older `--extra-prompt` flag did, write `--post-prompt "# Additional Instructions\n\nfocus on..."` — the heading is just a markdown convention, no magic.

[^wrap]: See [Ad-hoc prompt wrap](#ad-hoc-prompt-wrap---pre-prompt----post-prompt) for the shared wrap-order contract.

## Commands

### `ateam init [PATH]`

Create a `.ateam/` project directory at PATH (default `.`) with an `ateam.hcl` naming the project and listing every role with its status, then register the project under `~/.ateam/state/projects.hcl`. The user directory (`~/.ateam`, or `$ATEAM_HOME` / `--home`) is created on first use with a starter `ateam.hcl`. Run in `$HOME` with no `~/.ateam` yet (an image whose `HOME` is the project root), it makes `~/.ateam` the project and keeps the user directory in `~/.config/ateam`; with a `~/.ateam` already there it refuses.

```bash
ateam init                                             # name defaults to the directory name, in lowercase
ateam init --name myproject --role test.gaps,project.security
ateam init --auto-setup                                # then let an agent pick the roles
```

| Flag | Description |
|------|-------------|
| `--name NAME` | Project name: unique across your projects, `[a-z0-9._-]`. Defaults to the directory name, in lowercase |
| `--role LIST` | Roles to enable (comma-separated); others are set to `off` |
| `--auto-setup` | Run `ateam auto-setup` right after |
| `--agent-config CHOICE` | Where unattended agents keep their config: `home`, `project` or `none`; asked on first use of `~/.ateam` when run from a terminal (see `ateam setup`) |
| `--debug` | Print step-by-step progress |

### `ateam auto-setup`

Run the supervisor to analyze the project and auto-configure roles in `ateam.hcl` and recommend settings. Creates `.ateam/setup_overview.md` as a setup reference (not included in agent prompts).

```bash
ateam auto-setup
ateam auto-setup --dry-run
ateam auto-setup --profile docker
```

| Flag | Description |
|------|-------------|
| `--profile NAME` | Runtime profile |
| `--agent NAME` | Agent name from ateam.hcl |
| `--timeout MINUTES` | Timeout in minutes |
| `--dry-run` | Print the prompt without running |
| `--verbose` | Print agent and docker commands to stderr |

### `ateam report`

Run one or more roles in parallel to analyze the project and produce markdown reports.

```bash
ateam report --roles all
ateam report --roles project.security,test.gaps
ateam report --roles all --post-prompt "Focus on the API layer"
ateam report --roles all --dry-run
ateam report --rerun-failed              # re-run only roles that failed last time
ateam report --rerun-failed --dry-run    # preview which roles would be rerun
ateam report --auto-roles                # let a planner agent pick the role list
ateam report --auto-roles --plan-only    # print the recommendation, don't run
```

| Flag | Description |
|------|-------------|
| `--roles LIST` | Comma-separated role list, or `all` (default: all enabled roles) |
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--profile NAME` | Runtime profile (overrides config resolution): a name, or a `.hcl` file by path, which stands for the profiles it defines. Several compose, in order: `sandbox/nono/open,dev/go`. Repeatable. Every command that takes a profile reads it this way |
| `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`, `--outside-command` | Rules added to the profile for this command, as for [`ateam run`](#ateam-chat-ateam-run-ateam-shell). They need a profile with a sandbox backend; refused with `--agent` |
| `--agent NAME` | Agent name from ateam.hcl. With `--profile` it replaces the profile's agent, and a model the profile names for another agent is not used. Alone it is a shortcut: that agent with no container |
| `--cheaper-model` | Use a cheaper model (sonnet); ignored if `--model` is also set (`--model` wins) |
| `--model MODEL` | Model override; takes precedence over `--cheaper-model` |
| `--effort VALUE` | Reasoning effort override, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--timeout MINUTES` | Timeout per role (overrides `ateam.hcl`) |
| `--parallel N` | Max number of roles to run in parallel (overrides `ateam.hcl`) |
| `--max-budget-usd USD` | Per-role USD spend cap (claude-only; warns on codex) |
| `--max-budget-usd-batch USD` | Stop dispatching new roles once batch cost crosses this USD |
| `--print` | Print reports to stdout after completion |
| `--rerun-failed` | Re-run only roles that failed in the last report round (mutually exclusive with `--roles`) |
| `--dry-run` | Print computed prompts without running roles |
| `--ignore-previous-report` | Do not include the role's previous report in the prompt |
| `--container-name NAME` | Override container name (for docker-exec containers) |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--force` | Run even if the same action+role is already running |
| `--verbose` | Print agent and docker commands to stderr |
| `--review` | Run review automatically after reports complete |
| `--auto-roles` | Spawn a planner agent (`defaults/prompts/report_auto_roles.prompt.md`) that inspects git history since the last review, prior reports, and the latest code-cycle execution report, then picks a short role list. Mutually exclusive with `--roles` and `--rerun-failed`. |
| `--plan-only` | With `--auto-roles`: print the planner's rationale and recommended commands, then exit before running any reports. |

### `ateam review`

Have the supervisor read role reports and produce a prioritized decisions document.

By default review only feeds reports from currently-enabled roles into the supervisor prompt. Use `--all` to include disabled roles too, `--roles` to restrict to a specific subset, and `--max-age` to drop stale reports. When all filters together leave zero reports, review exits non-zero with a per-step funnel breakdown.

```bash
ateam review
ateam review --post-prompt "This is a production financial app"
ateam review --roles project.security,project.dependencies        # only these reports
ateam review --all                         # include disabled roles' reports
ateam review --max-age 2h                  # drop reports older than 2h
ateam review --dry-run
```

Override the supervisor body by dropping a `review.prompt.md` under
`.ateam/prompts/` (project anchor) or `~/.ateam/prompts/` (home anchor) —
the standard framing still composes around it.

| Flag | Description |
|------|-------------|
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--profile NAME` | Runtime profile (overrides config resolution): a name, or a `.hcl` file by path, which stands for the profiles it defines. Several compose, in order: `sandbox/nono/open,dev/go`. Repeatable. Every command that takes a profile reads it this way |
| `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`, `--outside-command` | Rules added to the profile for this command, as for [`ateam run`](#ateam-chat-ateam-run-ateam-shell). They need a profile with a sandbox backend; refused with `--agent` |
| `--agent NAME` | Agent name from ateam.hcl. With `--profile` it replaces the profile's agent, and a model the profile names for another agent is not used. Alone it is a shortcut: that agent with no container |
| `--cheaper-model` | Use a cheaper model (sonnet); ignored if `--model` is also set (`--model` wins) |
| `--model MODEL` | Model override; takes precedence over `--cheaper-model` |
| `--effort VALUE` | Reasoning effort override, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--timeout MINUTES` | Timeout (overrides `ateam.hcl`) |
| `--roles ROLE,...` | Limit review to these roles' reports (default: all enabled roles) |
| `--all` | Include reports from roles disabled in `ateam.hcl` |
| `--max-age DURATION` | Drop reports older than this. Accepts stdlib durations (`30m`, `2h30m`, `90s`) and plain `Nd` (e.g. `1d`, `7d`) |
| `--max-budget-usd USD` | USD spend cap for the supervisor (claude-only; errors on codex) |
| `--print` | Print review to stdout after completion |
| `--dry-run` | Print computed prompt and list reports without running |
| `--container-name NAME` | Override container name (for docker-exec containers) |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--force` | Run even if the same action+role is already running |
| `--verbose` | Print agent and docker commands to stderr |

### `ateam code`

Read the review document and execute prioritized tasks as code changes.

```bash
ateam code
ateam code --review @custom_review.md
ateam code --dry-run
```

| Flag | Description |
|------|-------------|
| `--review TEXT` | Review content (text or `@filepath`; defaults to `.ateam/shared/review.md`) |
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--profile NAME` | Profile for sub-runs (passed to `ateam exec --profile`) |
| `--agent NAME` | Agent for sub-runs (passed to `ateam exec --agent`) |
| `--supervisor-profile NAME` | Profile for the supervisor itself |
| `--supervisor-agent NAME` | Agent for the supervisor itself |
| `--cheaper-model` | Use a cheaper model (sonnet); ignored if `--model` is also set (`--model` wins) |
| `--model MODEL` | Model override for the supervisor and every sub-run; takes precedence over `--cheaper-model` |
| `--effort VALUE` | Reasoning effort for the supervisor and every sub-run, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--timeout MINUTES` | Timeout in minutes (overrides `ateam.hcl`; default 120) |
| `--max-budget-usd USD` | USD spend cap for the supervisor and every sub-run (claude-only) |
| `--max-budget-usd-batch USD` | Stop spawning new sub-runs once the code batch crosses this USD |
| `--print` | Print output to stdout after completion |
| `--dry-run` | Print the computed prompt without running |
| `--container-name NAME` | Override container name (for docker-exec containers) |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--verbose` | Print agent and docker commands to stderr |
| `--force` | Run even if the same action is already running |

`ateam code` stops after the code phase. Run `ateam verify` afterward (or `ateam run-all` for the full pipeline) to inspect the commits and run the test suite.

`ateam code` refuses to launch when the working tree has uncommitted tracked changes (untracked files are OK): the coding phase makes commits and its recovery paths inspect git state, so starting dirty is unsafe. Commit or stash your changes first. In `ateam run-all` this short-circuits the pipeline before the verify phase runs.

`ateam code` also exits non-zero when the supervisor itself finished cleanly but its delegated work did not: any sub-run in the code batch that is still running or ended in error (e.g. `parent_terminated`, timeout), or an execution report whose Summary counts a `Failed`, `Incomplete after retry` or `Not attempted` task. A report without those counters only prints a warning. In `ateam run-all` this too short-circuits before verify.

For live output from a running `code` session, run `ateam tail --coding` in a separate terminal; the previous `--tail` flag has been removed.

### `ateam verify`

Have the supervisor inspect commits made by the most recent `ateam code` run, look for logical bugs, broken or missing tests, and risky changes, then run the project's test suite and record findings in a verification report.

Run it explicitly after `ateam code`, or rely on `ateam run-all` which always runs verify as the final pipeline phase.

```bash
ateam verify
ateam verify --post-prompt "Pay extra attention to migrations"
ateam verify --dry-run
```

| Flag | Description |
|------|-------------|
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--timeout MINUTES` | Timeout in minutes (overrides `ateam.hcl`) |
| `--print` | Print verification report to stdout after completion |
| `--dry-run` | Print the computed prompt without running |
| `--cheaper-model` | Use a cheaper model (sonnet); ignored if `--model` is also set (`--model` wins) |
| `--model MODEL` | Model override; takes precedence over `--cheaper-model` |
| `--effort VALUE` | Reasoning effort override, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--profile NAME` | Runtime profile (overrides config resolution): a name, or a `.hcl` file by path, which stands for the profiles it defines. Several compose, in order: `sandbox/nono/open,dev/go`. Repeatable. Every command that takes a profile reads it this way |
| `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`, `--outside-command` | Rules added to the profile for this command, as for [`ateam run`](#ateam-chat-ateam-run-ateam-shell). They need a profile with a sandbox backend; refused with `--agent` |
| `--agent NAME` | Agent name from ateam.hcl. With `--profile` it replaces the profile's agent, and a model the profile names for another agent is not used. Alone it is a shortcut: that agent with no container |
| `--max-budget-usd USD` | USD spend cap for the supervisor (claude-only; errors on codex) |
| `--verbose` | Print agent and docker commands to stderr |
| `--force` | Run even if the same action is already running |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--container-name NAME` | Override container name (for docker-exec containers) |

### `ateam run-all`

Run the full pipeline sequentially: report → review → code → verify. Verify always runs as the final phase — to stop earlier, run the individual commands instead (e.g. `ateam report && ateam review && ateam code`).

`--roles` applies to both the report and review phases (and never to the code phase). `--all` and `--max-age` only affect review — report always runs only on enabled roles, since producing fresh reports for disabled roles defeats the purpose of disabling them.

```bash
ateam run-all
ateam run-all --post-prompt "Focus on security"
ateam run-all --roles code.structure,test.gaps   # report+review only those roles
ateam run-all --all                                  # include disabled roles' stale reports in review
ateam run-all --max-age 2h                           # review drops reports older than 2h
ateam run-all --report-profile cheap --supervisor-agent claude --code-profile docker
ateam run-all --auto-roles                           # planner picks the role list before the pipeline runs
ateam run-all --auto-roles --plan-only               # print the recommendation, don't execute the pipeline
```

| Flag | Description |
|------|-------------|
| `--pre-prompt TEXT` | Text wrapped at the very front of every phase's assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of every phase's assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--cheaper-model` | Use a cheaper model (sonnet) |
| `--model MODEL` | Model override applied to every phase; takes precedence over `--cheaper-model` |
| `--effort VALUE` | Reasoning effort applied to every phase, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--max-budget-usd USD` | Per-agent USD spend cap applied to every phase (claude-only; warns on codex) |
| `--timeout MINUTES` | Per-phase timeout (overrides config) |
| `--parallel N` | Max parallel report roles (overrides config `max_parallel`) |
| `--roles ROLE,...` | Limit report and review to these roles (default: all enabled roles). Does not affect the code phase. |
| `--all` | Include reports from roles disabled in `ateam.hcl` (review phase only). |
| `--max-age DURATION` | Drop reports older than this in the review phase (e.g. `2h`, `30m`, `1d`). |
| `--profile NAME` | Profile for code sub-runs (passed to `ateam code --profile`) |
| `--report-profile NAME` | Override profile for the report phase |
| `--report-agent NAME` | Override agent for the report phase (uses 'none' container) |
| `--supervisor-profile NAME` | Override profile for the supervisor (review + code management) |
| `--supervisor-agent NAME` | Override agent for the supervisor (review + code management) |
| `--code-profile NAME` | Override profile for code sub-runs (overrides `--profile`) |
| `--code-agent NAME` | Override agent for code sub-runs (uses 'none' container) |
| `--container-name NAME` | Override container name (for docker-exec containers) |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--quiet`, `-q` | Suppress output printing |
| `--verbose` | Print agent and docker commands to stderr |
| `--auto-roles` | Spawn a planner agent before phase 1 that picks the role list based on git history, prior reports, and the last code-cycle execution report. Mutually exclusive with `--roles`. |
| `--plan-only` | With `--auto-roles`: print the planner's rationale and recommended commands, then exit before running any phase. |

### `ateam secret`

Manage secrets (API keys). Secrets are stored in the OS keychain (macOS Keychain, Linux Secret Service, Windows Credential Manager) or plain `.env` files.

You can obtain a long-lived token for claude code with:
```bash
claude setup-token
```

```bash
ateam secret                                  # list all required secrets
ateam secret ANTHROPIC_API_KEY                # check/set a specific secret
ateam secret ANTHROPIC_API_KEY --set          # set (reads from stdin or --value)
ateam secret ANTHROPIC_API_KEY --get          # print raw value (for scripting)
ateam secret ANTHROPIC_API_KEY --delete
ateam secret ANTHROPIC_API_KEY --storage file # force .env file backend
ateam secret --print                          # print all as KEY=VALUE (raw, for piping)
ateam secret --save-project-scope             # write all to .ateam/secrets.env
```

| Flag | Description |
|------|-------------|
| `--scope SCOPE` | Secret scope: `global` (default, `~/.ateam/secrets.env`) or `project` (`.ateam/secrets.env`) |
| `--storage BACKEND` | Storage backend: `keychain` (default if available) or `file` |
| `--set` | Set the secret (reads value from stdin) |
| `--get` | Print raw value to stdout (for scripting) |
| `--value VALUE` | Secret value (alternative to stdin) |
| `--delete` | Delete the secret from the selected backend |
| `--print` | Print all (or named) secrets as raw `KEY=VALUE` to stdout |
| `--save-project-scope` | Resolve from any source and write to `.ateam/secrets.env` |

Agents declare required secrets via `required_env` in `ateam.hcl`. Scopes (`global`, `project`) match the two storage tiers; the store always beats the process environment for the same key.

Use `ateam env` to see every configured credential (including shadowed ones) and which the default agent will use. Use `ateam exec --dry-run` for the per-invocation view.

For the full priority chain, alternatives handling (`A|B` syntax), credential isolation, validation rules, and how secrets reach containers, see [ISOLATION.md → Secrets](ISOLATION.md#secrets).

### `ateam agent-config`

[experimental] Audit and configure Claude Code agent authentication. Default action is audit.

```bash
ateam agent-config                                        # audit (default)
ateam agent-config --audit --container my-app             # remote audit inside a container
ateam agent-config --copy-out --container my-app          # copy config from container to host
ateam agent-config --copy-in --container my-app --force   # copy config into container
```

| Flag | Description |
|------|-------------|
| `--audit` | Show auth state, `claude auth status`, and mismatch detection (default action) |
| `--copy-out` | Copy `.claude/` and `.claude.json` from a container to a local directory |
| `--copy-in` | Copy `.claude/`, `.claude.json`, and `secrets.env` into a container |
| `--container NAME` | Target container (for `--copy-out`, `--copy-in`, `--audit`) |
| `--path PATH` | Local directory for agent config (default: `~/.ateam/state/agents/claude-linux`) |
| `--home PATH` | Override container home directory (auto-detected by default) |
| `--force` | Overwrite existing config in container (for `--copy-in`) |
| `--copy-ateam` | Also copy ateam linux binary into the container (for `--copy-in`) |
| `--dry-run` | Show what would be copied without executing |
| `--essentials-only` | Copy only essential files (credentials, settings, plugins, skills, hooks, backups) |

**`--audit`** detects all auth sources (env vars, ateam secrets, credential files, keychain), runs `claude auth status` for ground truth, and warns on mismatches. With `--container`, runs audit remotely via `docker exec`.

**`--copy-out`** copies `.claude/` and `.claude.json` from the container. Useful for bootstrapping `~/.ateam/state/agents/claude-linux` from a container where you've already logged in. Does not copy `secrets.env` (manually maintained).

**`--copy-in`** copies `.claude/`, `.claude.json`, and `secrets.env` (if present) into the container. **Not recommended for production use** — copying credentials breaks OAuth refresh token rotation. When one container refreshes its token, the other's copy is revoked. Use the shared mount approach instead (see [ISOLATION.md](ISOLATION.md)). Can be useful for one-time experimentation.

To log into the config directory an unattended agent uses, run [`ateam login`](#ateam-login).

### `ateam container-cp`

Copy the ateam linux binary into a running Docker container.

```bash
ateam container-cp --container-name my-app-dev
ateam container-cp --profile my-app
```

| Flag | Description |
|------|-------------|
| `--container-name NAME` | Target container name (supports partial matching) |
| `--profile NAME` | Read container name from profile's `docker_container` field |
| `--dry-run` | Show what would be copied without executing |

Requires a pre-built linux binary (`make companion` produces `build/ateam-linux-<arch>`).

### `ateam setup`

Two optional steps for unattended agents, per agent CLI found on PATH. With no flags both run; a flag selects one.

```bash
ateam setup                                   # asks: config dir, then model pin
ateam setup --agent-config home               # ~/.ateam/state/agents/<agent>, every project
ateam setup --agent-config project --agent codex   # <project>/.ateam/agents/codex, this project only
ateam setup --agent-config none               # keep inheriting ~/.claude / ~/.codex
ateam setup --model                           # propose a model pin (asks)
ateam setup --model-choice suggested          # pin the suggested model without asking
ateam setup --model-choice claude-haiku-5-5 --layer project
ateam setup --refresh-models                  # fetch current prices and suggested models
```

| Flag | Description |
|------|-------------|
| `--agent-config CHOICE` | Config dir: `home`, `project` or `none`; without it and with a terminal, `ateam setup` asks |
| `--agent LIST` | Agent CLIs to configure (`claude`, `codex`); default: every one on PATH |
| `--model` | Propose a model pin for unattended runs (asks) |
| `--model-choice CHOICE` | Pin without asking: `suggested`, `none`, or a model id |
| `--layer LAYER` | Where `--model` writes the pin: `home` (default, every project) or `project` |
| `--refresh-models` | Fetch the current pricing tables and suggested models into `~/.ateam/ateam.hcl` |

**Model pin.** With nothing pinned the agent CLI picks its own default, often the top model, and burns the weekly limit. The pricing table's `suggested_model` is the tier below the top in the current generation (`claude-sonnet-5-5` for claude); `ateam setup --model` shows it with its price next to the alternatives and what runs today, and writes `model = "..."` on the agent block of the chosen layer. An agent already pinned by an `ateam.hcl` layer is left alone unless `--model-choice` says otherwise.

**Price tables.** Prices and suggested models are embedded in the binary with a `pricing_as_of` date, refreshed at release time. `--refresh-models` fetches the current `defaults/ateam.hcl` from the ateam repository (`ATEAM_DEFAULTS_URL` overrides the source) and writes its pricing blocks into a marked section of `~/.ateam/ateam.hcl`, replaced in place on the next refresh. `ateam env` warns when the tables are older than 90 days.

Why: the interactive Claude or Codex install carries hooks, plugins, MCP servers and notifications that are noise or interfere in an unattended run, and a separate directory keeps unattended sessions and history out of the interactive one. The choice is written as `config_dir` in the agent's `unattended` block, in the chosen layer's `ateam.hcl` (derived agents inherit it through `base`). In a terminal, setup then asks whether `ateam chat`, `shell` and `run` use it too (the `attended` block, default no: they keep the interactive install). Nothing is copied, `ateam login` creates the credentials. `ateam init` asks the same question the first time it creates `~/.ateam`, and takes `--agent-config` for scripts. An agent whose `unattended` block already has a `config_dir` is reported and left alone.

### `ateam login`

Log into the agent CLI in the config directories ateam uses. Works on any OS.

```bash
ateam login                        # the default profile's agent, each of its config dirs
ateam login --profile codex
ateam login --agent claude-isolated
ateam login --config-dir ~/.ateam/state/agents/claude_interactive   # that directory only
ateam login --dry-run              # show the commands and env, run nothing
ateam login -- --help              # pass args to the CLI's login command
```

| Flag | Description |
|------|-------------|
| `--profile NAME` | Pick the agent through a profile (default: the project's default profile). Repeatable, as for a run |
| `--agent NAME` | Pick an agent block directly, or on top of `--profile` |
| `--config-dir PATH` | Log into this directory only |
| `--dry-run` | Show what would be executed without running |

The agent is chosen the way a run chooses it (`--profile`, with `--agent` on top when both are given; `--agent` alone; else `ateam.hcl`). The `config_dir` of its `attended` and `unattended` blocks is resolved like the runner does (`~` expanded, relative paths under `.ateam/` or `~/.ateam/`) and exported as `CLAUDE_CONFIG_DIR` (claude) or `CODEX_HOME` (codex). Each distinct directory gets a login, in turn; two modes sharing one get one. With no `config_dir` in either block, the CLI's own default directory gets the login; once a block sets one, the CLI's own directory is left alone (it is the plain CLI's login). The agent's `env` map is applied and the credential env vars that would shadow a stored login (`CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`) are removed, then `claude auth login` or `codex login` runs, followed by the CLI's auth status. The first line of output names the agent and what selected it, so re-login after an expiry needs no guessing.

### `ateam claude`

Run interactive claude inside a Docker container with the agent's unattended config directory. Only works on Linux inside a container; on the host use `ateam login`.

```bash
ateam claude                                       # default profile's agent config_dir
ateam claude --config-dir ~/shared_claude           # explicit path (e.g. a mounted dir)
ateam claude --profile codex                        # error: not a claude agent
ateam claude --raw                                  # no default flags
ateam claude -- --name "my-session"                 # pass args to claude
```

| Flag | Description |
|------|-------------|
| `--config-dir PATH` | Config directory (default: the resolved agent's `config_dir`; none → claude's own default) |
| `--profile NAME` / `--agent NAME` | Pick the agent, as for `ateam login` |
| `--raw` | Run claude without `--dangerously-skip-permissions` and `--remote-control` |
| `--dry-run` | Show what would be executed without running |

Sets `CLAUDE_CONFIG_DIR` so all Claude state (`.credentials.json`, `.claude.json`, `settings.json`) lives in one directory. Unsets `CLAUDE_CODE_OAUTH_TOKEN` and `ANTHROPIC_API_KEY` to avoid auth conflicts.

**Recommended mount setup** (from the host):
```bash
docker run \
  -v "$(ateam env --print-home)/state/agents/claude-linux:/home/agent/shared_claude" \
  ...
```

### `ateam chat`, `ateam run`, `ateam shell`

Run an attended agent, a command or your shell with the access of a composed profile. See [CONFIG.md → Composable profiles](CONFIG.md#composable-profiles) for the profile fields and [ISOLATION.md → nono](ISOLATION.md#-nono-sandbox) for the sandbox.

```bash
ateam chat  [flags] [-- AGENT_ARG...]        # the profile's agent, in this terminal, after the profile's agent_extra_args
ateam run   [flags] [-- COMMAND [ARG]...]    # a command
ateam shell [flags]                          # $SHELL
```

| Flag | Description |
|------|-------------|
| `--profile NAME\|FILE` | Profile to compose, in order. Repeatable, comma-separated. A value ending in `.hcl` is a profile file. |
| `--agent NAME` | Agent from ateam.hcl, replacing the profile's: the one `chat` starts. A model the profile names for another agent is not used. |
| `--model NAME` | Model of the agent, replacing the profile's. `chat` passes it to the agent as `--model NAME`; so does a profile's `model`. |
| `--read PATH` | A path readable for this launch: an `override include` line of the launch's read filter, which replaces an exclude of the profiles on exactly that path. Repeatable. |
| `--write PATH` | A path writable for this launch: the same line in the write filter. It also opens a path the read filter excludes. Repeatable. |
| `--exclude PATH` | A path neither readable nor writable for this launch: an `override exclude` line of both filters, which replaces an include of the profiles on exactly that path. Repeatable. |
| `--domain HOST` | A reachable host, `localhost` or `localhost:PORT` for this launch. Repeatable. |
| `--listen PORT` | A port the command serves on, to reach from outside the sandbox. `0.0.0.0:PORT` for other machines too. Repeatable. |
| `--socket PATH` | A Unix socket the command may connect to (the Docker socket). It is readable too, and replaces an exclude of the profile on that path. Repeatable. See [ISOLATION.md → Unix sockets](ISOLATION.md#unix-sockets). |
| `--deny-domain HOST` | A host refused for this launch, even when a `--domain` covers it. Repeatable. See [network rules](CONFIG.md#network-rules). |
| `--outside-command "COMMAND @ WHERE"` | A command line the sandboxed command may have run outside its sandbox, typed as it is or through `ateam outside-command`: `"ASKED [=> COMMAND] @ WHERE"`. `WHERE` is a profile (a sandbox of its own: `"gh issue * @ tools/gh"`), `current` for the rules of this launch, with flags for a few more (`"gh issue * @ current --domain api.github.com"`), or `unsandboxed` (`"make test-sandbox @ unsandboxed"`); `*` last for any further arguments. Repeatable. See [OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md). |
| `--command "CMD"` | `run` only: replaces the profile's saved command (split on spaces). |
| `--no-clipboard` | `chat` only, macOS: keeps the clipboard closed, which a chat opens by default. |
| `--report-allowed` | Debugging, macOS under ateam-fence. For this launch every system service (Mach), system value and kind of system information is open, whatever the profile lists, and macOS logs each one used: the way to find what a tool asks for when its refusal leaves no line in the log. Shown by `--dry-run` and warned at the launch; no profile can set it. Makes the system log noisy. See [ISOLATION.md](ISOLATION.md#finding-what-a-tool-asks-for---report-allowed). |
| `--dry-run` | Print what the launch gets, by sections ([`ateam profile show`](#ateam-profile)), and the full command line. Run nothing. |
| `--full` | With `--dry-run`: every rule in place of the sections. |

- A relative `PATH` of `--read`, `--write` and `--exclude` is under the current folder, as in a shell; `~` is the home. (In a profile's filter, `./x` is under the folder granted to the launch.) See [CONFIG.md → Filters](CONFIG.md#filters).
- `--dry-run --full` lists each of these flags with the absolute path it resolved to and the rules it replaced (`flag  --read docs = /abs/docs: replaces ...`), every other rule an override replaced with the override (`override  ...: replaces ...`: the agent's profile, a profile's override line, a path of ateam's configuration), then the warnings of the filters (`WARNING`). A launch prints the warnings on stderr.
- The flags are above every profile, the agent's own included: `--exclude PATH` closes a path a profile opens with `override include PATH`.
- A flag against another flag on the same path is an error. A `PATH` is an exact path: `* ? [ ] { } \ $ !` are characters of a name, not a pattern.
- `run`: the profile's `command` with the arguments after `--` appended. Without a saved command, the command is what follows `--`.
- `chat`: starts the profile's agent, or the default agent, with your own agent configuration, or the `config_dir` of the agent's `attended` block. Under a sandbox backend it adds the `agent/<type>` profile and turns Claude's own sandbox off for the launch. The attended block's `settings` and `sandbox` reach Claude through one `--settings`. See [CONFIG.md → Attended and unattended](CONFIG.md#attended-and-unattended).
- `chat`, `run`, `shell`: the attended `config_dir` is exported (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`), made when missing and opened in the sandbox; a different value from the environment is not used, and the launch says so. `ATEAM_MODE=attended` is set: ateam runs started inside use the attended block too.
- `shell`: ignores the profile's `command` and agent.
- The folder granted to the launch is the project root inside a project, else the current folder. It is writable when a rule says so: `sandbox/BACKEND/open` and `sandbox/BACKEND/project` (the project and git's configuration, the rest of the home closed) have `write_filter = "."`; `sandbox/BACKEND` (the closed starting point) and `sandbox/BACKEND/native` (the sandbox as it comes) grant nothing. BACKEND is `nono` or `ateam-fence`. Running in the home or `/` is refused under every profile.
- Under a sandbox backend, ateam waits for the command and compares `.git/config` and `.git/hooks` afterwards: a change is listed and the launch exits with code 3.
- A profile whose rules its container cannot enforce is refused. `none` enforces nothing, `nono` enforces all of them, and so does `ateam-fence`; `docker` and `docker-exec` are not supported by these commands yet.
- Flags come before the command: everything after the first argument belongs to it.

```bash
ateam run --profile sandbox/nono/open,dev/go -- make test
ateam chat --profile sandbox/nono/open,dev/go --write ~/SyncDatabox/dotfiles
ateam shell --profile myproject
ateam chat --agent codex --model gpt-6-astra
```

### `ateam outside-command`

Inside a sandbox ateam started: have an allowed command run with no sandbox, or list what the launch allows. See [OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md).

```bash
ateam outside-command                                   # what this launch allows
ateam outside-command [--cwd DIR] -- COMMAND [ARG]...   # run one
```

| Flag | Description |
|------|-------------|
| `--cwd DIR` | Folder to run the command in (default: the current folder). It must be the launch's working folder or below. |

- Only the command lines the launch lists (`outside_commands` in its profile, or `--outside-command`) are run, word for word. The command's output and exit code come back.
- A listed command line typed as it is (`make test-sandbox`) is the same request: the first word of each entry is a shim, first in the sandboxed command's `PATH`. The same name with other arguments runs the real program, inside the sandbox.
- Exit code 126: refused. The reason and the allowed list are printed.
- Outside an ateam sandbox the command runs in place, after one line on stderr saying so.

### `ateam probe`

Report what the environment ateam runs in can read, write, replace, reach and do: a plain terminal, a sandbox (ateam's or another), a container, a remote host. Background: [ISOLATION.md → Seeing what a profile does](ISOLATION.md#seeing-what-a-profile-does).

```bash
ateam probe [flags] [PATH]...
```

Nothing is started unless asked for, and the first line of the output says what was.

| Flag | Description |
|------|-------------|
| `PATH`... | Extra paths to check. |
| `--profile`, `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket` | The launch flags of `run`. Alone they start nothing: the current environment is compared with what the profile asks for. |
| `--start-sandbox` | Start the sandbox the profile describes and run the checks inside it. From a plain terminal: a sandbox does not start inside another. The checks are run by ateam itself inside the sandbox: when the profile does not read the ateam binary (a closed home), that one file is read for the probe, and a line says so; an exclude over it refuses the probe. |
| `--with ID` | Also run an active check, which starts something: `playwright-launch`, `docker-build`, `docker-build-expand-bind`. Repeatable, comma-separated. |
| `--only LIST`, `--skip LIST` | Groups or check ids to run, or to leave out. Repeatable, comma-separated. |
| `--list` | Print every group and check, whether it is on, and what an active one starts. Check nothing. |
| `--program NAME`, `--connect HOST[:PORT]`, `--url URL`, `--listen-check [ADDR:]PORT` | Extra targets. Repeatable. |
| `--all` | Also list the ok rows with nothing there, and each row of a folded line. |
| `--quiet` | Only the rows that are not ok. |
| `--json` | One JSON document. Ids of the built-in checks are the same on every machine: compare two documents with a diff tool. |
| `--dry-run` | Print the checks that would run, what each is compared with, and with `--start-sandbox` the sandbox command line. Check nothing. |

Each row is a verdict, what was found, a type and a name:

```
nothing started: checking this environment
linux, user: root, proxy: none, isolation: marker:/.dockerenv

secrets
  RISK   read     file        ~/.npmrc                 may hold credentials
  RISK   set      env         GH_TOKEN                 a variable that looks like a credential: ...
  ok     blocked  file        ~/.ssh
docker
  RISK   present  capability  docker daemon            rootful, ...; cannot tell if limited: --with docker-build
```

- Types and what can be found: `file` (`absent`, `create`, `blocked`, `read`, `write`, `connect` for a socket), `network` (`blocked`, `connect`, `listen`), `capability` (`absent`, `present`, and for an active check `works`, `fails`), `env` (`set`).
- Verdicts: `ok`; `RISK`, more open than it should be; `UNMET`, more closed than the profile asks (only with a profile).
- Groups: `profile`, `paths`, `where`, `secrets`, `shell`, `agent`, `ateam`, `git`, `programs`, `sockets`, `docker`, `playwright`, `identity`, `mounts`, `network`.
- Beside the fixed lists, files, variables and sibling projects are discovered **by name** (`id_*`, `*.pem`, `.env*`, `*TOKEN*`, ...), to a bounded depth. A secret in a file called `notes.txt` is not found. No file content and no variable value is read or printed.
- The checks change nothing that exists: a file is opened and never written; a folder gets one empty `.ateam-probe-*` file that is removed at once. A path with nothing there is tested by creating an empty file at that path and removing it at once (a sandbox refuses by name); if the removal fails, the path is printed.
- The `network` group leaves the machine (`example.com`, `1.1.1.1`, a DNS lookup): `--skip network`.
- Without a sandbox, most rows are a `RISK`: that is the answer. The header says `isolation: none detected`.
- On macOS, reading `~/Documents`, `~/Desktop` or `~/Downloads` from a plain terminal can make the system ask for permission; a refusal shows as `blocked`.
- Exit code: 0 when every row is ok, 1 with a `RISK` or an `UNMET`, 2 for a usage or launch error.

```bash
ateam probe                                    # where am I, what is open?
ateam probe ~/.ssh ./secrets.env --only paths  # these paths and nothing else (one a built-in check names keeps that check's row)
ateam probe --skip network,programs --quiet
ateam probe --profile dev/go                   # does this environment give what dev/go needs?
ateam probe --start-sandbox --profile sandbox/nono/open,dev/go
ateam probe --with docker-build,docker-build-expand-bind --only docker
ateam probe --json > mac-nono.json
```

On a remote host or in a container, copy the Linux binary (`build/ateam-linux-<arch>`, from `make companion`) and run it there: it needs no configuration.

### `ateam profile`

```bash
ateam profile list
ateam profile show [NAME|FILE]... [--launch run|shell|chat|exec] [--full] [launch flags]
ateam profile save NAME|FILE.hcl [launch flags] [--command "CMD"] [--name NAME] [--in-project] [--force] [-- AGENT_ARG...]
ateam profile export [NAME|FILE]... --out DIR [--backend nono|ateam-fence]
ateam profile gen [--out FILE.hcl] [--name NAME] [--force | --print-only] [--fresh] [launch flags] [--os darwin,linux] [--probe]
                  [--gen-profile P | --gen-agent A] [--gen-model M] [--timeout D] [--pre-prompt TEXT] [--post-prompt TEXT] [--dry-run] [-- AGENT_ARG...]
```

- `list`: every profile with its agent, container, `use` and rule count.
- `show`: what a launch with the same flags gets, in the same sections every time, each value with the profile it comes from: `PROFILE` (and the profiles it uses, as a tree), `FILES`, `NETWORK`, `VM`, `OUTSIDE COMMANDS`, `IPC` (sockets, the clipboard, system services), `ENVIRONMENT`, `BY LAUNCH` (what `chat` and an unattended run add), `WARNINGS`. An empty section says so, and more than a few paths of one profile are counted. A profile no sandbox runs is printed as with `--full`. `--dry-run` of `chat`, `run` and `shell` prints the same sections for that launch.
- `show --launch run|shell|chat|exec`: exactly what that command gets, what it adds being in its place in the sections. `exec` stands for every unattended run. Without it, `show` describes a `run` and lists what the others add.
- `show --full`: every rule instead. the composed result, each value with the profile it comes from; the read and the write filter combined from every profile used, each rule as written with the profile it is written in (the lines are filter syntax, `./` being the folder printed in the heading); then the launch summary: the rules as the sandbox backend gets them, each wildcard rule with the paths it matched now, the path flags, the rules an override replaced and the warnings of the filters. Takes the same flags as a launch. The filters are also printed for a profile no sandbox runs.
- `save`: writes `profiles/NAME.hcl` in the user's ateam directory, which a sandboxed command cannot reach (`--in-project`: the project's `.ateam/profiles/`). A target ending in `.hcl` is the file itself, its profile named after the file (`../myproject.hcl` holds `profile "myproject"`) or `--name`, to load with `--profile ../myproject.hcl`. The name of a profile in a file is not tied to the file: `--profile FILE` applies every profile the file defines. A name another layer already defines (`cheap`, a profile of your `ateam.hcl`) adds to that profile instead of defining a new one: `save` and every launch loading the file warn of it. The profile uses the `--profile` names and adds the agent, model, paths, domains and command given, and the arguments after `--` as its `agent_extra_args`: replacing `chat` in a `chat` command line with `profile save TARGET` saves that launch. A path flag becomes a line of `read_filter` or `write_filter`, with its absolute path (`~/` under the home): an `override` line when it replaces a rule of the profiles used, a plain rule otherwise. Nothing is launched; an existing file needs `--force`.
- `export`: writes the backend's own config (`profile.json` for nono, `fence.json` for ateam-fence; `--backend` picks another backend than the profile's), `run.sh` with the command line, and `RULES.md` listing every rule and its origin, and prints the command line. The files do not reference ateam: use them to troubleshoot, to reach a backend feature ateam does not expose, or to run ateam itself under rules you edited. A wildcard rule is written as the paths it matched at that moment (`RULES.md` and the command's output say so): export again after the tree changes.

```bash
ateam profile show sandbox/ateam-fence/open                    # the built-in rules, combined
ateam profile show sandbox/nono/open dev/go --read ~/.ssh/config
ateam profile save myproject --profile sandbox/nono/open,dev/go --write ~/SyncDatabox/dotfiles
ateam chat --profile myproject
ateam profile save ../myproject.hcl --profile sandbox/ateam-fence/project,dev/go -- --name foobar
ateam chat --profile ../myproject.hcl
ateam profile export myproject --out ~/sandboxes/myproject
~/sandboxes/myproject/run.sh make test
```

#### `ateam profile gen`

An agent reads the project in the current folder and writes its sandbox profile: the profiles it uses (`dev/go`...), the paths its tools read and write outside the project, the hosts they reach, the commands that run outside the sandbox. Meant to be run once per project, the file kept with the rest of your workspace configuration, outside the repository.

```bash
cd ~/projects/myproject
ateam profile gen --out ../myproject.hcl                 # generate, print, write
ateam chat --profile ../myproject.hcl
ateam profile gen --out ../myproject.hcl --force         # again, from the last version
ateam profile gen --out ../myproject.hcl --print-only    # again, without writing
ateam profile gen --dry-run                              # the prompt, with what ateam gathered
```

- **Output**: the profile on stdout, everything else on stderr. `--out FILE.hcl` also writes it. The file starts with the agent's notes as `//` comments (Stack, Decisions, Not covered, Not verified), then the profile block, a reason on every line the agent added.
- **An existing file**: refused before the agent starts, unless `--force` (replace it; a diff is printed on stderr) or `--print-only` (write nothing). Either way it is read back and given to the agent as the starting point; `--fresh` does not read it. A file with more than one profile is refused.
- **The profile's content**: `--profile`, `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`, `--outside-command`, `--agent`, `--model` and the arguments after `--` are the generated profile's, as for `save`: the agent keeps them and adds to them. When no profile given has a sandbox, `sandbox/ateam-fence/project` comes first. `--os` (default `darwin,linux`): the systems the paths are written for.
- **Its name**: the project folder's name, or `--name`. A name another layer defines already is refused: the file would add to that profile.
- **The generator's run**: `--gen-profile` (default `profile-gen`: the agent's default model at medium effort, $3.00 at most; `profile-gen/codex` for Codex), `--gen-agent NAME` (picks `profile-gen/NAME`, or `profile-gen` for an agent of its agent's type: `--gen-agent codex`, `--gen-agent claude-isolated`), `--gen-model`, `--timeout`, `--pre-prompt`, `--post-prompt`. It must give a sandbox: `profile-gen` runs under `sandbox/ateam-fence/readonly`, the project readable, nothing writable, no host but the agent's API. Web search works (it runs on the provider's side), fetching a page does not. With Codex, give it a config dir of its own (`ateam setup --agent-config home --agent codex && ateam login --agent codex`): an interactive `~/.codex/config.toml` whose permissions name a path the sandbox closes (`/Volumes/...`) stops Codex at startup.
- **An agent that could not read the project** answers `ERROR: ...` (the prompt asks it to): ateam prints the reason and writes nothing.
- **What ateam gives the agent**: the required content, the base composed (as `show` prints it), the profiles available, the previous file, and facts it gathers about this machine outside the sandbox and outside the project folder: the programs found in `PATH` with their versions (Xcode's and Swift's included), where Go, npm, uv and Docker keep their files, on macOS the developer tools folder (`xcode-select -p`), the variables that move them.
- **Checks before anything is written**: the file holds one profile block and nothing else; it writes only `use`, `read_filter`, `write_filter`, `domains`, `deny_domains`, `listen`, `outside_commands`, one `vm` block (and `agent`, `model`, `agent_extra_args` when given); it holds what the command line asked for; it loads; a launch of it plans on this machine. A failure prints the agent's answer and writes nothing. A `WARNING` names each risky grant the agent added: an `override` line, a write outside the project, an include of `~` or `/`, an outside command `@ unsandboxed` or ending in `*`, a `*/open`, `*/native` or `agent/ateam` profile, a profile whose outside commands run `@ unsandboxed` (`dev/macos`, `dev/ios`: one line per entry).
- **Then**: it prints `ateam probe --start-sandbox --profile FILE`; `--probe` runs it.

### `ateam proxy`

Every command under the ateam-fence sandbox and every VM has a network proxy of its own, the same program for both: it decides what is reached (for a command the profile's `domains`, for a VM the hosts written for it) and logs each decision. See [VM_DOCKER_PROXY_DESIGN.md](VM_DOCKER_PROXY_DESIGN.md).

```bash
ateam proxy logs --blocked     # what this folder's commands and VMs were refused
ateam proxy logs -n 50         # the last 50 decisions
ateam proxy logs ~/projects/x  # another folder's, from anywhere
```

**`ateam proxy logs [FOLDER]`** prints the decisions of the proxies of a folder, merged in the order they were made: the current folder (the project's root inside a project), or `FOLDER`, the folder the commands were started in, from anywhere. Each line names its proxy: `FOLDER-ID-sandbox` for a sandboxed command, or the VM.

| Flag | Description |
|---|---|
| `--blocked` | Only what was blocked: the hosts to add to a profile's `domains`, or for a VM to the `domains` of the profile's `vm` block. |
| `-n`, `--last N` | Only the last N decisions. |
| `-f`, `--follow` | Go on with the decisions made from now on, also by a command or a VM started after. |
| `--json` | The logs' own JSON lines. |
| `--all` | The proxies of every folder. |

- One log file a proxy: `~/.ateam/state/proxy/FOLDER-ID-sandbox/WHEN-PID/logs/network.jsonl` for a sandboxed command (the last 30 of a folder are kept), `~/.ateam/state/vm/NAME/logs/network.jsonl` for a VM.
- A launch with `domains = ["*"]` (every host), or under nono, is not decided by ateam's proxy and not logged here.

**`ateam proxy run --domain HOST [--domain HOST]...`** runs the same proxy alone, in the foreground, until Ctrl-C: to try an allow list. It prints its URL (with its password) on stderr, then one JSON line per decision on stdout.

```bash
ateam proxy run --domain example.com --domain '*.github.com'
```

| Flag | Description |
|---|---|
| `--domain HOST` | A host the proxy allows: `HOST`, `*.HOST` (its subdomains), or either with `:PORT`. Without a port, 443 and 80. Repeatable. |
| `--deny-domain HOST` | A host it refuses, even when a `--domain` covers it. Repeatable. |
| `--listen ADDR:PORT` | The loopback address and port. Default: `127.0.0.1` and a free port. |

- A client reaches a listed host through it and gets `403` for any other; a request without the password gets `407`:
  ```bash
  curl -x "$URL" https://example.com/       # allowed when listed
  curl -x "$URL" https://www.google.com/    # 403
  ```
- `localhost` entries are refused: this machine's localhost is not reachable through this proxy yet.
- The proxy never decrypts: it reads the host a client asks for, and for TLS checks that the connection names the same host.
- It is two processes: a broker, and a child that reads the clients' traffic. On macOS the child starts under a sandbox with no network and no file access but its own; where `sandbox-exec` cannot start (inside another sandbox), the proxy says so on stderr and runs the child unconfined.
- The proxy's code is ateam's own, first copied from DevVM (`internal/vmproxy/README.md`): some of its own log lines still begin with `devvm`.

### `ateam vm`

The Linux VM of a project and the proxy that holds its network to an allow list. A profile gives a launch one by a block `vm "NAME" {}` (the built-in `capability/docker-project` and `capability/docker-no-mounts` give Docker in one); the commands below look after the VMs there are, and make one by hand.

**A VM for a launch.** A profile with a `vm "NAME" {}` block gives its command a VM named after the working folder and the block (`myproject-1a2b3c-docker`): a clone of the block's image, made at the first use and kept. When the block has `export_docker_socket = true`, as the built-in `docker` has, the command gets the VM's Docker in `DOCKER_HOST`.

```bash
ateam run --profile sandbox/ateam-fence/project,capability/docker-project -- docker run --rm -v "$PWD":/src alpine ls /src
# or, for one command of a session, a place of its own (ateam.hcl):
#   outside_commands = ["make test-docker @ sandbox/ateam-fence/project,capability/docker-no-mounts"]
```

- The VM is made when the launch starts (the first time builds the image: minutes) and started before the command runs. A place's VM is started when one of its commands runs, each time it is found stopped.
- Its hosts and its mounts are those written for it: the `domains`, `deny_domains` and `mounts` of the `vm` block ([CONFIG.md](CONFIG.md#vms)), then those of the profile's block for it, then the hosts of the profiles in `domain_profiles`: for the built-in `docker`, the command's own profile ([Hosts from profiles](CONFIG.md#hosts-from-profiles)). `ateam shell --dry-run ...` shows both on the `vm` line.
- What the VM sees of this machine is in the profile's name. `capability/docker-project` mounts the working folder, writable, at the same path: `docker run -v "$PWD":...` works, and files a container writes there are yours on this machine. `capability/docker-no-mounts` mounts nothing: enough for `docker build` and `docker run` of an image. `capability/docker` alone is refused, with an error that names the two. A profile of your own adds folders and hosts:
  ```hcl
  profile "my-docker" {
    use = ["capability/docker-no-mounts"]
    vm "docker" {
      mounts  = ["./src", "~/data"]
      domains = ["ghcr.io"]
    }
  }
  ```
- **A VM that gives Docker and does not see the working folder**: the launch says so in one line. `docker run -v "$PWD":...` gets an empty folder there, which Docker makes on the VM's own disk, with no error.
- **A working folder reached through a link** (`~/projects` to `~/SyncDatabox/projects`) is mounted at the path it resolves to, and reached in the VM by the path typed too: ateam makes a link there. No restart when a launch comes by the other path. A plain folder of the VM's own disk at the typed path (left by a `docker run -v "$PWD":...` from before the mount) is moved aside and named, never removed.
- **A folder of the VM's own disk under a path that is now mounted** (left by such an empty `-v`, or copied there by hand) is hidden by the mount. A launch that starts the VM says so and names the path; nothing is removed.
- **Ports**: no port of the VM is reachable from this machine but those of `ports` in the `vm` block or the profile's block (`ports = ["8080:3000"]`: `localhost:8080` here is port 3000 of the VM), on `127.0.0.1` alone. `"0:3000"` leaves this machine's number to ateam: one that follows the VM's name, so each checkout of a project has its own. The launch gets each published port in a variable (`ATEAM_VM_PORT_3000`). See [CONFIG.md → Ports of a VM](CONFIG.md#ports-of-a-vm). A VM that runs with other ports than the profile's now is stopped and started again, as for mounts. `ateam shell --dry-run ...` and `ateam vm ls` show them.
- A launch gets one VM for now: a profile with two `vm` blocks is refused.
- A VM made with other mounts than the profile's now is stopped, given the profile's, and started again: its disk, with Docker's images and build cache, stays. Not while another launch uses it: that one is told so and refused.
- A VM made from another image than its block's now (the block was changed) is kept as it is. A launch says so once: `ateam vm rm NAME` to have it made again from the new image. Not said of a VM made from another VM on purpose (`ateam vm up BLOCK --from VM`, below).
- After its command, a launch says in one line what its own proxy and its VM's refused, by host.
- **Idle stop**: none by default (`idle_stop`, default `"never"`). With `idle_stop = "30m"` in the `vm` block, the VM is stopped once no launch that uses it still runs and its proxy let nothing through for that long. Nothing on disk is lost.
- **Stopped under a session** (by hand, a sleep of the machine): `docker` then fails with "cannot connect". Inside the sandbox, `ateam-vm-up` starts it again: an outside command ateam adds to a launch whose profile has a `vm` block.
- **Its state, and a restart, from the session**: `ateam-vm-ls` says whether the launch's VM runs, what it mounts and its ports (`ateam vm ls NAME`); `ateam-vm-stop` stops it (`ateam vm stop NAME`); a stop that takes the VM from other launches of the folder goes through, with a warning that counts them, and with `ateam-vm-up` after it that is a restart. Outside commands ateam adds to such a launch too. They take no argument and name the launch's VM: a session lists, stops, clones and removes no other VM, and clones or removes none at all.
- **A command in the VM, from the session**: `ateam-vm-exec CMD ARGS...`, the fourth outside command ateam adds to such a launch. It runs `ateam vm exec` for the launch's VM: as the VM's user, `sudo` for root, in the launch's folder when the VM mounts it.
- **A process that keeps running in the VM** (a database, a dev server): a systemd unit (`ateam-vm-exec sudo systemd-run --unit NAME CMD`, or a unit file and `systemctl enable --now` for one that comes back at a restart), which has a status, logs and a stop. A process put in the background with its output redirected also outlives `ateam-vm-exec`. A VM that was started again has lost both, except the enabled units.
- **The agent is told by a skill file**: at each such launch ateam writes `.claude/skills/ateam-vm/SKILL.md` (Claude Code) and `.agents/skills/ateam-vm/SKILL.md` (Codex) in the launch's folder, the same file. It says what the VM is, the four commands, how to keep a process running, and what the VM sees and reaches. The file is ateam's: it is written again at each launch, its folder ignores itself for git, and it stays after the launch (its text tells the agent to check that `ateam-vm-exec` exists). Whether Codex reads `.agents/skills` in the version you run was not checked with a real Codex session: its docs name that folder.

```bash
ateam vm ls                                    # the VMs and the images, this folder's first
ateam vm ls docker                             # this folder's VM of the block docker: its state, its mounts, its ports
ateam vm up                                    # start this folder's VMs that are stopped
eval "$(ateam vm up docker)" && docker ps      # this folder's VM of the block docker, and its Docker
ateam vm log --blocked                         # what this folder's VM asked for and was refused
ateam vm stop                                  # this folder's VMs; their disks are kept
ateam vm rm docker                             # this folder's VM of the block docker, and its disk
ateam vm stop --all                            # every folder's VMs
ateam vm rebuild docker                        # build the image of the block docker again (minutes)
ateam vm prune --dry-run                       # the images nothing uses
# a VM by hand, outside any profile:
eval "$(ateam vm up build --image docker --domain registry-1.docker.io --domain auth.docker.io)" && docker ps
ateam vm up build --port 8080:3000             # localhost:8080 here is port 3000 of the VM (set at a start)
# this folder's VM of the block planify, made from the VM of another checkout (stopped):
ateam vm up planify --from planify-998869-planify --profile planify
```

**Which VMs a command means.** `up`, `stop`, `rm`, `log` and `rebuild` take the same argument. The folder is the current one (the project's root inside a project).

| Argument | Means |
|---|---|
| none | This folder's VMs. An error when it has none. |
| A `vm` block's name (`docker`) | This folder's VM of that block. |
| A VM's own name, as `ateam vm ls` shows it (`myproject-1a2b3c-docker`) | That VM, from any folder. |
| `--all` (`up`, `stop`, `rm`), with no name | Every folder's VMs. |

- An image is named only by its own name (`img-BLOCK-KEY`): no name and `--all` leave the images alone.
- `log` prints one VM's log: in a folder with several VMs, name one.
- `rebuild` takes a `vm` block's name, not a VM's. With no name: the blocks this folder has VMs of.

The VMs run on [Lima](https://lima-vm.io) (`limactl` 2.2 or newer, `brew install lima`), in a Lima home of ateam's own, `~/.ateam/lima`: apart from your own Lima and Colima VMs. `LIMA_HOME=~/.ateam/lima limactl ...` reaches them directly. What ateam writes for a VM (its proxy's config and logs, its sandbox profile) is in `~/.ateam/state/vm/NAME/`.

**`ateam vm up [NAME] [--all]`** returns once the VMs it means run. With no name it starts this folder's VMs that are stopped, each as its last launch left it: the same folders, the same hosts. For one VM it prints on stdout what reaches its Docker daemon from this machine: `DOCKER_HOST`, and for a confined VM `DOCKER_CONFIG`, a Docker client config that hands the VM's proxy to the containers and builds `docker` starts. For a VM without Docker it prints neither, and says so on stderr.

A VM by hand, outside any profile: `ateam vm up NAME` with `--image` or `--from` makes `NAME` as a clone when it does not exist. These two flags and `--mount` make one VM: they need a `NAME`, and refuse `--all`.

| Flag | Description |
|---|---|
| `--image BLOCK` | The `vm` block (`ateam.hcl`; `docker` is built in) whose image is cloned when `NAME` does not exist. The image is built first when it is missing. |
| `--from VM` | Instead of `--image`: a stopped VM of your own making to clone, by its name. With a `vm` block's name as `NAME`: this folder's VM of that block, made from `VM` (below). |
| `--profile NAME` | Only with a `vm` block's name and `--from`: the profile a launch here uses, for what it adds to the block. Repeatable. |
| `--mount PATH[:w]` | A folder of this machine a new clone sees, at the same path; `:w` for writable, read-only otherwise. Repeatable. None by default: the VM then sees nothing of this machine. |
| `--domain HOST` | A host the VM reaches: `HOST`, `*.HOST`, or either with `:PORT`; without a port, 443 and 80. Repeatable. The hosts given replace the VM's list, also while it runs. |
| `--deny-domain HOST` | A host it is refused, even when a `--domain` covers it. Repeatable. |
| `--port PORT[:GUEST_PORT]` | A port of the VM reachable from this machine's `127.0.0.1`: `PORT` here leads to `GUEST_PORT` there, the same number when one is given. `0:GUEST_PORT` leaves this machine's number to ateam. Repeatable. The ports given replace the VM's list and are kept with it: a later `up` with no `--port` publishes the same. They are set at a start: a VM that runs with other ports is refused, `ateam vm stop` it first. For one VM. Not with `--open`. |
| `--open` | Lima's own network, not confined: the internet and this machine's localhost. |
| `--all` | Every folder's VMs, not this folder's. |

**This folder's VM made from another VM**: `ateam vm up BLOCK --from VM`, where `BLOCK` is a `vm` block of this folder's configuration. It makes the VM a launch here uses for that block (`FOLDER-HASH-BLOCK`) as a clone of `VM`, and starts it. For a second checkout of a project: its VM starts from the first one's, with the dependencies installed and the database. Typed once per checkout; on macOS the clone shares its disk's blocks with its source until one writes them.

```bash
ateam vm stop planify-998869-planify           # the first checkout's VM: a VM is cloned while stopped
cd ~/projects/planify-2 && ateam vm up planify --from planify-998869-planify --profile planify
```

- `VM` must be stopped: when it runs, the command is refused and says to stop it. It is not stopped for you.
- The new VM's mounts, hosts and ports are those the configuration writes for the block, never those of `VM`. With `--profile` (the profiles of a launch here, repeatable): what a launch with them gives the VM. Without: the block's own lists, and the first launch adds what its profile adds, with a restart of the VM when the mounts or the ports differ.
- `--image`, `--mount`, `--domain`, `--deny-domain`, `--port` and `--open` are refused with it.
- Only when this folder has no VM of the block: one that exists is not changed, and the command is refused (`ateam vm rm BLOCK` first).
- ateam records that the VM was made from `VM` on purpose (`~/.ateam/state/vm/NAME/made-from`): a launch does not say it is from another image than its block's.
- A name that is no `vm` block of the configuration keeps the other meaning: a VM named so, by hand.

- **The network of a VM is held to its proxy**: the VM reaches the `--domain` hosts through it and nothing else, not the internet, not this machine's localhost. No `--domain`, no network. The rule is on this machine: root in the VM cannot change it. On macOS it is a sandbox on the process of Lima that carries the VM's traffic. On Linux it is QEMU's own (`restrict=on`), with one address of the VM's network carried to the proxy: Lima starts QEMU through a program ateam writes for the VM, which refuses a command line it cannot restrict.
- **Checked at each start**: from inside the VM, a connection that skips the proxy must fail, and the proxy must refuse a host on no list. A VM that fails the check is stopped, and `up` fails.
- **No port of a VM is published on this machine** but those it was given (`ports`, `--port`), each on `127.0.0.1`: Lima forwards every port a guest listens on by itself, and ateam's rules for a VM forward the listed ones and no other. For a VM with ports the start also checks, from this machine, that a port of the VM that is not listed does not answer (about 6 seconds). A clone starts with no port of its source.
- A VM that runs and was not started by `ateam vm up` (by `limactl start`) is refused: its network is not confined.
- Given no `--domain`, a VM keeps the list it had, over a stop too.
- **Transparent mode**: in a confined VM every name resolves to one stand-in address, and what connects to it is carried to the VM's proxy, which reads the host in the connection's first bytes (a TLS server name, an HTTP Host) and judges it like any request. So a container, a build step or a tool that is told no proxy works, held to the same list, and the `docker` command is given no proxy setting and no password. A connection to an address by number, or one that names no host, is refused. An image with no `dnsmasq`, `socat` and `nft` in it has no transparent mode: its containers are told the proxy by `DOCKER_CONFIG`.
- **What a tool in the VM is told**: `HTTP_PROXY` and `HTTPS_PROXY` are `http://127.0.0.1:61078`, `ALL_PROXY` is `socks5h://127.0.0.1:61078`, with no user and no password. That is the VM's relay, a listener on the VM's own loopback: it hands each connection to the VM's proxy and adds the VM's password itself. A tool that takes a proxy's host and port and drops the rest (Chromium, Playwright) works with the variables as they are; so does a SOCKS client that knows no password (`nc -X 5 -x 127.0.0.1:61078`). The proxy's own port, on this machine, still asks the password (407 without it). The port 61078 of a VM cannot be listed in `ports`. A VM without transparent mode has no relay: its variables hold the proxy's own address, with the password.
- **Linux**: a VM runs on QEMU (`qemu-system-<arch>` must be installed); a VM on another Lima driver is started with `--open` only.
- A VM that exists is started when stopped and otherwise left as it is: a VM made by hand keeps the mounts it was made with. `ateam vm rm` then `up` to change them.
- A clone is instant on macOS (the disk is shared until written) and a full copy on Linux.
- A VM's name is lowercase letters, digits and dashes, at most 40.
- `ateam vm --verbose ...` shows limactl's own progress lines.

**Images.** The image of a `vm` block ([CONFIG.md](CONFIG.md#vms)) is built by itself at the first use of the block: by a launch, or by `up --image`. No command is needed.

- An image is a stopped VM named `img-BLOCK-KEY` (`KEY`: 8 characters), never started again: the VMs that run are clones of it. One image a block.
- The build: the image is created from the block's `create_template`, started once with its network held to the block's `build_domains`, then stopped. Lima runs what the template's `provision:` installs during that one start. Nothing else is open while an image is built. A script refused a host fails the build: `ateam vm log img-BLOCK-KEY --blocked` names the host, to add to `build_domains`.
- Lima fetches the template's disk image itself, on this machine, once (`~/Library/Caches/lima` or `~/.cache/lima`).
- `KEY` follows `create_template` and `build_domains`. When one changes, the image is built again at the next use, and the former one stays, as another folder may define the block that way: `ateam vm prune` removes it once nothing uses it. The VMs cloned from it do not need it: a clone has its own disk.
- A build that fails leaves its VM stopped, to look at; the next build makes it again.
- A block with `clone_image` has no image of ateam's: the VM it names is cloned as it is.
- `ateam vm rm img-BLOCK-KEY` removes an image: it is built again at the next use.

**`ateam vm exec [NAME] -- CMD [ARGS...]`** runs a command in a VM that runs, as the VM's user, with the terminal as its input and output, and ends with its exit code. With no name it is this folder's VM. The command starts in the current folder when the VM mounts it, in the VM's home otherwise. `ateam vm exec -- sudo apt-get install -y jq` is root in the VM. It reaches what the VM reaches: the hosts of its profile, through the VM's proxy.

**`ateam vm prune [--dry-run]`** removes the images nothing uses: not the image of a `vm` block as this folder's configuration defines it, not the one a VM that is there was made from, not running, not being built. `--dry-run` lists them. No VM is removed. A folder that still defines a block as a removed image was built gets it built again at its next use.

**`ateam vm rebuild [BLOCK]`** builds the image of a `vm` block again and prints its name: for a newer system or newer packages, the template being the same. It takes minutes. The VMs made from the image of before stay as they are: `ateam vm rm NAME` to have one made again from the new image. A block with `clone_image` is refused: ateam does not build that image.

**`ateam vm ls [NAME]`** lists the VMs and the images (`KIND`): status, CPUs, memory, what each really takes on disk, the ceiling of its disk, and its ports. This folder's VMs come first, marked `this one` in the last column, `FOLDER`. On macOS a clone shares blocks with the VM it was cloned from, counted in both. With a name (a `vm` block's or a VM's own): that VM alone, then what it mounts of this machine (as its last launch gave it; nothing for a VM made by hand) and a line for each port (`localhost:27412 on this machine reaches port 3000 of the VM`).

**`ateam vm stop [NAME] [--all]`** stops VMs. Their disks are kept.

**`ateam vm rm [NAME] [--all]`** removes VMs, running or not, with their disks and what was installed and built in them. The next launch whose profile gives the folder a VM makes it again, from the image of its `vm` block.

**`ateam vm log [NAME|FILE]`** prints what a VM's proxy allowed and blocked, a line per decision. With no argument: the VM of the current folder, when it has one VM. `NAME` is a `vm` block's name or a VM's own (its log is `~/.ateam/state/vm/NAME/logs/network.jsonl`); `FILE` is a log file by its path. [`ateam proxy logs`](#ateam-proxy) shows a folder's sandboxed commands and VMs together.

| Flag | Description |
|---|---|
| `--blocked` | Only what was blocked: the hosts to add to the `domains` of the profile's `vm` block. |
| `-f`, `--follow` | Go on with the decisions made after the end of the log. |
| `--json` | The log's own JSON lines. |

The request of the check ateam makes at each start of a VM (a host on no list, refused) is in the log's own lines only.

### `ateam filter`

```bash
ateam filter list                 # every named filter and where it is defined
ateam filter show NAME            # the filter as written
ateam filter show NAME --paths    # the absolute paths it includes and excludes here
ateam filter access --profile P PATH...               # what the rules give on each PATH: write, read or denied
ateam filter access --profile P --mode write PATH...  # exit 1 unless every PATH is writable
```

A profile holds its rules itself, in `read_filter` and `write_filter`: `ateam profile show NAME` prints them combined. A named filter (a `filter` block, a file under `filters/` of a layer) holds rules several filters share: a line `use NAME` inside a filter names one. ateam has no built-in one, so `list` prints nothing until you define one. See [CONFIG.md → Filters](CONFIG.md#filters).

`access` answers from the rules alone: it builds what a launch of these profiles would give its sandbox (`--profile`, `--read`, `--write`, `--exclude`, as a launch takes them), starts nothing and opens no PATH. One line per PATH, `PATH: write` (readable too), `PATH: read` or `PATH: denied`; `--why` adds the rule that decides and the profile it is written in.

- **Exit code**: 0 when every PATH gets what `--mode` asks (`read`, the default, or `write`), 1 when one does not, 2 for a usage error.
- **A relative PATH** is under the current folder. A link is decided as the path it leads to as well: an exclude there closes it.
- **A wildcard rule** covers what exists when the command runs, as at a launch: a path created later is decided by the other rules.
- **Profiles with no sandbox** (`--profile dev/go` alone): a note on stderr says nothing enforces the answers.
- To measure what a running sandbox really does, not what the rules say: `ateam probe --start-sandbox --profile P PATH... --only paths`.

### `ateam exec`

Run an agent with a prompt. Can run standalone (just needs `~/.ateam/`) or within a project.

Prompt sources, in order of precedence:
- the positional argument: literal prompt text, `@PATH` to read a file, or `-` / `@-` to read stdin until EOF
- if no argument is given **and** stdin is piped/redirected, stdin is read automatically

The positional argument routes through one of three Prompt impls based on its shape and `--raw` (see [CONFIG.md → `@PATH` dispatch](CONFIG.md#path-dispatch-exec--parallel--prompt) for the full table):

- `--raw` + anything → byte-through, no template engine.
- `@foo.prompt.md` (path separator or leading `.`) → anchored composition: the file's parent dir is injected as a temporary anchor, so sibling `foo.pre.*.md` / `foo.post.*.md` / dir-level `_pre.*.md` fragments compose around the body.
- Anything else (`@foo.md`, `@-` stdin, literal text) → engine-expanded inline text. `{{namespace.key}}` directives resolve; no anchor walk.

```bash
ateam exec "say hello"
ateam exec "Analyze the auth module" --role project.security
ateam exec "test" --profile docker
ateam exec @./team_prompt.prompt.md              # anchored: sibling .pre.*.md compose
ateam exec @notes.md                             # engine expansion only, no framing
ateam exec --raw @baked.md                       # verbatim, no engine
echo "explain this code" | ateam exec            # auto-detected
git diff | ateam exec --role critic.engineering  # auto-detected
echo "still works" | ateam exec -                # explicit "-"
```

When used with `--agent codex-tmux` the prompt has an extra shape: the first line may be a `/slash` command and subsequent lines are tmux keystroke sequences (e.g. `2 Enter`, `Down Down Enter`) sent after the slash command's submenu appears. See [`codex-tmux` in CONFIG.md](CONFIG.md#codex-tmux-experimental) for the working example and the picker workaround.

| Flag | Description |
|------|-------------|
| `--role ROLE` | Role to run (optional — requires project context) |
| `--action NAME` | Action label recorded for this run (default `exec`). Free-form; affects `ps`/template vars/labels, not output promotion |
| `--profile NAME` | Runtime profile to use. Several names compose, in order: `sandbox/nono/open,dev/go`. Repeatable |
| `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`, `--outside-command` | Rules added to the profile for this command, as for [`ateam run`](#ateam-chat-ateam-run-ateam-shell). They need a profile with a sandbox backend; refused with `--agent` |
| `--agent NAME` | Agent name from ateam.hcl. With `--profile` it replaces the profile's agent, and a model the profile names for another agent is not used. Alone it is a shortcut: that agent with no container |
| `--model MODEL` | Model override |
| `--effort VALUE` | Reasoning effort override, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--agent-args "ARGS"` | Extra args passed to the agent CLI |
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--raw` | Feed the prompt to the agent byte-for-byte: skip template-engine expansion (no `{{var}}` substitution, no dynamics, no anchor walk). Default expands `{{exec.*}}`, `{{prompt.*}}`, and other vars. |
| `--batch ID` | Group related agent_execs |
| `--max-budget-usd USD` | Per-agent USD spend cap (claude-only; errors on codex) |
| `--max-budget-usd-batch USD` | Abort if `--batch` already exceeds this USD before starting |
| `--no-stream` | Disable progress updates on stderr |
| `--no-summary` | Disable cost/duration/tokens summary |
| `--quiet` | Disable both streaming and summary |
| `--timeout DUR` | Override the run's wall-clock timeout (Go duration, e.g. `30s`, `8m`, `1h30m`; overrides `Exec.TimeoutMinutes` from `ateam.hcl`) |
| `--dry-run` | Print resolved command, secrets, container config, and prompt without running |
| `--container-name NAME` | Override container name (for docker-exec containers) |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--force` | Run even if the same action+role is already running |
| `--verbose` | Print agent and docker commands to stderr |
| `--format jsonl` | Emit a structured JSONL event stream on stdout. Implies `--no-stream --no-summary` and suppresses the agent's text output on stdout (preserved in the event stream's `assistant` events). See [Structured event stream](#structured-event-stream-jsonl) below |
| `--progress-fd N` | Redirect `--format` output to file descriptor `N` instead of stdout. Use when the orchestrator wants stdout for something else; pair with Popen's `pass_fds` |

#### Structured event stream (jsonl)

`ateam exec --format jsonl` emits one JSON object per line on stdout, interleaving bundle-lifecycle and per-agent events with a `source` discriminator (`"bundle"` or `"agent"`). Use for external orchestrators (Python framework, shell scripts, CI) that drive `ateam exec` subprocesses and need structured progress per subprocess.

```bash
ateam exec --format jsonl "say hi" | jq .
```

```python
proc = subprocess.Popen(
    ["ateam", "exec", "--format", "jsonl", "say hi"],
    stdout=subprocess.PIPE)
for line in proc.stdout:
    event = json.loads(line)
    update_progress(event)
```

Pass `--progress-fd N` to redirect events to a different fd (e.g. when the caller wants stdout for the agent's text output):

```python
proc = subprocess.Popen(
    ["ateam", "exec", "--format", "jsonl", "--progress-fd", "3", "say hi"],
    pass_fds=(3,))
```

The runner also prints `exec_id=<id>` on stderr right after the row is allocated — orchestrators can `grep ^exec_id=` to correlate without parsing the JSONL stream.

Lifecycle event vocabulary lives in `plans/Feature_prompt_report_fs_refactor_phaseH.md`. The same `bundle.jsonl` content is also written to `<state-dir>/logs/<exec_id>/bundle.jsonl` for post-mortem inspection.

### `ateam parallel`

Run multiple agents in parallel, each with its own prompt. All execs share a single runner instance and batch for unified cost tracking.

```bash
ateam parallel "analyze auth module" "analyze payment module"
ateam parallel @task1.md @task2.md @task3.md --labels auth,payment,users
ateam parallel "task A" "task B" --max-parallel 1 --pre-prompt @context.md
ateam parallel "task A" "task B" --dry-run
```

Each positional argument is a prompt (text or `@filepath`). Each arg dispatches independently using the same rules as `ateam exec` — see [CONFIG.md → `@PATH` dispatch](CONFIG.md#path-dispatch-exec--parallel--prompt). `@foo.prompt.md` args pick up sibling framing fragments; other args run through the engine as inline text; `--raw` skips the engine entirely for every arg. Agent execs run concurrently up to `--max-parallel`, with a live ANSI progress table showing status, tool calls, and elapsed time per exec.

| Flag | Description |
|------|-------------|
| `--labels LIST` | Comma-separated names for each prompt (must match prompt count; default: `agent-1`, `agent-2`, ...) |
| `--max-parallel N` | Maximum concurrent agent execs (default: 3) |
| `--pre-prompt TEXT` | Text wrapped at the very front of each task's prompt (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of each task's prompt (text or `@filepath`). [^wrap] |
| `--raw` | Feed each prompt to the agent byte-for-byte: skip template-engine expansion. Applies to every arg. |
| `--common-prompt-first TEXT` | Deprecated alias for `--pre-prompt`. |
| `--common-prompt-last TEXT` | Deprecated alias for `--post-prompt`. |
| `--batch ID` | Custom batch name (default: `parallel-TIMESTAMP`) |
| `--profile NAME` | Runtime profile. Several names compose, in order: `sandbox/nono/open,dev/go`. Repeatable |
| `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`, `--outside-command` | Rules added to the profile for this command, as for [`ateam run`](#ateam-chat-ateam-run-ateam-shell). They need a profile with a sandbox backend; refused with `--agent` |
| `--agent NAME` | Agent name from ateam.hcl. With `--profile` it replaces the profile's agent, and a model the profile names for another agent is not used. Alone it is a shortcut: that agent with no container |
| `--model MODEL` | Model override |
| `--effort VALUE` | Reasoning effort override, passed verbatim to the agent CLI (see [Effort levels](CONFIG.md#effort-levels)) |
| `--timeout MINUTES` | Timeout per agent exec |
| `--max-budget-usd USD` | Per-agent USD spend cap (claude-only; warns on codex) |
| `--max-budget-usd-batch USD` | Stop dispatching new agents once batch cost crosses this USD |
| `--no-progress` | Suppress ANSI progress table (use plain line output) |
| `--print` | Print exec outputs to stdout after completion |
| `--dry-run` | Print assembled prompts without running |
| `--container-name NAME` | Override container name (for docker-exec containers) |
| `--docker-auto-setup` | Auto-generate `.ateam/Dockerfile` when using a docker profile (default true) |
| `--verbose` | Print agent and docker commands to stderr |
| `--force` | Run even if the same action is already running |

**Batch**: All execs are grouped under a single batch (visible in `ateam cost`, `ateam ps`, and `ateam serve`). Use `--batch` to set a custom name or let it auto-generate as `parallel-TIMESTAMP`.

**Shared wrap**: Use `--pre-prompt` and `--post-prompt` to inject shared context. For inline-text args the wrap is concatenated (`pre + "\n\n---\n\n" + prompt + "\n\n---\n\n" + post`); for `@foo.prompt.md` args the wrap flows through the assembler's `AssembleOptions` and frames the composed result. (`--common-prompt-first` / `--common-prompt-last` are deprecated aliases for the same vars.)

**Output**: Progress and status go to stderr. With `--print`, exec outputs are printed to stdout in submission order, each preceded by a label header (omitted for single-exec runs). This makes it composable with downstream tools.

**Logs**: Each exec's logs are stored under `logs/parallel/{label}/` in the project `.ateam/` or, outside a project, under `~/.ateam/state/`.

**Progress table columns**: `ID, LABEL, STATUS, EstTOKENS, TURNS, DETAILS`. `EstTOKENS` is the running input+output token count for each task. While a task is live it is an *estimate* built from the per-turn usage reported in the stream (the final total only arrives on the agent's terminal result event); once the task finishes it reflects the authoritative total from that event. The column exists so a crash or timeout before the terminal event still gives visibility into how much the task consumed. The same table is also rendered by `ateam report`.

### `ateam prompt`

Resolve and print the full prompt for a role or top-level action without running it. Default mode prints the assembled prompt body. Two inspection modes (`--paths`, `--inline-paths`) trace where each part of the prompt came from — useful when debugging an override or wondering whether a project-level fragment is taking effect.

```bash
ateam prompt --role project.security --action report                   # role-bound
ateam prompt --action code --post-prompt @task.md                      # top-level singleton: implementer body + task
ateam prompt --action code_management                                   # top-level singleton: supervisor body
ateam prompt --action review
ateam prompt --action verify
ateam prompt --role project.security --action report --post-prompt "Focus on auth"

ateam prompt --role project.security --action report --paths           # tabular per-section breakdown
ateam prompt --role project.security --action report --inline-paths    # full prompt with per-section anchor/path headers

ateam prompt @./mine.prompt.md                                          # @PATH: anchored, sibling .pre.*.md compose
ateam prompt @notes.md                                                  # @PATH non-.prompt.md: engine expansion only
ateam prompt @./mine.prompt.md --raw                                    # verbatim, no engine
```

When `--role` is omitted, `--action <NAME>` resolves the top-level singleton at `<NAME>.prompt.md`. This is how the code-management supervisor produces per-task implementer prompts: `ateam prompt --action code --post-prompt @task.md | ateam exec --action code ...`.

Positional `@PATH` follows the same three-way dispatch as `ateam exec` (see [CONFIG.md → `@PATH` dispatch](CONFIG.md#path-dispatch-exec--parallel--prompt)).

`--paths` example output:

```
Assembly for "report/project.security" (5 sections)

SLOT             ANCHOR      PATH                                                LAST MODIFIED             EST. TOKENS
root_pre         [embedded]  defaults/prompts/_pre.context.md                    05/28 (just now) (build)  660
dir_pre:report   [embedded]  defaults/prompts/report/_pre.intro.md               05/28 (just now) (build)  501
role_main        [embedded]  defaults/prompts/report/project.security.prompt.md  05/28 (just now) (build)  568
role_post        [project]   .ateam/prompts/report/project.security.post.extra.md  03/18 (70d ago)         39
dir_post:report  [embedded]  defaults/prompts/report/_post.format.md             05/28 (just now) (build)  1.0K
TOTAL                                                                                                      2.8K
```

`--inline-paths` prints the same sections in assembly order, each preceded by a metadata header so you can visually trace any paragraph of the prompt back to its source file. Headers are not markdown; the output is for a human, not for feeding to an agent.

| Flag | Description |
|------|-------------|
| `--role ROLE` | Role name (omit for top-level singletons) |
| `--action ACTION` | Action name. Required when no positional `@PATH` is given. With `--role`: `report` or `code`. Without `--role`: any top-level `<ACTION>.prompt.md` (e.g. `code`, `code_management`, `review`, `code_verify`). |
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled prompt, after every other section (text or `@filepath`). [^wrap] |
| `--no-project-info` | Omit the ATeam Project Context section |
| `--ignore-previous-report` | Do not include the role's previous report |
| `--raw` | Literal-file mode only: print `@PATH` verbatim (no template engine, no framing). Has no effect on `--role` / `--action` resolution. |
| `--paths` | Show the per-section breakdown table (slot / anchor / path / last modified / est. tokens). No prompt body printed. |
| `--inline-paths` | Print the full prompt with each section preceded by an anchor/path/mod-time/tokens header. Troubleshooting view, not for agent consumption. |

### `ateam env`

Show what a run in this project will use, then the environment around it.

```bash
ateam env                      # profiles in use, layers, container mode, credentials, this folder's VMs, project
ateam env --models             # plus the per-layer model/effort chain for each profile
ateam env --roles              # plus the role table with the last report time per role
ateam env --trace              # every merged attribute with the file:line that set it
ateam env --trace agent.claude # one block (or one attribute: agent.claude.model)
ateam env --trace --abs        # absolute file paths instead of relative / ~
```

The Runtime section opens with one block per profile a flag-less run can pick (the default, the supervisor's review/code choices, every role override from `ateam.hcl`), each naming what chose it:

```
Profile default (ateam.hcl project.default_profile)
  agent:      claude (type claude, container none)
  model:      opus (~/.ateam/ateam.hcl)
  effort:     medium (~/.ateam/ateam.hcl)
  config dir: ~/.ateam/state/agents/claude_shared (~/.ateam/ateam.hcl)
  auth:       CLAUDE_CODE_OAUTH_TOKEN (ateam secret, global scope)
```

Model and effort show the file that set them, or that nothing pinned them and the agent CLI will pick its own default. Warnings from the model audit (see [CONFIG.md → Agents](CONFIG.md#agents)) follow each profile. `--models` adds the resolution chain, lowest precedence first: the agent CLI's own configuration (claude's `settings.json` and `ANTHROPIC_MODEL`, codex's `config.toml`, read from the config dir the run would use; not inspected for container profiles), flags hidden in `args`, each `ateam.hcl` layer (a value inherited through `base` shows the base agent), then CLI flags, then a profile's `agent_extra_args`. The same chain is printed by every `--dry-run` (`exec`, `report` per role, `review`, `code`, `verify`), there including `--model` / `--cheaper-model` / `--effort`.

Then `Layers:` lists the `ateam.hcl` files consulted, marking the ones that do not exist. The Runtime section also includes an "Agent in container mode" line plus a 2×2 detection matrix (docker layer + sandbox layer × toggle on/off × source detected), e.g.:

```
Agent in container mode: false
  Docker  detected: no — docker_detection=true
  Sandbox detected: yes (fence) — sandbox_detection=false, NOT applied
```

See [ISOLATION.md](ISOLATION.md#detection-of-an-outer-sandbox-or-container) for what each row means.

The section ends with a line for each VM a launch made for this folder, with what it sees of this machine (`VM myproject-1a2b3c-docker: mounted: /Users/me/myproject:w`, or `nothing of this machine mounted`).

The model warnings under each profile cover: no model pinned (the agent CLI then picks its own default), a pinned model priced above `expensive_output_per_mtok`, or a `--model` / `--effort` hidden inside `args`. Each names the file and block to edit. The same warnings print to stderr when a run starts, including `--dry-run`.

`--trace` replaces the report with the merged configuration itself: every attribute of every `agent`, `container`, `profile`, `project`, `role`, `supervisor`, `sandbox_extra` and `container_extra` block plus the top-level scalars, sorted by key, each with the file and line that set it. Lower layers the value overrides follow, indented (`plus` instead of `overrides` for a `_prepend` / `_append` list, whose layers accumulate; naming a list such as `agent.claude.args` also shows its additions). A value inherited through `base` names the base agent and where the base set it; `built-in:N` is a line of the embedded defaults (`ateam cat --defaults`). The optional `KEY` keeps the keys equal to it or under it: a block (`agent.claude`, `role`), one attribute (`agent.claude.model`), or an `env` key (`agent.claude.env.FOO`). Files under the current directory print relative to it and files under the home directory with `~`; `--abs` prints every path in full, for editors and scripts.

```
agent.claude.env.CLAUDECODE = ""  (built-in:278)
agent.claude.model = opus  (.ateam/ateam.hcl:5)
    overrides ~/.ateam/ateam.hcl:2 = sonnet
agent.claude.sandbox = { ... (180 lines)  (built-in:277)
agent.kid.model = opus  (agent "claude" (base) at .ateam/ateam.hcl:5)
role.security.status = on  (.ateam/ateam.hcl:8)
```

| Flag | Description |
|------|-------------|
| `--models` | Print the full per-layer model/effort chain for each profile in use |
| `--roles` | Print the role table with the last report time per role |
| `--trace [KEY]` | Print every merged attribute with the file and line that set it, and the layers it overrides; `KEY` limits it to a block or attribute |
| `--abs` | With `--trace`: absolute file paths instead of relative to the current directory / `~` |
| `--claude-sandbox` | Print the generated Claude sandbox settings JSON for the default profile |
| `--print-home` | Print the absolute path to the user ateam directory |

### `ateam project-info [PATH]`

Emit a small set of generic, language- and build-system-agnostic facts about a git repository: top-level entries, tracked-file count, recent commits, docs at the root, detected manifest files (`go.mod` / `package.json` / `Cargo.toml` / `pyproject.toml` / `Makefile` / …), and HEAD plus working-tree status.

The data is read-only and depends only on `git`. The output is intended as a stable, scriptable summary; downstream callers can consume the JSON form via `--format json`.

```bash
ateam project-info                          # markdown summary for cwd's git repo
ateam project-info /path/to/repo            # against another directory
ateam project-info --format json            # machine-readable
ateam project-info --format json | jq .head_hash
```

| Flag | Description |
|------|-------------|
| `--format` | Output format: `markdown` (default) or `json` |

### `ateam inspect [ID...]`

Show the ps summary and log files for one or more agent runs. Select runs by ID, batch, or shorthand flags.

```bash
ateam inspect 42
ateam inspect 42 43
ateam inspect --last
ateam inspect --last-report
ateam inspect --last-report --auto-debug
ateam inspect --last --auto-debug --post-prompt "focus on the timeout"
```

| Flag | Description |
|------|-------------|
| `--last` | Select the most recent run (alias for `--last-run`) |
| `--last-run` | Select the most recent run |
| `--last-report` | Select all execs from the last report batch |
| `--last-review` | Select the last review run |
| `--last-code` | Select all execs from the last code session |
| `--batch NAME` | Select all runs in a batch |
| `--auto-debug` | Launch an agent in streaming mode to investigate the selected runs |
| `--pre-prompt TEXT` | Text wrapped at the very front of the assembled auto-debug prompt, before anchor-discovered content (text or `@filepath`). [^wrap] |
| `--post-prompt TEXT` | Text wrapped at the very end of the assembled auto-debug prompt, after every other section (text or `@filepath`). [^wrap] |
| `--profile NAME` | Profile for the auto-debug agent |
| `--agent NAME` | Agent for the auto-debug run |

The debug prompt is composed via the v1 assembler (`prompts/exec_debug.prompt.md`). Debug reports are saved to `.ateam/logs/supervisor/`.

For each row, `inspect` prints the same metadata + `To resume run:` block that `ateam resume` produces (when the agent is resumable — `claude`, `codex`, `codex-tmux` — and a session id is recoverable from the stream file), followed by a `Files:` listing of every log + runtime artifact for that run. The resume block honors `ATEAM_RESUME_*_CMD` overrides (see [`ateam resume`](#ateam-resume-exec_id) below) so the printed command matches what would actually run.

### `ateam resume [EXEC_ID]`

Resume a previous agent run as an interactive session. The session id is read on demand from the run's `*_stream.jsonl` (no schema changes). The resumed session runs **outside** ateam — no `agent_execs` row, no sandbox, no tracking — and picks up where the original left off.

Supported agents: `claude`, `codex`, `codex-tmux`. Codex and codex-tmux share the same on-disk session id (codex rollout JSONL) and the same `codex` CLI, so resume is identical for both.

```bash
ateam resume 191             # print session id and the resume command
ateam resume --last          # most recent claude / codex / codex-tmux run
ateam resume 191 --launch    # exec into "claude --resume <id>" (or "codex resume ...")
```

| Flag | Description |
|------|-------------|
| `--last` | Resume the most recent `claude`, `codex`, or `codex-tmux` run instead of taking an `EXEC_ID` |
| `--launch` | Replace the current process with the resume command (uses `syscall.Exec`) |

Resume command per agent:

| Agent | Command (under `--launch`) |
|-------|----------------------------|
| `claude` | `claude --resume <session-id>` |
| `codex` / `codex-tmux` | `codex resume --include-non-interactive <session-id>` (the flag exposes sessions started by `codex exec --json`, which the interactive picker hides by default) |

Environment variable overrides for the resume binary:

| Env var | Default | Applies to |
|---------|---------|------------|
| `ATEAM_RESUME_CLAUDE_CMD` | `claude` | `claude` runs |
| `ATEAM_RESUME_CODEX_CMD`  | `codex`  | `codex` and `codex-tmux` runs |

Each may include extra leading arguments — the value is parsed with `strings.Fields`, the first token becomes the binary, and the remaining tokens are prepended to the resume args. Example: `ATEAM_RESUME_CLAUDE_CMD="my-claude --foo"` runs `my-claude --foo --resume <id>`.

`CLAUDE_CONFIG_DIR` resolution order:
1. The value recorded under `## Specified` in the run's `*_exec.md` (canonical — what was actually used).
2. Re-resolved from the agent's `config_dir` in the current `ateam.hcl` (best-effort fallback; the definition may have drifted since the run).

Container support:

| Container | Behavior |
|-----------|----------|
| `none` | Prints + supports `--launch` (host `claude --resume` / `codex resume`) |
| `docker-exec` | Prints session id and a `docker exec -it <name> ...` recipe; refuses `--launch` (session lives inside the long-lived container). Codex / codex-tmux runs warn that codex auth must already be set inside the container. |
| `docker` / `docker-oauth` / `docker-api` | Prints session id with a "oneshot container is gone" caveat; refuses `--launch` |

### `ateam version`

Print version, build, and system information.

```
ateam:  <version>
commit: <git-sha>
built:  <build-timestamp>
system: <os>
```

### `ateam serve`

Start a localhost web UI for browsing reports, reviews, sessions, and cost data.

| Flag | Description |
|------|-------------|
| `--port N` | Listen on a fixed port (default: remembered in `.ateam/cache/serve.port`, regenerated if the cached port is busy; also configurable in `ateam.hcl`) |
| `--no-open` | Do not open the browser automatically |
| `--public` | Bind to `0.0.0.0` instead of `127.0.0.1` (allow access from other machines) |
| `--bind IP` | Bind to a specific IP address (e.g. `192.168.1.50`) |

### `ateam cat`

Read and format stream logs for one or more completed runs. Arguments can be numeric call IDs or file paths to JSONL stream files. Pass `--last` instead of an ID to format the most recent run.

```bash
ateam cat 42
ateam cat 42 43 44 --verbose
ateam cat --last
ateam cat .ateam/logs/42/agent.jsonl
ateam cat --defaults                                   # the built-in ateam.hcl
ateam cat --defaults prompts/report/project.security.prompt.md
```

| Flag | Description |
|------|-------------|
| `--last` | Format the most recent run (when no ID is given) |
| `--defaults [PATH...]` | Print the built-in defaults instead: `ateam.hcl` (no path), `Dockerfile`, or an embedded prompt path |
| `--verbose` | Show full tool inputs and text content |
| `--no-color` | Disable color output |

### `ateam tail`

Live-stream agent output from running processes.

```bash
ateam tail                                 # all running processes
ateam tail 42 43                           # specific calls by ID
ateam tail --last                          # the most recent run
ateam tail --reports                       # current report runs
ateam tail --coding                        # current coding session
ateam tail 42 43 --final-message | jq .    # wait for finish, JSONL per run
```

| Flag | Description |
|------|-------------|
| `--last` | Tail the most recent run |
| `--reports` | Tail all current report runs |
| `--coding` | Tail the latest coding session (supervisor + sub-runs) |
| `--verbose` | Show full tool inputs and text content |
| `--no-color` | Disable color output |
| `--final-message` | Suppress the formatted stream and instead emit one JSONL line per run on stdout as each one finishes. Each line carries the call metadata (`exec_id`, `agent`, `model`, `role`, `action`, `batch`, `started_at`, `ended_at`, `duration_ms`, `is_error`, `exit_code`, `error_message`, `cost_usd`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens`, `turns`) plus `final_message` (the last assistant message text). Exits non-zero if any run reported `is_error=true`. Works with any selector (IDs, `--last`, `--reports`, `--coding`, or none for all running). Designed for pipelining parallel runs: spawn N agents, then `ateam tail --final-message \| jq -r .final_message` to act on each as it completes. |

### `ateam top`

Live, top-like status table of running agents. Takes no flags.

Runs are discovered from the call database (any exec without an end time) and progress — turns, tokens, context size, current tool — is read from each run's stream log on disk, so `top` can attach to runs started from other terminals at any point in their lifetime. New runs appear as they start; finished rows keep their final status (`done` / `ERROR` / `canceled`, classified like `ateam ps`). Press Ctrl-C to quit.

Renders the same live table as `ateam parallel` / `ateam report` (`ID, LABEL, STATUS, EstTOKENS, TURNS, DETAILS`) and requires a terminal; use `ateam ps` for a one-shot snapshot.

### `ateam cost`

Display aggregated cost and token usage. When run inside a project, results are filtered to that project.

### `ateam ps`

Display recent agent runs.

| Flag | Description |
|------|-------------|
| `--role ROLE` | Filter by role |
| `--action ACTION` | Filter by action (report, review, code, exec) |
| `--batch NAME` | Filter by batch |
| `--work-dir PATH` | Filter by the agent's working directory (absolute path; resolved against cwd) |
| `--pwd` | Shortcut for `--work-dir $(pwd)` |
| `--limit N` | Max rows (default 30) |
| `--git-hash` | Append GIT_START and GIT_END columns (first 6 chars of each hash) |
| `--git-branch` | Append GIT_START_BRANCH and GIT_END_BRANCH columns |

Output columns (12): `ID, STARTED, PROFILE, ACTION, ROLE, MODEL, DURATION, COST, TOKENS, STATUS, BATCH, REASON`.

### `ateam roles`

List roles configured for the current project.

| Flag | Description |
|------|-------------|
| `--enabled` | List enabled roles only |
| `--available` | List all roles with status (default) |
| `--docs` | Generate markdown documentation for built-in roles |

### `ateam projects`

List the projects registered under the user's ateam directory (`~/.ateam/state/projects.hcl`) with their path and whether their `.ateam/` is still there.

### `ateam project-rename`

Re-register the current project after a directory move, or rename it.

```bash
ateam project-rename                  # re-register at the current path
ateam project-rename --name backend   # rename: ateam.hcl project block, state db rows, registry
```

| Flag | Description |
|------|-------------|
| `--name NAME` | New project name |
| `--dry-run` | Show what would be done without executing |

### `ateam export`

Export project reports as a self-contained HTML file with three tabs (Overview, Review, Code) and anchor-based navigation.

```bash
ateam export                              # writes to .ateam/ateam.html
ateam export --output report.html         # custom output path
ateam export --project "My Project"       # override display name
ateam export --ateam-project /path/to/.ateam  # export a specific project
```

| Flag | Description |
|------|-------------|
| `--output PATH` | Output file path (default: `.ateam/ateam.html`) |
| `--project NAME` | Display name override (instead of ateam.hcl name) |
| `--ateam-project PATH` | Path to a `.ateam/` directory to export |

## Troubleshooting

### Debugging Prompts

```bash
ateam report --roles project.security --dry-run      # print prompt without running
ateam review --dry-run                       # print prompt and list reports
ateam prompt --role project.security --action report  # resolve and print a role prompt
```

### Stream Logs

```bash
ateam cat 42                    # pretty-print a completed run
ateam tail                      # live-stream all running processes
ateam tail --coding             # live-stream current coding session
```

### Where Output Goes

Each run writes to `.ateam/runtime/<exec_id>/` (the agent's scratch directory). On success, the primary output is promoted to its canonical destination. Single-file actions (`report`/`review`/`verify`/`auto-setup`) promote only the primary file — any sidecars the agent wrote stay in `runtime/<exec_id>/` (visible via `ateam inspect <id>`). `code` promotes every file (besides `*_prompt.md`) because its session naturally produces a tree. On failure, nothing is cloned — files stay in `runtime/<exec_id>/` and are listed in `.ateam/logs/<exec_id>/cmd.md` under `# Files Copy`.

| Action       | Canonical destination                                |
|--------------|------------------------------------------------------|
| `report`     | `.ateam/shared/report/<role>.md`                     |
| `review`     | `.ateam/shared/review.md`                            |
| `verify`     | `.ateam/shared/verify.md`                            |
| `code`       | `.ateam/shared/code/<exec_id>/` (whole session dir)  |
| `auto-setup` | `.ateam/shared/auto_setup.md` (written by the agent directly) |
| `exec`       | _none_ — output stays in `.ateam/runtime/<exec_id>/` |
| `parallel`   | _none_                                               |

For actions with no canonical destination, view the output with `ateam cat <exec_id>`. See [DEV.md](DEV.md) "Project on-disk layout" for the full per-run layout.

### Run Artifacts

| Path                                  | Content                                                      |
|---------------------------------------|--------------------------------------------------------------|
| `.ateam/logs/<exec_id>/cmd.md`        | Run details, command, env, settings, `# Files Copy` log      |
| `.ateam/logs/<exec_id>/stderr.out`    | Captured stderr                                              |
| `.ateam/logs/<exec_id>/agent.jsonl`  | Raw agent stream events                                      |
| `.ateam/logs/<exec_id>/prompt.md`     | Rendered prompt (used by `ateam resume`)                     |
| `.ateam/logs/<exec_id>/settings.json` | Rendered sandbox settings                                    |
| `.ateam/runtime/<exec_id>/`           | Agent-written output (preserved on both success and failure) |

On failure, error context lives in `cmd.md` / `stderr.out` / `agent.jsonl`; there are no per-action `*_error.md` files.

### History

The canonical copy of each artifact lives in the flattened `.ateam/shared/` tree (e.g. `.ateam/shared/report/<role>.md`, `.ateam/shared/review.md`) and is overwritten on each successful run. Prior versions are not archived under the canonical path; instead, every run keeps its own per-run directories keyed by `<exec_id>`:

```bash
.ateam/runtime/<exec_id>/   # the agent-written output for that run (preserved on success and failure)
.ateam/logs/<exec_id>/      # rendered prompt, stream, stderr, and settings for that run
```

Use `ateam ps` to list past runs and `ateam inspect <exec_id>` to browse a specific run's prompt and output.
