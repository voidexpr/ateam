# ATeam

**Run coding agents unattended. Keep your codebase healthy in the background.**

ATeam is a CLI to run existing coding agents unattended (currently Claude Code and Codex).

It uses this ability to provide a four-stage software engineering quality pipeline (**report → review → code → verify**) and a library of role prompts covering bugs, tests, security, dependencies, docs, architecture, and more.

It can be used to automate repeated work that benefits from reusable prompts to focus your attention on features, architecture, or any other task better suited in interactive agent sessions.

* Unlike skills it can run in the background and chain multiple sessions sequentially or in parallel
* It has similarities with Claude Code Workflows but can mix Claude and Codex, composition is done via shell scripts instead of code, inputs/output and observability (cost, runtime) are persisted and available both for real-time tracking and later review.

## Why ATeam

### The missing quality pipeline

Coding agents prioritize feature completion over long-term software quality, which is a good short-term tradeoff that degrades over time. Tests fall behind, security issues accumulate, code becomes spaghetti, docs go stale, dependencies rot, ...

At the same time, coding agents are good at auditing and fixing quality issues. They can be prompted to avoid feature changes and be pragmatic: adapt to the project size, skip any change that would alter how a feature works, small wins are ok, avoid busy work, look for automation opportunities so cost goes down over time, ...

ATeam makes quality-oriented work a one-liner you can run on demand, daily, or on a weekly schedule to keep your codebase healthy. It's useful whether the code is written by agents, humans, or both: humans also forget to add tests, postpone refactors, and neglect security. A consistent automated baseline is a clear win either way.

### Attention is the new bottleneck

Developing new features or evolving a project's architecture requires a lot of thinking and concentration. Interactive agents are a great enabler, helping brainstorm, design, and code extremely quickly. But then the bottleneck becomes your attention.

A growing share of code is written by coding agents. Without automation, humans become full-time reviewers, juggling an ever-growing set of slash commands like `/write-tests /update-docs /update-architecture /simplify /code-review high --fix recent changes` to keep up. Automating this kind of work as a CLI gives some attention back.

Quality-oriented work is the sweet spot for unattended agents because it can be prompted once, unlike features that benefit from an interactive session. `ateam resume` turns any past unattended session into an interactive one, so you can talk to the agent that did that refactor last Tuesday night and ask what it did and why.

### The CLI for unattended agents

Ateam handles the boring bits:
* tracks prompts, logs and cost
    * cost is essential to improve prompts over time or avoid running a $20 one-liner without realizing it
* single spot to track all running unattended agents
* configurable isolation (sandbox, containers, none of already executed within a container) on the CLI or in a reusable config file

## Key Features

