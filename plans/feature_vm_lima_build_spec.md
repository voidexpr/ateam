# Build spec: a Lima VM per project, with Docker and a filtering proxy

Status, 2026-12-09: **spec, to review with the owner; nothing built.**
It follows the investigation in `plans/feature_vm_docker_capability.md`
(the experiments, the tools compared, the reasons). That file says why;
this one says what to build, in what order, and what is left open.

What the experiments established, on macOS (Lima 2.2.1, `vz`) and Linux
(Lima 2.3.1, QEMU with KVM), with the scripts of
`plans/vm_docker_experiments/`:

- A Lima VM cloned from a reference VM, with folders shared read-only or
  writable, gives a Docker daemon behind a Unix socket on the host.
- Its network can be held to one port of the host, where a filtering
  proxy listens, by something the guest's root cannot change: a macOS
  sandbox around Lima's host process, QEMU's `restrict=on` on Linux.
- With the proxy named to Lima, to Docker's daemon and to the `docker`
  command, `make test-docker` passes in that VM, Makefile and Dockerfile
  unchanged, through eight allowed hosts.

## Goal of this build

An ateam profile can name a VM. A launch with such a profile has, for the
command it runs on the host (an agent, or an outside command's place):

- a Docker daemon of the project's own, reached through `DOCKER_HOST`;
- whose VM sees only the folders the profile lists;
- whose network is the profile's `domains`, enforced on the host, with a
  log of what was allowed and blocked.

The agent stays on the host. The VM is a tool the agent's commands use.

## Not in this build

- The agent running inside the VM (a container type `lima`): see the
  last section. A spec of its own.
- Secrets put into requests, the ssh agent of a project key, a
  Playwright VM. They come after, on the same proxy: its parts for them
  are copied in this build and left unconfigured.
- A transparent mode for tools that ignore proxy variables. They get no
  network, which is the safe failure.
- Overlay disks for clones on Linux: a clone is a full copy there for
  now.
- Tightening the macOS profile beyond the network (files), and Windows.

## Part 1: DevVM's proxy, copied into ateam

**What.** The packages of DevVM (`~/imports/devvm`, MIT, commit
`406ce535`) that make its proxy, copied as they are:

| From `internal/` | Lines | Role |
|---|---|---|
| `proxy` | 11,101 | The proxy: a broker and a sandboxed child |
| `daemon`, `landlock`, `redact`, `safefile`, `vmname` | 2,350 | What it imports |
| `leaktest`, `memnet` | 630 | For its tests |

- **Where:** `internal/vmproxy/` holding those folders under their
  names, with DevVM's `LICENSE` beside them and a `README.md` that names
  the commit and the rule below.
- **The rule: no edit but the import paths.** The copy can then be
  refreshed from a newer DevVM by one script
  (`scripts/sync-devvm-proxy.sh`: copy, rewrite the imports, run the
  tests). What ateam needs differently goes in ateam's own code around
  it. A change we cannot avoid is listed in that README, with why.
- **Kept, unconfigured:** the capture of agents' logins, the links
  between VMs, the ssh agent relay, secret substitution. **Kept and
  never configured:** the Nix cache, Cursor's parts, the company proxy.
  Nothing is stripped: a stripped copy cannot be refreshed.
- **Go version:** the code needs Go 1.27; ateam's `go.mod` says 1.26.5.
  It moves to 1.27 (owner to confirm: the companion build, the Docker
  test image `golang:1.26-alpine` and CI follow).
- **Tests:** the copied tests run in `make test`. Five read DevVM's
  release fixtures (`testdata/v0.1.0/...`): copy the fixtures too, or
  skip those five by name in the sync script. Checked in a scratch
  module on 2026-12-09: builds, vets, and its other tests pass.

**How ateam runs it.** The package's entry points are
`proxy.Main(ctx, args, IO)` (the broker, flag `-config FILE`) and
`proxy.ChildMain(args, IO)`. ateam adds two hidden commands that call
them, as DevVM has `_proxy` and `_proxy-child`, and one place that
writes the config:

| ateam writes | From |
|---|---|
| `Listen` | A free port on the loopback, kept for the VM |
| `Password` | Random per VM, in the config file (mode 600) and in the VM's proxy URL |
| `Policies` | One policy file, a rule per line, made from the profile's `domains` and `deny_domains` |
| `Log`, `ProxyLog` | Under the VM's state folder |
| `Lifeline` | The pid file of the VM's host process: the proxy ends with the VM |
| `IO.Seatbelt` | The `sandbox-exec` line for the child (DevVM's `internal/seatbelt/proxychild.go`, 131 lines, to adapt: it imports DevVM's paths) |
| `IO.Secret`, `IO.Capture` | nil in this build |

- The proxy is a process of its own, started by ateam before the VM and
  outliving the `ateam` command that started it (as the VM does).
- **Rules.** ateam's `domains` entries are hosts, `*.host`, `localhost`
  forms. The policy file's syntax is close (`host`, `*.host`,
  `host:port`, `!deny`). A small translation, with tests on every form
  ateam accepts; a form the proxy cannot express is an error at the
  launch, not a silent drop.
