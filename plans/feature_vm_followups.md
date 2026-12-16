# VMs and Docker for a launch: where it stands, what is open, what comes next

Written 2026-12-10, at commit f15beb7, so that nothing of the discussion
is lost. Three parts: the state of what is built, the list of open
issues, and the design ideas discussed with the owner and not built.

- What was built, step by step, with every real run:
  `plans/feature_vm_lima_build_spec.md` ("Build log").
- Why Lima, why DevVM's proxy, the experiments:
  `plans/feature_vm_docker_capability.md`.
- Where the code is: DEV.md, "VMs: where the pieces are".

## Status, 2026-12-16: read this first

**This section says what is built and what is not.** The sections below
keep the discussions and the decisions as they were written; where they
say "not built", "today" or "open", this section wins.

Built, and run for real on macOS and on Linux (`meerdog`):

| What | Commit | Where it is described |
|---|---|---|
| The VM design made simpler (I4): a `Driver` interface with Lima behind it, `create_template` or `clone_image`, one image a block, `vm "NAME" {}` in a profile, names optional, VMs kept running | 0dd1119, 782bc07 | CONFIG.md "VMs", COMMANDS.md "`ateam vm`" |
| One proxy for the sandbox and for VMs, HTTP and SOCKS5 on one port (I2). Its code is ateam's own | 49ec2d9 | `VM_DOCKER_PROXY_DESIGN.md`, section 13 |
| fence starts no proxy of its own when ateam's runs | 8035752, fence 33bd3e2 | the same |
| A command in the VM: `ateam vm exec`, `ateam-vm-exec` from a session; a skill file that tells the agent (Claude Code, Codex) | b0e60dc | COMMANDS.md |
| `ateam vm prune`; a port, an address or a range in a command's `domains` (ateam-fence); a deny covers every port | cc6f57e | CONFIG.md "Network rules" |
| `profile show` and `--dry-run` by sections, `--launch`, `--full`; `chat --no-clipboard`; `capability/clipboard` (macOS; on Linux by the sandbox probes in a container) | eeaca86, a784541 | COMMANDS.md "`ateam profile`" |

Built, run for real on macOS only:

- **Single ports of localhost on macOS under ateam-fence**: a host no
  longer opens localhost; `localhost:PORT` and `listen` open that port
  alone (26c6ed7).
- **`config_dir` followed by the agent profiles** (42e807f) and **`@ current`
  with flags for an outside command** (f011fcb).

Built, and not run for real:

- `clone_image`, `ateam vm rebuild`, and `ateam vm prune` beyond its
  `--dry-run`: unit tests only.
- Whether Codex reads the skill in `.agents/skills`.

Limits of what is built:

- One VM a launch. A profile with two `vm` blocks is refused; the
  configuration already holds a list.
- fence's own proxies still run for a command with no host (they refuse
  everything) and for `domains = ["*"]` (every host, no log).
- nono: names only in `domains`, all of localhost with any host.
- On Linux a name found only in `/etc/hosts` is not reached through the
  proxy.
- The proxy cannot tell a SOCKS client why it was refused: the log does.

Not built, in no agreed order but the first:

| What | State |
|---|---|
| **Profiles for the owner's projects**, with Playwright (item f) | next; the owner is testing the minimon one |
| ssh through the proxy (I3, item g) | put off. The proxy side works (`github.com:22` in `domains`); missing: a small command of ateam's as `ProxyCommand` |
| `.ateam` protected from a VM that mounts the project (I1) | put off: the important state has to leave that folder first. Accepted and documented |
| Plain "proxy" names in the code in place of "devvm" | planned: `plans/feature_vm_impl_plan.md`, "Later cleanup" |
| **The ways out an allowed host leaves** (registries, Google's storage, GitHub): finer filtering in the proxy, by package manager | listed and planned: `plans/feature_egress_escape_hatches.md`. Until then, more of the coding and testing moves to VMs (owner, 2026-12-16) |
| Tests on a random localhost port, on macOS | not planned: a VM, or the tests alone with localhost. What macOS allows, and why the proxy cannot help: `plans/feature_sandbox_tests_random_port.md` |
| Faster, more flexible VMs: folders shared read-only, a maintenance VM, overlay disks on Linux (item d) | not started |
| Secrets put in by the proxy | last, by the owner's order |
| The files of Lima's host processes (open issue 1) | not done, on purpose |

## 0. Priorities and order (owner, 2026-12-11)

**"What is next" is answered here.** A critical review of the same day
(section 4) goes against parts of this plan: its table "Where the
review goes against the plan" must be settled before the order below is
taken as it is. Decided already from it: **SOCKS comes back**, in
ateam's proxy.

### Decided, to implement (built but for I1 and I3: see "Status")

**How it is built: `plans/feature_vm_impl_plan.md`** (the steps, their
order, what "done" is for each).

| # | What | Where it is described |
|---|---|---|
| I1 | **Put off, 2026-12-14** (after this work; it needs the important state moved out of `.ateam`). For now accepted and documented: a VM that mounts the project mounts `.ateam` too. ~~A check of `.ateam` around a sandboxed command~~, on the model of the git check: what `.ateam` is (folder or link, inode, target) and the content of the configuration in it, compared after the command; a change is said, with a copy. Not the database nor the logs | Section 4, "A check to add" |
| I2 | **One proxy that does HTTP and SOCKS**, for the sandbox and for a VM; fence's own proxy gone, not kept as a pass-through. A SOCKS listener in ateam's proxy with fence's feature set if it ports cheaply; a way for fence to use a proxy it does not start | Section 4, row 4 and R3.7 |
| I4 | **The simpler VM design**: drivers in Go, `create_template` and `clone_image`, a base image rebuilt when its definition changes, `ateam vm rebuild`, names optional in a folder, `ateam proxy run`, a VM kept running by default | "The simpler VM design", below |
| I3 | **Document ssh through the proxy**: `GIT_SSH_COMMAND` with a `ProxyCommand` for git, a `ProxyCommand` for plain ssh. The ssh agent that shows only allowed keys comes later | Section 4, answer 4; `VM_DOCKER_PROXY_DESIGN.md`, section 10 |

Decided and done as documentation only: what a VM opens again inside a
mount (ISOLATION.md). Optional, not planned: `.ateam` outside the
project behind a link; file rules around Lima with reverse-sshfs.

### The simpler VM design (decided 2026-12-14; built, 782bc07)

The answer to "can the VM design be made simpler, as `container {}`
was". It replaces ateam's own recipe language (`from`, `provision`, the
chain of images and their keys, the script runner).

**A driver per VM technology, in Go, linked into ateam.** No shell hook
and no JSON contract: more robust.

