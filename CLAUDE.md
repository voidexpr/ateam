# Agents

## Mission
A Go CLI to manage unattended agent + software engineering quality oriented prompts and workflows

## Current objectives
* get to v1 feature set
* test, refactor, code quality
* gear up to be in a good release state

## Tool Use
* avoid complex commands that require approvals. Consider using reusable scripts for common testing

## How to use Git
* you are the agent for ateam own software development, not a member of ateam so don't follow the [ateam: ROLE] convention in commits
* when not executing a skill don't commit without asking first
* do NOT git commit without asking me first
* if you are asked to commit make sure to run: `make run-ci` and fix any issues found

## How to learn
* README.md: mission, core features, core commands
* DEV.md: internals — on-disk layout, runner contract, prompt-assembly internals, legacy migration, compat shims
* when changing agent related code or code dealing with concurrency: CONCURRENCY.md
* how to run ateam: COMMANDS.md
* how to configure ateam: CONFIG.md
* how isolation of agents work in ateam: ISOLATION.md
* how a sandboxed command has an allowed command run with no sandbox (the command broker): OUTSIDE_COMMANDS.md
* the network proxies of the sandbox, the VMs and Docker (how they work, what protects against what, the direction decided, future work such as ssh): VM_DOCKER_PROXY_DESIGN.md

## How to build
* `make build-all`: after all code changes (runs `make build` + `make companion`)
    * the companion binary `build/ateam-linux-<arch>` (arch-suffixed — `arm64` on Apple Silicon) is needed for the `docker` / `docker-exec` runtime container modes, NOT for `make test-docker`, which builds ateam from source inside Docker-in-Docker

## How to test
* ateam testing requires to create and delete files, use ./test_data/
* `internal/tmuxctl` tests skip when tmux is unavailable

### Which target when
| When | Run |
|---|---|
| After every change | `make test` (about 20 s) |
| Before a commit | `make run-ci` (about 1.5 min: `make test-race`, then the checks) |
| After changes to a sandbox backend, the runner, containers, probes | the target of that area, below, on top of the two above |
| After extensive changes, before a release | `make test-thorough` (no API cost), then `make test-live` (a few cents); `make test-all` is both |

* a slow test or target goes in `test-race`, `test-thorough` or `test-live`, never in `make test`. Nothing may be covered by `make test` only: `make test-race` runs everything `make test` does, in full

### Always
* `make test`: the quick run, after every change. Every Go test, without the race detector and under `-short`; the package `cmd` runs in several processes side by side (`test/go-tests.sh`)
    * a test over a whole matrix of cases may keep to the main ones under `testing.Short()`; it must run in full without it
* `make test-race`: the same tests in full, under the race detector, about three times longer. `make check`, `make run-ci` and `make test-thorough` run this one, so a commit is still checked for races and for every case

### CLI Related / end-to-end testing
* `make test-cli`: slightly slower, run on most changes related to ateam's dealing with its environment or CLI interface

### Sandbox backends (nono, ateam-fence)
* `make test-sandbox` (or `test-sandbox-nono`, `test-sandbox-ateam-fence`): real launches of a probe under each sandbox backend, in a scratch project. Cannot run from an agent's sandbox (a sandbox does not nest): ask the owner after changes to `internal/sandboxpolicy/`, `cmd/sandbox_launch.go` or `cmd/sandbox_fence.go`. `SANDBOX_PROBE_DRY_RUN=1` only plans the launches and does run from an agent's sandbox
* `make test-sandbox-docker`: the ateam-fence probes on Linux, in a Debian container, as root. Runs from macOS and from an agent's sandbox (Docker is reachable there): use it after any change to the ateam-fence backend

* `make test-sandbox-many` (macOS) and `make test-sandbox-docker-many` (Linux container): the probes plus the suite "many" (how many matched paths each backend takes, up to 5,000). Minutes per backend, measured and not judged: run them only after changes to wildcard expansion or to how a backend receives its rules. The macOS one needs the owner's plain terminal. `make test-all` runs both

* `make test-sandbox-live`: real agent runs (a cheap model, a few cents) under nono and ateam-fence, in and outside a project: the sandbox holds for the agent's tools, an outside command is served and logged with its run, and the tools' processes are identified from outside. It cannot start from inside an agent's sandbox: an agent runs it only where the session's settings let exactly this command out of the sandbox, else asks the owner. Needs an API token (`ateam secret`). Run after changes to how sandboxed runs are started (`cmd/runner_setup.go`, `cmd/sandbox_*.go`, `internal/container/sandbox.go`) and to the command broker

* `make test-probe`: real runs of `ateam probe` (in place, compared with a profile, inside nono and ateam-fence, the active probe scripts, the Linux binary in a Debian container), outputs kept in `test_data/probe-runs/`. The sandbox launches and the browser need the owner's plain terminal; `make test-probe PROBE_RUNS="plain json compare linux"` runs from an agent's sandbox when it reaches Docker. Run after changes to `internal/sandboxprobe/`, `cmd/probe.go` or `defaults/probes/`
* adding a check to `ateam probe`: DEV.md, "Adding a probe"

### VMs (ateam vm)
* `make test-vm`: real runs of a profile's VM (`capability/docker-project`, `capability/docker-no-mounts`): its Docker reached from a sandboxed launch, its network held to the VM's hosts, the mount, the idle stop, the restart from a place and by `ateam-vm-up`. It starts Lima VMs, so it cannot run from an agent's sandbox: ask the owner after changes to `internal/vm/`, `cmd/vm.go`, `cmd/vm_launch.go` or the `vm` blocks of `defaults/`. Needs Lima, and QEMU on Linux; it runs with an ateam folder of its own (`~/.cache/ateam-vm-test/home`: your configuration is not read, your VMs are not touched), where the first run builds the image (minutes). Not part of `make test-all`
* `internal/vmproxy/` is the proxy of the sandbox and of the VMs (HTTP and SOCKS5 on one port). It is ateam's own code now, edited like any other: it was first copied from DevVM (MIT, `internal/vmproxy/LICENSE`), and there is no upstream to follow

### Dock Related
* `make test-docker`: any time you change agent, container, runner related code or dependencies, they run slower — when modifying `internal/runner/`, `internal/container/`, `cmd/runner_setup.go`, or `cmd/docker.go`, read `CONCURRENCY.md` first; violations cause SIGSEGVs under parallel workloads
* `make test-docker-live`: runs test-docker plus uses Anthropic API to do more end to end testing, run to be even more thorough

### Full regression run
* `make test-thorough`: every target above that costs nothing but time (`test-race`, `test-cli`, `test-sandbox-many`, `test-sandbox-docker-many`, `test-probe`, `test-docker`). It includes the sandbox and probe targets, so it cannot run from inside an agent's sandbox: ask the owner
* `make test-live`: the targets that run a real agent and call the API (`test-docker-live`, `test-sandbox-live`): a few cents, needs a token
* `make test-all`: `test-thorough`, then `test-live`. Run when making extensive changes

## How to check code quality
* `make check`: quick local health check — test-race + fmt-check + check-tidy + check-docs + lint
* `make run-ci`: full CI pipeline — `check` plus `vuln` and `deadcode`; run before commit (also referenced in the git section above)
* `make fmt`: auto-format with gofmt
* `make tidy`: `go mod tidy`
* no git hooks: nothing runs on its own at commit time. Run `make run-ci` yourself before a commit