**Agents and isolation**
- Drives Claude Code (`claude -p` with `stream-json`) and Codex (`exec`); experimental `codex-tmux` lets TUI-only commands like `/review` run unattended
- A Linux VM per project for Docker (experimental): a profile gives a sandboxed command the Docker daemon of a Lima VM of its own, which sees only the folders the profile mounts and reaches only the hosts it lists. `make test-docker` can then be an agent's without the machine's Docker socket. See [`ateam vm`](COMMANDS.md#ateam-vm).
- Multiple isolation modes: built-in agent sandbox (default), one-shot Docker, exec into a long-lived container (Docker / devcontainer / compose), run ateam itself inside Docker (removes all permission checks), or an OS sandbox set from outside the agent: [nono](https://nono.sh), or [fence](https://github.com/fencesandbox/fence), which is built into ateam (experimental). These modes let you balance permissions vs. safety.
- Sandboxed attended sessions and commands: `ateam chat`, `ateam run` and `ateam shell` start an agent, a command or a shell under composable profiles (files, network), saved per project with `ateam profile save` — see [ISOLATION.md](ISOLATION.md#-nono-sandbox). A profile can list commands to run outside the sandbox ([OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md))
- Config files to manage agent and container invocation, for example, profiles select combinations of agent + container + custom arguments (`--profile docker`, `--profile codex-high`)
- Dynamic prompt assembly: ad-hoc pre/post instructions on top of named prompts, with macro support inside prompts
- Can use the default subscription, OAuth, or API keys, with secrets stored in the OS keychain, prioritizing the cheapest mode if multiple keys are available
- Single configuration file `ateam.hcl` for project settings, roles, agent CLI args and isolation (container, sandbox), layered from `~/.ateam` down to the project

**Quality pipeline**
- Four stages: `report` (parallel role audits) → `review` (supervisor prioritizes) → `code` (delegated fixes, small commits) → `verify` (commit inspection + tests). Run as `ateam run-all` or stage-by-stage.
- 23 built-in roles, 11 enabled by default: code bugs, recent-change review, structural quality, system architecture, internal/external docs, project automation, dependencies, security, test gaps, recent-test coverage (see [ROLES.md](ROLES.md))
- Stateful markdown artifacts: each cycle reads the previous reports and review; quality compounds, and no context is lost
- Layered prompt fallback (project `.ateam/` → ancestor layers → `~/.ateam/` → embedded defaults) with composable pre/post extensions; new roles are a single markdown file

**Observability and troubleshooting**
- `ateam ps`: show status of current run and all stats of past runs (turns, tokens, cost, timestamps, ...)
- `ateam tail`: live agent output
- `ateam top`: live status table of running agents (turns, tokens, context size, current tool)
- `ateam inspect EXEC_ID`: full execution details, prompts, and logs; `--auto-debug` runs an agent that reads the failure and proposes a fix
- `ateam resume EXEC_ID`: create an interactive session from an unattended one and ask questions to any past agent
- `ateam cost`: token usage and dollars per run, role, and agent
- `ateam serve`: web UI for browsing all reports, reviews, runs, and costs
- `ateam prompt` shows the exact assembled prompt

## Use agents to help with ateam itself

A lot of work can now be offloaded, and ateam uses its own machinery to help maintain itself:

- **`ateam auto-setup`**: an agent reads your project and decides which roles to enable, so you don't have to read the docs
- **`ateam profile gen`**: an agent reads your project, read-only in a sandbox, and writes its sandbox profile (toolchains, caches, hosts, commands that run outside), with its reasons as comments
- **`ateam report --auto-roles`**: dynamically picks which roles to run based on recent commits
- **`ateam inspect --auto-debug`**: when an agent fails, another agent investigates the failure, proposes local fixes, and drafts a bug to file against ateam
- **`scripts/ateam-run-all-managed.sh`**: runs a full quality pipeline and, on error, has an agent try to get it back on track

## Install

```bash
git clone https://github.com/voidexpr/ateam.git
cd ateam && ./install.sh
```

`install.sh` builds `./ateam` in the clone and symlinks it into `$INSTALL_DIR` (default `~/.local/bin`).

Authenticate Claude Code or Codex if you haven't already (`claude` / `codex`). For unattended use in cron or containers, store a token with `ateam secret CLAUDE_CODE_OAUTH_TOKEN --set` (see [ISOLATION.md](ISOLATION.md#secrets) and [`ateam secret`](COMMANDS.md#ateam-secret)).

Requires Go 1.27+ (installed automatically by `install.sh`) and one coding agent CLI. On Linux the default sandbox needs bubblewrap (`bwrap`). Docker is optional.

Optional programs, installed by `scripts/install-deps.sh` (macOS, Homebrew): the `usage` list (Lima, the `docker` command and its buildx plugin, for a profile with a VM such as `capability/docker-project`), and with `scripts/install-deps.sh dev` the `dev` list too (nono, the second sandbox backend, which only ateam's own tests need).

### Upgrading

```bash
cd /path/to/ateam-clone && git pull --rebase && make build
```

The symlink created by `install.sh` points at the rebuilt binary. Run `make build-all` instead if you use the Docker modes that copy ateam into containers (`docker`, `docker-exec`). Re-running `./install.sh` also works (set `INSTALL_DIR` again if you used a non-default one).

Coming from a version that used `.ateamorg/` or `.ateam/config.toml`: run `scripts/migrate-ateamorg.sh` before any other ateam command (see [Migrating from `.ateamorg`](CONFIG.md#migrating-from-ateamorg)).

## Quick Start

### 1. Configure ateam for a git workspace
```bash
cd /path/to/your/project
ateam init                # create .ateam/
```

### 2. Select which roles to enable for your project

* A: Edit `.ateam/ateam.hcl` to select which [roles](ROLES.md) to enable in your project
* B: Or let an agent decide: `ateam auto-setup` (detect stack, enable a reasonable role set)

### 2b. Give unattended agents their own config dir, then log in
The first `ateam init` asks where unattended agents keep their config; the default is a separate directory under `~/.ateam`. If a config dir is set, `ateam login` is required before running agents:
```bash
ateam setup     # set or change the config dir (keeps your interactive hooks, plugins and sessions out of unattended runs)
ateam login     # log the unattended agent into that directory
```
For scripted use, `ateam init --agent-config none` skips the question and keeps unattended runs on the interactive install (no extra login).

### 3. Run the quality pipeline; ATeam commits changes locally
```bash
ateam run-all                 # report → review → code → verify

# or run one by one:
ateam report         # parallel audit along multiple 'role' dimensions
ateam review         # prioritize the most important findings only
ateam code           # implement the fixes, git commit to the local branch
ateam verify         # verify the commits for bugs, re-run tests
```

### 4. Browse all artifacts in a web browser
```bash
ateam serve               # browse artifacts in your browser
```

That's the whole flow. You can also run `ateam exec` and `ateam parallel` from there for your own scripts.

Once you are familiar with ateam, read [ISOLATION.md](ISOLATION.md) to choose the best balance for your project.

## How it works

`ateam init` creates a `.ateam/` directory in your repo. It holds a small SQLite database tracking agent executions and cost, plus all logs and the markdown artifacts produced by roles. You can run `ateam init` anywhere — the CLI walks up parent directories to find it, like `git`.

Your own `~/.ateam/` (or `$ATEAM_HOME`) holds the prompts and configuration you want in every project, plus your state (scratch runs, the project registry, agent config dirs). Any `.ateam/` in a parent directory of the project is a further config layer (`~/.ateam` itself is only ever the user layer).

Prompts and configuration resolve in order: **project → ancestor layers → `~/.ateam` → embedded defaults.** You can fully override a prompt at any level, or — more commonly — extend it with a post-prompt fragment. Example: drop `*.post.extra.md` into `.ateam/prompts/report/project.security/` with *"do not flag GitHub Actions secrets, we use a separate vault"* and that instruction is appended every time the role runs.

For per-run steering, every prompt-taking command also accepts `--pre-prompt TEXT` (wrapped at the front) and `--post-prompt TEXT` (wrapped at the end), each taking text or `@file`.

Full details: [CONFIG.md](CONFIG.md).

`ateam serve`:
![ateam serve — browse reports, reviews, and cost in your browser](docs/ateam_serve_overview.jpg)

`ateam ps`:
![ateam ps — recent runs with duration, cost, and tokens](docs/ateam_ps.jpg)

## Two ways to use it

### As a quality pipeline

`ateam run-all` runs the four-stage loop across the [roles](ROLES.md) enabled in `.ateam/ateam.hcl` (also runnable stage-by-stage).

```
ateam report  →  ateam review  →  ateam code  →  ateam verify
   │                  │                │                │
   ▼                  ▼                ▼                ▼
 Role agents       Supervisor       Supervisor       Supervisor
 audit code        prioritizes      delegates        inspects commits
 (parallel)        findings         coding tasks     and runs tests
```

**Report**: role-specific agents analyze your code and produce markdown reports. Each role focuses on one dimension (security, testing, etc.). Runs in parallel.

**Review**: the supervisor reads all reports, applies judgment, and produces a prioritized list of coding tasks. You can edit `.ateam/shared/review.md` before `ateam code`, or steer with `--post-prompt`.

**Code**: the supervisor executes the top-priority tasks by delegating to coding agents and records what was completed.

**Verify**: the supervisor inspects the commits for logical bugs, broken or missing tests, and risky changes, then runs the project's test suite and records findings.

Each run archives its artifacts. The next cycle's reports incorporate previous findings, so quality improves incrementally with memory of what's been done.

Roles are simple markdown prompt files; add your own by dropping a file in `.ateam/prompts/report/`. See [CONFIG.md](CONFIG.md).

#### Git

During the `code` and `verify` phases, ateam commits its changes to whatever branch you ran it on. There's no built-in branch management or worktree handling — pick whatever git workflow fits your project:

- **Simplest**: run ateam in your working directory, review its commits, push
- **Worktree**: run ateam in a separate `git worktree`, review, merge/cherry-pick
- **Branch**: same as worktree but on a dedicated branch

### As a primitive

`ateam exec` and `ateam parallel` run unattended coding agents with your own prompts. Drop them into shell scripts to build any workflow.

```bash
ateam exec "audit recent changes for bugs" --agent codex

# run multiple agents at the same time, use @ to distinguish files vs. text prompts
ateam parallel "@prompts/security.md" "@prompts/tests.md"

# run any number of prompts by at most 4 at a time
ateam parallel "@prompts/mystuff/*.md" --max-parallel 4

# easy-to-read multi-line prompts fit well in scripts
ateam exec --agent claude <<EOF
review findings in $REPORT and apply the fixes
If you disagree then clearly document why
EOF

# @foo.prompt.md auto-composes with sibling fragments — drop
# audit.pre.context.md / audit.post.format.md next to audit.prompt.md
# and they wrap the body the same way the built-in roles do
ateam exec @prompts/audit.prompt.md --agent claude

# look at cost of previous runs or what failed, see current running processes
ateam ps

# observe the agent stream logs of all running processes
ateam tail

# see the log files for agent run 12, have another agent analyze why it failed
ateam inspect 12 --auto-debug

# Start an interactive session in claude or codex (based on how it was run)
# with the exact context at the end of agent run 12
ateam resume 12 --launch
```

```bash
# an attended agent, a command or a shell under a sandbox profile (macOS, needs nono;
# sandbox/ateam-fence/open instead of sandbox/nono/open uses the built-in sandbox, experimental)
ateam chat --profile sandbox/nono/open,dev/go
ateam run --profile sandbox/nono/open,dev/go -- make test
ateam shell --profile sandbox/nono/open,dev/go

# an app for iPhone or iPad: xcodebuild, simctl and devicectl run outside the sandbox
ateam chat --profile sandbox/ateam-fence/project,dev/ios

# what can this environment (a terminal, a sandbox, a container) read, write and reach?
ateam probe
ateam probe --start-sandbox --profile sandbox/nono/open,dev/go

# save how this project runs, then reuse it
ateam profile save myproject --profile sandbox/nono/open,dev/go --write ~/some/other/dir
ateam chat --profile myproject

# or have an agent write it (it reads the project read-only, in a sandbox)
ateam profile gen --out ../myproject.hcl
ateam chat --profile ../myproject.hcl
```

more at [COMMANDS.md](COMMANDS.md), [CONFIG.md](CONFIG.md) and [ISOLATION.md](ISOLATION.md)

## Examples

### Daily pass on recent changes
```bash
ateam run-all --roles code.recent,test.recent
```
Quick, focused, cheap. Good before a PR or as a recurring run.

### Adversarial review — Codex critiques, Claude implements
```bash
ateam exec "critical review of recent changes into review.md" --profile codex-high
ateam exec "review.md → apply fixes and push back on what you disagree with, commit each separately" --profile high
```
Two agents, two viewpoints. The CLI primitive lets you compose any pattern in shell.

More complete versions of this can be found in:
* `scripts/codex-reviews-claude-codes.sh`: the example above, but using codex-tmux to call `/review`, which is only available in TUI mode
* `scripts/critical-code-review.sh`: multiple rounds selecting any agent
* `scripts/double-review.sh`: run both codex-tmux `/review` and claude `/code-review` in parallel, then merge reports and code the fixes as a third agent run.

### Background quality on a fast-moving project
```bash
ateam run-all                # end-of-day, in cron, or before commits
```
Roles from `.ateam/ateam.hcl` run unattended. You wake up to small commits to review or merge.

More recipes (lunch-pass / weekly audit / step-by-step / mixed-agent scripts): [GUIDE.md](GUIDE.md).

## Isolation

ATeam runs unattended agents that must operate safely without constant permission approval requests. The field is evolving; ATeam supports multiple approaches and will adapt as best practices emerge.

**Why isolation matters:**
- **Filesystem**: prevent accidental or malicious writes outside the project, protect access to sensitive files, avoid time-wasting configuration breakages
- **Network**: prevent data exfiltration (especially combined with filesystem access), prevent remote control

**The tradeoff**: stricter restrictions increase safety but can break tools that rely on directories outside the project, Unix sockets (Docker), pipes (tsx), nested sandboxes (Playwright on macOS), or shared `/tmp` directories. Heavier isolation environments (Docker especially) require more configuration, plus extra steps to authenticate coding agents inside containers.

Isolation is configuration-driven, so any of the above can be tuned per project.

### Execution modes

```
┌─ Host ──────────────────────────────┐   ┌─ Host ──────────────────────────────┐
│ ┌─ ateam ─────────────────────────┐ │   │ ┌─ ateam ─────────────────────────┐ │
│ │ ┌─ agent ─────────────────────┐ │ │   │ │ ┌─ container ─────────────────┐ │ │
│ │ │ ┌─ sandbox ───────────────┐ │ │ │   │ │ │ ┌─ agent ─────────────────┐ │ │ │
│ │ │ │    tools / commands     │ │ │ │   │ │ │ │    tools / commands     │ │ │ │
│ │ │ └─────────────────────────┘ │ │ │   │ │ │ └─────────────────────────┘ │ │ │
│ │ └─────────────────────────────┘ │ │   │ │ └─────────────────────────────┘ │ │
│ └─────────────────────────────────┘ │   │ └─────────────────────────────────┘ │
└─────────────────────────────────────┘   └─────────────────────────────────────┘
① Built-in sandbox — default profile      ② Docker one-shot — --profile docker

┌─ Host ──────────────────────────────┐   ┌─ Host ──────────────────────────────┐
│ ┌─ ateam ─────────────────────────┐ │   │ ┌─ container ─────────────────────┐ │
│ │ ┌─ running container ─────────┐ │ │   │ │ ┌─ ateam ─────────────────────┐ │ │
│ │ │ ┌─ agent ─────────────────┐ │ │ │   │ │ │ ┌─ agent ─────────────────┐ │ │ │
│ │ │ │    tools / commands     │ │ │ │   │ │ │ │    tools / commands     │ │ │ │
│ │ │ └─────────────────────────┘ │ │ │   │ │ │ └─────────────────────────┘ │ │ │
│ │ └─────────────────────────────┘ │ │   │ │ └─────────────────────────────┘ │ │
│ └─────────────────────────────────┘ │   │ └─────────────────────────────────┘ │
└─────────────────────────────────────┘   └─────────────────────────────────────┘
③ Docker exec — --profile docker-exec     ④ ATeam inside Docker or a sandbox — container-native
```

| Approach | How it works | Best for |
|----------|-------------|----------|
| **Built-in sandbox** (default) | OS-level syscall restrictions (Seatbelt/bubblewrap) per command | Most projects — fast, no setup |
| **Built-in sandbox** and **separate agent configuration** | Same as above, but does not share the same configuration as interactive agents (different hooks, ...) | Useful when the default agent configuration is highly customized with notifications |
| **Docker one-shot** | Fresh Linux container built and run per command | Strong isolation; need build/test tooling |
| **Docker exec** | Exec into an existing user-managed container (docker-compose, devcontainer, …) | You already run a long-lived dev container |
| **ATeam inside a container** | Run ateam itself from inside a container (Docker or an OS-native sandbox like [fence](https://github.com/fencesandbox/fence)); agents inherit the container's isolation and run without per-command restrictions | Docker-native projects, or sandboxing ateam itself if you don't trust it |
| **nono sandbox** | The whole agent process, or any command or shell, under an OS sandbox set from outside it ([nono](https://nono.sh)); file and network rules come from composable profiles | A boundary the agent cannot edit; the same rules for attended and unattended work. macOS for now |
| **None** | No isolation (agent runs directly on host) | Debugging only |

By default ATeam uses the agent's built-in sandbox. Use `--profile docker` for one-shot container isolation, `--profile docker-exec` to exec into an existing container, `--profile sandbox/nono/open` for the nono sandbox, or `--profile sandbox/ateam-fence/open` for the built-in ateam-fence sandbox (experimental). See `ateam cat --defaults` (the built-in `ateam.hcl`) for all profiles.

## Commands

| | |
|---|---|
| **Per project setup** | `init`, `auto-setup`, `setup`, `login` |
| **Pipeline** | `run-all` or: `report`, `review`, `code`, `verify` |
| **Ad-hoc** | `exec`, `parallel` |
| **Process / cost** | `ps`, `tail`, `top`, `resume`, `inspect`, `cat`, `cost` |
| **Web Interface for Artifacts** | `serve`, `export` |
| **Config / debug** | `env`, `prompt`, `roles`, `secret` |

Full reference: [COMMANDS.md](COMMANDS.md).

## Note about maturity and cost

ATeam was started in February 2026 and has been used mostly on projects where the code is owned by coding agents (including ateam itself). The approach is validated: it improves codebases and saves attention. Projects shape up while spending a fraction of the effort it would take by direct prompting.

But ateam runs are not free, especially once the mid-June 2026 Claude subscription price increase for unattended use kicks in. It still seems well worth it; perhaps run less often than every day, or with more targeted roles. Built-in prompts have already gone through a round of token-usage tuning, with more to come. A realization that comes from working with coding agents: the cost of building features may be less than half the true cost of building quality software.

## Docs

- [GUIDE.md](GUIDE.md) — recipes, role tuning, when (not) to use ateam
- [APPROACH.md](APPROACH.md) — rationale, positioning, how ateam compares to other frameworks
- [CONFIG.md](CONFIG.md) — directory layout, prompt overrides, runtime profiles
- [ISOLATION.md](ISOLATION.md) — sandbox and container modes
- [ROLES.md](ROLES.md) — built-in role catalog
- [FAQ.md](FAQ.md)
- [DEV.md](DEV.md) — development setup, testing, internals