- The driver: make the VM exist with its mounts (create or clone), start
  it with its network held (through ateam's proxy, or by the
  technology's own means), run a command in it, stop it, remove it, and
  say where its Docker socket is and how it sees the host.
- ateam's core, the same for every driver: the proxy; the root setup
  when a VM comes up (the forwarder, Docker's proxy), a Go function that
  runs commands in the VM through the driver; the start check; idle
  stop and leases; the launch's wiring (`DOCKER_HOST`, start on use).
- The Lima driver is today's code moved behind that interface.
- Docker is not a driver: the Lima driver with a template ateam ships.

**A `vm` block, for the Lima driver:**

```hcl
vm "docker" {
  driver        = "lima"
  idle_stop     = "30m"
  build_domains = ["archive.ubuntu.com", "download.docker.com"]

  # Lima's own format. ateam adds the mounts and the network settings
  # itself, in each VM cloned from this.
  create_template = <<-EOF
    base: template:_images/ubuntu-lts
    cpus: 2
    memory: 4GiB
    provision:
    - mode: system
      script: |
        ...
  EOF
}

vm "my-tools" {
  driver      = "lima"
  clone_image = "tools-reference"   # a stopped VM made outside ateam
}
```

- **`create_template`** (optional): a fragment of a Lima template, as
  text in `ateam.hcl`, where it is read in an audit. ateam makes a base
  image from it when there is none: created, started once with its
  network held to `build_domains`, Lima running the template's own
  scripts, stopped. Sizes are the template's.
- **`build_domains`**: the hosts reachable while that base image is
  built, and only then.
- **`clone_image`** (instead): the name of a stopped VM in ateam's Lima
  home, made by the owner by any means. It gives a VM built outside
  ateam to a sandbox. Nothing is built, so no `build_domains`.
- **Every VM a launch uses is a clone**, of the base image or of
  `clone_image`. Mounts and network settings go in the clone alone.
- **A changed definition is seen** (a hash of the template and of the
  build hosts): a new base image is built at the next use, and the
  block's former base image is removed (a clone has its own disk).
- **A VM that exists is kept** when the definition changes: speed, and
  no loss of data (Docker's images, cache and volumes are in it). ateam
  says it is from an older definition, and `ateam vm rm NAME` gets the
  new one.
- **`ateam vm rebuild VM`** builds the base image again with no change
  of definition (system updates).
- Not offered: a free `limactl` command line for the creation. The
  template says as much and is read in one place.
- Lima's own scripts run at each boot: they must leave when their work
  is done. After the first boot the network is the profile's.
- A VM given by `clone_image` may lack the three programs of
  transparent mode; ateam then tells containers the proxy the old way.
  A change of the VM that `clone_image` names is not seen.

**Mounts and hosts are a VM's arguments: two places for them** (owner,
2026-12-14). The owner's rule for a capability: one that takes no
argument is a profile (`capability/...`); one that takes arguments
needs a block, which a `capability/...` profile can then package.

- **The top-level block is the definition and its defaults**: what the
  VM is made from, and the mounts and hosts every use of it gets.
- **A block inside a profile is one use of it**: it names the
  definition and adds its own mounts and hosts. A profile's block adds
  to the definition's lists; across `use`, blocks of one name add up.
- **A VM reaches the hosts written for it, and no other**: not the
  `domains` of the profile, which are the command's. (Today a VM takes
  the command's list, the agent's API hosts included.)
- `mounts` and `domains` as plain profile attributes for the VM go
  away.

```hcl
vm "docker" {
  driver               = "lima"
  export_docker_socket = true
  domains = ["registry-1.docker.io", "auth.docker.io", "production.cloudfront.docker.com"]
  create_template = <<-EOF
    ...
  EOF
}

profile "capability/docker" {
  vm "docker" {}
}

profile "myproject" {
  use = ["sandbox", "dev/go"]
  vm "docker" {
    mounts  = ["./src"]
    domains = ["deb.debian.org"]
  }
}
```

- **`export_docker_socket = true`** (the name can be shortened if it
  stays as explicit): this VM has Docker, and ateam wires it. It tells
  the daemon its proxy, forwards the VM's Docker socket to this machine
  and gives the launch `DOCKER_HOST` and `DOCKER_CONFIG`. Without it a
  VM is a plain Linux machine and the launch gets no Docker variable.
  The template still has to install Docker. It ends "every image
  forwards the Docker socket" (open issue 16).
- **The name of a `vm` block has no meaning to ateam.** `vm "docker"` is
  a block like another; `vm "my-docker"` with another template works
  the same.
- **Left aside: `use` between top-level blocks**
  (`vm "project-docker" { use = "docker" ... }`). A profile's block
  covers the case, and a second way to inherit is more to explain and
  to audit. To take up again if a definition must be made from another.
- What `capability/docker` mounts by default: nothing. A project lists
  its own mounts (the working folder mounted whole opens `.git` and
  `.ateam`: ISOLATION.md).
- The machine's own Docker daemon (`tools/docker` today) gets a name
  that says its danger, `capability/docker-host-danger` or the like.

**A VM as a capability for an agent (the second goal), made simpler**
(owner, 2026-12-14). No handling of `limactl` by ateam:

- ateam gives the agent one VM, made and checked by ateam.
- Inside it the agent installs and runs what it wants, Lima or QEMU
  included: the VMs it makes there are inside the first one, whose
  mounts and proxy hold all of them.
- On this machine, `limactl` typed in the agent's sandbox fails by
  itself: the sandbox reaches neither Lima's folder nor the hypervisor.
- What ateam adds: a way into the VM, an outside command
  (`ateam-vm-exec CMD...`) beside `ateam-vm-up`; and a way to tell the
  agent, a skill put in the project's `.claude` (the owner's idea) or a
  paragraph added to the agent's system prompt, which writes no file in
  the project. Not chosen.
- Not checked: VMs inside a VM on a Mac (hardware help for it needs a
  recent Apple chip and system; without it they run by emulation,
  slowly); that their network goes through the first VM's forwarder.
- This replaces both approaches of `plans/feature_vm_limactl_spec.md`.

**A VM keeps running by default.** `idle_stop` is "never" unless a
block sets a duration; the keeper runs only then. A launch that ends
never stops its VM. A VM stops by `ateam vm stop`, or by its keeper
after `idle_stop` with no launch using it and nothing let through its
proxy. A place's command, or `ateam-vm-up`, starts it again.

**No name needed in a folder.** In every `ateam vm` command the name is
optional:

| Typed in `foobar/` | Means |
|---|---|
| `ateam vm stop` | the VMs of this folder |
| `ateam vm stop docker` | this folder's VM of the block `docker` |
| `ateam vm stop foobar-1a2b3c-docker` | that VM, from anywhere |
| `ateam vm stop --all` | the VMs of every folder |

The same for `up`, `rm`, `log`, `rebuild`. `ateam vm ls` lists this
folder's VMs first and marks them.

**Commands.**

| Command | State |
|---|---|
| `ateam vm up`, `stop`, `rm`, `ls`, `log` | kept |
| `ateam vm rebuild VM` | new: builds a base image again, also ahead of its first use |
| `ateam vm build` | dropped: a base image is built at its first use, and `rebuild` builds ahead |
| `ateam vm prune` | dropped: a block's former base image is removed when the new one is built; `ateam vm rm NAME` for the rest |
| `ateam vm proxy` | moved to **`ateam proxy run`**, beside `ateam proxy logs`: one proxy alone, in the foreground, to try a list of hosts. It is not a VM's |

**What a driver must do to hold a VM's network, written in the
interface.** A VM reaches one thing, the port of its proxy, by a rule on
the host that root in the VM cannot change. The driver's documentation
must say how its technology does it, as the Lima driver does:

- macOS: Lima's own start command, run under a profile file ateam
  writes for the VM. Everything allowed, the network closed but the
  VM's ssh port, the sockets of its Lima folder and its proxy's port:

  ```
  /usr/bin/sandbox-exec -f ~/.ateam/state/vm/NAME/sandbox.sb \
    limactl start --tty=false --timeout 5m NAME
  ```

- Linux: Lima's own start command, with one variable that names a
  program of ateam's to start QEMU through:

  ```
  QEMU_SYSTEM_X86_64=~/.ateam/state/vm/NAME/qemu \
    limactl start --tty=false --timeout 5m NAME
  ```

  That program is two lines, written at each start
  (`exec ATEAM _vm-qemu /usr/bin/qemu-system-x86_64 127.0.0.1:PORT "$@"`).
  It adds to the one network argument Lima writes for QEMU
  `restrict=on` (the VM cut off from everything) and
  `guestfwd=tcp:192.168.5.4:3128-cmd:ATEAM _vm-pipe 127.0.0.1:PORT`
  (one address in the VM that leads to its proxy), then becomes QEMU.
  A network shape it does not know is refused: QEMU is not started.
  Network only: neither does anything about files.

- Whatever the driver, ateam's core checks it from inside the VM at
  each start (a connection by number fails, a host on no list is
  refused by the proxy) and stops a VM that fails.

Settled for this design: where `mounts` and `domains` go (above).

The owner's priorities, in order:

1. HTTP allow and deny (the proxy): one implementation, built
   (`VM_DOCKER_PROXY_DESIGN.md`, section 11).
