# Build spec: a Lima VM per project, with Docker and a filtering proxy

**Kept for its record of the experiments and the first build. The design
changed since: `plans/feature_vm_followups.md`, "Status", says what is
built today.**

Status, 2026-12-10: **built, steps 1 to 8 of "Order of work"** (see
"Build log" at the end, which records each step, what differs from this
spec, and the owner's real runs). `make test-vm` passes on macOS and on
Linux. What is left is under "Left after this build"
at the very end, and in full in `plans/feature_vm_followups.md`.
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
- **Tests:** the copied tests run in `make test`, but its fixture tests
  (`fixture_test.go`, `fixture_v010_test.go`, `TestFixtureHosts`). Those
  read the frozen state folders of DevVM's release 0.1.0 (2 MB under its
  `testdata/`) to check that a newer DevVM still reads what an older one
  wrote: its users' upgrades, nothing of ours. The sync script leaves
  the two files out and skips the third test by name. Owner, 2026-12-09:
  not imported. Checked in a scratch module the same day: builds, vets,
  and its other tests pass.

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

A `vm` is not a `container`. A container wraps the agent or the command
of a launch. A VM is a resource beside the launch, with a life of its
own: built, cloned, started, stopped, removed (owner, 2026-12-09; the
word may change, the split stays).

```hcl
# Built in (defaults/ateam.hcl); redeclare one in ~/.ateam/ateam.hcl to change it
vm "base" {
  template      = "ubuntu-lts"       # a Lima template
  cpus          = 2
  memory        = 4                  # GiB
  disk          = 20                 # GiB, a ceiling: the disk grows as used
  idle_stop     = "30m"
  build_domains = ["archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com"]
  provision     = ["vm/base.sh"]     # run in the VM, as root, while it is built
}

vm "docker" {
  from          = "base"             # built on base's image
  build_domains = ["download.docker.com"]
  provision     = ["vm/docker.sh"]
}

vm "playwright" {                    # later; shown for the layering
  from          = "base"
  build_domains = ["registry.npmjs.org", "playwright.azureedge.net"]
  provision     = ["vm/playwright.sh"]
}

# A profile uses one
profile "tools/docker-vm" {
  vm      = "docker"                 # this launch gets a clone of that VM
  mounts  = ["./:w"]                 # what the clone sees of the host; none by default
  domains = ["registry-1.docker.io", "auth.docker.io", "production.cloudfront.docker.com"]
}
```

**A `vm` block is a recipe for an image.**

- `template` starts from a Lima template; `from` starts from another
  `vm`'s image. One or the other. `from` chains: `playwright` is built
  on `base`, not on `docker`.
- `provision`: scripts run in the VM as root while the image is built,
  in order, by ateam (through `limactl shell`), not by Lima's own
  provisioning: ateam then decides their network. A path is relative to
  the file that declares the block; the built-in ones are embedded.
- `build_domains`: the hosts reachable **while the image is built**, and
  only then. A block's list adds to its parents': `docker` is built with
  Ubuntu's mirrors and Docker's repository. The build runs confined like
  any VM, through the same proxy, with that list. No open network at any
  point (owner, 2026-12-09); the list is in the block, so a default can
  be changed (a local mirror, another distribution).
- Sizes and `idle_stop` are inherited through `from` and can be set
  again.
- **An image is rebuilt when its recipe changes.** Its key is a hash of
  the parent's key, the template, the provision scripts' content and the
  build list. A changed `base` rebuilds `docker` and `playwright` at
  their next use. Old images stay until `ateam vm prune`; `ateam vm ls`
  shows them with their size.
- Built, an image is a stopped Lima VM that is never started again:
  project VMs are clones of it.

**A profile's `vm = "NAME"` gives the launch a project VM**: a clone of
that image, made at the first launch and kept. One per project and `vm`
name (its Lima name: `ateam-PROJECTID-NAME`, shortened to fit). When the
image was rebuilt since, ateam says so and keeps the old clone until
`ateam vm rm` (its Docker cache is in it).

