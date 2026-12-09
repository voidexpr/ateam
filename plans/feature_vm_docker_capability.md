# Plan: a VM with Docker as a capability of a project

Status, 2026-12-08: **investigation; the whole chain was run once by
hand on macOS and works** ("The chain, run by hand"). Nothing is designed
for good, and nothing is built beyond the two commits listed in "Built so
far". Direction after the experiments of 2026-12-08: smolvm as the VM,
behind ateam's sandbox places and the capability model. **Reopened on
2026-12-09** by the owner's shortlist (`plans/agent-vm-shortlist.md`) and
by DevVM: the same network control can be had with plain Lima confined by
a host sandbox, which ateam already has. See "DevVM, and Lima confined by
ateam's own sandbox". Written from experiments with the owner. Each fact below says how it is known:
**run** (the owner ran it that day, on macOS, Apple Silicon), **read**
(a config file or help text on the owner's machine), or **research** (web
pages read by a sub-agent on 2026-12-08, not run by us).

Related: `plans/feature_capability_git.md` (the model of named
capabilities; Docker is named there as a later one),
`OUTSIDE_COMMANDS.md` ("A sandbox of its own"), `ISOLATION.md` ("Unix
sockets").

## Goal

Give each project's agents a Docker daemon and a full Linux machine to
port, build and run tests in, without adding exposure:

- **No cross poisoning.** A project cannot see, change or replace the
  containers, images and volumes of another project, or the owner's own.
- **Files.** The machine sees only the folders the project's
  configuration names.
- **Network rules the agent cannot change.** Which hosts are reachable,
  the Mac's localhost included, is decided outside the machine.
- **Makefiles work as they are.** `make test-docker` typed by a human in
  a plain terminal and by an agent in a sandbox is the same line.
- Same workflow on macOS and Linux, as far as the tools allow.
- Wasting resources is accepted: a machine per project, stopped when not
  needed.

## The threat model

- The agent is assumed to be **root inside the VM**: whoever holds a
  Docker socket can run a privileged container. So nothing configured
  inside the VM (a firewall, a mount option) is a boundary.
- **The VM is the boundary.** Every restriction has to be enforced on the
  host side: by the program that runs the VM, or by ateam's sandbox
  around the commands that talk to it.
- The agent must not reach the VM's management (the commands that create
  an instance, change its mounts or its network).
- Set aside for now, by the owner: what a container can do to the folders
  that are mounted on purpose.

## Where this started

An outside command `make test-docker @ unsandboxed` runs a Makefile the
agent can edit, with the owner's access. The rule that came out of it:

> The boundary is defined where the agent cannot write, and everything
> the agent can write runs inside it.

- `make X @ PROFILE` keeps the rule: the agent may rewrite the target, it
  still runs in the place's sandbox. A profile in `~/.ateam/` or in the
  project's `.ateam/` is closed to the session.
- Three kinds of targets were found in the owner's projects:
  - **needs Docker only** (ateam `test-docker`, `test-sandbox-docker`;
    minimon `build-all`; listmanager `*-docker-exec`): a place with the
    Docker socket. Done, see below.
  - **starts a sandbox around a plain command** (targy `test-sandbox`
    runs `nono run ... pytest`): split the target in two, the inner one
    being what the agent's place runs. Left for later; it needs
    environment variables in a place (targy sets `HOME` and `TMPDIR`).
  - **tests sandboxes themselves** (ateam `test-sandbox`,
    `test-sandbox-live`, `test-probe` on macOS): no profile around them
    means anything. Stays `@ unsandboxed`, or goes to a VM.

## Built so far