2. Docker as a capability of a profile.
3. A whole VM as a capability.
4. VMs faster and more flexible: Lima clones, folders shared read-only
   between VMs, a maintenance VM pattern.

Then, before going further: **a profile (`.hcl`) for each of the owner's
projects, tested until it is solid**, with the refactoring that shows
up. That will need the Playwright work (a Playwright server held to
some hosts, with a log): it is part of that step, not optional.

The order of work agreed on 2026-12-11:

| # | What | State |
|---|---|---|
| a | The small items: `ateam proxy logs -f`; `ateam vm log` with no name in a project; a line at the end of a launch for what was refused; snapd removed in `base`; changed mounts applied, not refused | built 2026-12-11; `make test-vm` passes on macOS at be611b1 (the idle stop, the VM log, snapd gone); mounts change and `-f` not run for real |
| b | The forwarder in the VM (design doc, sections 5 and 12): containers and the Docker client need no proxy setting | built 2026-12-11 with DevVM's transparent mode; `make test-vm` passes on macOS at be611b1; Linux not run yet |
| c | `limactl` brokered to the VM of a launch (3.2): needs a short spec first. May run beside b | after a |
| d | Image management: overlay disks on Linux, read-only shares between VMs, what goes in which image | after b and c |
| e | A design session: the `docker {}` and `vm {}` blocks, with Playwright and ssh in view | later, with the owner |
| f | Profiles for all the owner's projects; Playwright | after the priorities above |
| g | ssh through the proxy and the broker (design doc, section 10) | after all of the above |

**What a VM sees of this machine** (owner, 2026-12-11; the reason this
work was started: never the home folder by default):

- Closed by default, and a mount only where a profile lists it, is
  enough for now. No further check on what a profile lists: the `.hcl`
  file is the place of audit and of power.