- `mounts`: host folders the clone sees, at the same path in the VM
  (a container's bind mount names a path of the daemon's machine).
  `:w` for writable, read-only otherwise. `./` is the folder granted to
  the launch. Nothing is mounted unless listed: `docker build` and
  `docker cp` need no mount. Lists add up across `use`.
- `domains` of the composed profile are the VM's allow list while it
  runs. A profile with `vm` and no `domains` gives a VM with no network.
  They are the profile's, not the `vm` block's: two projects on the same
  image have each their list.
- The launch gets `DOCKER_HOST` (the clone's socket), listed in the
  launch's sockets, and the Docker config folder of `tools/docker` with
  the proxy added to its `proxies` (so containers and builds use it).
  `tools/docker` and a `vm` are two ways to the same variable: a profile
  uses one.
- Meant for a place: `"make test-docker @ sandbox/ateam-fence/project,tools/docker-vm"`.

**Idle stop.** A VM outlives the launch that started it: a start is 6
to 12 s, and it may hold what a session started (a database container).

- Each launch that uses a VM holds a lease on it (a file naming its
  process) until it ends.
- The VM's keeper (the ateam process that runs its proxy) stops the VM
  once it has had **no lease and no request through its proxy for
  `idle_stop`**. Default `"30m"`.
- `idle_stop = "0"` stops it when its last launch ends; `"never"` leaves
  it to `ateam vm stop`. Set in the `vm` block; a project's own
  `ateam.hcl` can redeclare it.
- Stopping loses nothing on disk: images, volumes and Docker's build
  cache are in the clone. It ends running containers.

**A stopped VM comes back by itself.**

- A launch whose profile names a VM starts it when it is stopped, before
  its command runs. Nothing to type.
- During a launch the VM does not idle out: the launch holds its lease.
  It can still be stopped under a session (`ateam vm stop` by hand, a
  crash, the machine's sleep). For that, `ateam vm up` is served by the
  launch's broker: typed inside the sandbox, it is run outside by ateam,
  for the VM of that launch only, and returns when Docker answers. ateam
  adds the entry itself when the profile has a `vm`, as it adds `ps` on
  macOS. `docker` failing with "cannot connect" is what tells the
  session; the launch's summary and the docs name the command.
- Later, if that proves clumsy: ateam owns the socket the launch sees
  and starts the VM at the first connection. More transparent, more code
  (a relay per connection). Not in this build.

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
| An image missing or out of date | From a template: `limactl create --mount-none ... template:T`. From another `vm`: `limactl clone` of its image. Then a confined start with the block's build list, the `provision` scripts run through `limactl shell`, and a stop |
| Project VM missing | `limactl clone REF CLONE --mount-only ...`; `chmod 750` on the clone's `sock` folder (Lima leaves it with no permission, 2.2.1 and 2.3.1); a fixed `ssh.localPort` chosen by ateam and recorded (Lima takes another one at each start otherwise, and the macOS profile names it) |
| Start | The proxy first; then `limactl start` confined (below), with the proxy variables in its environment; then Docker's daemon in the VM told the proxy (a systemd drop-in) |
| A launch that finds it running | Checks it still runs on the host process ateam started, confined; uses it |
| Mounts or domains changed | Domains: the policy file is rewritten, the proxy rereads it, no restart. Mounts: stop, `limactl edit`, start |
| `ateam vm stop`, `rm`, `ls` | Stop the VM and its proxy; delete the clone; list VMs with their state, size on disk and project |

- **Who stops it.** `ateam vm stop`, or its keeper after `idle_stop`
  (see Config).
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
3. `internal/vm`: the clone of an image made by hand, with no
   confinement yet (Docker through the socket, mounts).
   `ateam vm ls/stop/rm`.
4. Confinement on macOS, with the start check.
5. Confinement on Linux, with the wrapper.
6. Images: the `vm` blocks, `from`, `provision`, `build_domains`, the
   image key and the rebuild; the built-in `base` and `docker`.
7. The `vm` attribute of a profile wired into a launch and a place:
   `DOCKER_HOST`, the socket, the Docker config with the proxy; leases
   and the idle stop.
8. Docs (ISOLATION.md, CONFIG.md, COMMANDS.md), and a test target that
   needs the owner's terminal, as `make test-sandbox` does.

Each step ends with something that runs. Steps 1 and 2 are useful
without a VM later (a log of requests for host sandboxes).

## Decided (owner, 2026-12-09)

- Go 1.27 for the whole module.
- A `vm` block apart from `container`, for now: another life cycle.
  "Capability" was the other word considered.
- No open network while an image is built: a list in the block.
- Images layer through `from`.
- DevVM's fixture tests and files are not imported.
- A container type `lima` is for later; its section below stays as a
  note.

## To find out while building

- **Does a plain Ubuntu template boot and get provisioned with only
  Ubuntu's mirrors reachable?** Lima's own boot scripts may fetch
  packages (for a mount type, for its guest agent). The experiments
  built their VM with the network open, from Lima's `docker-rootful`
  template, which downloads Docker's install script. First thing of
  step 6: a confined first boot of the base, and the proxy's log of what
  it asked for. The base's `build_domains` default comes from that log.
- `apt` behind a proxy needs its own config line, and `sudo` drops the
  proxy variables: the provision runner sets both (DevVM does, in its
  guest script).
- The default `idle_stop` of 30 minutes is a guess, to adjust with use.
- Whether a rebuilt image should offer to move a project's clone onto it
  (losing its Docker cache), or leave that to `ateam vm rm`.

## Later: a container type `lima` (the agent inside the VM)

Not this build. Sized here because the owner asked.

**It makes sense, and it is not too heavy.** A clone is instant on
macOS and a start takes 6 to 12 s; kept running per project it costs
its memory (2 to 4 GB), as a persistent Docker container does plus a
kernel. Against ateam's `docker` container mode it gives a real
boundary (a VM, not a shared kernel), the network allow list with its
log, and Docker inside without the host's socket.

**What it reuses.** Everything of this build: the images, the clone, the
mounts, the confinement, the proxy. Its agents' CLIs would be one more
`vm` block built on `base`.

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

## Build log

**Step 1, 2026-12-09 (commit `00bfe93`).** `internal/vmproxy/`: DevVM's
proxy and seven packages, from commit `406ce535`, made by
`scripts/sync-devvm-proxy.sh`. Go 1.27 (`go.mod`, the Docker test image,
the race build image, `install.sh`). Lint and deadcode leave the folder
out. The script makes three changes: import paths, the fixture tests
left out, and a skip in `daemon`'s `TestDetach` where `ps` cannot run
(a macOS sandbox refuses it, and `make run-ci` in an agent's session runs
in one).

**Step 2, 2026-12-09.** `internal/vm`: the profile's entries turned into
the proxy's policy file (`PolicyText`), the proxy's config written for
the user alone with a password that survives a rewrite (`WriteProxy`),
and the macOS sandbox of the proxy's child (adapted from DevVM's
`internal/seatbelt`, which could not be copied: it imports DevVM's paths
and messages). Commands: `ateam vm proxy` (the proxy alone, in the
foreground), `ateam vm log`, and the hidden `_proxy-child` the broker
starts.

- Differences from the spec: the broker runs in the `ateam vm proxy`
  process for now; the detached `_vm-proxy` comes with the VM's start
  (step 4), where a proxy must outlive the command.
- `localhost` entries are refused for a VM: the proxy would have to dial
  this machine's loopback, and a client in the VM does not send
  `localhost` to a proxy. To design with the first need for it.
- Run by the owner in a plain terminal, macOS, 2026-12-10:
  `ateam vm proxy --domain example.com` starts its child
  `confined: full seatbelt` (the ateam binary runs under the child's
  profile); through it `https://example.com/` answers 200 and
  `http://www.google.com/` 403.
- Run from the agent's session (itself sandboxed), 2026-12-09: a request
  without the password gets 407, an unlisted host 403 with a `blocked`
  line. The child fell back to unconfined there, since `sandbox-exec`
  cannot nest.
- `ateam vm proxy` is a trial proxy with no name: it belongs to no VM.
  From step 3 a VM's proxy carries the VM's name, which is what
  `ateam vm log NAME` reads.
- **To decide:** DevVM's proxy starts its child unconfined, with a
  warning, when `sandbox-exec` fails. For a VM ateam should refuse
  instead (the proxy records how its child is confined, in
  `proxy.confined`, which ateam can read after the start).

**Step 3, 2026-12-10.** `internal/vm`: `Lima`, which drives `limactl` in
ateam's own Lima home (`~/.ateam/lima`): `Check` (limactl there, 2.2 or
newer, a home short enough for Lima's sockets), `List` (from
`limactl list --json`, a JSON object per line), `Clone` (with
`--mount-only` or `--mount-none`, the `chmod 750` of the clone's `sock`
folder, a fixed `ssh.localPort`), `Start`, `Stop`, `Delete`, and `Up`,
which clones when the VM is missing and starts it when stopped.
Commands: `ateam vm up NAME [--from VM] [--mount PATH[:w]]`, `ls`,
`stop`, `rm`.