| Commit | What |
|---|---|
| `0aaec7b` | Profile attribute `sockets` and flag `--socket`: the Unix sockets a command may connect to. Built-in profile `tools/docker` (the Docker sockets of the usual installs, `~/.docker/config.json`, `~/.docker/contexts`). |
| `aa84de9` | `tools/docker` opens buildx (`~/.docker/cli-plugins` readable, `~/.docker/buildx` writable). Run once with buildx: it stops on the owner's credential helper ("The chain, run by hand"), so `tools/docker` as it is does not build with buildx on a machine that uses Docker Desktop's helper. |
| after `61881cc` | Profile attribute `env` (`"NAME=VALUE"`), for launches and places. `tools/docker` sets `DOCKER_CONFIG` to a folder ateam makes (`~/.cache/ateam/docker-config`: the current context, links to the contexts and plugins) and opens `auth.docker.io`; it no longer reads `~/.docker/config.json`. The Makefile uses plain `docker build`. Unit tests and dry runs; the real run is the owner's, pending. |

What the runs showed (all **run**, 2026-12-08, macOS):

- With `--read` alone on the socket, `docker ps` is refused
  (`permission denied while trying to connect`). On macOS only a listed
  socket can be connected to.
- With `--socket`, `docker ps` works under ateam-fence and under nono. A
  listed socket that does not exist makes nono print a warning and start.
- A sandboxed `make test-docker`, served as an outside command in a place
  of its own (`@ sandbox/ateam-fence/project,tools/docker`): image built,
  tests pass, exit 0. The Makefile was not changed.
- Linux, ateam-fence: it filters no socket; any visible one can be
  connected to (**read**, the code). A `sockets` entry only makes the
  path visible there.

## What a Docker socket gives, in one shared daemon

Inside one daemon there is no isolation: the holder of the socket
controls everything in it.

- The owner's other containers: `docker exec` into them, read their
  environment, stop them, delete images and volumes.
- Image poisoning: rebuild an image under a tag the owner runs later,
  outside any sandbox.
- Every folder the daemon's VM mounts, through a bind mount.
- The network of the VM, whatever `domains` the place has.
- Published ports, on every interface if asked.

So isolation between projects means **one daemon per project**, and on
macOS a daemon lives in a VM.

## Colima and Lima: what they can and cannot do

The owner's machine: Colima 0.10.3, Lima 2.2.1, `vmType: vz`, network
`user-v2` (**read**). The default instance mounts only
`~/projects_data/colima_home`, writable; `forwardAgent` is off.

A throwaway instance was created with
`colima start ateam-test --activate=false --cpu 2 --memory 4 --disk 20 --mount none --port-forwarder none`
and checked (script: `plans/vm_docker_experiments/colima-check.sh`; all
**run**):

| Check | Result |
|---|---|
| The owner's current Docker context | Unchanged |
| Containers of the new instance | None: the default instance's are not there |
| The Mac's home mounted in a container | An empty folder |
| A published container port, from the Mac | Not reachable |
| A container reaching a server on the Mac's `127.0.0.1` | **Reached** (through `host.docker.internal`) |
| The internet from a container | **Open** |

| Need | Colima / Lima | Known how |
|---|---|---|
| Limit the folders the VM sees | Yes: `--mount`, `--mount none` | run |
| No container port on the Mac | Yes: `--port-forwarder none` | run |
| A second instance that does not become the current context | Yes: `--activate=false` | run |
| One instance per project | Yes: an instance is a VM of its own, reached through `~/.colima/NAME/docker.sock` | run |
| Only one project reaches an instance | ateam's part: on macOS a sandboxed command connects only to the sockets its profile lists. Unsandboxed commands reach every instance | run (sockets) |
| Close the Mac's localhost | Lima 2.3.0 has `networkOpts.hostLoopback: false`, for `vz` only, and it is refused together with a `user-v2` network, which Colima's generated config adds. So probably **not usable under Colima**. It also leaves the Mac's LAN address reachable | research; the conflict is inferred, not run |
| Limit which hosts the VM reaches | **No.** Lima PR #4326 (policy for user-v2) is a draft, last touched 2026-10-08, waiting on another open PR. No other released option | research |
| Pass Lima settings through Colima | Yes: `~/.colima/_lima/_config/override.yaml` | research |
| Linux hosts | Supported, with QEMU (KVM to be fast). Several network settings of Colima are "macOS only". Not run by us | research, read |