- Documented in ISOLATION.md, "What a VM sees of this machine": the
  default, a container's bind mount of a folder that is not listed (an
  empty folder, no error), named volumes (in the VM's disk), a link
  made in the VM.
- **Not done, on purpose**: restricting the files of Lima's own host
  processes. They run as the user; a guest that took one over through a
  bug of Lima or of the hypervisor would have the user's files. Lima
  does not start under ateam-fence (tried 2026-12-09). Two ways if it is
  ever wanted: on macOS, the profile ateam already puts around Lima's
  host process, extended to deny the home folder but Lima's own folder,
  its download cache and the VM's mounts; on Linux, the same for QEMU
  through ateam's wrapper.
- **To keep in mind**: the owner's use is chat agents in sandboxes on
  one machine. Nothing ateam starts may be a local service they could
  reach each other through. What listens today for a VM: Lima's ssh
  port (wants Lima's key, in `~/.ateam/lima/_config`, closed to
  sandboxes) and the proxy's port (wants its password). The Docker
  socket is a file under `~/.ateam/lima`, closed to sandboxes. No port
  of a guest is published. How Lima shares a folder: virtiofs on macOS
  (the hypervisor's), and on Linux **9p** over virtio (QEMU's own:
  checked on `meerdog`, 2026-12-11, `type 9p (ro,...,trans=virtio)`).
  Neither is a file server on a port; no sftp is involved. So `sshfs`
  in `base.sh`, installed on the guess that Lima used it with QEMU, is
  not needed: to remove at the next change of that script (it renames
  the images).
- The word for it: a command **uses** a VM; it does not control it.
  ateam controls it (makes it, starts it, decides what it sees). What a
  VM mounts is visible to whatever runs in it, so to the command that
  uses it. With a place, only the place's commands use the VM, not the
  session.

For the naming pass (with the design session, e):

- `tools/docker`, the machine's own daemon, gets a name that says its
  danger (`tools/docker-fullaccess-danger`); `tools/docker-vm` is the
  reasonable one. Renamed once, with the `capability/...` names.
- `vm = "docker"` misleads: it names a recipe. Ideas: `vm_image =
  "lima-docker"`, or `vm = "docker-in-vm"`. Not settled.
- Variables (`{{PROJECT_FULL_PATH}}`...) in `mounts`, and in most
  profile fields in general, through the resolver container fields use:
  one resolver, not a second.

Decided the same day:

- **Command-line arguments are not secret.** Assume any process can
  read them, whatever `ps` shows: no experiment needed. The rule "no
  secret on a command line" is a requirement, not a precaution.
- ssh waits (g): sandboxed commands have none since SOCKS was given up.
  (SOCKS comes back: section 4, row 4.)

Run for real since the proxy takeover (44f2a3b, 1d9be60):

- macOS: `make test-sandbox-ateam-fence`, `make test-vm`: pass.
- Linux (`meerdog`): `make test-vm` at 1d9be60: all eight checks pass;
  at 821bfaa, with transparent mode: all nine pass.
- An agent under the new proxy, macOS: `ateam exec "run: make
  build-all ..." --profile ../minimon_sandbox.hcl --model sonnet` in
  minimon: the agent ran, the VM was started for it, both CPUs built.

## 1. State (as of 2026-12-10: see "Status" above for today)

**Goal 1, Docker for a launch through a Lima VM: built, and run for real
on macOS and Linux.**

A profile with `vm = "docker"` (the built-in `tools/docker-vm`) gives
the command of a launch, or of a place, the Docker daemon of a VM of its
own:

- one VM per working folder and `vm` block, named
  `FOLDER-HASH-BLOCK`, a clone of an image ateam builds from a recipe
  (`vm` blocks: `base`, `docker`);
- the VM sees only the profile's `mounts`;
- the VM, its containers and its builds reach only the profile's
  `domains`, through a proxy, by a rule on the host that root in the VM
  cannot change (macOS: a sandbox on Lima's host process; Linux: QEMU's
  `restrict=on`);
- made and started by itself, stopped when unused (`idle_stop`),
  started again when a place's command runs or by `ateam-vm-up`;
- `ateam vm up|build|ls|stop|rm|prune|log|proxy`.

Run for real:

| What | macOS | Linux |
|---|---|---|
| `make test-vm` (8 checks) | pass | pass |
| `make test-docker` of ateam under `ateam run` with the VM | pass | pass (by script, step 5) |
| minimon `make build build-all`, both CPUs | pass | not run |
| `ateam run`, `exec`, `chat` with a VM profile | owner: "things look ok" | not run |

**Goal 2, a whole VM as a capability for an agent: half.** Any `vm`
block gives a Linux machine with the same policies. Only Docker is
wired to the launch (`DOCKER_HOST`): there is no way yet for the agent
to run a command in its VM.

Done beside the VM work, same day:

- `--profile` takes a `.hcl` file by path for every command (716bb8a).
- Profile `sandbox`: the short name of `sandbox/ateam-fence/project`
  (f15beb7).
- `ateam init` lowercases the name taken from the folder (38ed68d).

## 2. Open issues (written 2026-12-10, marked 2026-12-16)

Settled since: 2 (the password goes into the VM's config by a file
write), 4 (a VM has its own list), 5 (changed mounts are applied), 6
(names are optional; a launch says what was refused), 10 (snapd
removed), 11 (a VM is kept unless its block sets `idle_stop`), 16
(`export_docker_socket`), 17 (the template sets the disk), 18 (a way
into the launch's VM in place of `limactl`). Still open: 1, 3, 7, 8, 9,
12 to 15, 19 to 22.

Safety:

1. **macOS: the sandbox of Lima's host process limits the network
   only.** A guest that took over that process would read and write the
   user's files. To tighten.
2. **The proxy's password is on `limactl edit`'s command line** for a
   moment at each start, and in the VM's Docker config that a launch
   reads.
3. **A project's own `.ateam/ateam.hcl` can redeclare a `vm` block**
   (scripts, `build_domains`). The scripts run in a VM only, and the
   hosts open only that VM's build. Same trust as a project's profiles;
   to keep in mind.

Behaviour:

4. **One list of hosts for the command and for its VM.** The VM gets the
   composed profile's `domains` (less `localhost`). With `exec` and
   `chat` that includes the agent's API hosts. See 3.1.
5. **Changed mounts are refused**, with the `ateam vm rm` to run; the
   VM's Docker cache goes with it. Stop, `limactl edit`, start is not
   built.
6. **`ateam vm log` needs the VM's name.** In a project it could be the
   folder's VM. A launch does not say how many hosts its VM was refused.
7. **Allowed requests are always logged**, and the log
   (`network.jsonl`) is not known to be rotated: to check.
8. **A place cannot name a profile file** (`"... @ ./file.hcl"`) unless
   the file is also given with `--profile`.
9. **Sub-runs of `ateam code`** get a profile file's path as typed: a
   relative path relies on the same folder.
10. **snapd in `base`** asks for updates for ever (`api.snapcraft.io` in
    every VM's blocked list). Quiet it or remove it.
11. **A VM started by `ateam vm up` by hand has no idle stop**, unless a
    launch gave it one before.
12. **No `ateam vm doctor`**: the first use says what is missing
    (limactl, QEMU on Linux, a cgo build on Linux).

Disk and time (image management, to get through before this work is
closed, owner 2026-12-10):

13. **A clone is a full copy on Linux** (instant and shared on macOS):
    overlay disks.
14. **No sharing between VMs**: Lima can share folders read-only; common
    tools could be one read-only share instead of a copy in each image.
15. **What goes in which image.** QEMU's user emulation (builds for
    another CPU) is in the built-in `docker` image for now; it could be
    an image of its own or a shared tool.
16. **Every image forwards the Docker socket**, with or without Docker:
    a block attribute once a second kind of VM needs another socket.
17. **`disk` is set at the template's layer only.**

Not built, each its own spec:

18. `limactl` as a tool of the agent (3.2).
19. The `lima` container type: the agent itself inside the VM.
20. Secrets put in by the proxy (keyit, Touch ID): the command never
    sees them.
21. Outbound ssh with a key the broker holds (an agent of that key
    alone).
22. A Playwright server VM, held to some hosts, with a log.

## 3. Ideas discussed, not built

### 3.1 `docker {}` and `vm {}` blocks in a profile (owner's proposal)

Today a profile says `vm = "docker"`, `mounts = [...]`, and the VM takes
the profile's `domains`. The owner's proposal: a block states the
capability and carries its own policy.

```hcl
profile "myproject" {
  use = ["sandbox", "dev/go"]      // tools/docker-vm no longer needed

  docker {}                        // Docker, in a VM of the project's own
  docker { domains = [...] }       // with its own list of hosts

  vm { kind = "lima" }             // a whole VM for this project
  vm {
    kind    = "lima"
    domains = [...]                // a list for the VM alone
  }
}
```

- `docker {}` is the clearer capability: "this profile may use Docker".
  ateam adds what `tools/docker-vm` adds today.
- `vm {}` gives a VM (goal 2).

To settle (Claude's suggestions, not decided):

- **The name `vm` is taken twice.** Top-level `vm "docker" { ... }` is
  an image recipe, and a profile's `vm = "docker"` names one. A profile
  block could name the recipe: `vm { image = "base" }`, `kind = "lima"`
  being the default and only kind.
- **What `domains` in the block means.** Suggested: no `domains` in the
  block, the VM gets the profile's list (today's behaviour); `domains`
  in the block replaces it for the VM, so what the VM reaches is written
  in one place; `deny_domains` in the block removes hosts for the VM
  only. The alternative, "adds to the profile's", is shorter to write
  and harder to audit.
- **`docker {}` and `vm {}` together**: one VM per launch is simpler
  (`docker {}` = `vm { image = "docker" }` plus `DOCKER_HOST`). Two VMs
  double disk and start time.
- **`mounts` moves into the block.** `tools/docker-vm` stays as a
  built-in profile that holds `docker {}`.
- Later, `docker { daemon = "host" }` could be today's `tools/docker`
  (the machine's daemon): one capability, two strengths.
- Across `use`: the blocks merge attribute by attribute, lists add up.

### 3.2 `limactl` for the agent, brokered (owner's proposal)

Agents know `limactl`. Expose it as a tool whose command lines the
broker serves for the VM of the launch only: `shell`, `stop`, `start`,
maybe `copy`. It must not change the VM's definition (mounts, network,
sizes), or only narrow it. A restart from inside the session should be
possible.

- The base exists: `ateam-vm-up` is an outside command ateam adds, bound
  to one VM.
- To design: which `limactl` verbs, how the VM's name is forced
  (the agent types `limactl shell default`?), `LIMA_HOME`, and how a
  start stays a confined start (it must go through ateam, not
  `limactl start`: a VM started by `limactl` alone is not confined, and
  ateam refuses to use it).
- The smallest first step: one outside command that runs a command line
  in the launch's VM.

### 3.3 One proxy (owner's direction)

**Continued in `VM_DOCKER_PROXY_DESIGN.md`, at the repository's root**:
the reference for the proxies, with the decisions taken after this was
written (one implementation, a proxy per entity, SOCKS given up, ssh as
future work). What follows is the first reading.

Today there are two proxies, and the owner does not want two.

| | The sandboxed command | The VM |
|---|---|---|
| Whose | fence's (the library, the owner's fork), inside `ateam fence-exec` | DevVM's, copied in `internal/vmproxy`, one process per VM |
| Protocols | HTTP proxy and SOCKS5 | HTTP proxy (CONNECT for the rest) |
| Rules | fence's `allowedDomains`, `deniedDomains` | DevVM's policy file (`host`, `*.host`, `host:port`, `!deny`) |
| Log | none kept by ateam (fence can log refusals: its "monitor" mode, not turned on) | every decision, `~/.ateam/state/vm/NAME/logs/network.jsonl`; `ateam vm log NAME` |
| Lives | as long as the command | as long as the VM (its lifeline is Lima's host process) |

Both get the same `domains` today and match them each their way: not
compared rule by rule.

The owner's model: **a launch has a command broker and a proxy.** The
proxy is the one taken from DevVM; the sandbox and the VM both go
through it. Later, a proxy per VM or per Docker.

What was found (2026-12-10, reading the fence fork and the proxy):

- **fence can hand its traffic to another proxy as it is**:
  `network.upstreamProxy` with `defaultAction = "proxy"` sends what its
  own lists do not decide to an upstream HTTP proxy. With empty lists,
  everything HTTP goes to ateam's proxy, which decides and logs. fence
  stays in place as the piece that holds the command to one port.
- **Two things do not fit yet**:
  - fence's CONNECT to the upstream sends no credentials, and ateam's
    proxy wants its password: a small change in the fork (or a proxy
    without a password on a port only that sandbox reaches).
  - fence's SOCKS side has no upstream: what goes through SOCKS (plain
    TCP, tools that use `ALL_PROXY`) would still be decided by fence
    alone, with its own list and no log. To decide: keep that list in
    fence, or close SOCKS.
- **The proxy is not shared-ready**: one config is one name, one
  password, one policy, one log. Its events do not say who asked (the
  command or the VM), and its life is tied to one process (the lifeline
  file). A launch-level proxy needs a lifeline of the launch, and either
  one policy for both clients or two listeners.
- **Who may reach it**: it listens on the loopback, behind a password
  in the proxy URL. A sandbox of another project reaches a loopback
  port only if its rules allow it; on macOS a profile that allows
  local outbound allows every local port, so the password is what keeps
  another project out. A proxy per launch, with its own password, keeps
  that.
- **Logs today**: only the VM's proxy logs, per VM, under
  `~/.ateam/state/vm/NAME/logs/` (`network.jsonl`: decisions;
  `proxy.log`: the proxy's own messages). Read with
  `ateam vm log NAME [--blocked] [-f] [--json]`, while it runs and
  after. A launch-level proxy needs a log per launch and a command that
  finds it without a VM's name (`ateam proxy log`, or the run's own
  record for an unattended run).

Not decided: the order (proxy first, or the blocks of 3.1 first), and
what the policy of a shared proxy is when the command and its VM are
meant to have different lists (3.1).

## 4. Critical review (2026-12-11), merged from `plans/feature_vm_critic.md`

A side discussion between the owner and Claude, written at commit
1d9be60: the doubt that ateam builds a lot around VMs and proxies that
another project may do already. Merged here whole, so that there is one
file. Its sections are numbered R1 to R7 (its own numbers, with an R).
**Nothing in it is built.** Where it goes against the plan of section 0
is listed first.

What was read for it: the plans, the commit log, `internal/vm/confine.go`,
`internal/vm/seatbelt.go`, `internal/vm/qemu.go` (start),
`cmd/vm_launch.go` (mounts), `internal/vmproxy/guest/transparent.sh`
(header). The VM code was not reviewed line by line. Airlock was not
tried. Also used: `plans/agent-vm-shortlist.md` (the owner's survey of
VM tools) and, outside the repository, the owner's research on network
proxies (Airlock, smolvm, DevVM, OpenShell, OpenSandbox, sing-box).

### Where the review goes against the plan (to settle with the owner)

| # | The plan (section 0, and what is built) | The review | State |
|---|---|---|---|
| 1 | Mounts: no check on what a profile lists; "closed by default and explicit mounts is enough" (owner, 2026-12-11) | R2.2 names a hole and R3.1 proposes a check first: `tools/docker-vm` mounts `./:w`, so through Docker the command writes `.git/hooks`, `.git/config` and the sealed `.ateam`, and reads what its `read_filter` excludes in the working folder. R2.3: a place does not keep the mounts from a session that can edit the Makefile it runs | **Open.** To check first: whether the git check ateam runs around a launch sees a hook written through Docker |
| 2 | Lima's host processes: documented, nothing done | R3.2: confine them for files, second in its order | Open |
| 3 | Images built from `vm` blocks (step 6), idle stop with a keeper and leases (step 7), `ateam vm build, ls, stop, prune, proxy`; item d (image management) next | R3.3: drop the recipes (an image is a Lima template or a VM the owner made), drop idle stop unless memory proves it needed, keep `up`, `rm`, `log`. Item d and open issues 13 to 17 fall away. To keep in mind: transparent mode needs `dnsmasq`, `socat` and `nft` in the image, which `base.sh` installs today | Open; "owner agrees with the direction" |
| 4 | SOCKS given up (`VM_DOCKER_PROXY_DESIGN.md`, 8.2) | R3.7: a SOCKS5 listener in ateam's proxy | **Decided by the owner, 2026-12-11: add SOCKS**, with fence's feature set if it ports cheaply. See below |
| 5 | `limactl` for an agent: a brokered filter, one VM, no change of its definition (`plans/feature_vm_limactl_spec.md`, set aside) | R3.5: `limactl` in a sandbox profile of its own; the agent makes any VM it wants and all are held | Open. Lima starts under ateam's own profile on macOS (network only), not under ateam-fence or nono; on Linux a `limactl` left to itself starts QEMU without ateam's wrapper |
| 6 | Profile shape: `docker {}` and `vm { kind }` blocks (3.1), then the owner's lean to `capability/...` profiles with variables, blocks last | R3.4: two tiers, `docker {}` and `vm { up = "COMMAND" }` for any tool, with `network = "ateam"` or `"own"` | Open: three shapes for the design session (e) |
| 7 | ssh: an agent socket served by the broker, through the proxy (design doc, section 10); last in the order (g) | R3.7: SOCKS covers ssh; R5: ssh as an outside command with a fixed list of command lines, "stricter than an ssh agent, and built already" | Open. Note: `ssh` does not use `ALL_PROXY`; with SOCKS it still needs a `ProxyCommand` |
| 8 | Order: c `limactl`, d images, e design session, f profiles for every project with Playwright, g ssh | R6: mount check, Lima's files, simplify, SOCKS, secrets, then the `vm` block and `limactl`. R3.9: Playwright waits for the secrets | Open |
| 9 | "No local change to the copy beyond the sync script" (R3.6) | Built since: the user of a proxy URL renamed to `ateam` by the sync script, in the proxy and its log redaction (about 35 places). Mechanical, but more than import paths | To judge |
| 10 | The `lima` container type, later (open issue 19) | R3.3: not built, a VM tool's job. R5b: the owner's attended work may move to VM workspaces without ateam | Lowers issue 19; may lower the priority of `chat` with a VM |

**SOCKS: the rules decided (owner, 2026-12-14).** The same proxy and the
same behaviour for a sandboxed command and for a VM. Built beside the
VM refactoring (I4) and joined after.

- **An entry of the list may be an address**, with or without a port:
  `192.168.1.10:5432`, `10.0.0.5`, `localhost:5432`. A request to an
  address is allowed when the list writes that address, and refused
  otherwise. (First decided the other way, "an address is refused";
  changed the same day: a machine of the local network is a real use.)
- **A name that resolves to a loopback, private or link-local address
  is refused**, allowed name or not. A local machine is reached by an
  entry that writes its address.
  - The refusal must say why, in the error the client gets and in the
    log: the name, the address it resolved to, that a name is never
    followed to a local address, and the entry to write instead
    (`192.168.1.10:PORT`).
- To write in the user docs:
  - The caveat of an address entry: an address is not a site. Allowing
    one allows whatever answers there; behind a CDN many sites share
    one address, so the entry lets all of them through.
  - Why a name is not followed to a local address: it is the classic
    way around a list (DNS rebinding). An allowed, harmless-looking
    name is made to resolve to `127.0.0.1` or to a machine of the local
    network, and the request lands on a service that was never listed.
  - A client that hands the proxy the name (`socks5h`,
    `CONNECT name:port`) is judged by that name.

**The owner's answers to the table (2026-12-11, later the same day):**

1. **Mounts: reopened.** `.git` and `.ateam` are devastating examples;
   "explicit mounts are enough" does not stand. What to do is being
   worked out: see "Mounts and the working folder" below.
2. A place does not keep a mount from the session: agreed. ISOLATION.md
   to correct.
3. **Simplify, as was done for `container {}`**, which began with life
   cycle hooks and was made simpler for the better: to discuss. Image
   management does not become less important: cloning an existing image
   instead of starting fresh is wanted; where an image is built is not
   clear yet.
4. **One proxy for the sandbox and the VM, which does HTTP and SOCKS.**
   fence's own proxy is meant to be gone, not kept as a pass-through.
   ssh: to document now (`GIT_SSH_COMMAND` with a `ProxyCommand` for
   git, a `ProxyCommand` for plain ssh); an ssh agent that shows only
   the allowed keys comes later, after proxy, Lima and Docker land.
5. `limactl` in a sandbox of its own: folded into
   `plans/feature_vm_limactl_spec.md`. Worth it on macOS alone, for
   agents to do Linux experiments.
6. Profile shape: more options to investigate and decide on.
7. ssh decisions: later; then whether several approaches are warranted.
8. **Order: the review's (R6), with secrets last**: the mount check,
   (Lima's files: see 10), simplify, SOCKS, the `vm` block and
   `limactl`, secrets.
9. The rename of the proxy URL's user in the copy: nothing to decide.
10. Confining Lima's host processes for files: not "cannot". Lima does
    not start under ateam-fence; ateam's own profile around it could
    deny files too, untried. Left undone for now.

### Mounts and the working folder (open, 2026-12-11)

The problem: a VM that mounts the working folder writable lets the
command that uses the VM write `.git/hooks`, `.git/config` and `.ateam`
through a container, and read what its `read_filter` excludes there.
The sandbox's own rules do not apply to what the VM does.

Facts:

- **Lima mounts whole folders.** No exclusion, no partial mount. Several
  folders can be listed.
- **Nothing inside the VM holds against its root.** A read-only mount
  laid over `.git` inside a writable one can be unmounted by root in
  the VM, and a container can be privileged. What protects a file must
  be on the host.
- `docker build` and `docker cp` need no mount: the `docker` command
  sends and fetches the files, under the launch's sandbox.

Ways, to choose from:

| | What | Protects | Costs |
|---|---|---|---|
| A | `tools/docker-vm` mounts nothing by default | Everything, for a build | A `docker run -v $PWD:...` sees an empty folder until a mount is listed |
| B | A check: a mount is refused when it holds a path the launch's rules keep read-only (for a writable mount) or closed (for any mount). The message names the path | `.git`, `.ateam`, excluded files | The working folder of a git repository cannot be mounted whole and writable; subfolders are listed instead (`./src`, `./dist:w`) |
| C | B, with a way to say "I know": a marked entry that the launch summary shows as a risk | The audit: the risk is written in the profile | Nothing is enforced for that entry |
| D | A copy: ateam mounts a scratch copy of the folder without the protected paths, and brings back chosen outputs | Everything | New machinery: what is copied back, when; two trees to keep in step |
| E | Host-side masking, Linux: QEMU started in a mount namespace where the protected paths are read-only or absent | `.git`, `.ateam`, exclusions, with the folder mounted whole | Linux only; ateam's QEMU wrapper grows |
| F | Host-side masking, macOS: the sandbox profile around Lima's host process denies writes to the protected paths | The same | **Tried 2026-12-11: it does not work with virtiofs** (below) |

**Option F, run by the owner on macOS, 2026-12-11**
(`plans/vm_docker_experiments/mount-mask-check.sh`, Lima 2.2.1, `vz`,
virtiofs). Lima started under a profile of `(allow default)` and three
lines: no write under `PROJECT/.git`, no read and no write under
`PROJECT/.ateam`. As root in the VM, every one of these was done, and
was on the Mac after: a `.git/hooks/pre-commit` written, a line added to
`.git/config`, `.ateam/state.txt` read, `.ateam` listed, a file written
in it, `.ateam` renamed and replaced by a folder of the VM's.

- So with virtiofs the shared folder is not served by Lima's host
  process or a child of it: Apple's Virtualization service does it, and
  a profile around Lima does not reach that process. **No file rule of
  ateam's protects a part of a virtiofs mount on macOS.** (The network
  is another matter: the VM's traffic does pass through Lima's process,
  which is why its profile holds the network.)
- One variant left to try, same script with
  `MOUNT_TYPE=reverse-sshfs`: Lima then serves the folder itself, by a
  program it starts on the Mac (`sftp-server`, over the VM's ssh
  connection, no port), which is a child of Lima's host process and so
  under the profile. Slower than virtiofs. **Run once, 2026-12-11:
  it shows nothing yet.** The folder was not mounted in the VM at all:
  the control (a read and a write in `src/`) failed with "No such file
  or directory", so the refusals of `.git` and `.ateam` are not the
  profile's doing. Why the mount did not come up is not known. The
  script now checks the mount first, prints what Lima said about it,
  and takes `NO_PROFILE=1` to tell a mount that fails by itself from one
  the profile breaks.
- **Run twice more, with and without the profile: the same.** The
  mount fails in the guest by itself: `fusermount3: mount failed:
  Permission denied`. Lima did start its file server on the Mac
  (`/usr/libexec/sftp-server -e -d PROJECT`); it is the guest that
  refuses to mount. So reverse-sshfs does not work with ateam's `base`
  image (Ubuntu 26.04) as it is, whatever the profile. A guess, not
  checked: the guest's AppArmor profile of `fusermount3` refuses a mount
  point under `/Users`. The script takes `FUSE_FIX=1` to try with that
  profile turned off in the guest. 
- **Run with `FUSE_FIX=1`, 2026-12-11: it works.** The guest does have
  an AppArmor profile named `fusermount3`; with it turned off the
  folder mounts (`type fuse.sshfs`). Then, Lima started under
  `(allow default)` and the three file rules, as root in the VM:
  - the control passes: a file of `src/` read, one written, and it is
    on the Mac after;
  - every protected path is refused: no hook written in `.git/hooks`,
    `.git/config` not changed (one line, as before), `.ateam/state.txt`
    not read, `.ateam` not listed, nothing written in it, not replaced.
  - Nothing of it is on the Mac after.
- **So on macOS a profile around Lima can mask parts of a mount, when
  the mount is reverse-sshfs**: the folder is then served by a program
  Lima starts itself (`/usr/libexec/sftp-server`), a child of the
  process under the profile. With virtiofs it cannot.
- **Run again with more ways, 2026-12-11: all refused.** A rename of
  `.ateam` and of `.git/hooks` asked for directly, a removal of
  `.ateam/state.txt`, a read of it through a link made in `src/`, a
  hard link of it into `src/`: each "Permission denied", and nothing of
  them on the Mac after. `.git/config` stays readable, as meant.
- What it would take in ateam: mounts as reverse-sshfs on macOS; the
  guest's AppArmor profile of fusermount3 turned off or widened in the
  `base` image (no loss: the guest's root can do it anyway, and the
  rule that counts is on the host); the file rules of Lima's profile
  written from the launch's own rules for what lies inside each mount.
  Costs: sshfs is slower than virtiofs (not measured); the image
  changes.
- Linux is another case: the folder is served by QEMU (9p). The like of
  it there is option E, not tried.
- Not to confuse with the attempt of 2026-12-09: there Lima was started
  under `sandbox/ateam-fence/project`, a profile that denies everything
  first, and it stopped on two sysctl reads that profile refuses. That
  was not pursued and says nothing about files.

**Option G, the owner's (2026-12-11): `.ateam` out of the project, a
link in its place.**

```
cd myproject/
mv .ateam ../.myproject.ateam
ln -sf ../.myproject.ateam .ateam
```

- What it gives, on both systems, with virtiofs and no change to the
  image: the VM does not see what is in `.ateam`. The link points
  outside the mount, and such a link is not readable in the VM (seen in
  the experiment of 2026-12-09). No read of the database or of other
  agents' logs, no write in them.
- What it does not give by itself: **the link is an entry of the
  mounted folder.** The VM can remove it and put a folder of its own
  named `.ateam` there, with its own `ateam.hcl`. ateam would then read
  a config the VM wrote. So ateam must know where a project's `.ateam`
  really is, from its own registry, and refuse a `.ateam` that is not
  the link it expects.
- To look at: `ateam.hcl` is the project's config, kept with the
  project in git; outside the folder it is no longer versioned with it,
  and a link to a path outside the repository means nothing in another
  checkout. The sandbox's rules for `.ateam` follow the real path, which
  is then outside the working folder. Where the folder goes (beside the
  project, or under `~/.ateam`).
- It protects `.ateam` only: `.git` stays writable through the VM
  (accepted by the owner: it allows `git commit`), and a file the
  `read_filter` excludes in the working folder stays readable through
  it.

**Decided by the owner, 2026-12-11:** moving `.ateam` out is
**optional**, for when the added isolation is wanted. For now the
behaviour is **documented** (ISOLATION.md, "What a VM sees of this
machine": a VM opens again, inside a mount, what the sandbox closes,
`.git` and `.ateam` first). The file rules around Lima (F with
reverse-sshfs) are kept as a result, not built.

**A check to add (the owner's idea: notice that `.ateam` changed during
a run).** ateam has the like of it for git already (`cmd/gitcheck.go`):
around every sandboxed command it records `.git/config` and
`.git/hooks`, compares them after, says what changed, keeps a copy and
ends with exit code 3. The same for `.ateam`:

- what `.ateam` is: a folder or a link, its inode, a link's target. A
  change is the replacement the link approach is open to;
- the content of what ateam reads as configuration there (`ateam.hcl`,
  the profiles, the filters): an inode alone does not change when a
  file inside a folder is rewritten;
- not the database and the logs: ateam writes them itself during a run.

Limits: it finds a change, it does not prevent one; and a container left
running in a VM that outlives the launch can write after the check. A
record kept outside the project, compared at ateam's next start, would
cover that. Not built.

**The two ways that work, side by side:**

| | G: `.ateam` outside, a link | F with reverse-sshfs: file rules around Lima |
|---|---|---|
| Protects | `.ateam`, when ateam checks the link | Any path of a mount, by the launch's own rules: `.ateam`, `.git/hooks`, excluded files |
| macOS | yes | yes (run 2026-12-11) |
| Linux | yes | no: there QEMU serves the folder (option E, not tried) |
| Speed of the shared folder | unchanged | sshfs, slower (not measured) |
| The VM image | unchanged | the guest's AppArmor profile of fusermount3 turned off |
| Work in ateam | where a project's `.ateam` is, and a check of the link | the mount type, the profile's file rules from the launch's rules |

**SOCKS, as decided (row 4).** The owner changed his mind: ateam's proxy
gets SOCKS. What is known for the cheapest way:

- fence's SOCKS proxy still runs inside `ateam fence-exec` for every
  sandboxed command. Since the takeover its list is empty, so it refuses
  everything.
- R3.7 wants a listener of ateam's that calls the copied policy. A
  cheaper way to look at first: fence's SOCKS proxy keeps listening and
  opens each connection through ateam's proxy (`CONNECT name:port`, with
  the credentials), as its HTTP side does since the fork's last change.
  The rules and the log are then ateam's, the code a few lines in the
  fork. A request by address would be judged by ateam's proxy like any
  other, which needs a rule that names it.