- The VM to clone is made by hand with `limactl` for now (COMMANDS.md
  has the line): images are step 6.
- The clone's network is open, and `up` warns of it at each use:
  confinement is steps 4 and 5.
- A VM that exists keeps its mounts: changing them is `rm` then `up`.
  The spec's "stop, edit, start" on a change of mounts comes with the
  profile's `mounts` (step 7), where ateam knows what was asked before.
- No record of ateam's own beside the VM yet (which VM it was cloned
  from, for which project): it comes with the first thing that needs it,
  the proxy's files in step 4.
- Tested with a stand-in for `limactl` that records its command lines.
  Run from the agent's session against the real `limactl`: `ls` on an
  empty home, and the refusals.
- Run by the owner in a plain terminal, macOS, 2026-12-10, from a
  reference VM made by hand (`docker-rootful`, 49 s for its first
  start): `ateam vm up build --from docker-ref` clones and starts in
  6 s, `docker ps` answers through the printed `DOCKER_HOST`, `ls` shows
  both, `stop` and `rm` leave the reference alone.
- Seen in that run: limactl's progress is some forty lines a start. It
  is now shown only with `--verbose`; a failure carries its last lines.
  And Lima's defaults for a VM made by hand are 4 CPUs and a 100 GiB
  ceiling: the image step sets them from the `vm` block.

