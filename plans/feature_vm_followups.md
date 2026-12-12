# VMs and Docker for a launch: where it stands, what is open, what comes next

Written 2026-12-10, at commit f15beb7, so that nothing of the discussion
is lost. Three parts: the state of what is built, the list of open
issues, and the design ideas discussed with the owner and not built.

- What was built, step by step, with every real run:
  `plans/feature_vm_lima_build_spec.md` ("Build log").
- Why Lima, why DevVM's proxy, the experiments:
  `plans/feature_vm_docker_capability.md`.
- Where the code is: DEV.md, "VMs: where the pieces are".

## 0. Priorities and order (owner, 2026-12-11)

**"What is next" is answered here.** The owner's priorities, in order:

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

Run for real since the proxy takeover (44f2a3b, 1d9be60):

- macOS: `make test-sandbox-ateam-fence`, `make test-vm`: pass.
- Linux (`meerdog`): `make test-vm` at 1d9be60: all eight checks pass;
  at 821bfaa, with transparent mode: all nine pass.
- An agent under the new proxy, macOS: `ateam exec "run: make
  build-all ..." --profile ../minimon_sandbox.hcl --model sonnet` in
  minimon: the agent ran, the VM was started for it, both CPUs built.

## 1. State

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

## 2. Open issues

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