- A host with no port is ports 443 and 80 for ateam's proxy: another
  port must be written (`github.com:22`).
- Not checked: what ateam's proxy answers for an address, a local one
  included (R3.7's proposal on local addresses is not decided).

### R1. Three things, not two

The owner's framing was "workspace" and "agent environment". Sharper
with three:

| | What | Whose |
|---|---|---|
| **Workspace** | Where a person works with agents, attended | ateam for a native one (`shell`, `chat`, `code`, outside commands); a VM tool (DevVM or another) for one where the agent lives inside the VM |
| **Launch sandbox** | A native process under an OS sandbox | ateam's core. macOS builds force it |
| **Capability** | Something a sandboxed launch is given: Docker in a VM, an outside command, later ssh, a browser | ateam. No VM tool does this |

- A native attended workspace is a use ateam should embrace (owner):
  native build and execution, fine-grained rules through outside
  commands. DevVM cannot do that.
- The test for a new feature: if it only makes sense with the agent
  inside the VM, it is a workspace feature of a VM tool, not ateam's.

### R2. Findings in today's code

#### R2.1 What a Lima VM can touch

- **The guest** sees the profile's `mounts` and nothing else of the
  host (`--mount-only`, `--mount-none`).
- **Lima's host process on macOS** runs under `(allow default)` with
  the network closed (`internal/vm/confine.go`). The whole home is open
  to it. Known: follow-up item 1.
- **On Linux**, no file confinement of QEMU was found in `internal/vm`.
  Only its network is held (`restrict=on`).

#### R2.2 Mounts go around the profile's file rules (a hole)

`cmd/vm_launch.go` parses `mounts` and hands them to Lima. They are not
checked against the read and write filters.

- The command of a launch that has the VM's Docker is root in that VM
  (`VM_DOCKER_PROXY_DESIGN.md`, section 3).
- So it reaches every file of a mount: `docker run -v PATH:/x ...`.
- The built-in `tools/docker-vm` mounts `./:w`: the working folder,
  writable.
- Result: a file the `read_filter` excludes in the working folder is
  readable through Docker. `.git/hooks`, `.git/config` and the sealed
  `.ateam`, which the sandbox keeps read-only, are writable through
  Docker.

#### R2.3 Anything mounted is reachable by whatever runs an editable file

The owner's statement, confirmed, with one addition.

- Giving Docker only to an outside command
  (`"make test-docker @ ...,tools/docker-vm"`) keeps the socket away
  from the rest of the session.
- It does not keep the mounts away: the session can edit the Makefile,
  a Dockerfile, a test script or a compose file, and the outside
  command then runs it against the VM.
- A mount is closed to the session only when the outside command has a
  fixed command line **and** runs no file the session can write.
  `make ANYTHING` in a writable project never meets that.
- The addition: this matters only for what the mount gives **beyond**
  the launch's own rules. A mount that holds nothing the command could
  not already read or write gives it nothing new. So the practical
  rule is on the mount, not on the command line (R3.1).
- The same holds for the network: a VM that reaches more hosts than
  the command gives the command those hosts.

#### R2.4 What the VM's network filtering does today

A correction to an assumption made in the discussion: a VM is not open
for tools that ignore proxy settings. Transparent mode came with the
copy of DevVM's proxy and ateam turns it on (`setupTransparent`,
`internal/vm/machines.go`).