**Step 4, 2026-12-10.** `internal/vm`: `Machines.Up`, which starts a
stopped VM confined on macOS:

1. the proxy's config and policy written, a free port taken for it;
2. the VM told its proxy in its own Lima config (`.env`, with
   `.propagateProxyEnv = false`), as `http://devvm:PASSWORD@192.168.5.2:PORT`;
3. the sandbox profile written (`sandbox.sb`: outbound network denied but
   the sockets of the VM's Lima folder, its ssh port and the proxy's
   port; binds held to the ssh port and those sockets; DNS service
   denied);
4. the proxy started detached (`ateam _vm-proxy -config FILE`), its
   lifeline Lima's `ha.pid`, so it ends with the VM;
5. `sandbox-exec -f sandbox.sb limactl start`;
6. the pid of Lima's host process recorded (`started`);
7. Docker's daemon in the VM given the proxy (a systemd drop-in), and a
   Docker client config written for the host (`docker/config.json` with
   `proxies`, the user's plugins linked);
8. the check, from inside the VM: a connection without the proxy fails,
   and the proxy answers 403 for a host on no list.

Any failure from 5 on stops the VM and its proxy. A running VM is used
only when its `ha.pid` is the one recorded and its proxy is alive; new
hosts rewrite the policy file, which the proxy reads again.
`ateam vm up` gained `--domain`, `--deny-domain` and `--open`, and prints
`DOCKER_CONFIG` beside `DOCKER_HOST`.

- Differences from the spec: on Linux `up` refused a confined start and
  asked for `--open` until step 5. The proxy's port changes at each start
  of the VM (the VM is told again each time); its password does not.
- The password is on `limactl edit`'s command line for a moment (the
  `.env` expression): visible to the user's other processes, which can
  read the config file anyway. DevVM writes a stand-in and patches
  `lima.yaml` after: to do if it matters.
