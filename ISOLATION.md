# Isolation

ATeam runs unattended coding agents — they must operate safely without per-tool permission prompts. This guide covers the execution modes, from the simplest to the most isolated, plus secret management and credential handling. The nono sandbox also covers attended sessions and plain commands (`ateam chat`, `run`, `shell`).

See [README.md](README.md) for the project overview and the *why* of isolation, [COMMANDS.md](COMMANDS.md) for command reference, and [CONFIG.md](CONFIG.md) for `ateam.hcl` details.

## Execution modes at a glance

See the [Execution modes diagram in README.md](README.md#execution-modes) for a visual map of the four modes.

| Mode | When to use | Setup cost |
|------|-------------|------------|
| ① Built-in sandbox | Most projects. Default. | None |
| ② Docker one-shot | Strong isolation; clean env every time; need build/test tooling | `.ateam/Dockerfile` + `ateam secret` |
| ③ Docker exec | You already have a long-lived dev container (docker-compose, devcontainer, …) | One config block |
| ④ ATeam inside Docker | The whole project is Docker-native; you already shell into a container to work | Mount the linux binary |
| ⑤ nono sandbox | A boundary set from outside the agent, the same for agents, commands and shells; rules saved per project. macOS for now | Install [nono](https://nono.sh); `--profile sandbox/nono/open`. Or nothing to install: `--profile sandbox/ateam-fence/open` ([ateam-fence](#ateam-fence-the-built-in-backend), experimental) |

A "no isolation" option also exists (run the agent directly against the host with no sandbox) — covered briefly below; rarely the right choice.

The rest of this guide walks through each mode in order, then covers cross-cutting concerns: secrets, authentication, shared Linux agent config (used by modes ③ and ④), precheck scripts, and troubleshooting.

## No isolation

If you run `ateam` with a profile whose container is `none` and use a custom agent that disables the sandbox (or use `--dangerously-skip-permissions` directly with `claude`), the agent operates on the host with full filesystem and network access. Useful only when ateam itself is already inside an isolated environment (e.g. CI runner, throwaway VM) — otherwise prefer the sandbox.

## ① Built-in sandbox (default)

No config needed. ATeam's default profile runs each agent through its built-in OS-level sandbox (Seatbelt on macOS, bubblewrap on Linux). Filesystem access is restricted to fewer directories than the agent's default, and network access is limited to package registries and API endpoints.

### Customizing the sandbox

Edit `.ateam/ateam.hcl`:

```toml
[sandbox-extra]
allow_write = ["/tmp/my-tool-output"]
allow_read = ["/opt/my-sdk"]
allow_domains = ["my-internal-registry.dev"]
unsandboxed_commands = ["playwright"]    # commands that can't run inside a sandbox
```

Use `ateam env --claude-sandbox` to see the merged sandbox settings. See [CONFIG.md `sandbox_extra`](CONFIG.md#sandbox_extra) for the full field reference.

### Known limitations

These will change as agents evolve:

- Claude Code does not yet support Unix domain sockets or named pipes — Docker, playwright-cli and tsx must run unsandboxed.
- Sandboxes cannot be nested (e.g., Playwright CLI inside a sandbox).
- All files are readable by default; sensitive paths must be explicitly excluded.

## ⑤ nono sandbox

[nono](https://nono.sh) is an OS-level sandbox set from outside the process: Seatbelt on macOS, no container, no image. ateam renders a profile into a nono profile and starts `nono run` around the command. The same rules apply to an attended agent, an unattended agent, a plain command and a shell.

Compared to the built-in sandbox (①): the boundary wraps the whole agent process, not only the commands it runs, and it does not depend on the agent's own settings, which an agent can edit.

```bash
ateam chat  --profile sandbox/nono/open,dev/go                # an attended agent
ateam run   --profile sandbox/nono/open,dev/go -- make test   # a command
ateam shell --profile sandbox/nono/open,dev/go                # your shell
ateam exec "review the diff" --profile sandbox/nono/open      # an unattended agent
```

Requires `nono` in `PATH` (tested with 0.82). macOS only for now. A second backend, ateam-fence, is built into ateam and needs nothing installed: see [ateam-fence, the built-in backend](#ateam-fence-the-built-in-backend).

### What a launch may touch

| | Rule |
|---|---|
| Writing | The includes of the profile's `write_filter`, except what that filter excludes. Under `sandbox/nono/open` that is the working folder (the project root inside a project, else the current folder: `write_filter = "."`). Nothing else. Running in the home or `/` is refused, and so is a `write_filter` that includes one of them. |
| Reading | The includes of the profile's `read_filter`, except its excludes. Under `sandbox/nono/open` that is the home (`read_filter = "~"`), except `sandbox/secrets` and `sandbox/private-files`: keys, credentials, app data and personal folders. Reading is closed by default because the read filter excludes `/` (`sandbox/nono` and `sandbox/ateam-fence` hold that rule); without it, reading is as the backend leaves it. |
| Network | The profile's `domains`: hosts, `localhost`, `localhost:PORT`; `deny_domains` refuses a host inside them. Without any, the network is closed, localhost included. localhost is opened by its own entries: on macOS it is this machine's, under ateam-fence one port at a time or whole (nono opens all of it with any host); on Linux the sandbox has one of its own. See [CONFIG.md → Network rules](CONFIG.md#network-rules). |
| ateam's own files | Closed: the user's ateam directory, and in the project's `.ateam/` everything but `runtime/`, `shared/`, `prompts/`, `cache/` and `.gitignore`. |
| Git | `.git/config` and `.git/hooks` of the working folder are read-only where the folder is writable. A hook planted there would run outside the sandbox later. |
| System services (macOS) | The groups of the profile's `mac_services`: `clipboard`, `disks`, `authorization`, `audio`, `speech`, `extensions`, `preferences`, `chrome`. The others are closed. `ateam chat` opens the clipboard on its own. See [System services](#system-services-macos). |
| System values (macOS) | Under ateam-fence a command reads a fixed list of `sysctl` values, plus the profile's `mac_sysctls`. Under nono it reads them all. See [System values](#system-values-macos). |
| Unix sockets | On macOS, only the profile's `sockets` (and `--socket`) can be connected to: a read rule shows a socket and no more. See [Unix sockets](#unix-sockets). |

Details:

- **The profile's excludes decide alone what is unreadable.** nono has required deny groups of its own (credentials, keychains, browser data, shell configs and history) that no profile can remove. ateam lifts every path of theirs that the profile does not exclude: `~/.bashrc` and `~/.npmrc` stay readable, `~/.aws` stays closed because `sandbox/secrets` excludes it.
- **Read-only inside a writable folder.** A read that reopens an excluded path there stays read-only (`--read .ateam/ateam.hcl`); a write opens it fully. An exclude of the `write_filter` there is read-only too (`exclude ./vendor`): reading is left as it is. The folders above a read-only path cannot be renamed or removed. nono has no such rule: ateam adds raw Seatbelt rules to the profile. Under nono, a write include inside a path the write filter excludes is refused: that combination was not checked.
- **A literal path always holds. A wildcard covers what exists at launch.** `exclude ./**/.env` is expanded by ateam when the launch starts, into the `.env` files that exist then; one created during the session (a repository cloned by the agent) is not covered. Matching is case-sensitive: `.ENV` is another name. A wildcard include never grants through a link, and a folder the walk cannot read refuses the launch. The summary lists each wildcard with what it matched. See [CONFIG.md → Wildcards](CONFIG.md#wildcards).
- **Between two rules, the closest decides.** With `exclude ~/.ssh` and `include ~/.ssh/config`, the file is readable. An include and an exclude on exactly one path are an error; an `override` line, or `--read`, `--write` and `--exclude` on the command line, replace the opposite rule on that path. See [CONFIG.md → Filters](CONFIG.md#filters).
- **A tool that walks the whole project meets ateam's closed folders.** `gofmt -l .` or a linter prints `open .ateam/logs: operation not permitted` and goes on. The logs hold the prompts and outputs of other runs and stay closed: have the tool skip `.ateam`.
- **Git keeps working** (status, add, commit). `git config --local`, `git remote add` and setting an upstream fail inside the sandbox: they write `.git/config`.
- **A folder above an excluded path cannot be renamed.** Under nono a path is closed by its name: ateam pins the folders above each excluded path inside a writable folder, as it does above a read-only path. Seen in a run before the pins: `mv sub sub2` made `sub2/secret.env` readable. With them every such rename is refused (run on macOS, 2026-12-04).
- **Links.** A path is compared by where it really is: `~/projects/x` and the folder that link leads to are one path. An excluded link is excluded at its target too. An include and an exclude that name one place through a link are an error: write both with the same path.
- **A rule that cannot be enforced is an error.** A profile with rules on a container that enforces none (`none`) is refused, attended or not. One exception, said at every launch: ateam-fence on Linux cannot keep a protected path that does not exist yet from being created (see Limits).

### Profiles

A launch composes profiles, in order, and adds its own flags. See [CONFIG.md → Composable profiles](CONFIG.md#composable-profiles) for the attributes and [filters](CONFIG.md#filters).

```bash
ateam profile list                                       # what exists
ateam run --profile sandbox/nono/open,dev/go --write ~/tmp/scratch --domain example.com -- make test
```

| Built-in profile | Gives |
|---|---|
| `sandbox/nono/native` | The nono container and no file rule of ateam's: the sandbox as it comes. nono then opens 38 system paths and `/tmp`, and nothing of the home, the working folder included: no read, no listing, no write, and `git status` fails (run on macOS, 2026-12-04). `agent/claude` on top of it is not enough for Claude to start: the profile has to add the working folder, `~/.claude` and the Claude binary. Its rules describe what nono does on its own and are not sent to it. See [CONFIG.md → `native`, the closed starting point and `open`](CONFIG.md#native-the-closed-starting-point-and-open) |
| `sandbox/nono` | The closed starting point, the same as `sandbox/ateam-fence`: `sandbox/nono/native` and the rule `exclude /`. Reading is closed by default, nothing is writable by a rule of ateam's, and nono opens what a program needs to run. To start a tuned profile from |
| `sandbox` | The short name of the default base profile: `sandbox/ateam-fence/project` and nothing more. `--profile sandbox,dev/go`. |
| `sandbox/nono/project` | The minimum a project needs, the same as `sandbox/ateam-fence/project`: `sandbox/nono`, the working folder readable and writable, git's configuration readable. Nothing else of the home. The files the global git configuration includes are readable with it, as exact paths listed at launch (never a repository's configuration, never a write). The agent's own files come from `agent/claude` or `agent/codex`, a toolchain's from `dev/*`. See [CONFIG.md → `project`](CONFIG.md#project) |
| `sandbox/nono/open` | `sandbox/nono`, `sandbox/secrets` and `sandbox/private-files`, the home readable (`read_filter = "~"`) and the working folder writable (`write_filter = "."`) |
| `sandbox/ateam-fence/readonly` | `sandbox/ateam-fence`, `sandbox/secrets` and `sandbox/private-files`, the working folder readable, nothing writable, no host. To look at a code base without changing it, one not trusted yet included: `ateam exec "audit this repository" --profile sandbox/ateam-fence/readonly`. An unattended run still writes its own folders and reaches its agent's API. `ateam profile gen` runs under it |
| `sandbox/secrets` | Keys, credentials, shell histories, app data that holds logins: unreadable. Also external volumes, the folders of terminal multiplexers, and on Linux the sockets that control the machine (`/run/user`, Docker, containerd, podman, D-Bus) |
| `sandbox/private-files` | Personal content: `~/Documents`, `~/Desktop`, `~/Downloads`, `~/Pictures`, `~/Movies`, `~/Music`, cloud folders, mail, messages and calendars, an editor's session (Sublime Text): unreadable. To set your own list, declare this profile in `~/.ateam/ateam.hcl` |
| `agent/claude`, `agent/codex` | The agent's own files and API hosts, and its login: `agent/claude` reopens the keychain, `agent/codex` reopens `~/.codex/auth.json`, both closed by `sandbox/secrets`. Added automatically for the agent a launch runs. Listed for a launch of another agent, their reopening contradicts `sandbox/secrets`: the launch is refused |
| `agent/ateam` | ateam's own files, open: to run ateam inside the sandbox (below) |
| `dev/go`, `dev/rust`, `dev/python`, `dev/node`, `dev/deno`, `dev/all` | Each toolchain's caches (writable) and registries (reachable) |
| `dev/github` | github.com hosts |
| `dev/macos`, `dev/ios` | macOS: Xcode. `xcodebuild` runs outside the sandbox, and with `dev/ios` `xcrun simctl`, `xcrun devicectl` and `open -a Simulator`. SwiftPM runs in a sandbox of its own (`tools/swiftpm`). Xcode's build products, the crash reports and the simulators' devices are readable. See [Xcode](#xcode-devmacos-and-devios) |
| `capability/clipboard` | macOS: the clipboard service. Added by `ateam chat` on its own, by nothing else |
| `desktop/system-info` | macOS: the disk and authorization services, for `diskutil`, `system_profiler`, `networksetup` |
| `tools/ps` | macOS: `ps` typed in the sandbox is run outside it by ateam, and lists every process. `/bin/ps` is setuid root there, which neither backend runs. The options that print the environment of processes (`-E`, `-e`, `e`) are refused. Used by `open` and `project`. See [OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md#ps-on-macos) |
| `capability/docker-project`, `capability/docker-no-mounts` | Docker in a VM of the project's own, not the machine's daemon: a block `vm "docker" {}`. What the VM sees of this machine is in the name: `docker-project` mounts the working folder, writable, at the same path (`docker run -v "$PWD":...` works; the VM then reads and writes `.git` and `.ateam` too); `docker-no-mounts` mounts no folder (enough for `docker build` and `docker run` of an image; a `-v "$PWD":...` gets an empty folder, and the launch says so). `capability/docker` alone is refused, with an error that names the two. The VM's network is held to Docker Hub, the mirrors of Alpine, Debian and Ubuntu, and the `domains` of the profile that uses it (`dev/go`, `dev/node`...), without the agent's own hosts: [CONFIG.md → Hosts from profiles](CONFIG.md#hosts-from-profiles). The command itself reaches `auth.docker.io`: `docker build` asks for the token of a pull from where it is typed. Another registry needs its token host in the profile's `domains`, which the VM gets too, and its other hosts in the `vm` block. A profile of your own adds folders and hosts: `vm "docker" { mounts = ["~/data"] }`. A container there mounts what the VM sees and reaches what the VM's list allows. For a place: `"make test-docker @ sandbox/ateam-fence/project,capability/docker-no-mounts"`. See [`ateam vm`](COMMANDS.md#ateam-vm) and [What a VM sees of this machine](#what-a-vm-sees-of-this-machine). |
| `capability/docker-host-danger` | Docker's command line, on the machine's own daemon: the daemon's socket connectable (Colima, Docker Desktop, `/var/run/docker.sock`), and a Docker config folder of the sandbox's own (`DOCKER_CONFIG`), so that `~/.docker/config.json` stays closed and buildx works. One host, `auth.docker.io`. It grants the daemon's access: use it for a place of its own, `"make test-docker @ sandbox/ateam-fence/project,capability/docker-host-danger"`. See [Unix sockets](#unix-sockets). |

The paths are written in the profiles themselves, as `read_filter` and `write_filter` blocks. `ateam profile show sandbox/nono/open` prints the combined filters of a profile, each rule with the profile it is written in, and `ateam cat --defaults` the built-in profiles.

Save how a project runs, then reuse it:

```bash
ateam profile save myproject --profile sandbox/nono/open,dev/go --write ~/SyncDatabox/dotfiles
ateam chat --profile myproject
ateam run  --profile myproject -- make test
```

`profile save` writes `profiles/myproject.hcl` in the user's ateam directory, which a sandboxed command cannot reach: a session cannot widen its own next launch. Hand-written files work the same (`--profile ./myproject.hcl`).

Or have an agent write it: `ateam profile gen` reads the project under `sandbox/ateam-fence/readonly` (the project read-only, web search only) and writes a profile on `sandbox/ateam-fence/project`, with its reasons as comments. Review it before use. See [COMMANDS.md → `ateam profile gen`](COMMANDS.md#ateam-profile-gen).

```bash
cd ~/projects/myproject && ateam profile gen --out ../myproject.hcl
ateam chat --profile ../myproject.hcl
```

### Seeing what a profile does

```bash
ateam profile show myproject            # what it gives, by sections, and what each kind of launch adds
ateam profile show myproject --full     # every rule, as written and as the sandbox gets it
ateam run --profile myproject --dry-run -- make test    # the same sections for one launch, and its command line
ateam profile export myproject --out ~/sandboxes/myproject
```

`ateam probe` checks instead of describing: what the environment can read, write, reach and do, as a table of `ok`, `RISK` and `UNMET` rows ([COMMANDS.md](COMMANDS.md#ateam-probe)).

```bash
ateam probe                                            # this environment, nothing started
ateam probe --profile myproject                        # compared with what the profile asks for
ateam probe --start-sandbox --profile myproject        # inside the sandbox the profile starts
```

- Run it inside any sandbox or container, ateam's or not: it needs no configuration.
- `RISK` is more open than it should be (an excluded path that is readable); `UNMET` is more closed than the profile asks (a writable folder that is refused, an allowed host that does not answer).
- One limit under ateam-fence on Linux: a write into an excluded folder inside a writable one succeeds in a throwaway copy, and from inside that looks like `write`.

`profile export` writes the nono profile (`profile.json`), a script with the command line (`run.sh`) and the list of rules with their origin (`RULES.md`). The files do not reference ateam. Use them to troubleshoot, to reach a nono feature ateam does not expose, or, if you do not trust ateam itself, to run it under rules you edited.

When something is refused inside the sandbox, nono names the path or host at the end of the run. Add it to a profile:

- A build tool's cache: `--write PATH`, or the matching `dev/` profile.
- A server the command starts, to reach from your browser: `--listen PORT` (needed under ateam-fence on Linux).
- A host: `--domain HOST`. A server on this machine: `--domain localhost:PORT`.
- Tests that start a server of their own on a port they pick, on macOS: `--domain localhost` (every port). Without it they fail with "operation not permitted" or "connection refused". On Linux they need nothing.
- Your shell's own startup writes: stop the write where you can, and do not open a folder that is on your `PATH`. pyenv refreshes `~/.pyenv/shims` at every shell start and prints `cannot rehash` when it is refused: the message is harmless, and `eval "$(pyenv init - --no-rehash)"` in the shell's startup file ends it. A sandboxed command that could write there could plant a `git` or a `python` that runs later in your own shell, outside any sandbox, as with `.git/hooks`.

### Attended launches: `chat`, `run`, `shell`

- `chat` starts the profile's agent with your own agent configuration, or the `config_dir` of the agent's `attended` block (see [Separate config directory](#separate-config-directory-for-the-coding-agent)). The `agent/<type>` profile is added: it opens that directory. `run` and `shell` start no agent and do not open it: list `agent/claude` for a shell you start Claude in. The attended block's `settings` reach Claude through `--settings`.
- `chat`, `shell` and `run` set `ATEAM_MODE=attended` for their command: an ateam started inside (`ateam exec` typed in a chat) runs its agents attended too, with the same config directory.
- Claude's own sandbox is turned off for the launch (it cannot nest inside another). Its permission prompts follow your own settings; add `-- --dangerously-skip-permissions` to skip them, since nono is the boundary.
- ateam waits for the command and compares `.git/config` and `.git/hooks` afterwards, as a second check behind the read-only rule. A change is listed, the versions from before the run are kept, and the launch exits with code 3.
- `docker` and `docker-exec` containers are not supported by these three commands yet.

### Unattended runs: `exec`, `report`, `review`, `code`, ...

Any profile whose container is `nono` or `ateam-fence` works with the unattended commands, through `--profile` or the project's profile settings.

```bash
ateam exec "review the diff" --profile sandbox/nono/open,dev/go --read ~/.ssh/config --domain example.com
```

- `exec`, `parallel`, `report`, `review` and `verify` take the profile composition and the rule flags of the attended commands: `--profile a,b`, `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`. They apply to every run the command starts, on top of each run's profile. `ateam code` and `ateam run-all` do not have the rule flags: their `--profile` names the profile of the sub-runs their supervisor starts.
- With or without a project: a run outside a project is sandboxed the same way.

- The agent runs as in any container: its `inside_container` block applies (no agent sandbox, permission prompts skipped). Claude is also started with `--settings '{"sandbox":{"enabled":false}}'`, so a `settings.json` of its config directory that enables its sandbox does not apply.
- The `agent/<type>` profile is added, which opens the agent's `config_dir`, plus what the run writes: `runtime/`, the agent's `rw_paths` / `ro_paths` and the project's `sandbox_extra`. Each of these paths acts as an override: it opens exactly the path a profile excludes. An unattended run says every rule an override replaced on stderr, the agent profile's too (`ateam: write ~/.gnupg (agent claude, rw_paths) replaces exclude ~/.gnupg (...)`).
- The agent's profile is used above the profiles selected: its `override` lines reach them. See [CONFIG.md → Filters](CONFIG.md#filters), the order of use.
- When one of those lies inside the user's ateam directory (the agent's config folder, the output of a run without a project), it is opened inside that directory, which stays closed as a whole: its configuration, secrets, state database, logs and the other agents' folders.
- The agent uses its host login (`ateam login`). Unlike Docker, no secret has to be configured up front.
- ateam compares `.git/config` and `.git/hooks` after the command, as for an attended launch: once for the whole command, around all its runs, since they share the working folder and may overlap. A change is listed, the versions from before are kept, and the command exits with code 3.
- `container_extra` does not apply, and every run of a command shares the working folder of the launch.

### Running ateam inside the sandbox

A sandbox cannot start another one. A command that runs `ateam` itself (a shell you work in, a supervisor that starts sub-runs with `ateam exec`) needs two things, both automatic with the `agent/ateam` profile:

- ateam's own files open (`ateam_files = "open"`): the inner ateam reads its configuration and writes its state.
- `ATEAM_IN_SANDBOX=1`, which ateam sets for every command it runs under a sandbox. An ateam that sees it starts no second sandbox and runs its agents in place.

```bash
ateam shell --profile sandbox/nono/open,agent/ateam,agent/claude,dev/go
$ ateam exec "ping" --model haiku        # runs inside the same sandbox
```

The inner runs share the outer sandbox: **the outer profile's rules apply to them, not their own profile's.** ateam prints a line saying so. Add `agent/claude` (or the agent the inner runs use) to the outer launch for its files and API hosts. For Codex, give the outer launch `--agent codex` too: `agent/codex` reopens Codex's login, which only the profile of the launch's own agent may do.

For supervised coding (`ateam code`), either run the supervisor without nono and give its sub-runs a nono profile (each sub-run gets its own sandbox), or run the supervisor under `sandbox/nono/open,agent/ateam` (all of it shares one sandbox).

### ateam-fence, the built-in backend

ateam-fence is a second sandbox backend: [fence](https://github.com/fencesandbox/fence), compiled into ateam as a library. `sandbox/ateam-fence/open` needs no other program. ateam builds with [its own fork](https://github.com/voidexpr/fence), which adds carve-outs to fence: a read or a write opened inside an excluded folder. It takes the same profiles and applies the same rules as `sandbox/nono/open`.

```bash
ateam run   --profile sandbox/ateam-fence/open,dev/rust -- cargo test
ateam chat  --profile sandbox/ateam-fence/open
ateam shell --profile sandbox/ateam-fence/open
ateam exec "review the diff" --profile sandbox/ateam-fence/open     # an unattended agent
```

Experimental. Checked on macOS by real launches of the file, git and host probes (`make test-sandbox-ateam-fence`), not yet by daily use, an interactive session or an agent run.

How it runs:

- ateam renders the profile into a fence configuration and starts itself again as `ateam fence-exec --settings FILE --workdir DIR -- COMMAND`, which applies the sandbox (Seatbelt, through the system's `sandbox-exec`) and runs the command. `--dry-run` prints that command line.
- Network rules are enforced by a filtering proxy inside that ateam process, one per run. The command gets `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY`; direct connections are refused by the sandbox. A program that ignores these variables reaches nothing.
- `TMPDIR` is `/tmp/fence` inside the sandbox. ateam also sets `CLAUDE_CODE_TMPDIR` to it: Claude Code keeps the files of its shell tool directly under `/tmp` otherwise, which ateam-fence does not let it write on macOS, and every shell command of the agent then fails.
- Before a launch, ateam asks ateam-fence about every rule of the profile on the file it wrote. A rule ateam-fence would not apply as written is an error that names it.

`sandbox/ateam-fence/native` is ateam-fence as it comes, with no file rule of ateam's: every file is readable (the home and `~/.ssh` included), nothing is writable but ateam-fence's own temporary folders. Run on macOS and on Linux (suite `native`, 2026-12-04). With `agent/claude` on top, Claude starts on macOS (run, 2026-12-04). ateam's own files stay closed. A launch under it prints a WARNING that every file is readable. On Linux the Docker socket and the session bus stay connectable too, unless the profile also uses `sandbox/secrets`: a second WARNING says so. Its rules describe that (`include /`, the system paths fence keeps readable once reading is closed, its fixed write refusals) and are not sent to fence.

`sandbox/ateam-fence` is the closed starting point (suite `closed`, run on macOS and Linux, 2026-12-04; under nono too): `native` with `override exclude /`, which replaces native's `include /`. ateam then tells fence to deny reading by default; fence keeps its system paths readable. Nothing is writable. It is the same starting point as `sandbox/nono`, and what a tuned profile starts from. `sandbox/ateam-fence/open` is built on it.

When the installed backend is not the version the `native` rules were taken from, a launch, `ateam profile show` and `ateam probe` print a warning with both versions (for nono, with the first differences of its lists). It is never an error. See [CONFIG.md](CONFIG.md#native-the-closed-starting-point-and-open).

Differences from nono (the full table per operating system, with the network rules: [SANDBOX_DIFFERENCES.md](SANDBOX_DIFFERENCES.md)):

| | nono | ateam-fence (the fork of fence built into ateam) | fence, upstream |
|---|---|---|---|
| Install | `nono` in `PATH` | Nothing | The `fence` command, for an exported profile |
| A read inside a folder that stays excluded (`--read ~/.ssh/config`) | Opened | Opened, read-only. On Linux a listing of the folder shows the opened entries only | Stays closed: a denied folder is denied as a whole |
| A write inside a folder that stays excluded | Opened | Opened | Stays closed |
| A write inside a path the write filter excludes | Refused by ateam: not checked | Opened: the deeper path wins | Not checked |
| `dev/go` (reads `~/Library/Application Support/go`, inside a folder `sandbox/secrets` excludes) | Works | Works | Go runs without your `go env -w` settings |
| The backend's own blocked reads | Lifted where the profile does not exclude | None: ateam-fence blocks no read on its own | Same as the fork |
| Writes the backend refuses on its own | None left | In the working folder, at any depth: `.gitmodules`, `.mcp.json`, `.ripgreprc`, `.vscode/`, `.idea/`, shell startup files. In the home: shell startup files and `.gitconfig`. No setting lifts this; a write include of one of them is an error | Same as the fork |
| Writable besides the profile | nono's defaults | `/tmp/fence`, the per-user temporary and cache folder (`/var/folders/XX/YYY`, whatever `TMPDIR` says), `~/.npm/_logs` | `/tmp/fence`, `~/.npm/_logs`, and the folder above `TMPDIR` only when it is `/var/folders/XX/YYY/T` |
| Readable besides the home | nono's defaults | The system folders, `/tmp`, `/opt`, the per-user temporary and cache folder (Xcode's tools keep `xcrun_db` and their temporary files there) | The system folders, `/tmp`, `/opt` |
| Read-only paths | Raw Seatbelt rules added by ateam | ateam-fence's own write-deny rule, which also refuses the rename of the folders above | Same as the fork |
| An excluded path that is a link (`~/.ssh` kept in a synced folder) | The link and its target are closed | macOS: both closed (since the fork; not yet seen in a run) | The target is closed; the link itself can be seen (its name and where it points) |
| `profile export` | `profile.json`, run by `nono` | `fence.json`, run by `ateam fence-exec` | The same `fence.json`, run by the `fence` command (`run.sh`): a read inside an excluded folder then stays closed |

`ateam profile export NAME --backend ateam-fence` (or `nono`) writes a profile for the other backend than its own.

**The network of a command under ateam-fence goes through ateam's own proxy**, the one a VM has (`ateam proxy logs`, [VM_DOCKER_PROXY_DESIGN.md](VM_DOCKER_PROXY_DESIGN.md)).

- A proxy is started with each sandboxed command and ends with it. fence holds the command to that proxy's port and runs no proxy of its own. The proxy decides by the profile's `domains` and `deny_domains` and logs every decision.
- The command is told the proxy in its environment: `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY`, the same port for all three. The URL holds the proxy's user and password, made for that one command. A tool that ignores these variables reaches nothing; a tool that reads the address and drops the password gets a 407.
- A host is its ports 443 and 80. `HOST:PORT` is that port alone: `github.com:22`. A `deny_domains` entry refuses every port of its host.
- HTTP, HTTPS, and SOCKS5 (`ALL_PROXY=socks5h://...`): the name is resolved by the proxy.
- An entry may be an address or a range of addresses, with or without a port (`10.0.0.5:5432`, `192.168.1.0/24`). A range that holds this machine's localhost is refused: `localhost` and `localhost:PORT` open that. These entries and `HOST:PORT` are for ateam-fence only: nono lists names alone, and a launch under it with one is refused.
- Any protocol goes through SOCKS once its port is listed. The tool must use `ALL_PROXY`; ssh does not by itself, and a recipe for it is future work.
- A name that resolves to a loopback, private or link-local address is refused by the proxy, listed or not: whoever answers for the name could point it at this machine or its network. Such an address is reached by an entry that is the address itself (`10.0.0.5:5432`, `192.168.1.0/24`).
- A command with no `domains` has no proxy of ateam's and no network: fence's own proxies run and refuse everything. `domains = ["*"]` is left to fence's own proxies too, with every host open and no log.
- The `localhost` entries are rules of the sandbox, not of the proxy: they hold for any protocol and need no variable. **On macOS a port rule limits what this sandbox reaches; it does not hide a service from others.** Every sandbox there shares this machine's localhost, and one that has `localhost` open reaches every port. A service meant for one sandbox needs a Unix socket of its own (`sockets`), or a password, as ateam's proxy has.

### Where a sandbox backend can start

Both backends use the operating system's own sandbox. Where that is not available, the launch fails; ateam does not fall back to running without it.

| Where | nono | ateam-fence |
|---|---|---|
| macOS, plain terminal | Works (Seatbelt). Needs `nono` installed | Works (Seatbelt). Nothing to install |
| macOS, inside another Seatbelt sandbox (an agent's own sandbox, another nono or ateam-fence) | Cannot start: Seatbelt does not nest | Cannot start: same reason (`sandbox_apply: Operation not permitted`) |
| Linux | Not enabled in ateam: nono (Landlock) cannot deny a path inside a grant, nor take the home as one grant | Experimental. Needs `bwrap` (package `bubblewrap`) and `socat` installed, and a network namespace `bwrap` can create. ateam checks all three before a launch and refuses with the reason |
| Linux, Ubuntu 24.04 or later | Not checked | fence's documentation: AppArmor restricts user namespaces by default; `bwrap` needs a profile that allows them |
| Inside a Docker container (Docker on macOS included: it is a Linux machine) | Not checked. Landlock depends on the host's kernel and on the container's seccomp profile | fence's documentation: `bwrap` needs `--cap-add=NET_ADMIN` or `--privileged` to isolate the network; user namespaces must be allowed |
| CI runners (GitHub Actions) | Not checked | fence's documentation: no network isolation without elevated permissions |

The Linux rows come from each tool's documentation, not from runs by ateam. Inside a container, the container is usually the boundary: use modes ②, ③ or ④.

### Commands outside the sandbox

A profile can list command lines that a sandboxed command may have run with no sandbox, typed as they are or through `ateam outside-command -- COMMAND`: for a test that starts sandboxes itself, which cannot run inside one. Only the listed command lines run, word for word, and each request is logged.

```bash
ateam chat --profile sandbox/ateam-fence/open,dev/go --outside-command "make test-sandbox @ unsandboxed"
$ make test-sandbox                         # inside the session: runs outside
$ make build                                # not listed: the real make, inside the sandbox
$ ateam outside-command -- make test-sandbox        # the same request, asked for by name
```

It is a hole by design: such a command usually runs files the session can edit. What it opens, the syntax, and when a request is refused: [OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md).

### Xcode: `dev/macos` and `dev/ios`

```bash
ateam chat --profile sandbox/ateam-fence/project,dev/ios      # an app for iPhone or iPad
ateam chat --profile sandbox/ateam-fence/project,dev/macos    # an app for macOS
```

| | `dev/macos` | `dev/ios` adds |
|---|---|---|
| Run outside the sandbox, with no sandbox | `xcodebuild`, any arguments | `xcrun simctl`, `xcrun devicectl`, any arguments; `open -a Simulator` (the simulators' window, which `simctl boot` does not open) |
| Run in a sandbox of their own | `swift build`, `swift test`, `swift run`, `swift package`, any arguments: `--disable-sandbox` is added, under `sandbox/ateam-fence/project,tools/swiftpm` | |
| Readable | `~/Library/Developer/Xcode/DerivedData` (products, logs, test results), `~/Library/Logs/DiagnosticReports` (crash reports, a simulator's included) | `~/Library/Developer/CoreSimulator/Devices` (an app's files, at the path `simctl get_app_container` prints) |

Why these run outside:

- `xcodebuild` starts sandboxes of its own: for script phases, Swift package manifests and package plugins. A sandbox cannot start inside another one.
- `xcodebuild`, `simctl` and `devicectl` reach system services a sandbox refuses: CoreSimulator, CoreDevice, the keychain to sign. In Claude Code's own Seatbelt sandbox (2026-12-09) `simctl` stops with "CoreSimulatorService connection became invalid" and `devicectl` with "Timed out waiting for CoreDeviceService".
- SwiftPM starts a sandbox for manifests too, and fails in one (`sandbox-exec: sandbox_apply: Operation not permitted`) unless it is given `--disable-sandbox`. ateam adds the flag, so `swift build` typed as it is works: `swift build -c release` runs `swift build --disable-sandbox -c release`. Its place, `tools/swiftpm`, writes SwiftPM's `~/Library/Caches/org.swift.swiftpm` and `~/Library/org.swift.swiftpm` and reaches the hosts of `dev/github`. The session writes neither.

What it opens:

- **A build runs the project's code with your access**: script phases, package plugins, the tests of `xcodebuild test`. The sandboxed command can edit all of them. Against a session that tries, these profiles hold no more than your own terminal (see [OUTSIDE_COMMANDS.md → What this opens](OUTSIDE_COMMANDS.md#what-this-opens)). Each of the three open unsandboxed entries draws a WARNING at the launch.
- SwiftPM's commands stay sandboxed: `swift test` and `swift run` run the project's code under `sandbox/ateam-fence/project`, whatever the session's backend.
- What stays in the session's sandbox: the other tools of Xcode (`xcrun swiftc`, `xcrun xcresulttool`: `xcrun` with a tool not listed is the real one, in the sandbox) and `swift` with another subcommand.

Details:

- With `--disable-sandbox`, a package builds and runs inside a Seatbelt sandbox (Claude Code's, 2026-12-09). Not run yet under ateam-fence, which refuses more system services: a package that fails there names the service in the system's log (see [System services](#system-services-macos)).
- A package fetched over SSH (`git@github.com:...`) fails in its place: `~/.ssh` is closed. A host other than GitHub needs `domains` in a profile of your own.
- Xcode is read from `/Applications`, which both backends read. An Xcode elsewhere (`~/Applications`) needs `--read`.
- Not listed: CocoaPods (`~/.cocoapods`, `cdn.cocoapods.org`), Carthage, fastlane, `xcrun notarytool` and `altool` (they sign in with the keychain), Instruments (`xcrun xctrace`), opening a macOS app you built (`open PATH`): add an entry of your own for it.
- macOS only: on Linux the launch is refused, `xcodebuild` is not found.
- Checked: the plans of the launches under both backends (`--dry-run`, a unit test). Not run yet: an agent building and running an app through them.

### System services (macOS)

On macOS a program gets much of what it knows by asking a system service by name: the clipboard, the list of disks, an authorization. No file rule and no network rule covers that. A profile lists the groups a command may reach:

```hcl
profile "mine" {
  use          = ["sandbox/ateam-fence/open", "dev/go"]
  mac_services = ["disks"]
}
```

| Group | Services | What for |
|---|---|---|
| `clipboard` | `com.apple.pasteboard.1` | `pbpaste`, `pbcopy`, an image pasted into an agent. It holds what you copied last, a password included |
| `disks` | `com.apple.DiskArbitration.diskarbitrationd`, `com.apple.storagekitd`, `com.apple.storagekitd.dm` | `diskutil list`, `system_profiler SPStorageDataType` |
| `authorization` | `com.apple.authd` | `networksetup` asks it even to list; a command also asks it to act as an administrator, and macOS then prompts you |
| `audio` | `com.apple.audio.*` | Playing and recording sound: `say`, `afplay`. Recording still needs the microphone permission macOS gives your terminal. The built-in `capability/audio` lists it. Under nono these services were open before the group existed; they are closed now unless a profile lists it |
| `speech` | `com.apple.accessibility.voices` | The list of voices `say` reads. With `audio` and `extensions` in the built-in `capability/speech` |
| `extensions` | `com.apple.pluginkit.pkd`, `com.apple.CoreServices.coreservicesd`, `com.apple.tccd`, `com.apple.tccd.system` | Finding and starting an app extension (a speech synthesizer is one, run as its own process outside the sandbox), and the privacy checks it makes; macOS still decides what it is allowed. **Not closed under nono when unlisted**: much of macOS asks for these, and nono reaches them by default |
| `preferences` | `com.apple.cfprefsd.daemon`, `com.apple.cfprefsd.agent` | The preferences daemon. ateam-fence allows reading preferences but not reaching the daemon: a program then reads the files, which a profile closes, and may fail without a trace (`say` produces nothing). Not closed under nono when unlisted |
| `chrome` | `com.google.Chrome.MachPortRendezvousServer.*`, and the same name for Chrome Beta, Dev and Canary, Chrome for Testing and Chromium | Starting a Chrome in the sandbox: its first process offers this service, and the ones it starts reach it. See [Chrome in the sandbox](#chrome-in-the-sandbox-macos) |

- **A group no profile of the launch lists is closed**, under both backends, but `extensions` and `preferences`: nono leaves them open.
- **`ateam chat` opens the clipboard**: it adds the profile `capability/clipboard`. `run`, `shell` and the unattended commands do not. `ateam chat --no-clipboard` keeps it closed for one chat. For every chat, write `profile "capability/clipboard" { mac_services = [] }` in `~/.ateam/ateam.hcl`: an empty block changes nothing, a layer replaces only what it writes. For one `run`, `--profile capability/clipboard` opens it. The terminal's own paste (Cmd-V) types text and needs none of this.
- Typing and pasting text into an attended session needs none of this: your terminal does the paste.
- `--dry-run` and the launch summary print a `mac_services` line.
- How each backend does it:
  - ateam-fence refuses every service outside a fixed list of its own (logging, fonts, name lookups); the groups listed are added to it.
  - nono allows every service but the keychain's. ateam appends a deny for each service of the groups not listed. **A service ateam has no group for stays open under nono**: the two backends are the same for these groups only.
- The names were read in the system's log of refusals under ateam-fence (2026-12-07). A tool may ask for more services once these answer: the log shows them, `log show --last 3m --predicate 'sender == "Sandbox" AND eventMessage CONTAINS "mach-lookup"'`. `log` refuses to run inside a sandbox: a launch with the built-in `capability/dev-logs` gives its command `sandbox-refusals`, the refusals of the last five minutes, run outside it: those of the launch's own sandboxes under ateam-fence, those of every sandbox of the machine under nono ([OUTSIDE_COMMANDS.md → Sandbox refusals](OUTSIDE_COMMANDS.md#sandbox-refusals)).

### Finding what a tool asks for: `--report-allowed`

macOS does not log every refusal. A refused lookup of an XPC service, of `com.apple.cfprefsd.daemon` or of `com.apple.runningboard` often leaves no line: the tool fails, or does nothing (`say` exits 0 and writes an empty file), and `sandbox-refusals` shows nothing to open.

```bash
ateam run --report-allowed --profile sandbox/ateam-fence/project,capability/dev-logs -- sh -c 'say -o out.aiff hello; sleep 2; sandbox-refusals'
```

- **A debugging launch**, for `run`, `shell` and `chat`, under ateam-fence on macOS. Under nono, on Linux or without a sandbox the flag is an error.
- **Wider than its profile**: every system service (Mach lookup), every system value and every kind of system information is open for this launch, whatever `mac_services`, `mac_sysctls` and `mac_system_info` list. Files and the network are as the profile says.
- **macOS logs each one used**: `say(123) allow mach-lookup com.apple.audio.AudioComponentRegistrar`, where a refusal reads the same without `allow`. Compare the names with what the profile opens, add the missing ones (`mac_services` groups, `mac_sysctls`, `mac_system_info`), and run again without the flag.
- **A flag only.** No profile attribute sets it, so no saved profile leaves a launch wide open. `--dry-run` shows a `report allowed` line, and the launch prints a warning.
- **The system log gets a line per operation**, for as long as the launch runs: not for everyday use.
- Reading the log: the lines carry the launch's tag like its refusals, so `sandbox-refusals` is meant to show them. This was not checked on a real run when it was written; if they are missing there, read them in a plain terminal: `log show --last 5m --style compact --predicate 'sender == "Sandbox" AND eventMessage CONTAINS " allow "'` (every sandbox's; find the tool by its name).
- How: fence's `macos.reportAllowed`, which ends its wildcard rules with Seatbelt's `(with report)`.

### Chrome in the sandbox (macOS)

A test that starts a headless Chrome of its own can run under ateam-fence:

```hcl
profile "mine" {
  use          = ["sandbox/ateam-fence/project", "dev/go"]
  mac_services = ["chrome"]
  env          = ["MAC_CHROMIUM_TMPDIR=/tmp/fence"]
}
```

- `MAC_CHROMIUM_TMPDIR` is where Chrome puts its lock socket. Without it Chrome uses the per-user temporary folder, where ateam-fence refuses a socket, and stops with exit status 21.
- **Start Chrome with `--no-sandbox`.** Its own sandbox cannot start inside another, so ateam-fence is then the only one around it. Use it for pages of your own, not to browse.
- Give it a throwaway profile (`--user-data-dir`, under `$TMPDIR`), and `--use-mock-keychain --password-store=basic`.
- A DevTools port chosen at random needs all of localhost: `--domain localhost` on the entry that runs the tests.
- **Not under nono**: it refuses the lock socket (checked 2026-12-16, nono 0.82.0).
- **Scripting an application (AppleScript, `osascript`) stays closed**, and no setting opens it: it would reach your own Chrome, with the sites you are signed in to. Use an outside command that runs one fixed script, kept where the session cannot write.
- Checked with Chrome 159 by `make test-sandbox` (suite `chrome`, when Chrome is installed).

### System values (macOS)

A program also reads facts about the machine by name, with `sysctl`: the CPU, the memory, the time of the last boot. No file rule covers that either.

- **ateam-fence gives a fixed list**: about what Apple gives every sandboxed app (hardware and kernel facts). A value outside it is refused.
- **nono gives them all.** `mac_sysctls` changes nothing there.
- **A refused read is hard to recognise**: the tool says "Operation not permitted", often about something else. A write to a keychain failed this way under ateam-fence until `security.mac.sandbox.sentinel` was on the list (2026-12-14): reading the keychain worked, and no file or service was refused.

A profile adds the values a tool needs:

```hcl
profile "mine" {
  use         = ["sandbox/ateam-fence/open", "dev/go"]
  mac_sysctls = ["kern.hostid", "net.inet.*"]
}
```

- An entry is a name, a prefix ending in `*`, or `"*"` for every value.
- Reading only: no setting lets a command change a system value.
- `--dry-run` and the launch summary print a `mac_sysctls` line when the launch has entries.

Some information comes from the kernel by kind, not by name (Seatbelt `system-info`): the free space of a volume, `vfs.disk-space`, which `say` asks for. ateam-fence refuses every kind; nono gives them. `mac_system_info = ["vfs.disk-space"]` lists the kinds a tool needs (`"*"` for all). The system's log of refusals shows the kind: `deny(1) system-info vfs.disk-space`. It needs the fence version that reads `macos.systemInfo`: an older one ignores the entry.
- To find the name a tool needs: run it with `mac_sysctls = ["*"]`. If it works, the cause is a system value; narrow the list by prefix (`"kern.*"`, `"security.*"`), then by name (`sysctl -a` lists them).
- No built-in profile uses it. Not run with a real tool yet: the plan of the launch and what fence makes of it are unit tests.
- Run on macOS, 2026-12-07, with `ateam run`:
  - The clipboard, both backends: `pbpaste` is refused without `capability/clipboard` (exit 1) and prints the clipboard with it.
  - `diskutil list` with `desktop/system-info`: lists the disks under both backends. Under ateam-fence it first printed nothing, with exit 0, until `com.apple.storagekitd` joined the group. A device access both backends refuse (`iokit-open-user-client CoreStorageUserClient`) does not stop it.
  - `networksetup` and `system_profiler` were not run again with the groups open.
  - Not run: `ateam chat` itself, pasting an image into an agent.
- nono prints a footer after a command, "Sandbox blocked system services", that lists a refused service and `user-preference-read`, which nono refuses on its own. ateam turns off the prompt that offers to save a rule for them (`NONO_NO_SAVE_PROMPT`); the footer stays.
- No effect on Linux.

### Unix sockets

A program talks to a local service through a Unix socket: a file it connects to (Docker's is one). Seeing the file and connecting to it are two things on macOS.

```hcl
profile "docker-socket" {
  sockets = ["~/.colima/default/docker.sock"]
}
```

```bash
ateam run --profile sandbox/ateam-fence/project --socket ~/.colima/default/docker.sock -- docker ps
```

- **Only a listed socket can be connected to** on macOS, under both backends. `--read` on a socket shows it and no more: `docker` then fails with `permission denied while trying to connect`.
- An entry is a path starting with `~` or `/`. With `--socket` a relative path is under the current folder.
- An entry is a read too, and replaces an exclude written on that path: `sandbox/secrets` closes `/var/run/docker.sock`, and `--socket /var/run/docker.sock` reopens that one path.
- `--dry-run` and the launch summary print a `socket` line per entry, with the profile it comes from. The socket of the command broker is listed there too: ateam adds it.
- **Linux, ateam-fence**: it filters no socket. Any socket the command can see can be connected to, so an entry only makes the path visible. This is why `sandbox/secrets` closes the control sockets.
- **What a socket gives is what its service gives.** The Docker socket starts containers that mount any folder of the machine the daemon reaches: it is a grant of the daemon's access, not of one file. Give it to a place of its own (an outside command `@ PROFILE`, [OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md#a-sandbox-of-its-own)), not to the whole session.
- **Docker, the profile `capability/docker-host-danger`.** It lists the sockets of the usual installs and sets `DOCKER_CONFIG` to `~/.cache/ateam/docker-config`, which ateam makes at the launch:
  - `config.json` there holds the current context of your own `~/.docker/config.json` and nothing else of it. Yours stays closed: it can hold registry logins, and a credential helper it names (Docker Desktop's) cannot run in a sandbox, on which a build with buildx stops. A pull is anonymous.
  - `contexts` and `cli-plugins` there are links to yours, readable. The plugins hold buildx: without it `docker build` falls back on its legacy builder, slower and deprecated. buildx keeps its state in the folder's `buildx`, writable.
  - `auth.docker.io` is open: with buildx, `docker` itself asks Docker Hub for the token of a pull. Another registry needs its token host in `domains`.
  - Another Docker than the current context's: set `DOCKER_HOST` with the profile's `env`, and list that socket.
- A listed socket that does not exist opens nothing. nono prints a warning for it at the launch and starts.
- Checked by unit tests (the rules sent to each backend, the exclude replaced, the config folder) and run on macOS (2026-12-08):
  - `docker ps` through Colima's socket with `--socket`, under nono and ateam-fence, also with a second, absent socket listed. Under ateam-fence it is refused with `--read` alone.
  - A sandboxed `make test-docker` served as an outside command in a place of its own, with the socket, a Docker config folder of its own and `auth.docker.io`: built with buildx, the tests pass, exit 0. That run set the variables through the entry (`=> env DOCKER_CONFIG=... make test-docker`), before the profile could.
  - The same with the profile as it is now (`make test-docker @ sandbox/ateam-fence/project,capability/docker-host-danger`), the folder made by ateam: exit 0.

### What a VM sees of this machine

A profile's VM ([`ateam vm`](COMMANDS.md#ateam-vm)) sees **nothing of this machine by default**: not the home folder, not the working folder.

- Lima's own default would mount the home folder read-only. ateam never uses it: an image is made with no mount at all, whatever its template mounts, and a VM gets the mounts written for it and no other.
- The mounts written for a VM are the `mounts` of its `vm` block and those of the profile's block for it, `vm "NAME" { mounts = [...] }` ([CONFIG.md](CONFIG.md#vms)). `"PATH"` is read-only, `"PATH:w"` writable, `"./"` the launch's working folder. A folder appears in the VM at the same path as here.
- The two built-in Docker profiles say what they mount in their name: `capability/docker-no-mounts` nothing, `capability/docker-project` the working folder, writable (`vm "docker" { mounts = ["./:w"] }`). For other folders, a profile of your own:
  ```hcl
  profile "my-docker" {
    use = ["capability/docker-no-mounts"]
    vm "docker" { mounts = ["./src", "~/data"] }
  }
  ```
- A launch whose VM gives Docker and does not see the working folder says so in one line: `docker run -v "$PWD":...` gets an empty folder there, made by Docker on the VM's own disk, with no error.
- A working folder reached through a link (`~/projects` to `~/SyncDatabox/projects`) is mounted at the path it resolves to, and the VM has a link to it at the path typed: `$PWD` in a shell is the typed one, `pwd -P` and git give the other.
- The configuration is where this is read and decided: a folder is in a VM only because a line of a `vm` block says so. `ateam shell --dry-run ...` shows the mounts on the `vm` line.
- **A VM reaches only the hosts written for it**: the `domains` of its `vm` block and those of the profile's block for it. The profile's own `domains` are the command's, not the VM's. The rule is on this machine: root in the VM cannot change it.
- **A tool in the VM is told a proxy with no password**: `http://127.0.0.1:61078`, a relay on the VM's own loopback that adds the VM's password and hands the connection to the VM's proxy ([`ateam vm`](COMMANDS.md#ateam-vm)). Only what runs in the VM reaches it: not a container on a bridge, not this machine (the port cannot be published). The password stays on the proxy's port on this machine, where it keeps other local processes off the VM's list. It is no secret inside the VM, and never was: root there reads it in the relay's files.
- **A mount is visible to whatever runs in the VM, and so to whoever uses the VM.** ateam makes, starts and stops a VM and decides what it sees; the command that is given the VM uses it, and cannot change what it is. Using it is enough to reach its mounts: a command that has the VM's Docker reads and writes what the VM sees through a container, also a folder its own sandbox does not open.
  - A session whose profile has the VM (`--profile sandbox,my-docker`): the session's command uses the VM, and reaches its mounts.
  - A place (`"make test-docker @ sandbox,my-docker"`): only the commands of that place use the VM, and the session has no Docker of its own. That keeps the VM's mounts from the session only when the place's command runs no file the session can write. `make ANYTHING` in a project the session edits does not: the session writes the Makefile, the Dockerfile or the test script, and the place runs it against the VM.

**A port of a VM is published on this machine only when the configuration lists it** (`ports` in a `vm` block or a profile's block: [CONFIG.md → Ports of a VM](CONFIG.md#ports-of-a-vm)). Without `ports`, nothing that listens in a VM is reachable from here. A listed port is a local service like any other, and the first thing ateam starts that is one:

- It listens on `127.0.0.1` of this machine. Any process of yours reaches it, with no login of ateam's in front: the server's own is the only one.
- A sandboxed launch reaches it as it reaches any local port: under ateam-fence with `localhost:PORT` in its `domains`, under nono with any host in its `domains`. The launch whose own VM publishes the port reaches it without listing it, and says so. So two sandboxes that both reach the port can talk through the server behind it.
- Another VM does not reach it: a VM has no way to this machine's localhost.
- What is behind it is root's in the VM: a session that has the VM decides what answers on the port.

**A session whose profile has a VM is root in that VM.** ateam adds the outside command `ateam-vm-exec` to it, which runs any command in the VM, `sudo` included. Three more start, stop and describe that VM (`ateam-vm-up`, `ateam-vm-stop`, `ateam-vm-ls`): each names the launch's VM and takes no argument, so a session reaches no other VM, and cannot clone or remove one. This opens nothing the VM's Docker did not: a command given a VM's Docker is root in that VM already. What holds is around the VM, not in it: the folders it mounts, and the hosts it reaches, by a rule on this machine that root in the VM cannot change.

**What is mounted is open to the VM whole, including what the sandbox closes in it.** The rules of a launch's sandbox are for the command on this machine. What runs in the VM is not under them: it reads every file of a mount, and writes every file of a writable one. A VM that mounts the project folder mounts `.git` (its hooks, its config) and `.ateam` (ateam's own state: its database, the logs of other agents' runs) with it, so a command that uses the VM can change them. With the working folder mounted writable (`mounts = ["./:w"]`), that means in particular:

| In the working folder | Under the sandbox | Through the VM (a container that mounts the folder) |
|---|---|---|
| `.git/hooks`, `.git/config` | Read-only: git runs a hook, and reads the config, outside any sandbox at your next `git` command | **Writable.** A hook written there runs with your access the next time you commit |
| `.ateam` (the project's config, its database, the logs of every agent that ran there) | Closed, unless the profile says `ateam_files = "open"` | **Readable and writable**: other runs' logs can be read, the config and the profiles of the project can be changed |
| A file the profile's `read_filter` excludes (a `.env`) | Not readable | **Readable** |

- **This is accepted for now, and not protected**: ateam does not keep `.git` or `.ateam` out of a mount, and does not stop a write to them through the VM.
- ateam compares `.git/config` and `.git/hooks` after every sandboxed command and says so when they changed, with a copy of what they were (exit code 3). That finds a change made through the VM while the command ran. It does not prevent it, and it does not see one made later by a container left running in the VM.
- **`.ateam` is not compared today.**
- To keep a folder out of the VM, do not mount it: mount the subfolders a container needs (`vm "docker" { mounts = ["./src", "./dist:w"] }`) and not `./`. Lima mounts whole folders: it cannot leave `.git` or `.ateam` out of a mount of the project. `docker build` and `docker cp` need no mount at all.
- For more isolation of `.ateam` with the project still mounted whole, it can live outside the project, with a link in its place:

  ```bash
  cd myproject && mv .ateam ../.myproject.ateam && ln -s ../.myproject.ateam .ateam
  ```

  The link points outside the mount, so the VM cannot read or write what is in it. The link itself is still an entry of the mounted folder: the VM can remove it and put a folder of its own named `.ateam` there. ateam does not check for that yet. `ateam.hcl` is then no longer kept in git with the project.

With Docker in the VM:

- A container can bind-mount only what the VM sees. `docker run -v ~/other:/x` for a folder that is not in `mounts` does not fail: Docker makes an empty folder of that name inside the VM and mounts that. The container sees no file of yours, and what it writes stays in the VM. (`--mount type=bind,source=...` does fail: "bind source path does not exist".) To make it work, add the folder to the `mounts` of the profile's `vm` block: the VM is stopped and started again with it at the next launch, its disk kept.
- A named volume (`docker volume create`, `volumes:` in a compose file) is in the VM's own disk. It lasts as long as the VM, over its stops, and goes with `ateam vm rm`. To keep data on this machine instead, bind-mount a folder that is in `mounts` (`- ./data:/var/lib/data`).
- `docker build` and `docker cp` send and fetch files through the `docker` command, which runs in the launch's sandbox: they reach what that sandbox reaches, with no mount needed.

One thing to know about a writable mount: **a link made in the VM is a link on this machine.**

```bash
# in the VM, or in a container, inside a writable mount:
ln -s /Users/you/.ssh/id_ed25519 ./notes.txt
# on this machine, later, outside any sandbox:
cat notes.txt      # reads your key: the link points where the VM chose
```

The VM itself cannot follow the link (that path does not exist in it). A program of yours that follows links in the shared folder, outside a sandbox, reads or overwrites what the link names: an editor, a backup, `cp -L`, `tar -h`. A sandboxed command is held by its own rules whatever the link says.

### Terminal multiplexers

A terminal multiplexer (tmux, Herdr, Rex) serves a control socket. A sandboxed command that reaches it types into a terminal outside the sandbox. They are closed by default, on macOS and Linux, under both backends, for attended and unattended launches.

| What | How |
|---|---|
| The known folders: `~/.local/state/herdr-core`, `~/.config/herdr`, `~/.local/state/rex` (Rex on macOS is under `~/Library/Application Support`, closed already) | Excluded by the profile `sandbox/secrets` |
| tmux's folder, `/tmp/tmux-UID` | Excluded for every launch |
| What the launch's environment names: the socket in `TMUX`, the folder under `TMUX_TMPDIR`, `HC_TERMINAL_SOCKET`, `HERDR_SOCKET_PATH`, `HERDR_CLIENT_SOCKET_PATH`, `REX_SERVER`, `REX_RUNTIME_DIR` | Excluded for that launch |
| Those variables, with `TMUX_PANE`, `HC_SCOPE`, `HC_TERMINAL_ID` and Rex's token `OSC7577_TOKEN` | Removed from the sandboxed command's environment |

`--dry-run` and `ateam profile show` list the excluded places and the removed variables.

To let a command drive a multiplexer, reopen it: name the excluded place, exactly, with `--read`, or in a profile's `read_filter`. For a place `sandbox/secrets` excludes that is an `override include` line; for a place ateam excludes itself (tmux's folder, what the environment names) a plain include is enough.

```bash
ateam chat --profile sandbox/ateam-fence/open --read ~/.local/state/herdr-core
```

- Its variables then stay, and the socket they name can be connected to (on macOS a socket needs a rule of its own; ateam writes it).
- A wider read (`~/.local/state`) does not reopen it.
- The other multiplexers stay closed.

Limits:

- A socket at a place nobody declared (a tmux started with `-S PATH`, outside this launch's environment) is refused on macOS, where no socket connects without a rule, and reachable on Linux until you `exclude` it.
- On Linux, a server started after the launch in a folder that did not exist then is not hidden (a mount needs the path to exist).
- `codex-tmux` is not affected: it runs on the host, with a socket of its own that it names itself.
- Checked with stand-in files at those places (`make test-sandbox`, suite `multiplexers`), not with a running tmux, Herdr or Rex.

### Tests that start a server on localhost

Many tests start a server on a port the system picks, and connect to it. Nobody can write that port in a profile.

- **Linux, under ateam-fence:** it works, with nothing to write. The sandbox has a localhost of its own.
- **macOS:** the sandbox shares this machine's localhost, and its rules open one port or all of them. With a closed localhost such a test fails with `Operation not permitted`. Choose one, best first:

**1. Run the tests in a VM or a container.** They have a localhost of their own, and reach none of your services. With the VM of `capability/docker-project`:

```hcl
profile "myproject" {
  use              = ["sandbox", "dev/go"]
  outside_commands = ["make test-linux @ current,capability/docker-project"]
}
```

where `make test-linux` runs the tests in a container:

```make
test-linux:
	docker run --rm -v "$(CURDIR):$(CURDIR)" -w "$(CURDIR)" golang:1.27 go test ./...
```

Put both profiles in `~/.ateam/profiles/` and launch by name (`--profile myproject`): a file given by its path selects every profile in it, and the session would get the VM too. A mounted folder is open to the VM whole: see [What a VM sees of this machine](#what-a-vm-sees-of-this-machine).

**2. Give localhost to the tests alone**, for what needs macOS (Xcode, a native binary):

```hcl
outside_commands = ["make test @ current --domain localhost"]   # on Linux localhost opens nothing more
```

The session's localhost stays closed. The tests reach every service on this machine's localhost, and an agent that edits the tests can use that.

**3. A fixed port**, where the tool has a setting for it: `listen = ["5173"]` opens that port alone, both ways.

`domains = ["localhost"]` on the session's own profile opens every local service to the agent: the last choice. Why there is nothing finer on macOS: `plans/feature_sandbox_tests_random_port.md`.

### What an allowed host still lets out

**A list of hosts stops accidents, and code that calls a server of its own. It does not stop code that sends data to an account of its author on a host you allowed.** ateam's proxy sees the host of a connection, not the path or the account: the rest is encrypted.

Hosts the built-in profiles open, where anyone with an account can upload:

| Host | Opened by | Why it is open | What it also allows |
|---|---|---|---|
| `storage.googleapis.com` | `dev/go`, and so the VM of a Go project | Go downloads large modules from it | An upload to anyone's Google Cloud bucket |
| `registry.npmjs.org`, `crates.io`, `jsr.io` | `dev/node`, `dev/rust`, `dev/deno` | Packages | Publishing a package, with the attacker's token |
| `registry-1.docker.io` | the VM of `capability/docker-project` and `capability/docker-no-mounts` | Images | Pushing an image |
| `github.com` and its subdomains | `dev/github`, and what uses it (`dev/go`) | Clones, releases | Pushing to a repository, a gist or an issue |
| The agent's API, `claude.ai`, `chatgpt.com` | `agent/claude`, `agent/codex` | The agent | Calls with another account's key |
| `http-intake.logs.us5.datadoghq.com` | `agent/claude` | Claude's telemetry | Logs sent to another Datadog customer |

What helps today:

- **Give less to read.** What a command cannot read, it cannot send. Use `sandbox/BACKEND/project`, which closes the home, rather than `open`.
- **Run code and tests in a VM** (`capability/docker-project`, `ateam-vm-exec`). It holds no login and no home of yours: only the folders you mount, and what is sent to it (a `docker build` sends its folder). The VM has ways out too. There is less in it to take.
- **Leave out what a project does not use.** `deny_domains` closes a host a profile opens.

Finer filtering (downloads only, by package manager) is planned: `plans/feature_egress_escape_hatches.md`.

### Limits

- ateam-fence on Linux is experimental (checked by the probes on a desktop as a plain user and in a Debian container, 2026-11-23; an interactive shell only through a pseudo-terminal in the container; not yet with an agent run):
  - Needs `bwrap` and `socat`. When `bwrap` cannot create a network namespace (a Docker container without `NET_ADMIN`, a CI runner, AppArmor on Ubuntu 24.04), the launch is refused: ateam-fence would otherwise go on with the proxy variables as the only network rule.
  - The sandbox has a localhost of its own, as in a Docker container (Claude's built-in sandbox does the same on Linux). This machine's localhost is reached one listed port at a time (`--domain localhost:PORT`); plain `localhost` is ignored there, with a warning. A server started inside is reached from outside only when its port is listed (`--listen PORT`).
  - **Unix sockets are not filtered.** A command can connect to any socket whose file it can see. `sandbox/secrets` hides the ones that control the machine: the per-user runtime folder `/run/user` (session bus, agents' sockets) and the sockets of Docker, containerd, podman, libvirt, snapd and the system D-Bus. Another socket in a readable place stays reachable: exclude its path. On macOS both backends refuse every socket connection.
  - The project's `.ateam` is sealed: mounted read-only as a whole, with only its open entries writable (`runtime/`, `shared/`, `cache/`, created before the launch when missing). Nothing new can be created in it, so a command cannot plant `.ateam/profiles/x.hcl` or `.ateam/secrets.env`.
  - **Elsewhere, a protected path that does not exist yet can be created.** ateam-fence closes a path with a mount, which needs the path to exist. This concerns a repository without a `.git/hooks` folder, and an exclude (of either filter) of a path in the working folder that is not there yet. ateam lists these paths on stderr at every launch (`NOT ENFORCED`) and in `--dry-run`. With `strict = true` on the container, the launch is refused instead.
  - An excluded folder is seen as an empty one. Inside a writable folder a write into it succeeds and is thrown away at the end; the real folder is untouched.
- macOS only. On Linux nono refuses a deny inside a grant; the launch is refused until ateam lists the home around the excluded paths.
- The read-only rules use a nono profile key (`unsafe_macos_seatbelt_rules`) that nono's profile guide does not document.
- Same kernel as the host: a process sandbox, not a container or a VM.
- Network rules name hosts, not methods or paths. An allowed host is reachable for anything: see [What an allowed host still lets out](#what-an-allowed-host-still-lets-out).
- Secrets are not brokered: a token the agent needs is in its environment or its config directory.

## Separate config directory for the coding agent

This is a *form of isolation* that's independent of sandbox/Docker: instead of letting the unattended agent inherit your interactive Claude/Codex configuration (`~/.claude`, plugins, MCP servers, custom hooks, settings), point it at a different directory.

Why:
- Your interactive Claude likely has skills, plugins, custom logging, notifications. Some are helpful for unattended runs; many are noise or actively interfere.
- Keeps interactive state (sessions, history, settings) separate from unattended state.

Out of the box ateam uses the CLI's own directory (`~/.claude`, `~/.codex`) for everything. `config_dir` goes in the agent's `attended` block (`ateam chat`, `shell`, `run`, and what runs inside them) or `unattended` block (`exec`, `report`, `review`, `code`...), or both. `ateam setup` writes the unattended one for you (home-wide, per project, or none) and asks about the attended one; `ateam init` asks the same on first use. By hand (Claude example):

```hcl
# ~/.ateam/ateam.hcl
agent "claude" {
  unattended { config_dir = "~/.ateam/state/agents/claude_unattended" }
  attended   { config_dir = "~/.ateam/state/agents/claude_interactive" }   # optional
}
```

The agent reads/writes `.credentials.json`, `.claude.json`, `settings.json` from that directory. For codex agents `config_dir` sets `CODEX_HOME` instead. Under a sandbox backend the `agent/<type>` profile opens the directory writable, inside `~/.ateam` too. `~/.claude` is then read-only, its `.credentials.json` closed: your settings can still name a hook or a status line kept there, and a sandboxed agent cannot change what your own Claude runs outside the sandbox. See [CONFIG.md → Attended and unattended](CONFIG.md#attended-and-unattended) and [Template Variables](CONFIG.md#template-variables) (you can also use `{{ROLE}}` for per-role isolation, unattended only).

To authenticate, run `ateam login` (optionally `--profile` / `--agent`): it logs into each distinct `config_dir` of the agent in turn, one login when both modes share one, the CLI's own directory when neither sets one. `--config-dir PATH` logs into that directory only. It strips the credential env vars that would shadow a stored login, runs the CLI's own login command, then prints its auth status. Repeat it when the login expires.

For *containerized* shared agent configuration across multiple containers, see [Shared Linux agent config](#shared-linux-agent-config) below.

## ② Docker — one-shot (`--profile docker`)

A fresh container is built and run for each command, then destroyed. The simplest Docker mode — strong isolation, clean environment every time.

```bash
ateam report --profile docker
ateam exec "analyze the auth module" --profile docker
```

ATeam builds the image from `.ateam/Dockerfile` (or a layer's `Dockerfile`, or the embedded default), mounts your project, and runs the agent inside.

### Dockerfile resolution

First match wins:

1. `.ateam/Dockerfile` — project-specific
2. `<layer>/Dockerfile` — each config layer, nearest first (an ancestor `.ateam/`, then `~/.ateam/`)
4. Embedded default — `node:20-bookworm-slim` based image with git, curl, python3, ripgrep, jq, make, Claude Code and Codex (pinned versions, installed without npm)

The default image creates an `agent` user matching your host UID so bind-mount file ownership is correct.

### Mounts

| Host path | Container path | Mode | Purpose |
|-----------|----------------|------|---------|
| Git root (or project source) | `/workspace` | `ro` for report/review, `rw` for code/run | Source code |
| `.ateam/` | `/workspace/.ateam/` | `rw` | Agent state, logs, artifacts |
| `~/.ateam/` | `/.ateam-home/` | `rw` | User config and state (`ATEAM_HOME` is set to it inside the container) |
| `/etc/localtime` | `/etc/localtime` | `ro` | Host timezone |

When the project is in a subdirectory of the git root (e.g. `repo/myapp/`), the entire git root is mounted at `/workspace` and the working directory is set to `/workspace/myapp`.

### Built-in profiles

| Profile | Auth method | Cost model |
|---------|-------------|------------|
| `docker` | `CLAUDE_CODE_OAUTH_TOKEN` (default) or `ANTHROPIC_API_KEY` | Subscription |
| `docker-oauth` | Same as `docker` | Subscription |
| `docker-api` | `ANTHROPIC_API_KEY` only | Pay-per-use |

No credentials file of the host is mounted: a container authenticates with the token `ateam secret` stores (`claude setup-token` makes one). Set it once; every container run gets it.

If you have an existing long-lived container (e.g. a docker-compose service or devcontainer), prefer [③ Docker exec](#-docker--exec-into-existing-container---profile-docker-exec) — it avoids the rebuild-per-run cost.

### Per-project customization

Add raw `docker run` flags, env forwarding, or static env via the `container_extra` block of `ateam.hcl`:

```toml
[container-extra]
extra_args = [
  "-p", "3000:3000",
  "-p", "5432:5432",
  "-v", "pgdata:/pgdata",
  "--env-file", ".env",
]
forward_env = ["DATABASE_URL"]

[container-extra.env]
NODE_ENV = "test"
DB_HOST = "localhost"
```

These fields are **additive** — they extend the HCL container definition rather than replacing it (which is what redefining the whole `container` block would do, losing defaults like `forward_env` and `dockerfile`).

| Field | Applies to | Purpose |
|-------|-----------|---------|
| `extra_args` | `docker run` only | Raw flags: `-p`, `-v`, `--cpus`, `--memory`, `--network`, `--env-file`, … |
| `forward_env` | `docker run` and `docker exec` | Forward host env var values into the container |
| `env` | `docker run` and `docker exec` | Set literal env vars inside the container |

`extra_args` only applies on `docker run` (container creation). For env vars you need on every invocation, use `forward_env` or `env`.

## ③ Docker — exec into existing container (`--profile docker-exec`)

For projects that already manage a long-lived container (docker-compose, devcontainer, manually started), ATeam can exec into it without managing its lifecycle.

Zero-config quick start:

```bash
# Set the container name per-project (stored in keychain/secrets.env)
ateam secret CONTAINER_NAME=my-app-dev --scope project

ateam exec "do something" --profile docker-exec
# Or override on the command line
ateam exec "do something" --profile docker-exec --container-name my-app-dev
```

Container-name resolution order: `--container-name` flag > `ateam secret CONTAINER_NAME` > `CONTAINER_NAME` env var > `docker_container` in the container config. Use `--dry-run` to see which source is active.

Before exec, ateam runs `docker ps` to validate the container is running and to resolve partial names. If it isn't running, you get a clear error before the agent starts.

### Custom config

```hcl
container "my-app" {
  type             = "docker-exec"
  docker_container = "my-app-dev"             # or "{{CONTAINER_NAME}}" for secret-based
  precheck         = ["sh", "docker-precheck.sh", "{{CONTAINER_NAME}}"]
  forward_env      = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"]
  copy_ateam       = true                     # auto-copy ateam binary into container
  # exec           = "podman exec {{CONTAINER}} {{CMD}}"
}

profile "my-app" {
  agent     = "claude"
  container = "my-app"
}
```

- `copy_ateam = true` runs `docker cp` of the linux binary before each exec. Requires `make companion` (produces `build/ateam-linux-<arch>`). Manual variant: `ateam container-cp --container-name my-app-dev`.
- `exec` supports `{{CONTAINER}}` and `{{CMD}}` placeholders for podman / ssh / kubectl wrappers.

### Devcontainer

Devcontainers are supported via `docker-exec` plus a precheck script that brings the container up. Define a custom container in your `ateam.hcl`:

```hcl
container "my-devcontainer" {
  type             = "docker-exec"
  docker_container = "my-project-devcontainer"
  precheck         = ["sh", "devcontainer-precheck.sh", "{{CONTAINER_NAME}}"]
  forward_env      = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"]
}
```

```bash
#!/bin/bash
# .ateam/devcontainer-precheck.sh
CONTAINER="$1"
if ! docker ps --format '{{.Names}}' | grep -q "$CONTAINER"; then
    devcontainer up --workspace-folder .
fi
```

## ④ ATeam inside Docker

If your project is Docker-native — you already shell into a container to work — the simplest setup is to run `ateam` from within the container. No `--profile docker`, no cross-boundary auth. The container *is* the isolation boundary.

Setup: mount the ateam linux binary and the shared agent config:

```bash
docker run \
  -v ./build:/opt/ateam:ro \
  -v "$(ateam env --print-home)/state/agents/claude-linux:/home/agent/shared_claude" \
  -v "$(ateam env --print-home)/state/agents/claude-linux/secrets.env:/home/agent/.ateam/secrets.env:ro" \
  ...
```

Build the linux binary with `make companion` (produces `build/ateam-linux-<arch>`).

Running agents inside the container:

```bash
ateam exec "do something"
ateam report
```

The `claude` agent auto-detects `/.dockerenv` (or `/run/.containerenv` for Podman) and:
- skips the sandbox (container provides isolation)
- adds `--dangerously-skip-permissions` (no interactive prompts)

No `--profile` switch needed — the default profile works inside containers.

See [Detection of an outer sandbox or container](#detection-of-an-outer-sandbox-or-container) below for the full layered detection scheme (including fence/firejail/Seatbelt/bwrap) and the `--sandbox-detection` / `--docker-detection` toggles.

Alternatively, build a single Dockerfile that already includes ateam:

```dockerfile
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y curl ca-certificates git && curl -fsSL https://claude.ai/install.sh | bash
ENV PATH="/root/.local/bin:$PATH"
COPY --from=ateam-builder /ateam /usr/local/bin/ateam
WORKDIR /workspace
```

```bash
docker run -it -v $(pwd):/workspace \
  -e ANTHROPIC_API_KEY \
  my-project:latest \
  bash -c "cd /workspace && ateam init && ateam run-all"
```

## Agent behavior inside vs outside containers

Agents adapt to their environment through an `inside_container` block (and its host-side twin `outside_container`). The `claude` agent definition includes:

```hcl
agent "claude" {
  args    = ["-p", "--output-format", "stream-json", "--verbose"]
  sandbox = local.claude_sandbox

  inside_container {
    args_append = ["--dangerously-skip-permissions"]
    sandbox     = ""  # no settings file: the container is the isolation
  }
}
```

| Context | Sandbox | Permissions |
|---------|---------|-------------|
| Host (no container, no outer sandbox detected/applied) | Applied | Required |
| Container or outer sandbox detected (see [Detection](#detection-of-an-outer-sandbox-or-container)) | Skipped (outer layer is the sandbox) | Skipped |

A claude run in container mode that has no sandbox settings gets `--settings '{"sandbox":{"enabled":false}}'`: without it Claude would follow the `settings.json` of its config directory, which may enable a sandbox that cannot nest. An agent that passes its own `--settings`, or sets `sandbox` in its `inside_container` block, is left alone. Managed settings were not checked against this.

Override by writing a custom agent:

```hcl
agent "claude-with-sandbox" {
  base = "claude"
  inside_container {
    args    = ["-p", "--output-format", "stream-json", "--verbose"]  # own args: the base's --dangerously-skip-permissions is not added
    sandbox = "{ ... }"                                               # your settings JSON
  }
}
```

The `codex` agent similarly adapts: `--sandbox workspace-write` sits in its `outside_container` block, and inside a container or an ateam sandbox it gets `--dangerously-bypass-approvals-and-sandbox` instead. Without a `--sandbox` flag `codex exec` still starts its default read-only sandbox, which cannot start inside an ateam sandbox (Seatbelt does not nest). See [CONFIG.md → Agents](CONFIG.md#agents) for what the blocks accept.

## Secrets

Once you use Docker, secrets matter — agents inside containers need API credentials forwarded. The `ateam secret` command manages them across the host keychain and `.env` files.

### Setting secrets

```bash
ateam secret CLAUDE_CODE_OAUTH_TOKEN --set     # subscription-based usage
ateam secret ANTHROPIC_API_KEY --set           # pay-per-use API key
ateam secret                                    # list all required secrets and their status
```

You can obtain a long-lived Claude OAuth token with:

```bash
claude setup-token
```

Secrets are stored in the OS keychain (macOS Keychain, Linux Secret Service, Windows Credential Manager) or `.env` files.

### Resolution order

Per-key (the secret store beats the environment for the same key):

1. Project `.ateam/secrets.env` / keychain
2. Global `~/.ateam/secrets.env` / keychain
4. Process environment

**Alternatives (`A|B` in `required_env`)** — the winner is picked in two steps:

1. Walk alternatives at the **store tier** (project → global). The first alternative in declaration order that resolves wins.
2. Otherwise walk alternatives at the **env tier**. The first alternative in declaration order wins.

The default claude agents declare `CLAUDE_CODE_OAUTH_TOKEN|ANTHROPIC_API_KEY` (OAUTH first), so:

- OAUTH and API at the same level → **OAUTH wins**.
- API in store, OAUTH only in env → **API wins** (store tier beats env tier).
- OAUTH in store, API only in env → **OAUTH wins**.

**Credential isolation:** after resolution, ateam strips every non-winning alternative that also exists in the host environment, so the agent child process only sees the winner. This prevents Claude Code from picking up the wrong credential via its own internal auth priority (`ANTHROPIC_API_KEY > CLAUDE_CODE_OAUTH_TOKEN`). When a credential is stripped, ateam prints a notice:

```
Notice: use CLAUDE_CODE_OAUTH_TOKEN from ateam secret (project), ignore ANTHROPIC_API_KEY from the environment
```

Use `ateam env` to see every configured credential (including shadowed ones) and which one will be used. Use `ateam exec ... --dry-run` for the per-invocation equivalent.

### Host vs container behavior

| Context | Validation | Isolation |
|---------|-----------|-----------|
| Host (no container) | Skipped — agents handle their own auth | Always runs |
| Launching a container (`--profile docker`, any `container != none`) | Required — at least one credential must be resolvable, hard error otherwise | Always runs |
| Inside container, agent runs in-place (`container = none`, auto-detected — see [Detection](#detection-of-an-outer-sandbox-or-container)) | Warning only — proceeds if a credential is missing | Always runs |

On the host, if no `ateam secret` is configured and no credential env vars are set, ateam does not error — the agent authenticates itself (e.g., interactive Claude Code login, macOS Keychain).

When ateam **launches a fresh container** for the agent, that container starts empty, so at least one credential must be resolvable up front — a missing one is a hard error.

When **ateam itself runs inside a container** with `container = none` (the agent runs in-place in that same container), the container may have been pre-configured with regular auth — e.g. an interactive `claude` login that wrote `~/.claude/.credentials.json`. In that setup `CLAUDE_CODE_OAUTH_TOKEN`/`ANTHROPIC_API_KEY` need not be present, so a missing `required_env` is only a warning: ateam proceeds and the pre-configured auth is used. If the agent genuinely has no usable auth it fails loudly on its own.

### Secrets and Docker

OS keychains don't cross into containers. ATeam handles this per mode:

| Mode | How secrets reach the container |
|------|---------------------------------|
| Docker one-shot (`--profile docker`) | Resolved on host, passed via `docker run -e` |
| Docker exec (`docker-exec`) | Resolved on host, passed via `docker exec -e` |
| ATeam inside Docker | Mount `secrets.env` at `~/.ateam/secrets.env` (global scope) — see [Shared Linux agent config](#shared-linux-agent-config) |

### Printing secrets

```bash
ateam secret --print                       # all secrets as KEY=VALUE (raw)
ateam secret CLAUDE_CODE_OAUTH_TOKEN --print
ateam secret --save-project-scope          # write resolved values to .ateam/secrets.env (mounted into containers)
```

### Why not just use environment variables?

Setting `CLAUDE_CODE_OAUTH_TOKEN` as a shell environment variable works but causes problems:

- Claude Code's auth priority is `ANTHROPIC_API_KEY` > `CLAUDE_CODE_OAUTH_TOKEN` > interactive login.
- If `CLAUDE_CODE_OAUTH_TOKEN` is in your shell env, interactive Claude sessions can't use features like Remote Control.
- With `ateam secret`, the token is resolved at runtime and only injected into the agent child process — your shell stays clean.

### Authentication methods (Claude Code)

Claude-specific. The other agents (codex, etc.) have a single API-key model.

| Method | Token | `-p` (headless) | Interactive | Remote Control |
|--------|-------|-----------------|-------------|----------------|
| API Key | `ANTHROPIC_API_KEY` | Yes | Yes | N/A |
| OAuth Token | `CLAUDE_CODE_OAUTH_TOKEN` | Yes | **No** | **No** |
| Interactive Login | Browser → `.credentials.json` | Yes | Yes | Yes |

- **`CLAUDE_CODE_OAUTH_TOKEN`** (from `claude setup-token`) is inference-only. Works with `-p` (headless) but not for interactive sessions.
- **Interactive login** stores full-scope credentials in `~/.claude/.credentials.json` (on Linux/Docker; macOS uses the Keychain). Supports all features.
- **`ANTHROPIC_API_KEY`** works everywhere but is pay-per-use. Takes priority over everything else in Claude's own auth chain (which is why ateam strips it from the agent process when a different alternative wins — see Resolution order above).

#### Combining interactive + headless

`CLAUDE_CODE_OAUTH_TOKEN` is needed for headless ateam agents but blocks interactive Claude features. The [shared config](#shared-linux-agent-config) approach solves this:

- `ateam claude` uses `.credentials.json` (full-scope interactive login).
- `ateam exec` uses `CLAUDE_CODE_OAUTH_TOKEN` from the global secret scope.
- The token is injected only into the agent subprocess — your shell stays clean.

If `CLAUDE_CODE_OAUTH_TOKEN` is in the *shell* environment (e.g., from docker-compose), it will be used by Claude for `-p` mode but will prevent interactive features. Use `ateam agent-config` to see what auth is active.

#### Auditing auth state

```bash
ateam agent-config                                    # local audit (default)
ateam agent-config --audit --container my-app-dev     # remote audit inside a container
```

Shows all detected auth sources, runs `claude auth status` for both the default config and the shared config, and warns on mismatches.

## Shared Linux agent config

For running the same Claude identity across multiple Linux containers (typical with mode ③ or ④), use a shared config directory. This provides both interactive Claude sessions (via `CLAUDE_CONFIG_DIR`) and headless `ateam exec` (via the global secret scope).

### Layout

```
~/.ateam/state/agents/claude-linux/
  .credentials.json  # OAuth tokens for interactive sessions (access + refresh)
  .claude.json       # Account state, onboarding flags
  settings.json      # Claude settings
  secrets.env        # CLAUDE_CODE_OAUTH_TOKEN for headless ateam exec
```

### One-time setup

```bash
# 1. Create the shared config directory
mkdir -p ~/.ateam/state/agents/claude-linux

# 2. Start a container with the shared dir mounted
docker run -it \
  -v ~/.ateam/state/agents/claude-linux:/home/agent/shared_claude \
  your-image bash

# 3. Inside the container: login interactively
ateam claude --config-dir ~/shared_claude
# Complete the login flow, then /exit
# (or, with config_dir = "~/shared_claude" on the agent: ateam login)

# 4. Generate a headless token for ateam exec
claude setup-token
echo "CLAUDE_CODE_OAUTH_TOKEN=<token>" >> ~/shared_claude/secrets.env
```

Or bootstrap from a container that already has credentials:

```bash
ateam agent-config --copy-out --container my-app --path ~/.ateam/state/agents/claude-linux
```

### Mounting into containers

Two mounts — the shared dir (for interactive claude) and `secrets.env` at the global secret scope path (for headless `ateam exec`):

```bash
docker run \
  -v "$(ateam env --print-home)/state/agents/claude-linux:/home/agent/shared_claude" \
  -v "$(ateam env --print-home)/state/agents/claude-linux/secrets.env:/home/agent/.ateam/secrets.env:ro" \
  ...
```

### Why mount, not copy?

Copying credentials to multiple containers breaks OAuth refresh token rotation. When one container refreshes its token, the other's copy is revoked; using the revoked token triggers replay detection, invalidating all copies. A shared mount avoids this — all containers read/write the same credential file, like multiple sessions on a single Linux host.

`ateam agent-config --copy-in` exists for one-time experimentation but is not recommended in production.

## Precheck scripts

`docker-exec` containers can run a precheck on the host before each agent invocation — typically to ensure the target container exists, or to start dependencies like a database.

```hcl
container "my-app" {
  type             = "docker-exec"
  docker_container = "my-app-dev"
  precheck         = ["sh", "docker-precheck.sh", "{{CONTAINER_NAME}}"]
  forward_env      = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"]
}
```

`{{CONTAINER_NAME}}` is expanded to the resolved container name. Convention-discovered scripts (`.ateam/docker-agent-precheck.sh`) are auto-wrapped as `["sh", "<path>", "{{CONTAINER_NAME}}"]`.

Example — ensure the container is running:

```bash
#!/bin/bash
CONTAINER="$1"
if ! docker ps --format '{{.Names}}' | grep -q "$CONTAINER"; then
    docker compose up -d
    sleep 2
fi
```

## Running the supervisor in Docker

Typically only the `code` action benefits from Docker (it needs to build and run tests). Report and review are read-only analyses that work fine in the default sandbox.

If you want the supervisor itself to run in Docker and launch coding agents from inside it, a Linux build of ateam must be available inside the container:

```bash
make companion    # produces build/ateam-linux-<arch>
```

ATeam auto-detects the binary and mounts it at `/usr/local/bin/ateam` inside the container.

## Detection of an outer sandbox or container

When ateam runs inside an outer isolation layer, it switches the agent into "container mode": the agent's `inside_container` block applies (claude gets `--dangerously-skip-permissions` and drops its own inner sandbox), because nested sandboxes generally fail.

Detection is signal-driven, not tool-name-driven: anything that puts the process under one of the known signals is picked up the same way. Three layers:

| Layer | Signals | Toggle | Default |
|---|---|---|---|
| Always-on | `ATEAM_IN_CONTAINER=1`, `ATEAM_IN_SANDBOX=1` | — | — |
| Docker | `/.dockerenv` (Docker), `/run/.containerenv` (Podman) | `docker_detection` / `--docker-detection` | `true` |
| Sandbox | macOS `sandbox-exec` probe (fires for any active Seatbelt); Linux `/proc/self/ns/user` divergence vs PID 1 + `Seccomp:` + `NoNewPrivs:`; cooperative env vars `FENCE_SANDBOX`, `FIREJAIL_NAME`, `container=…` | `sandbox_detection` / `--sandbox-detection` | `false` |

What the sandbox layer catches in practice:

- **macOS**: anything Seatbelt-wrapped — `sandbox-exec`-launched shells, fence, App Sandbox apps, Claude Code's own session. The probe (`sandbox-exec -p '(version 1)(allow default)' /usr/bin/true`) takes ~46ms once per process and is cached.
- **Linux**: anything using user namespaces, seccomp, or no-new-privs — bubblewrap (which fence uses on Linux), firejail, Docker, Podman, systemd-hardened user services.
- **Both**: any tool that announces itself via the cooperative env vars above.

The sandbox layer is **off by default** because its signals can have false positives (e.g. systemd-hardened user services trip the Linux probe without being inside an outer sandbox). A false positive would silently drop the agent's inner sandbox on a bare host — fail-loud is better than silently unsandboxed.

When you knowingly run ateam under an outer sandbox, enable it explicitly in `ateam.hcl`:

```hcl
sandbox_detection = true
```

…or per-invocation:

```bash
ateam --sandbox-detection=true exec "..."
```

When sandbox detection is off but ateam still detects probable outer isolation (via the probes), `ateam env` shows it as `Sandbox detected: yes (<source>) — sandbox_detection=false, NOT applied`, and the runner prints a one-time stderr warning before each agent run pointing at this setting.

`ateam env` shows the full state:

```
Agent in container mode: false
  Docker  detected: no — docker_detection=true
  Sandbox detected: yes (macos:seatbelt) — sandbox_detection=false, NOT applied
```

The headline reads `true (via docker)` or `true (via sandbox)` when container mode is triggered. The `<source>` in the matrix row is one of: `fence`, `firejail`, `container=<runtime>`, `macos:seatbelt`, `linux:userns-diverged`, `linux:seccomp`, `linux:nnp`, or the raw `env:ATEAM_IN_SANDBOX` / marker path when an always-on or docker signal fires.

## Troubleshooting

### Dry-run

```bash
ateam exec --dry-run "hello" --profile docker
```

Shows the resolved agent command, docker command, secret resolution, and sandbox settings without running anything.

### Inspect a past run

```bash
ateam env             # active profile, agent, container type, auth status
ateam inspect 42      # full execution context for a run: docker cmd, mounts, env
```

### Image build fails

```bash
docker build -t test -f .ateam/Dockerfile .
```

### Agent can't access the API

```bash
ateam secret ANTHROPIC_API_KEY        # re-enter if needed
ateam env                              # check "secrets" section
```

## Known limitations

- **No macOS guest** — Docker containers run Linux; you can't test macOS-specific code inside.
- **Named volumes persist across runs** — volumes created via `extra_args` (e.g., `-v pgdata:/pgdata`) survive container removal (ateam uses `docker rm -f` without `-v`). Clean up manually with `docker volume rm <name>`.