- A resolver in the guest answers every name with one stand-in
  address. No DNS query leaves the VM.
- The guest's firewall sends connections to that address, on ports 80,
  443 and the ports the allow rules name (34 at most), to the proxy.
- The proxy reads the host name from the first bytes of the connection
  (the TLS server name, the HTTP `Host`) and judges it like any other
  request.
- Everything else is refused. None of the guest's side is the
  boundary: the host holds the VM to its proxy's one port.

So for HTTP and TLS the VM is closed by default and filtered by name,
without proxy settings. This is stricter than a list of resolved
addresses: two sites behind one CDN address are told apart.

What it cannot do:

- A protocol with no name in its first bytes: ssh, a database's own
  protocol, plain TCP.
- UDP, ICMP.
- More than 34 ports.

That is the real gap against smolvm and Airlock, which judge every
connection at the network layer (smolvm by resolved address, Airlock by
a synthetic address per name).

### R3. Decisions and proposals

#### R3.1 Check mounts against the launch's policy (proposed, first)

`Policy.Access` (added with `ateam filter access`) answers what a path
gets. For each mount:

- refuse a mount the command could not read;
- refuse a writable mount that holds a read-only or an excluded path.

Lima cannot leave a subpath out of a mount. The working folder would
then be mounted read-only, or as the subfolders a build needs, or the
build copies its context (`docker build` and `docker cp` need no
mount). To design: what `tools/docker-vm` mounts by default once
`./:w` is refused in a git repository.