- Tested with stand-ins for `limactl`, the proxy's start and the guest's
  answers: the order of the calls, the profile, the fail-closed paths.
- A first real run failed: Lima's host process did not start under the
  profile (`listen udp4 127.0.0.1:0: bind: operation not permitted`).
  That is the listener of Lima's own DNS for the VM, which the
  experiments' profile, without `(deny network-bind)`, had let through.
  As DevVM does, the VM's config now also gets
  `.hostResolver.enabled = false`, `.dns = ["127.0.0.1"]` (names resolve
  in the proxy; the VM has no DNS of its own) and port-forward rules that
  publish no port of the guest on this machine, Docker's socket forward
  kept. The check tries a name and an address by number.
- **Run by the owner, macOS, 2026-12-10**:
  `ateam vm up build --domain ...` with the eight hosts of the
  experiments starts the VM "held to its proxy"; `make test-docker`
  through the printed `DOCKER_HOST` and `DOCKER_CONFIG` builds on
  `docker:default` and passes; `ateam vm log build --blocked` shows one
  line, the start check's own host. Seen: the first lookup of image
  metadata took 39 s in that run (5 s and less in the experiments): to
  watch.
- To tidy: the start check's request shows in the VM's log as a blocked
  host.

### Step 5, 2026-12-10: confinement on Linux

`internal/vm/qemu.go`. On Linux `ateam vm up` no longer asks for
`--open`: the same start as on macOS, with these differences.

- No sandbox around `limactl`. ateam writes `state/vm/NAME/qemu`, a
  two-line program (`exec ATEAM _vm-qemu REAL_QEMU 127.0.0.1:PORT "$@"`),
  and starts `limactl` with `QEMU_SYSTEM_<ARCH>` naming it. The real
  QEMU is the one that variable named already, else `qemu-system-<arch>`
  on the PATH.
- `ateam _vm-qemu` (hidden) adds
  `,restrict=on,guestfwd=tcp:192.168.5.4:3128-cmd:ATEAM _vm-pipe 127.0.0.1:PORT`
  to Lima's `-netdev user,id=net0,...` and becomes QEMU. Passed through
  unchanged: a run with no network and nothing to boot (`--version`),
  and one that asks for a list (`-netdev help`, `-device help`,
  `-machine help`, `-cpu help`, `-accel help`). Refused: any other
  `-netdev`, `-nic` or `-net`, a second network, a network that names
  `restrict=` or `guestfwd=` already, a machine with no network argument
  (QEMU would give it an open one).
- `ateam _vm-pipe ADDR` (hidden) carries one connection to the proxy,
  for a loopback address only: ateam itself in place of the `nc` of the
  experiment.
- The VM is told `http://devvm:PW@192.168.5.4:3128`.
- The start check also reads the command line of the running QEMU
  (`qemu.pid`, `/proc/PID/cmdline`) and wants `restrict=on` and the
  forward on it.
- Only a QEMU VM: another Lima driver on Linux is refused (`--open`).
- The paths of ateam, QEMU and the program must be plain (letters,
  digits, `_ . / + @ -`): they go on QEMU's command line unquoted. A
  path with a space is refused with that reason.
- Kept as on macOS: `hostResolver` off, `dns = ["127.0.0.1"]`, no guest
  port published. The experiment on Linux had left Lima's resolver on:
  this combination is first run by the owner's test below.