- **The log.** `ateam vm log [--follow] [--blocked]` prints the event
  log (JSON lines: host, port, allowed or blocked, the rule). The first
  use is building an allow list: run, read the blocked hosts, add them.

**Done when:** `go test ./internal/vmproxy/...` passes on macOS and
Linux; a hand-started `ateam _vmproxy -config FILE` allows and blocks as
its policy file says, with `curl -x`; the sync script reproduces the
tree from the DevVM checkout with no diff.

## Part 2: the VM

### Config

```hcl
# ~/.ateam/ateam.hcl, or a project's .ateam/ateam.hcl
vm "docker" {
  template = "docker-rootful"     # a Lima template, for the reference VM
  cpus     = 2
  memory   = 4                    # GiB
  disk     = 20                   # GiB, a ceiling: the disk grows as used
}

profile "tools/docker-vm" {
  vm     = "docker"               # this launch gets a clone of that VM
  mounts = ["./:w"]               # what the clone sees of the host; none by default
  domains = ["registry-1.docker.io", "auth.docker.io", "production.cloudfront.docker.com"]
}
```

- `vm "NAME"` declares a **reference VM**: built once from a Lima
  template (later: plus a provision script), kept stopped, never used
  directly.
- A profile's `vm = "NAME"` gives the launch a **project VM**: a clone
  of the reference, made at the first launch and kept. One per project
  and reference (its Lima name: `ateam-PROJECTID-NAME`, shortened to
  fit).
- `mounts`: host folders the clone sees, at the same path in the VM
  (a container's bind mount names a path of the daemon's machine).
  `:w` for writable, read-only otherwise. `./` is the folder granted to
  the launch. Nothing is mounted unless listed: `docker build` and
  `docker cp` need no mount.
- `domains` of the composed profile are the VM's allow list. A profile
  with `vm` and no `domains` gives a VM with no network.