Disk (**read**, measured on the owner's Mac):

- Lazy: `--disk N` is a ceiling. The disk is one sparse file that grows.
- It does not shrink when images are deleted: the default instance has a
  60 GB ceiling and uses 58 GB on the Mac.
- Images, containers, volumes: `~/.colima/_lima/_disks/colima-NAME/datadisk`.
  The VM's system: `~/.colima/_lima/colima-NAME/disk`. Downloaded VM
  images: `~/Library/Caches/colima`.
- A disk `colima-agents` (100 GB ceiling, 6.4 GB used, 2026-11-19) has no
  instance listed for it: probably a leftover.

Verdict: Colima covers files, ports and per-project daemons today. It
does not cover the network: the Mac's localhost and the internet stay
open, and nothing released closes them from the host side.

## Other tools

The owner's quick survey named smolvm, Lima, QEMU, Colima, Podman
Machine and libkrun. A sub-agent checked the claims about the first
three against their repositories (**research**). smolvm was then
installed and **run**: see "smolvm, run" below.

### smolvm (https://github.com/smol-machines/smolvm)

A microVM per machine, on libkrun: Hypervisor.framework on macOS (Apple
Silicon only), KVM on Linux (x86_64, aarch64). Apache-2.0.

| Claim | Verdict |
|---|---|
| Network off by default | Confirmed. `--net` alone opens everything, the Mac's localhost included |
| Allow and deny lists | Allow by host, host pattern and CIDR; deny by CIDR only |
| Enforced on the host side | Confirmed, read in the source: a user-space gateway in the machine's host process ends every guest connection and applies the policy |
| How a host name is enforced | The gateway answers the guest's DNS and allows the addresses it returned. No check of the TLS name. Open bug #2282: another site on the same CDN addresses is reachable |
| `--block-private` | Confirmed: the host's loopback, the LAN, cloud metadata. The public internet stays open |
| Mounts and ports | Confirmed: `-v HOST:GUEST[:ro]`, `-p`, published on loopback |
| `--docker-socket` | Confirmed: the guest daemon's socket appears as a Unix socket in the machine's data folder on the host |
| dockerd inside | Documented as working on macOS arm64 and Linux x86_64, with Docker's data on the machine's ext4 disk. `docker run --privileged` and BuildKit: no explicit statement found |
| Lifecycle | `smolvm machine create/start/stop/delete --name N`; named machines persist. SDKs (Go included), an HTTP API on a Unix socket |
| Disk | A sparse image per machine, 20 GiB by default, under `~/Library/Caches/smolvm/vms/NAME/` on macOS |

It also has "mediated egress": a program on the host is asked about each
connection, with its first bytes (the TLS name is visible), and answers
allow, deny or redirect. That is the hook an ateam-side policy would use.

Against it:

- **Young.** Created 2025-12-18, first release 2026-01-28, 234 releases,
  several a day.
- **Security record in motion.** At least 50 advisories were published on
  2026-12-07, some on the egress policy. Open issues: guest-to-host
  escapes (#2223), the VMM not sandboxed on macOS (#2288), macOS binaries
  not notarized (#960), releases not signed.
- Its kernel is its own, without loadable modules. Enough for Docker's
  usual needs by its config; not checked for the Docker-in-Docker that
  `make test-docker` does.

### smolvm, run

smolvm 1.40.8 from Homebrew (`brew install smol-machines/tap/smolvm`),
macOS, Apple Silicon. A machine created with
`smolvm machine create --name ateam-test --image docker:dind -v /var/lib/docker -v /var/lib/containerd --docker-socket --block-private`
(script: `plans/vm_docker_experiments/smolvm-check.sh`; all **run**):

| Check | Result |
|---|---|
| The owner's current Docker context | Unchanged |
| Containers of the machine | None |
| The Mac's home mounted in a container | An empty folder |
| The Mac's `127.0.0.1`, from the machine by its gateway (`100.96.0.1`), by `host.docker.internal`, and from a container | **Refused**, all three |
| A published container port, from the Mac | Not reachable |
| The internet from a container | Open: no allow list on this machine |
| An allow list (`--allow-host example.com`, a one-off machine) | `example.com` reached, `www.google.com` blocked |
| A privileged container; `docker buildx ls` | Both work |
| `make test-docker` against the machine, from a plain shell | Built with buildx in 48 s, Docker-in-Docker starts, exit 0 |

- The machine's Docker socket is on the host at
  `~/Library/Caches/smolvm/vms/ID/docker.sock`
  (`smolvm machine data-dir --name NAME`).
- At creation, smolvm's own download of the image timed out once and it
  pulled from inside the machine instead. It worked.
- So the two things Colima leaves open (the Mac's localhost, an allow
  list of hosts) are closed here, from the host side, and its kernel runs
  what `make test-docker` needs.

### smolvm's security record (research, 2026-12-08)

Read by a sub-agent from the repository's advisories, issues and docs,
the company's pages and public commentary. Not checked by us beyond that.

**Advisories.** 112 published between 2026-10-23 and 2026-12-07, none
with a CVE id: 6 critical, 43 high, 46 medium, 17 low. Four batches (3,
9, 37, 63). Most come from an automated scan: the project enrolled in
Anthropic's OSS Scanner in November (issue #2037), whose reports are
model-generated; 18 are from people. Many concern parts an agent's Docker
machine does not use (packs, checkpoints, `smolvm serve`, the Kubernetes
shim). Those that concern our use:

| Area | Examples | Patched in |
|---|---|---|
| Host files through a mounted folder (virtio-fs), macOS included | GHSA-3f3h-2j75-mchp (escape via a symlink inode), GHSA-rh4q-5gf2-g3hf (guest-made symlinks reach host files outside the share), GHSA-pm5r-23wh-2j8m (read-only mounts enforced only in the guest), GHSA-9m3q-66qm-h7xr (host memory mapped through virtio-fs) | 1.3.7 to 1.35.5 |
| The host's localhost | GHSA-6333-qp4g-mgvf (the guest dials its gateway address) | 1.36.0. Our run on 1.40.8 tried exactly this: refused |
| The allow list | GHSA-8335-r3c5-xf6w, GHSA-pfvc-wf36-hxvv, GHSA-8gg6-m89x-hph3, GHSA-996j-299v-2647 and about 15 more bypasses | 1.36.0 to 1.38.0 |
| The Docker socket bridge | No advisory mentions it | |

Each is at `https://github.com/smol-machines/smolvm/security/advisories/GHSA-...`.

**Open issues.**

- #2288: **on macOS the VMM process is not confined.** It runs as the
  user who started it, so a bug of the VMM reachable from the guest gives
  that user's account. On Linux it has seccomp, Landlock and a uid per
  VM, all recent. The reporter confined it on macOS with `sandbox-exec`
  through `SMOLVM_BOOT_BINARY`, at about 30 ms a start. No reply from the
  maintainers.
- #2282: the allow list is by address, so another site on the same CDN
  passes. Open, no fix. `smolvm-allowlist.sh` checks it.
- #2223: five claims of escape and host damage; the maintainer accepts
  some, a fix PR is open.
- #960: macOS binaries are not signed by a developer id nor notarized.

**The project's own model** (`SECURITY.md`, `docs/security-model.md`):
guest root is untrusted by design; the user account, the host system and
libkrun are trusted. Out of scope: whatever is reached through what was
handed over (a mount, the network, a port), and unsigned releases. A
private disclosure channel exists. No bounty, no third-party audit.

**Who.** smol machines, Y Combinator Spring 2026, team size 1 by YC's
page. Founder BinBin He (`BinSquare`), formerly AWS ECS/Fargate by the
YC bio, about 90 % of the commits. A hosted product, smol cloud, billed
by use; the engine is Apache-2.0.

**What it stands on.** libkrun (Red Hat maintainers, since 2020, used by
Podman's `krun` runtime). libkrun's own security model says the VM alone
is not the boundary: the VMM is a proxy for the guest, and a virtio-fs
share is not a sandbox for it; it asks for a confined VMM. smolvm ships
**forks** of libkrun (433 commits ahead, 457 behind) and of its kernel.

**Releases.** 234 since January, several a day, only the latest
supported. Not signed: a checksum beside the binary. The Homebrew formula
takes its hashes from the release by a scheduled job.

**Commentary by others** is thin: the HN launch thread
(https://news.ycombinator.com/item?id=47808268, where the same point
about libkrun is made), a functional note by Simon Willison
(https://simonwillison.net/2026/Aug/19/smolmachines-untrusted-sandbox/),
a tutorial by Cylab. No adversarial review found.

**What this means for the design.**

- The network rules worked in our runs, and their bypasses get found and
  fixed fast. They are not proven: treat the allow list as a strong
  filter, not a guarantee.
- A mounted folder is the riskiest thing to give a machine. Mount as
  little as possible; `docker build` and `docker cp` need no mount.
- The macOS gap of #2288 is one ateam can close itself: **run the VMM
  inside an ateam sandbox**, as the reporter did with `sandbox-exec`. A
  guest that breaks out of the VMM then lands in a sandbox that reads
  and writes only the machine's own files. To try before relying on
  smolvm on macOS.
- Pin a version and review before upgrading, rather than following
  several releases a day.

### DevVM, and Lima confined by ateam's own sandbox (read 2026-12-09)

`plans/agent-vm-shortlist.md` is the owner's wider survey (smolvm, DevVM,
a gateway VM, Incus or libvirt, QEMU with a proxy, OpenShell). This
section is what was read of DevVM's repository on 2026-12-09
(https://github.com/devvmhq/devvm, its README and
`docs/content/docs/internals/lima.md`). Nothing of it was run.

**What it is.** A Go program (MIT) that gives each project folder a
Lima VM, the agent running inside it. It uses Lima directly, not Colima,
in a Lima home of its own.

**How it confines a VM's network**, which is the part of interest:

- All of a Lima VM's traffic leaves the host through one host process.
  On macOS (`vz`) it is Lima's hostagent; on Linux it is QEMU.
- macOS: DevVM starts the hostagent under `sandbox-exec`, with a Seatbelt
  profile that lets it connect to the VM's ssh port, to DevVM's proxy on
  the loopback and to the unix sockets of the VM's Lima folder, and
  nowhere else. Root in the guest cannot change that: the rule is on a
  host process.
- Linux: a wrapper adds `restrict=on` to QEMU's network and one
  `guestfwd` address that leads to the proxy.
- The proxy on the host applies the rules, by host name. The guest gets
  proxy variables; a "transparent mode" (0.2.0-rc.1) sends tools that
  ignore them to the proxy too, by TLS server name, on ports 80 and 443
  and a few listed ones. Other ports and UDP are refused.
- Stated limits: the macOS profile limits the network only, so a
  compromised hostagent still writes the user's files; `sandbox-exec` is
  deprecated; on Linux a build with the internet reaches the host's
  localhost.

**Its Docker.** A `docker` layer gives the VM a real Docker engine. No
socket on the host: DevVM turns off Lima's own forwards and has its own
forwarder for TCP ports. The shortlist proposes an ssh relay of the
guest's socket.

**The project.** Created 2026-11-06, one author (849 of 852 commits),
882 stars, stable 0.1.0 and four release candidates in a month. Releases
are signed (minisign). No published advisory yet. Younger than smolvm,
and as much one person's work.

**Why it matters here: the technique, more than the tool.** ateam
already has the two parts DevVM adds to Lima:

| DevVM's part | ateam's |
|---|---|
| A Seatbelt profile around the VM's host process | An ateam-fence (or nono) launch: `ateam run --profile ... -- limactl ...` |
| A proxy on the host that filters by host name | The proxy fence runs for `domains` |
| QEMU `restrict=on` on Linux | Not there: ateam-fence on Linux would have to confine QEMU, to be looked at |

So a third candidate, beside smolvm and DevVM: **plain Lima, its
hostagent started inside an ateam sandbox.** The VM's network rules are
then an ateam profile's `domains`, enforced by a tool ateam already
ships, around a VM tool that is mature and widely used. It also answers
the smolvm worry of #2288 from the other side: the host process of the
VM is confined by us, files included, since an ateam profile limits
files too, which DevVM's profile does not.

What is not known, and decides it:

- Does a Lima VM start and run when its hostagent is inside ateam-fence
  or nono? Virtualization.framework, the ssh master, the sockets of the
  Lima folder all have to work there.
- Does all guest traffic really leave through that one process with the
  default `vz` network? Colima's `user-v2` network uses a separate
  process shared between VMs, which is why Lima itself and not Colima.
- fence's proxy is an HTTP proxy: the guest must be told to use it
  (Docker daemon included), or something like DevVM's transparent mode
  is needed for tools that ignore proxy variables.
- The Docker socket: Lima forwards a guest socket to a host socket by
  itself (`portForwards` with `guestSocket` and `hostSocket`, which is
  how Colima's `docker.sock` exists). Inside the sandbox that forward
  must be allowed to listen in the Lima folder.

**OpenShell** (shortlist, not read by us): a VM with no network card
and a host supervisor, rich policy, but workloads must be non-root with
no capabilities, so no Docker daemon in it. The owner's reading, shared:
less aligned, more complex, and it lacks the Docker part.

### QEMU, driven directly

- `restrict=on`: the guest reaches neither the host nor the outside. All
  or nothing.
- `guestfwd`: with `restrict=on`, the only way out, one rule per
  destination, each pointed at a program on the host. A proxy of ours
  there would be the allow list.
- `hostfwd=unix:`: a host Unix socket to a guest TCP port, since QEMU
  10.2. The guest's dockerd would have to listen on TCP.
- Runs on macOS with HVF. Speed on Apple Silicon not checked.
- Strong primitives, and all of the orchestration (images, boot, mounts,
  lifecycle) would be ours to write.

### Pages the owner asked to review (read 2026-12-08)

- **Lima, default user network** (docs): confirms the run: services on
  the host's `127.0.0.1` are reachable from the guest as
  `host.lima.internal`. `networkOpts.hostLoopback: false` (Lima 2.3)
  refuses those connections; DNS and other hosts keep working. `vz`
  only, **not with a `user-v2` network**, and a host service on all
  interfaces stays reachable by the LAN address. Nothing on outbound
  hosts.
- **Lima, user-v2 network** (docs): adds VM to VM traffic by name
  (`lima-NAME.internal`), which is the opposite of what project VMs
  need. No filtering. It is the network Colima's config adds.
- **gvisor-tap-vsock issue #630** (open since 2026-03-19, last touched
  2026-05-30): a request for a deny-all mode with allow lists by domain
  and by IP, enforced in gvproxy on the host, with an interactive
  approval. It states our threat model: rules inside the VM are not
  enough when the guest has root. It is what Lima's stalled PR waits on:
  host-side filtering for Lima, Colima and Podman Machine depends on it.
- **softnet** (`openai/softnet`, created 2022, active): a host-side
  packet filter for Tart VMs on macOS. By default a VM reaches globally
  routable addresses and its gateway only; allow and block lists of IP
  ranges, changeable while the VM runs. IP ranges only, no host names.
  macOS 26 or newer, needs root (setuid or passwordless sudo), license
  to check.

### Tart: a possible later capability, for macOS guests

Tart runs macOS guests on Apple Silicon, and softnet filters their
network from the host. That is the one path seen for running tests that
need macOS itself in a VM (ateam's Seatbelt tests, `test-sandbox`,
`test-probe`). Owner, 2026-12-08: looked at recently, not an easy
solution; the ateam-fence sandbox with the capability model is the more
promising direction for now. Not planned.

### Not looked at

Podman Machine and bare libkrun: not checked. Podman Machine uses
gvproxy, so it is in the same position as Colima for the network.

## The chain, run by hand

The owner ran, on macOS (2026-12-08), a sandboxed `make test-docker`
whose Docker is the smolvm machine:

```
ateam run --profile sandbox/ateam-fence/project,dev/go \
  --outside-command "make test-docker => env DOCKER_HOST=unix://SOCK DOCKER_CONFIG=DIR make test-docker BUILDX_BUILDER= @ docker-vm-test" \
  -- make test-docker
```

Result: image built with buildx, Docker-in-Docker started, tests ran,
exit 0. What was in play:

- the session's sandbox (`sandbox/ateam-fence/project,dev/go`), where
  `make test-docker` is typed as it is;
- the command broker, which runs it in a place of its own;
- the place `docker-vm-test`: the closed project profile, plus one
  socket (the machine's), one folder (a Docker config of its own) and
  one host (`auth.docker.io`);
- the smolvm machine: no folder of the Mac, the Mac's private addresses
  blocked.

What it took to get there, each a finding for the design:

| Finding | Consequence |
|---|---|
| buildx reads `~/.docker/config.json` and `~/.docker/contexts` even with `DOCKER_HOST` set | `DOCKER_HOST` alone is not enough |
| The owner's `config.json` names Docker Desktop's credential helper, which cannot run in a sandbox. The legacy builder ignores the failure, buildx stops on it | The place gets **a Docker config folder of its own** (`DOCKER_CONFIG`): an empty `config.json` and a link to the buildx plugin. It then reads nothing of `~/.docker`. Better than what `tools/docker` does today |
| With buildx, the `docker` command itself asks the registry for a pull token | The place needs `domains = ["auth.docker.io"]` (other registries: their token host) |
| The Makefile forces the first running buildx builder (`--builder colima`), a global list | Wrong as soon as there are two Dockers. Passed around with `BUILDX_BUILDER=`. **To fix in the Makefile**: plain `docker build`, which uses buildx by itself when the plugin is there |
| A place cannot be named by a file path (`@ /path/file.hcl`: unknown profile) | The test profile went to `~/.ateam/profiles/` |
| A profile cannot set a variable | The remap `=> env NAME=VALUE ...` did it. Works, and is long |

Left on the owner's machine by the experiments: the smolvm machine
`ateam-test` (`smolvm machine delete --name ateam-test`), the Colima
instance `ateam-test` (`colima delete ateam-test`),
`~/.ateam/profiles/docker-vm-test.hcl`, `~/.cache/ateam-docker-vm-test/`
and an unused `~/.ateam/state/docker-vm-test/`.

## The network: open under Colima, closed under smolvm

Two things are open under Colima, and they are the reason this is not
simply "one Colima instance per project". smolvm closed both in the
owner's runs:

1. **The Mac's localhost** is reachable from a container. A database, a
   dev server or an agent's own control port on `127.0.0.1` is exposed.
2. **Outbound hosts** are not limited. A build that runs untrusted code
   can send the project anywhere.

Candidate answers. Only smolvm's was tried:

| Idea | Enforced where | Worry |
|---|---|---|
| A firewall inside the VM | Inside: not a boundary | Root in the VM removes it |
| Lima `hostLoopback: false` | Host | Not with Colima's network, by the sources; closes localhost only |
| smolvm's policy | Host | The tool's age and security record. **Run: it closes localhost and enforces an allow list** |
| QEMU `restrict=on` plus a proxy of ours | Host | We write and maintain the VM handling |
| A macOS packet filter rule (`pf`) on the VM's traffic | Host | Needs root to set up; user-mode networking makes the VM's traffic look like the host process's |
| ateam's sandbox around the VM's own process | Host | A sandbox profile limits hosts by proxy, and the VM's network stack does not go through a proxy |

## Sketch of the capability

Not a design yet: the shape the owner described, with what each part
would rest on.

```hcl
# .ateam/ateam.hcl of a project (closed to the session)
vm "build" {
  mounts  = ["./:w"]              # nothing else of the Mac
  domains = ["registry-1.docker.io", "dl-cdn.alpinelinux.org"]
  cpu     = 2
  memory  = 4
  disk    = 20
}

profile "docker" {
  use = ["sandbox/ateam-fence/project"]
  vm  = "build"                   # the capability: private to this project
}
```

| Part | How |
|---|---|
| Private to the project | The instance is named after the project's id. Its socket is listed in that project's place only (`sockets`) |
| Makefiles unchanged | The place sets `DOCKER_HOST` to the machine's socket and `DOCKER_CONFIG` to a Docker config folder ateam makes for it (run, with the remap `"make X => env DOCKER_HOST=... DOCKER_CONFIG=... make X @ ..."`). A profile cannot set a variable yet |
| Files | The VM tool's mounts |
| Ports | Off, or loopback only |
| Network | The open problem above |
| A Linux shell | An outside command into the VM (`colima ssh`, `smolvm machine exec`) |
| Lifecycle | ateam creates the instance at the first launch that needs it and starts it when stopped. Stopping and deleting: a command of ateam's, not the agent's |
| The agent cannot manage the VM | The VM tool's own files and sockets are not in the place's rules |

Needed in ateam whatever tool is chosen:

- Environment variables set by a profile or a place (also targy's case).
- A place per project that names the instance's socket only.
- On Linux under ateam-fence, the other instances' sockets must be
  excluded: no socket is filtered there.

## Next

Done on 2026-12-08: the checks under Colima and under smolvm, and the
whole chain by hand with smolvm. Not done: `make test-docker` against a
Colima instance with buildx (it stopped on the credential helper, which
is not Colima's doing; dropped, since smolvm is the candidate).

Still to find out. Scripts for 1 to 3 are in
`plans/vm_docker_experiments/` (README there), ready for the owner to run:

1. smolvm with an allow list on the machine that runs `make test-docker`:
   which hosts a real build needs (registries, package mirrors, the Go
   proxy), and whether the CDN weakness (#2282) matters for them.
2. A folder of the project mounted in the machine (`-v`), for what
   bind-mounts it (ateam's `docker` container mode, listmanager).
   `test-sandbox-docker` does not: it copies its files in with
   `docker cp`.
3. Linux: the same checks on a Linux host.
4. What smolvm leaves reachable for a session: its own files and
   commands must not be in the place's rules (the agent must not manage
   the VM).
5. smolvm's VMM inside an ateam sandbox on macOS (issue #2288,
   `SMOLVM_BOOT_BINARY`): does a machine still start and run Docker?
6. **Lima's hostagent inside an ateam sandbox** (see "DevVM, and Lima
   confined by ateam's own sandbox"): does the VM start, is its traffic
   held to the profile's `domains`, does the Docker socket forward work?
   The first thing to try next: it would make the VM tool a mature one
   and the network rules ateam's own.
7. DevVM as it is, for comparison: its checks of the same list.

Then, to build in ateam:

- Done (see "Built so far"): the Makefile on plain `docker build`,
  `env` in a profile, `tools/docker` with a Docker config folder of its
  own.
- The capability itself: create, start and name a machine per project,
  and give its socket to that project's place.

## To decide (owner)

- Is a closed localhost enough to start, with outbound hosts left open
  as they are for a human's `docker build` today, or does the first
  version need the allow list?
- Is smolvm's age acceptable for the part that is the security boundary?
  It passed every run of 2026-12-08; its security record is in motion
  ("smolvm", "Against it"). The alternative is writing the VM handling
  ourselves on QEMU.
- One VM per project, or one for all agents plus a dedicated one for a
  project whose data matters?
- ateam's own sandbox tests on macOS stay `@ unsandboxed`: a macOS guest
  would be needed (Tart, not planned). Does a Linux machine replace
  `@ unsandboxed` for the Linux ones?

## Sources

- Colima: https://github.com/abiosoft/colima , its FAQ on Lima overrides
- Lima: https://lima-vm.io/docs/config/network/ ,
  https://github.com/lima-vm/lima/pull/4326 ,
  https://github.com/lima-vm/lima/pull/5581 (hostLoopback)
- smolvm: https://github.com/smol-machines/smolvm (README, AGENTS.md,
  docs/security-model.md, docs/docker-in-machine, issues #2282, #2223,
  #2288, #960)
- QEMU: https://github.com/qemu/qemu/blob/master/qemu-options.hx