#### R3.2 Confine Lima's host process for files (proposed)

Follow-up item 1, on both systems. On macOS a profile that reads and
writes the VM's Lima folder and the mounts, not the home.

#### R3.3 Simplify the VM code (owner agrees with the direction)

The same move as for containers, where start, stop and suspend were
replaced by one "make sure it is up" command.

| Today | Proposed |
|---|---|
| Image recipes: `vm` blocks with `from`, scripts, `build_domains`; `ateam vm build` | An image is a Lima template, or an existing instance to clone. The owner builds reference VMs; ateam ships one template for Docker. Drops follow-up items 3, 10, 13 to 17 |
| Idle stop: a keeper process and leases | Removed unless memory use proves it is needed. A VM is up when asked for, and stopped by the user |
| `ateam vm up, build, ls, stop, rm, prune, log, proxy` | `up`, `rm`, `log`. `limactl` does the rest |
| The `lima` container type (agent inside the VM), follow-up item 19 | Not built: a workspace, a VM tool's job |

Kept: the confinement of the VM's network, the proxy, `DOCKER_HOST`.
Docker stays first class: many projects need it.

Not checked: how much of `internal/vm/machines.go` (636 lines),
`keeper.go` (243) and `image.go` (175) each row removes.

#### R3.4 The `vm {}` block: two tiers (owner: "seems ok")

- **`docker {}`**: Lima, enforced and tested by ateam.
- **`vm { up = "COMMAND" }`**: any tool (smolvm, DevVM, Airlock), as a
  container block takes any command that makes it be up. No driver
  layer.

The block states who enforces the network:

- **`network = "ateam"`**: the tool must hold the VM to one port of
  the host. ateam runs its proxy there: its rules, its log, later its
  secrets. The proxy's password identifies the VM, as for Lima.
- **`network = "own"`**: ateam hands `domains` to the tool. No log of
  ateam's, no secrets. A profile's audit must say "enforced by TOOL".

Checking that a VM is really held, for any tool: the block gives a
command that runs something in the VM; at `up` ateam tries a direct
connection from inside and refuses the VM when it succeeds.

Files: no patterns. A list of folders, read-only or writable, nothing
by default, each checked as in R3.1. Patterns were what made a common
model of the sandboxes fail; a VM mounts little, so it does not need
them. An external VM gets the project or a part of it, and no more
(owner).

The attribute names are examples, not decided.

#### R3.5 `limactl` for an agent (owner's use case)

The owner gave an agent `limactl`, unsandboxed, and it rehearsed a
production upgrade, the bootloader that unlocks LUKS volumes included.
Wanted: the same with strict file and network rules.

Likely shape: `limactl` as an outside command in a sandbox profile of
its own. Its only network is the proxy; its files are one Lima folder
and the allowed mounts. The agent makes any VM it wants there, and all
are held. The experiment of 2026-12-09 showed plain Lima under a
sandbox with a filtering proxy on macOS. On Linux this shape is not
tried.

If it holds, part of `machines.go` becomes that profile.

#### R3.6 The proxy: own it (owner torn, Claude's recommendation)

- It is the one place where the rules, the log and later the secrets
  are the same for the sandbox and for a VM.
- "No true DNS allow list" is not a gap for HTTP and TLS: see R2.4.
- Secret injection and an ssh agent relay are in the copied code, not
  wired. Wiring and a secret store are the work, not a new design.
- No local change to the copy beyond `scripts/sync-devvm-proxy.sh`.

#### R3.7 SOCKS (owner's direction; reverses section 8.2 of the design)

Add a SOCKS5 listener to ateam's proxy, taking back what fence had. It
covers TCP that is not HTTP (ssh, a database) with the same rules and
the same log.

- **A request by address is refused.** Only a request that carries a
  name is judged (`socks5h`: the client hands the name to the proxy).
- This stays until the proxy does name lookups itself. Then: **an
  address is refused unless an allowed name lookup, made through the
  proxy earlier, resolved to it** (owner).
- To record with that second step: it inherits the weakness of every
  list of resolved addresses. Another site on the same address passes
  (smolvm issue #2282).
- **Local addresses, explicitly** (Claude's proposal, 2026-12-11; not
  decided). The one exception to "an address is refused":
  - an entry that names a local address with its port opens it:
    `localhost:5432` (the syntax `domains` has already; `127.0.0.1`
    and `::1` are the same entry), `192.168.1.10:5432` for a machine
    of the local network;
  - a port is required: through the proxy a port can be told apart,
    which the macOS sandbox cannot do for a direct connection;
  - `*` and a `*.name` entry never cover a local address;
  - **a name that resolves to a loopback, private or link-local
    address is refused**, allowed name or not: a local address is
    reached by an entry that writes the address, never through a name
    (DNS rebinding). To check: what the copied proxy does about it
    already (`internal/vmproxy/proxy/dial.go`, not read);
  - the proxy runs outside the sandbox, so it reaches the host's own
    loopback. On Linux the sandbox's localhost is a private one: a
    loopback entry served by the proxy gives the command a port of the
    host it could not reach directly. It must then mean the same as
    today's host port entries, and show as such in the launch summary;
  - for a VM this is the only way to a service of the host, and the
    list is the VM's own (today a VM's list drops the `localhost`
    entries).
- Built as a listener of ateam's that calls the copied policy, not as
  a change to the copy.
- To update: `VM_DOCKER_PROXY_DESIGN.md`, section 8.2 ("SOCKS: given up
  for now").

#### R3.8 Tools that honour no proxy at all

After outside commands, environment variables, the HTTP proxy and
SOCKS, what is left:

- In the native sandbox, such a tool fails. Accepted.
- In a Lima VM, HTTP and TLS work without settings (R2.4). What does
  not: R2.4's list.
- For that rest the owner's idea: run the command in smolvm or
  Airlock, which filter at the network layer and start a command fast,
  as an outside command wrapper. That is `network = "own"` of R3.4, with
  the file rule of R3.4 (the project or a part of it, nothing else).
- Not to build before a real project needs it.

#### R3.9 Playwright (not designed)

The owner's sketch: an independent server per project, a secret for
its clients, reachable by this project only, held to the hosts under
test, wrapped as ateam commands that a profile can hold. Waits for the
secrets of R3.6.

A goal that frames all of the above (owner): each project has one
`.hcl` that lists every restriction and capability, to audit it and to
sign it against tampering. A capability enforced by another tool must
show as such there.

### R4. smolvm, judged by its architecture

The owner's point: many filed issues are a good sign, and ateam's own
code has had less scrutiny. Agreed: the count of advisories is not the
argument. What is architectural, from
`plans/feature_vm_docker_capability.md` (a sub-agent's reading, not
checked by us):

- The allow list is by address (#2282, open).
- On macOS the VM's host process is not confined (#2288). ateam can
  close that itself, with its own sandbox.
- One main author, a fork of libkrun, several releases a day.

### R5. Always-on agents (not started)

Monitoring production, curation, checks of backups and configuration.
They do not need macOS.

- ateam unattended on a small Linux host or VM, started by cron or a
  systemd timer. No daemon of ateam's.
- Production: ssh as an outside command with a fixed list of read-only
  command lines. The key stays outside the sandbox and the agent gets
  no shell there. Stricter than an ssh agent, and built already.
- Network: the inference hosts, through the proxy and its log.
- A personal assistant: later; it needs the secrets of R3.6.

The owner's cases, in the order of sensitivity:

- A monitor of production servers: no network beyond inference and
  search, narrow ssh without seeing the keys, very narrow file access;
  a loop that audits periodically and is triggered by events.
- Less sensitive: curation lists from saved content, a travel plans
  database, automatic fixes of backups, health checks, configuration
  checks, file integrity in production.
- A personal assistant on some mailboxes, with limited contact with
  the outside. Not a priority.

### R5b. Also said, for the record

- **The owner's attended work** may move to VM workspaces for web
  applications: agents, Playwright and Docker inside, no ateam, ateam
  for unattended work only. Docker with tmux was tried before and
  dropped (`docker exec` timing out on macOS, rendering problems). New
  now: VMs that share one agent login between workspaces, herdr.
- **The cost of the proxy copy**: about 14,000 lines without tests in
  `internal/vmproxy`, 2,200 in `internal/vm`. Acceptable while the
  sync stays mechanical; each local change makes it ateam's for good.
- **No project found that removes the hybrid** (a native sandbox plus
  a VM given to it). Airlock is the closest complete design, with the
  agent inside the VM: a workspace tool, beside DevVM. sing-box is an
  engine for a transparent gateway: not needed while a VM is held to
  one proxy port (R2.4), and GPLv3.
- **Lima-aware or VM-aware**: both, as the two tiers of R3.4. What
  holds a VM's network is particular to each tool and cannot be made
  generic.

### R6. Order proposed

1. Mount check against the policy (R3.1).
2. File confinement of Lima's host process (R3.2).
3. Simplify: images, idle stop, commands (R3.3).
4. SOCKS listener (R3.7).
5. Secrets in the proxy (R3.6).
6. The `vm {}` block with `up` (R3.4), `limactl` for an agent (R3.5).

### R7. Open

- What `tools/docker-vm` mounts once `./:w` is refused (R3.1).
- Whether idle stop is needed (R3.3).
- Whether a sandboxed `limactl` holds on Linux (R3.5).
- Which VM tools can be held to one host port (`network = "ateam"`,
  R3.4): not checked for smolvm or Airlock.
- Whether the copy of DevVM's proxy can stay unedited once SOCKS and
  secrets are wired.