- The launch gets `DOCKER_HOST` (the clone's socket), listed in the
  launch's sockets, and the Docker config folder of `tools/docker` with
  the proxy added to its `proxies` (so containers and builds use it).
  `tools/docker` and a `vm` are two ways to the same variable: a profile
  uses one.
- Meant for a place: `"make test-docker @ sandbox/ateam-fence/project,tools/docker-vm"`.

### Where things live

- One Lima home for ateam: `~/.ateam/lima` (`LIMA_HOME`), apart from the
  user's own Lima and Colima. Not under a project: Lima keeps sockets in
  an instance's folder and a socket path holds about 100 bytes; ateam
  checks the length and says so.
- Per VM, ateam's own state beside it (`~/.ateam/state/vm/NAME/`): the
  proxy's config, policy file and logs, the macOS profile, the record of
  the start.
- ateam needs `limactl` (2.2 or newer) on the host, and on Linux QEMU,
  KVM and `nc`. `ateam vm doctor`, or the first use, says what is
  missing. Lima is not bundled.

### Lifecycle

Driven through `limactl` only (no Lima library), from one package
(`internal/vm`), each step a command a person can read in the log.

| Step | What ateam runs |
|---|---|
| Reference VM missing | `limactl create --mount-none ... template:T`, a first start (it installs Docker, with the network open: the template's own steps), then stop |
| Project VM missing | `limactl clone REF CLONE --mount-only ...`; `chmod 750` on the clone's `sock` folder (Lima leaves it with no permission, 2.2.1 and 2.3.1); a fixed `ssh.localPort` chosen by ateam and recorded (Lima takes another one at each start otherwise, and the macOS profile names it) |
| Start | The proxy first; then `limactl start` confined (below), with the proxy variables in its environment; then Docker's daemon in the VM told the proxy (a systemd drop-in) |
| A launch that finds it running | Checks it still runs on the host process ateam started, confined; uses it |
| Mounts or domains changed | Domains: the policy file is rewritten, the proxy rereads it, no restart. Mounts: stop, `limactl edit`, start |
| `ateam vm stop`, `rm`, `ls` | Stop the VM and its proxy; delete the clone; list VMs with their state, size on disk and project |

- **Who stops it.** A VM outlives the launch (a start is 6 to 12 s, and
  Docker's cache is in it). It stops by `ateam vm stop`, or after an
  idle time (to decide; no default in the first version).
- **Concurrency.** Two launches of one project share its VM. Creating
  and starting are under a lock per VM (the pattern of
  `internal/container/prepare_guard.go`).

### Confinement

The whole point: the VM's network reaches the proxy and nothing else,
by a rule on the host.

- **macOS.** `limactl start` runs under `sandbox-exec` with a profile
  ateam writes per VM, of DevVM's shape: everything allowed, then
  outbound network denied but the sockets of the VM's Lima folder, the
  VM's ssh port and the proxy's port on the loopback; DNS service
  denied; binds held to the ssh port and those sockets. Lima's host
  process inherits it. Not through ateam-fence or nono: they close
  everything and open by rule, and Lima with Virtualization needs much
  that is not listed (tried, 2026-12-09).
- **Linux.** Lima is told (`QEMU_SYSTEM_<ARCH>`) to start QEMU through
  `ateam _vm-qemu`, which adds `restrict=on` and one `guestfwd` (to
  `192.168.5.4:3128`, carried to the proxy) to Lima's one user network,
  passes QEMU's own questions (`-netdev help`) through, and refuses any
  other shape of network arguments: QEMU never starts unrestricted.
- **The proxy's address in the VM:** `192.168.5.2:PORT` on macOS
  (Lima rewrites `127.0.0.1` itself), `192.168.5.4:3128` on Linux.
- **Fail closed.** After each start ateam records the host process it
  started and checks from the VM that a direct connection fails and one
  through the proxy to a blocked host is refused. A VM that fails the
  check is stopped and the launch fails. A VM started by hand with
  `limactl start` runs unconfined: ateam sees it is not on its recorded
  process and refuses to use it.

**Done when:** on macOS and on Linux, with a profile like the example,
`ateam run --profile sandbox/ateam-fence/project,dev/go
--outside-command "make test-docker @ sandbox/ateam-fence/project,tools/docker-vm"
-- make test-docker` passes from a clean state (no VM), and again with
the VM running; the checks of `lima-sandbox-check.sh` step 4 and
`lima-clone-mount-check.sh` hold against the VM ateam made (the Mac's
localhost closed, an unlisted host blocked and logged, a read-only mount
refused to root); `ateam vm log --blocked` names a host left out of
`domains`.

## Order of work

1. The proxy copied, its tests in `make test`, the sync script, Go 1.27.
2. The two hidden commands and the config writer; the `domains` to
   policy translation; `ateam vm log`. Tested alone, with `curl -x`.
3. `internal/vm`: the reference VM and the clone, with no confinement
   yet (Docker through the socket, mounts). `ateam vm ls/stop/rm`.
4. Confinement on macOS, with the start check.
5. Confinement on Linux, with the wrapper.
6. The `vm` attribute of a profile wired into a launch and a place:
   `DOCKER_HOST`, the socket, the Docker config with the proxy.
7. Docs (ISOLATION.md, CONFIG.md, COMMANDS.md), and a test target that
   needs the owner's terminal, as `make test-sandbox` does.

Each step ends with something that runs. Steps 1 and 2 are useful
without a VM later (a log of requests for host sandboxes).

## To decide (owner)

- Go 1.27 for the whole module.
- The names: the block `vm`, the attributes `vm` and `mounts`, the
  command `ateam vm`.
- Whether the reference VM's first start, which downloads and installs
  with the network open, is acceptable as it is (it runs Lima's template
  and Docker's install script, no project code), or is confined to a
  short allow list too.
- An idle stop, and its default.
- The fixtures of the five proxy tests: copied (2 MB of DevVM state
  files) or skipped.

## Later: a container type `lima` (the agent inside the VM)

Not this build. Sized here because the owner asked.

**It makes sense, and it is not too heavy.** A clone is instant on
macOS and a start takes 6 to 12 s; kept running per project it costs
its memory (2 to 4 GB), as a persistent Docker container does plus a
kernel. Against ateam's `docker` container mode it gives a real
boundary (a VM, not a shared kernel), the network allow list with its
log, and Docker inside without the host's socket.

**What it reuses.** Everything of this build: the reference VM, the
clone, the mounts, the confinement, the proxy.

**What it adds**, about the size of `docker_exec.go` (350 lines) plus
its tests:

| Piece | Note |
|---|---|
| `Run`: the agent's command through `limactl shell` (ssh) | Environment and working folder passed explicitly; ssh carries no environment by default |
| Stopping a run | An ssh session's end does not always kill the remote process: the same problem `docker exec` has, to solve the same way (a process group, a kill by pid) |
| The project mounted at its host path | `TranslatePath` is then the identity |
| The agent in the VM | Its CLI in the reference VM (a provision step); its login from ateam's shared Linux agent config, mounted, as for Docker |
| The ateam binary in the VM | The Linux companion binary, mounted read-only, as for Docker |
| Secrets | As for Docker today (environment); later the proxy's substitution, which is what makes this type worth more than `docker` |
| Detection inside | `ATEAM_IN_CONTAINER`, so that the agent's own sandbox settings follow `inside_container` |

**What is hard**: not the code, the upkeep of the reference VM (the
agents' CLIs change weekly), and making the allow list of an agent's own
traffic right (its API, its updates) without transparent mode.

**Estimate**: a few days once this build is done; a spec of its own
before, mostly about the reference VM's content and the agent's login.