- **Found by the owner's run on macOS, 2026-12-10** (the Linux script,
  started on the Mac): the proxy's child ran unconfined since step 4,
  `none seatbelt check-failed` in `proxy.log`. The proxy checks at its
  start that its child cannot open the config (it holds the password);
  the child may read its logs' folder, and ateam had put the logs beside
  the config. The logs are now in `state/vm/NAME/logs/`. And ateam reads
  `proxy.confined` after the proxy listens: a child confined by nothing
  fails the start. Not yet run for real.
- **Run by the owner, 2026-12-10.** macOS, after the fix: `full
  seatbelt`. Linux (`meerdog`, Lima 2.3.1, QEMU 8.2.2, kernel 7.1), at
  6a55c61, before the fix: the VM starts "held to its proxy", QEMU runs
  with `restrict=on` and the `guestfwd` to `ateam _vm-pipe`, this
  machine's loopback and the internet give no answer without the proxy,
  `make test-docker` passes, one blocked line (the start check's). Lima's
  resolver off and `dns = ["127.0.0.1"]` work on QEMU.
- Seen in that Linux run: the proxy's child was `none unsupported`. On
  Linux the child confines itself (Landlock, seccomp) on every thread,
  which Go does only without cgo, and `make build` built with cgo.
  `make build` now sets `CGO_ENABLED=0` on Linux, and the refusal of an
  unconfined child says so.
- The next Linux run was refused, "none unsupported", with a build
  without cgo: ateam had read the `proxy.confined` of the VM's earlier
  proxy, before the new one wrote its own. The file is now removed
  before a proxy starts. In a Linux container the same build gives
  `partial landlock landlock-signals` (that kernel's Landlock).
- **Run by the owner, Linux, 2026-12-10, at abdf2ac**: `full landlock`,
  QEMU restricted, no answer without the proxy, `make test-docker` exit
  0. Step 5 is done on both systems. Seen in the blocked list:
  `api.snapcraft.io` (snapd in the VM asking for updates): harmless, and
  a reason for `base` to remove or quiet snapd later.
- Tested with stand-ins (the wrapper's argument rules, the start's
  environment, the written program, the failed check). `_vm-qemu` run by
  hand on macOS with `echo` as QEMU. Not run on Linux by me.

### Step 6, 2026-12-10: images

`internal/runtime/vm.go` (the `vm` block), `internal/vm/image.go` (the
build), `defaults/vm/base.sh` and `docker.sh`, `ateam vm build VM`,
`ateam vm up NAME --image VM`.

- A `vm` block layers like a container block: attribute by attribute,
  lists replace. Checked at load: one of `template` and `from`, a parent
  that exists, no cycle, a name of at most 16, `idle_stop`, script paths
  under the folder of the file that names them.
- An image is the Lima VM `img-NAME-KEY8`. The key hashes the parent's
  key, the template, the build hosts, and each script's name and
  content. Sizes are not in it.
- A layer: `limactl create --mount-none --containerd=none template:T`
  (or a clone of the layer before, then its cpus and memory), a fixed
  ssh port, the forward of `/var/run/docker.sock`, a confined start with
  the hosts of the chain so far, each script through
  `limactl shell NAME -- sudo env HTTP_PROXY=... sh -c 'exec sh -s >&2'`,
  a stop, then a `built` mark in ateam's state. A VM with no mark is a
  failed build: removed and made again at the next one.
- `--containerd=none`: Lima would fetch its own container engine at the
  first start, from a host process that is confined then.
- Differences from the spec:
  - A provision path is beside the file that sets `provision`, as
    written; the built-in ones are embedded.
  - `disk` is set at the template's layer only.
  - Every image gets the Docker socket forward, with or without Docker:
    simpler than a block attribute, to revisit with Playwright.
  - `idle_stop` is read and checked, not applied (step 7).
  - No `ateam vm prune` yet: `ateam vm rm img-...` by hand.
  - `--from` stays, for a VM made by hand.
- Tested with stand-ins: names follow the recipe, the order and content
  of the calls, a second build touches nothing, a changed script builds
  on the same base, a failed script leaves no mark.
- **Run by the owner, macOS, 2026-12-10**:
  `ateam vm up dk6 --image docker --domain ...` builds `img-base-8f2cb38f`
  then `img-docker-d83af898` with the network held (Lima's first boot of
  the template passes confined; `docker.sh` finds its packages), clones
  `dk6`, and `make test-docker` passes through it (Docker 29.10.2).
  On disk: base 2.7 GiB, docker 2.9 GiB. Linux: not run yet.

### Step 7, 2026-12-10: a profile's VM, leases, idle stop

`cmd/vm_launch.go` (the VM of a launch), `internal/vm/keeper.go` (leases
and the keeper), profile attributes `vm` and `mounts`, the built-in
profile `tools/docker-vm`.

- **Planned with no side effect.** A profile with `vm` gives the launch
  the Docker socket of its VM (a `sockets` entry), `DOCKER_HOST`,
  `DOCKER_CONFIG` (the config ateam writes for the VM, readable, its
  `buildx` folder writable). The names are computed: nothing is made by
  a dry run or `profile show`.
- **The VM's name**: the working folder's name (16 characters), six hex
  of its path's hash, the block: `myproject-1a2b3c-docker`. Not the
  project's id as the spec said: a launch outside a project has a VM
  too.
- **When it is made and started.**
  - The launch's own profile (`ateam run`, `shell`, `chat`, and the
    unattended runs): made and started before the command.
  - A place: made when the broker starts (a first build prints then),
    started when a command of the place runs, each time it is found
    stopped. So a place's VM comes back by itself after an idle stop.
- **Hosts**: the composed profile's `domains` and `deny_domains`, less
  the `localhost` entries (the command's alone). Rewritten at each use.
- **Mounts**: recorded when the VM is made. Other mounts later are
  refused with the command that removes the VM; the spec's
  stop-edit-start is not built.
- **Leases**: a file named by the pid of the ateam process of the
  launch. No release: a lease whose process is gone counts for nothing.
- **Keeper**: `ateam _vm-keeper NAME IDLE`, detached, started when a
  launch starts the VM. It looks every tenth of IDLE (2 to 30 s) and
  stops the VM after IDLE with no live lease and no request the proxy
  let through. Blocked requests do not count: a guest asks for updates
  for ever (`api.snapcraft.io` in the Linux run). It leaves when the VM
  is stopped or started again by someone else. Not the proxy process as
  the spec said: the proxy's code is DevVM's, unedited.
- A VM started again another way (`ateam vm up NAME`, `ateam-vm-up`)
  gets the keeper it had: the idle time is recorded beside the VM.
- **`ateam-vm-up`**, not `ateam vm up`, is what a session types: an
  outside command is typed by its first word, and a shim named `ateam`
  would stand in front of ateam itself inside the sandbox.
- `base.sh` installs `sshfs`: Lima shares a folder with a QEMU VM
  through it and would install it at the first start of a VM with a
  mount, when the package mirrors are no longer reachable. This renames
  the images: they are built again.
- Tested with stand-ins: the plan of a launch and of a place, the
  keeper's rules with a clock of the test's. Not run for real.
- **Run by the owner, macOS, 2026-12-10**:
  `ateam run --profile sandbox/ateam-fence/project,tools/docker-vm --domain ... -- make test-docker`
  rebuilds the two images (`sshfs` in base), clones
  `ateam-a9df8b-docker`, starts it with the working folder mounted, and
  `make test-docker` passes inside the sandbox through the VM's Docker.
  Not run yet: a place, the idle stop, `ateam-vm-up`, Linux.


### Step 8, 2026-12-10: docs, a test target, tidying

- `make test-vm` (`test/vm/run-vm-tests.sh`): real runs, from a plain
  terminal, in a scratch folder outside any project: the launch's
  Docker, the VM without its proxy, a container to a listed host and to
  another, the mount, the idle stop (10 s, set by a profile file), the
  restart by a place's command, and `ateam-vm-up` after a stop under a
  session. Not in `test-all`.
- `ateam vm prune [--dry-run]`: the images no `vm` block of the
  configuration builds any more.
- `ateam vm log` no longer lists the request of the start check
  (`--json` still has it).
- Docs: README (a feature line, Go 1.27), COMMANDS.md, CONFIG.md,
  ISOLATION.md (the profile), DEV.md ("VMs: where the pieces are"),
  CLAUDE.md (the test target).

- **Run by the owner, macOS, 2026-12-10**: `make test-vm`, all eight
  checks pass: the launch's Docker, no answer without the proxy, a
  listed host reached and another refused, the mount, the idle stop, the
  restart by a place's command, `ateam-vm-up` after a stop under a
  session.

- **Run by the owner, Linux, 2026-12-10, at 3bcd112**: `make test-vm`
  passes seven of eight: images, the mount (sshfs on QEMU), the idle
  stop and the restart by a place work on Linux. `ateam-vm-up` did not:
  `ateam vm up` ended well and Docker answered on the host, yet the
  session could not connect. On Linux a sandbox holds the file it was
  shown, not its path, and the socket of a VM started again is another
  file. The launch is now shown the socket's folder there
  (`lima/NAME/sock`, which holds nothing else). To run again.
- **minimon's `make build-all`, by the owner, macOS**: the Go builds
  and the pull pass; `docker build --platform linux/amd64` stops on
  "exec format error" in the arm64 VM. `docker.sh` now installs QEMU's
  user emulation and its binfmt registration (`qemu-user-binfmt`, or
  `qemu-user-static` and `binfmt-support` on older releases). This
  renames the `docker` image. To run again.

- **Run by the owner, 2026-12-10, at a4e4d29**: Linux, `make test-vm`:
  all eight checks pass. macOS, minimon's `make build build-all` under
  `tools/docker-vm`: passes, the `linux/amd64` build included.

- **Owner, 2026-12-10**: more runs of `ateam run`, `exec` and `chat`
  with a VM profile, on macOS: "things look ok".
- Beside this work, the same day: `--profile` takes a `.hcl` file for
  every command (716bb8a), and the profile `sandbox` is the short name
  of `sandbox/ateam-fence/project` (f15beb7).

### Left after this build

**The full list of open issues, and the design ideas discussed after
the build (profile blocks `docker {}` and `vm {}`, `limactl` for the
agent, one proxy for the sandbox and the VM), are in
`plans/feature_vm_followups.md`.** The list below is the short form.


- Changed mounts: refused today; stop, `limactl edit`, start is not
  built.
- The proxy's password is on `limactl edit`'s command line for a moment.
- The macOS profile of Lima's host process limits the network only.
- A clone is a full copy on Linux: overlay disks.
- `base` could quiet snapd, which asks for updates for ever.
- Every image forwards the Docker socket; a block attribute when a
  second kind of VM (Playwright) needs another one.
- `ateam vm doctor`: today the first use says what is missing.
- **To revisit before closing this work** (owner, 2026-12-10):
  - A list of hosts for the VM apart from the profile's: today the VM
    gets the composed profile's `domains`, the command's own list. A
    profile should be able to add hosts for the VM alone, or give it
    fewer.
  - Image management, to get through before this work is closed:
    sharing between VMs to save disk and start time (Lima's clones are
    used; read-only shares of common tools between VMs are not, nor a
    disk shared by the clones of one image on Linux), and what goes in
    which image. QEMU's user emulation is in the built-in `docker`
    image for now (owner, 2026-12-10): it could be an image of its own,
    or a shared read-only tool.
  - `limactl` as a tool of the agent, brokered to the VM of its launch:
    shell, stop and start, but no change to the VM's definition except
    to narrow it. To spec (the second goal: a whole VM as a capability).
- Later features, each its own spec: the `lima` container type (the
  agent inside the VM), secrets put in by the proxy (keyit, Touch ID),
  outbound ssh with a key the broker holds, a Playwright server VM.
