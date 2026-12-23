# VMs: the work that is left, with planify as the first user

Written 2026-12-21, at e0f9102. One file for the state of the VM work and
what is left of it. Nothing below is built unless section 1 says so.

- **State on 2026-12-22**: 1.0, 1.1 and 1.4 are built, run on macOS and
  merged. 1.5 (a proxy with no password for the tools of a VM) is built
  and run on macOS on the branch `worktree-agent-ae6f2fd7812003fee`, not
  merged. 2.1, the port of a second checkout (1.1, "Open") and the first
  part of 2.2 are built on the branch `worktree-agent-a8f2ece563504cee3`,
  not merged. Each says what was found and what is left, under its
  section.
- **It replaces** five plans, removed from the tree on 2026-12-21:
  `feature_vm_followups.md`, `feature_vm_impl_plan.md`,
  `feature_vm_critic.md`, `feature_vm_lima_build_spec.md`,
  `feature_vm_limactl_spec.md`. They held the build log with each real run
  and the discussions. What they left open, and the decisions that hold,
  are carried here. To read one: `git show e0f9102:plans/NAME`.
- **Kept**: `feature_vm_docker_capability.md`, the investigation before the
  build (why Lima, the tools compared, how DevVM handles ssh).
- **What is built is described in the docs**, not here: CONFIG.md "VMs",
  COMMANDS.md "`ateam vm`", ISOLATION.md "What a VM sees of this machine",
  `VM_DOCKER_PROXY_DESIGN.md`, DEV.md "VMs: where the pieces are".
- **Plans of their own, not replaced**: `feature_egress_escape_hatches.md`,
  `feature_sandbox_tests_random_port.md`,
  `feature_outside_command_from_vm_and_identity_approaches.md`,
  `agent-vm-shortlist.md` (the survey of VM tools),
  `vm_docker_experiments/` (the scripts of the experiments).
- **planify's requests** (2026-12-21), carried here:
  `~/projects/planify/plans/ateam_vm_feature_requests.md` and
  `ateam_vm_port_mapping_spec.md`.

## 1. Where it stands

Built, and run for real on macOS and on Linux:

- A `vm` block: `create_template` or `clone_image`, `build_domains`,
  `idle_stop`, `export_docker_socket`, `mounts`, `domains`, `deny_domains`,
  `domain_profiles`. A profile's `vm "NAME" {}` block.
  `capability/docker-project` and `capability/docker-no-mounts` (1.0).
- A VM's network held to its proxy by a rule on this machine, checked at
  each start. Transparent mode in the VM.
- One proxy for a sandbox and a VM, HTTP and SOCKS5 on one port.
- `ateam vm up`, `stop`, `rm`, `ls`, `log`, `exec`; `ateam-vm-up`,
  `ateam-vm-stop`, `ateam-vm-ls` and `ateam-vm-exec` from a session; the
  skill file that tells the agent.
- `make test-vm`.
- On macOS only so far: Docker and the working folder (1.0), port
  mapping (1.1).

Built, and not run for real (state of 2026-12-16):

- `clone_image`, `ateam vm rebuild`, `ateam vm prune` beyond `--dry-run`.
  planify uses `clone_image` since 2026-12-21: its first real use.
- Changed mounts applied to a VM that exists.
- Whether Codex reads the skill in `.agents/skills`.

Limits that matter below:

- A port of a guest is published on this machine only when listed
  (`ports`, 1.1).
- `ateam-vm-exec` passes no input.
- One VM a launch.
- A VM is shared by the launches of a folder; its hosts are those of the
  last launch that started or used it.
- Transparent mode carries HTTP and TLS, on 34 ports at most. Not ssh, a
  database's own protocol, UDP.

## 2. The goal now

planify moves its development environment into one VM: Postgres, the app
server, the tests and Playwright. The agent stays outside, in the sandbox,
and reaches the VM with `ateam-vm-exec`.

- This is the step the owner set after the VM build (2026-12-11): a profile
  for each of the owner's projects, tested until it is solid, with
  Playwright. planify is the first; minimon (Docker builds) was the trial
  before.
- It is the first use of a VM as a whole machine, not as Docker alone.

Done when, in planify:

- start, test and end-to-end targets run through `ateam-vm-exec` from a
  sandboxed session, day after day, across a stop of the VM and a sleep of
  the machine;
- the owner's browser reaches the app in the VM through a listed port;
- a second checkout gets a VM of its own, made from the first one's, on
  its own port;
- day-to-day work needs nothing typed by hand in a plain terminal;
- each workaround of planify's request file is gone, or written in the
  docs as the way.

Works today, checked by planify (2026-12-21): `vm` blocks, `clone_image`,
`mounts = ["./:w"]`, `domains`; `ateam-vm-exec make TARGET`; a process put
in the background with its output redirected survives the end of
`ateam-vm-exec`; `/etc/environment` applies to every command.

## 3. The work, in order

### Phase 1: what blocks planify

#### 1.0 Docker and the working folder

Found in planify (2026-12-21): with `capability/docker`,
`docker run -v "$PWD:/w"` gives an empty folder, with no error. The
capability mounts nothing, on purpose (a writable mount of the working
folder opens `.git` and `.ateam` to the VM), and nothing says so at the
launch. Docker makes an empty folder on the VM's own disk at that path.

Decided (owner, 2026-12-21): the choice is written in the profile's name.

- `capability/docker-project`: `vm "docker" { mounts = ["./:w"] }`.
- `capability/docker-no-mounts`: what `capability/docker` is today.
- `capability/docker` goes: using it is an error that names the two.

To build with it:

- A launch whose VM gives Docker and does not mount the working folder
  says so in one line.
- `ateam env` lists the VM's mounts.
- A folder of the VM's own disk under a path that is now a mount (left by
  an empty bind mount, or a copy by hand) is detected and reported, not
  shadowed in silence.
- The skill recommends a systemd unit for a long-running process, with
  nothing particular to a project.
- `make test-vm`: a file made on this machine is seen by
  `docker run -v "$PWD:/w"`, a file made in the container appears here
  owned by the user; the same from a working folder reached through a
  link (`~/projects` to `~/SyncDatabox/projects`): which form of the path
  is mounted, and that both work.
- Changed mounts applied to a VM that exists: its first real run.

Also reported: `ateam env --print-org` is gone, and prints only the usage.
It printed the organisation's folder, which no longer exists as such:
`--print-home` (the user's ateam folder) took its place (1deb36e). The
owner's idea (2026-12-22): `--print-parent` or `--print-parents`. What it
would print is to settle (the `.ateam` folders above the project, which
are its layers?).

**Done (2026-12-21, branch `worktree-agent-a1bda3ec8678e14c6`).**

- The two profiles, and the error for `capability/docker`
  (`internal/runtime/profile_compose.go`, `splitProfiles`). `tools/docker-vm`
  now points at `capability/docker-project`.
  - Changed at the merge (owner, 2026-12-21): warn on load, error on use.
    A profile that still uses `capability/docker` loads, a launch names it
    in a warning, and it is refused when it is used, as is a profile that
    uses it (`ProfileConfig.Unusable`). The other profiles keep working.
    An outside command's place that names it (`@ current,capability/docker`)
    already loaded, and fails when that command is asked for.
  - The owner's own files to change: `~/.ateam/profiles/planify.hcl`,
    `minimon_sandbox.hcl`, `dotf_sandbox.hcl`, `ateam-dev.hcl`.
- The line at a launch (`launchVM.sayUnseen`): for the launch's own VM,
  once. Not for the VM of a place: its name is written in the outside
  command (`@ current,capability/docker-no-mounts`), and the line would
  come at each command of the place.
- `ateam env`: a line for each VM a launch made for this folder, read from
  `~/.ateam/state/vm/NAME/mounts`. No call to Lima.
- The skill: a section "A process that keeps running" (systemd unit,
  `systemd-run`, the background process, what a restart loses), and what
  `docker run -v` gives when the folder is not mounted.
- CONFIG.md: `$${VAR}` in `create_template` (1.3, first line).
- **A working folder reached through a link.** Found:
  - ateam resolves the working folder (`launchPlaces`): the VM's name and
    its `./` mount are of the resolved path. Before this change only that
    path was mounted.
  - The launch's command keeps the `$PWD` of the shell that started ateam,
    the path as typed (`~/projects/planify`). So `docker run -v "$PWD":...`
    named a path the VM did not have, and got an empty folder: the same
    symptom as no mount at all, with `mounts = ["./:w"]` written.
  - Now a mount in the working folder is mounted under both paths
    (`withTypedPaths`). Lima follows the link on this machine's side.
  - A VM made from the link keeps its second path when a later launch
    starts from the resolved path (`syncMounts`): no restart at each
    change of path.
  - Only the working folder is handled. Another mount written through a
    link (`"~/data"` where `~/data` is one) is mounted as written.
- **A folder of the VM's own disk under a mount** (`launchVM.sayShadowed`):
  when a launch starts its VM, one command in the guest looks at the disk
  under each mount (a second mount of `/`, which shows no other mount) and
  the launch names the paths that hold files. Nothing is removed. Not
  checked when the VM already runs.
- `make test-vm`:
  - It runs with an ateam folder of its own now
    (`ATEAM_HOME=~/.cache/ateam-vm-test/home`), like `make test-sandbox`:
    the owner's profiles are not read (they stopped it, see above) and
    the owner's VMs are not listed. Its Lima home and its image are its
    own (`~/.cache/ateam-vm-test/home/lima`).
  - **The first build of the image there did not end** (2026-12-21). The
    proxy dialed the IPv6 addresses of `archive.ubuntu.com`, each timed
    out after 15 s (this network has no IPv6 route today) before the IPv4
    one was tried, and Lima gave up after 10 minutes: 50 timeouts in
    `proxy.log`. Not looked into: it is the proxy's dial
    (`internal/vmproxy`), and it bears on any build on such a network.
    For this run the owner's built image was copied into the test's Lima
    home by hand (`cp -c -R ~/.ateam/lima/img-docker-2431a300`, and its
    `built` file).
  - Links from the test's folder to `~/.ateam/lima` and
    `~/.ateam/state/vm` were tried and do not work: the launch's sandbox
    rules name the Docker socket by the linked path, and the connection
    is refused.
  - Step 4 gains the files written by a container (as root, as the user)
    and their owner on this machine. Step 9 is the linked folder: first
    `capability/docker-no-mounts`, then `capability/docker-project` on the
    VM that exists (the mounts changed for real), both paths, the report
    of what Docker left on the VM's disk, `ateam env`.

Run for real (macOS, 2026-12-21, `make test-vm`): every step passes but
3b and 3c, which fail the same way before this work: the `docker` command
of this machine has no buildx (`unknown flag: --progress`), nothing of
the VM's.

- Files a container writes through the mount, as root and as the user's
  uid: on this machine both belong to the user.
- From `~/.cache/ateam-vm-test/link/linked` (a link to `real`): the
  session's `$PWD` is the path typed, `pwd -P` the resolved one. A
  container sees the folder by both. `ateam-vm-exec` starts in the path
  typed.
- The mounts of a VM that exists were changed (no mount, then the
  folder): the VM is stopped, given the mounts and started again, and the
  folder Docker had made on its disk under the mount is reported.

Left of 1.0:

- `ateam env --print-org`: not decided, nothing done.
- The run on Linux (`meerdog`): who owns a file a container writes
  through the mount is not the same mechanism there (9p or virtiofs under
  QEMU).

#### 1.1 Port mapping

A server that listens in a VM is reachable from this machine's
`localhost`, for the ports the configuration lists and no other.

Configuration:

```hcl
vm "planify" {
  ports = ["39496", "8080:3000"]
}
```

- An entry: `"PORT"` (the same on both sides) or `"HOST_PORT:GUEST_PORT"`.
  TCP only.
- On the `vm` definition and on a profile's `vm "NAME" {}` block. The
  profile's list adds to the definition's, like `mounts`.
- This machine's side always binds `127.0.0.1`. No option for another
  address.
- In the VM, a listener on `127.0.0.1` or on `0.0.0.0` both match.
- By hand: `ateam vm up NAME --port PORT[:GUEST_PORT]`, repeatable, kept
  with the VM like `--mount`.

Behaviour:

- No `ports`: nothing is forwarded, as today.
- The list changed on a VM that exists: as for mounts. Stop, apply, start;
  refused while another launch uses the VM.
- A port of this machine already taken: the start fails and names the
  port. The VM is not left half started.
- The start check gains: a port of the guest that is not listed does not
  answer on this machine.
- A sandboxed session reaches a forwarded port only with `localhost:PORT`
  in its `domains`. No new rule.
- `ateam vm ls`, `--dry-run`, `ateam profile show` and the `ateam-vm`
  skill show the ports.
- A clone does not start with the ports of its source, only with those its
  own configuration lists.

In ateam's code:

- `internal/vm/lima/start.go`: the `portForwards` expression keeps the
  socket forwards and adds `ignoreGuestPorts`. A rule per entry goes before
  those: Lima takes the first rule that matches.
- `internal/vm/lima/confine.go` (macOS): the profile of Lima's host process
  denies every bind but the ssh port and the sockets of the VM's folder. A
  bind of `localhost:HOST_PORT` per entry.
- `internal/runtime/vm.go`: the attribute and its checks (a number from 1
  to 65535, no port of this machine twice, a port under 1024 refused with
  its reason).
- `make test-vm`: a listed port reaches a listener bound to `127.0.0.1`
  and one bound to `0.0.0.0`; an unlisted one is refused; two different
  numbers; a changed list; a taken port; a clone.

Traced before building (2026-12-21, Lima 2.2.1: its source,
`pkg/hostagent` and `pkg/portfwd`, then a real run on macOS):

- **How Lima carries a forwarded connection.** Lima's host process
  listens itself on the port of this machine (`portfwd.Listen`), and
  carries each connection to its agent in the guest as a gRPC stream,
  over the link it already has: a vsock with vz
  (`LimaVzDriver.GuestAgentConn`), the socket `ga.sock` of the VM's
  folder with QEMU. The agent dials the port in the guest. ssh is the
  older way (`LIMA_SSH_PORT_FORWARDER=true`), not the default since
  Lima 1.1.
  - So on macOS **the bind is the only thing to open** in the profile of
    the host process: `(allow network-bind (local tcp "localhost:PORT"))`.
    Inbound connections were never closed there, and the link to the
    guest is not a network operation the profile judges (vsock) or is
    already allowed (a socket of the VM's folder). Confirmed by the run.
  - The listener is made when the guest starts listening, not at the
    start: the agent reports its listeners every 3 seconds or so. A port
    answers a few seconds after its server starts.
  - A port of this machine under 1024: on macOS Lima listens on every
    address for it (`0.0.0.0`) and filters after it accepts. Refused in
    the configuration for that reason.
  - A port of this machine that is taken: Lima logs it and goes on, the
    start does not fail. ateam tries the port itself before it starts
    anything.
- **One rule covers both listener addresses.** A rule's guest address
  defaults to `127.0.0.1`, and `forwardingAddresses` then matches a
  listener on `127.0.0.1`, on `::1`, and on every address (`0.0.0.0`,
  `::`). Confirmed by the run: a server on `127.0.0.1` and one on
  `0.0.0.0` both answer. Not matched: a server bound to one other
  address of the VM.
- **Linux: not run.** Read only: nothing is sandboxed on this machine's
  side there, the host process listens as on macOS, and with QEMU the
  agent's link is `ga.sock` in the VM's folder, which `restrict=on` has
  no hand in. To run on `meerdog` (`make test-vm`, step 10).
- Found on the way, for 2.3: Lima's host process sets the guest's clock
  itself, every 10 seconds, through the agent
  (`pkg/hostagent/timesync.go`). That is what steps the clock after a
  sleep of the machine.

**Done (2026-12-21, branch `worktree-agent-a1bda3ec8678e14c6`).**

- `ports` on a `vm` block and on a profile's block
  (`internal/runtime/vm.go`), `ateam vm up --port`, the Lima rules
  (`start.go`), the bind in the macOS profile (`confine.go`).
- The ports of a VM are ateam's record (`~/.ateam/state/vm/NAME/ports`),
  not kept in Lima's config: each confined start writes the rules again.
  So a clone has no port, a start that names none keeps the list, and
  `ateam vm ls` reads them with no call more.
- A changed list: `launchVM.syncPorts`, like `syncMounts`.
- Shown by `ateam vm ls` (a column), the `vm` line of a launch and of
  `--dry-run`, the launch summary, `ateam profile show`, and the skill
  file, which gets a section with the launch's ports.
- `make test-vm`, step 10. Run for real on macOS (2026-12-21), all of
  it passes: a listed port with a server on `127.0.0.1` and one on
  `0.0.0.0`, under another number; an unlisted port and the guest's own
  number closed; a sandboxed session (ateam-fence) with and without
  `localhost:PORT` in its `domains`; a changed list; a taken port, with
  the VM left stopped; a clone; `ateam vm up --port`.
- Seen once in these runs, not looked into: a VM stopped and started
  twice in a row (two launches that disagreed on its mounts) failed the
  start check of transparent mode the second time ("names resolve to
  ''"), and was stopped. The test's profiles no longer disagree.
  Seen a second time on 2026-12-22, in step 10's `ateam vm up --port`
  (the VM's fourth stop and start of that step), in one `make test-vm`
  of two. Still not looked into. A guess: the VM's resolver
  (systemd-resolved) still holds 127.0.0.1 as failed from the moment
  transparent mode's service was restarted with the new proxy port.

Decisions taken, to look at:

- **The start check is the negative one only.** A listener is started
  in the VM on a port no rule lists, given 6 seconds, and asked for from
  this machine. Only for a VM with ports.
  - A first version also started a listener on the first listed port and
    waited for it to answer here, to know when Lima had seen both. It was
    dropped: ateam's listener took the port from the VM's own server
    when that one starts with the VM, and the run showed a second fault
    (next point).
  - So the check rests on a wait. And a listed port that does not work
    is not found at the start: `make test-vm` covers it.
- **A port of the VM comes once in a list** too, not only a port of this
  machine: Lima takes the first rule that matches a guest port, and a
  second one would publish nothing.
- **`--port` is not "like `--mount`" in one way**: `--mount` is for a VM
  to make, `--port` applies to any VM at its next start, and is refused
  under a VM that runs with another list (stop it first).
- **Found in Lima**: when a listener on a port is replaced within one
  report of the agent by a listener on another address (`0.0.0.0:P` ends,
  `127.0.0.1:P` starts), Lima opens the new forward before it closes the
  old one, the new one fails to listen, and the port stays closed on this
  machine until the server is started again. A server restarted on the
  same address is not concerned. Written in CONFIG.md.

Left of 1.1:

- The run on Linux.

Accepted by the owner (2026-12-21), for a VM that publishes ports:

- Until now nothing of a guest was published on this machine, on purpose
  (2026-12-11: nothing ateam starts may be a local service that sandboxes
  could reach each other through). A forwarded port is such a service.
- Who reaches it: any process of the user. A launch under ateam-fence only
  with `localhost:PORT` in its `domains`. A launch under nono with any host
  in its `domains`, since nono opens all of localhost then. Another VM:
  never.
- Nothing of ateam's stands in front of it: the app's own login is the
  only one.

Not in the first version: UDP, ranges, another bind address, the other
direction (the VM reaching this machine's localhost).

Two checkouts of one project need two ports, and a number written in
the project's profile is the same for both (planify keeps its port in
the checkout's `.env`). The options were: a profile file per checkout; a
port read from a file of the working folder; an entry whose port of this
machine is left to ateam.

**Done (2026-12-22, branch `worktree-agent-a8f2ece563504cee3`): the
third, `"0:GUEST_PORT"`.**

- `ports = ["0:3000"]`, and `--port 0:3000`: the port of this machine is
  ateam's to give (`vm.AutoPorts`).
- **The number follows the VM's name and the VM's port** (a hash, into
  20000 to 32767, below the ports a system gives out by itself). It is
  not a free port found at the start and written down. Why:
  - A launch is planned with no side effect, and the plan holds the
    launch's environment, the `vm` line of `--dry-run` and the skill's
    text. A port found at the start is known too late for the three, or
    the plan writes a record, which `--dry-run` must not.
  - Nothing to keep: the same number at every start, and after
    `ateam vm rm`. A bookmark of the owner's browser holds.
  - The VM of another folder has another name, so another number.
- What it costs:
  - The number is not known to be free. When something listens on it the
    start is refused and names it, as for a written number; the way out
    is to write one. Two VMs of the owner get the same number with a
    chance of 1 in 12768 a pair.
  - A number the same list already holds is passed over (the next one).
- A launch gets every published port, left to ateam or not, in a variable:
  `ATEAM_VM_PORT_3000=27412` (`launchVM.grant`). A place with a VM gets
  its VM's the same way.
- Shown where the ports were: `ateam vm ls`, the `vm` line of a launch
  and of `--dry-run`, the launch summary, the skill file (with the
  variable's name). `ateam profile show` prints the entry as written
  (`0:3000`): a profile has no VM yet.
- For planify: the app listens on one fixed port in every VM (each VM is
  a machine of its own), `ports = ["0:PORT"]` in the one profile, and the
  owner's browser uses the number `ateam vm ls` shows for the checkout.
- `make test-vm`, step 12: the VM made from another has `"0:8000"`.

Open, for the owner:

- **A sandboxed session does not reach a port left to ateam.** Under
  ateam-fence a session reaches a published port only with
  `localhost:NUMBER` in its `domains` (1.1, "no new rule"), and a profile
  shared by two checkouts cannot write a number that differs between
  them. Today: `ateam-vm-exec curl http://localhost:3000/`, from inside
  the VM. To decide: whether a launch gets `localhost:NUMBER` for the
  published ports of its own VM by itself. It is a new rule, small, and
  it opens only what the profile's `ports` already name.
- If a free port found at the start is wanted after all: the record goes
  in `~/.ateam/state/vm/NAME/`, a launch reads it at plan time and shows
  "a free port" until the first start, and the variable is then missing
  from the first launch.

#### 1.2 File watchers through a mount

planify wants `node --watch` and vite, in the VM, to see edits made on the
Mac. Lima has `mountInotify: true` for it, written in `create_template`.

- ateam gives a clone its mounts itself (`--mount-only`), and edits them
  when they change. Not checked: whether `mountInotify` is still in the
  clone's configuration after both.
- To run: a watcher in the VM, an edit on this machine, on macOS and on
  Linux (the shared folder is not served the same way on the two).
- If the setting is lost: ateam keeps it when it writes the mounts.

#### 1.3 Three lines of docs

- CONFIG.md: in `create_template`, HCL reads `${VAR}` as its own. A shell
  script there writes `$${VAR}`.
- The `ateam-vm` skill: a VM that was started again has lost its
  background processes.
- COMMANDS.md and the skill: what to expect of the VM's clock after a
  sleep of the machine, until 2.3 is done.

#### 1.4 Found on 2026-12-22

**A log of 637 GB in a night.** A fresh image build (`make test-vm`, its
own ateam home) never finished, and Lima's host process wrote
`ha.stderr.log` for nine hours.

- Lima 2.2.1 carries ssh over the VM's vsock when it can
  (`pkg/driver/vz/vsock_forwarder.go`). In that start every `Accept` of its
  listener failed ("bad file descriptor"); Lima logs each failure and tries
  again with no wait. ssh then never answers, so the build cannot end.
- Why that start: not found. The owner's seven VMs use the same forwarder
  with no such error. The VM track's fresh build of the day before failed
  the same way in the same home, and was put down to IPv6 then: that
  diagnosis is in doubt.
- Done: ateam sets `.ssh.overVsock = false` at each confined start, so the
  forwarder is not used; ssh goes by the port ateam fixed, which the
  sandbox profile already opens. With it a fresh image build passes
  (`make test-vm`, 2026-12-22).
- Done: a stop that fails is tried again with `--force`
  (`lima.Driver.Stop`), so a VM whose start failed is not left running.
- Kept: the proxy tries a host's addresses side by side (0bc41b2). Not
  shown to have been the cause of anything.
- Done: a start that fails names a log of Lima's host process past 64 MiB
  (`lima.Driver.bigLog`).

**A clone's folder read-only though its profile says `:w`** (planify's
request 7). Seen in `planify-998869-planify`: Lima's config says writable,
the guest's fstab says `rw`, the mount is `ro`.

- Cause: at a clone's first boot the guest mounts by the fstab of the disk
  it was cloned from, where the base had the same folder read-only. Lima
  writes the new fstab after and runs `mount -a`, which leaves what is
  mounted as it is.
- Done: after each start that is not an image's build, ateam mounts
  writable again the shared folders whose fstab line is writable and whose
  mount is not (`Machines.remountWritable`). Unit test only; not run for
  real. By hand, in a VM that has it:
  `ateam-vm-exec sudo mount -o remount,rw PATH`, or a restart of the VM.

**Dependencies.** `scripts/install-deps.sh`: the `usage` list (Lima, the
`docker` command, its buildx plugin and the link in
`~/.docker/cli-plugins`), and with `dev` the `dev` list (nono). macOS with
Homebrew; on Linux it prints the list.

#### 1.5 A browser in a VM cannot use the proxy as it is handed over

planify's report (2026-12-22):
`~/projects/planify/plans/ateam_vm_proxy_identity.md`. Measured there.

- The VM's proxy variables carry a user and a password. Chromium takes
  the host and port from them and drops the password; the proxy answers
  407; a headless Chromium then loses mouse input, with no error and
  nothing in the blocked log. `curl`, `npm`, `apt` and containers are not
  affected.
- planify's way today: `--no-proxy-server`, so transparent mode carries
  the browser's traffic to the same proxy and the same list.

Answers to its questions:

1. Yes: the password is there so that only the VM uses the VM's list. The
   proxy listens on this machine's loopback, where another process (a
   sandbox with localhost open) could connect.
2. What needs the explicit proxy, which transparent mode cannot carry:
   what is not HTTP or TLS (ssh by `CONNECT HOST:22`, a database through
   SOCKS), a listed address by number, more than 34 ports, a VM whose image
   lacks `dnsmasq`, `socat` and `nft` (a `clone_image`), and the image's
   own build.
3. Neither A nor B as written. The owner's direction (2026-12-22): **the
   variables name a proxy inside the VM, with no password**, so a tool
   needs to know nothing. Designed and built: "The relay" below.
4. A browser in a sandbox on the Mac: not designed, see "Later" below.

**The relay: design** (2026-12-22)

What a tool in the VM sees: `HTTP_PROXY=http://127.0.0.1:61078` (and
`HTTPS_PROXY`, the lower-case copies), `ALL_PROXY=socks5h://127.0.0.1:61078`,
`NO_PROXY=localhost,127.0.0.1`. No user, no password, for HTTP and for
SOCKS alike.

- **In the VM**: one more `socat` listener of transparent mode's service
  (`internal/vmproxy/guest/transparent.sh`), on the VM's `127.0.0.1:61078`.
  For each connection it opens a `CONNECT relay.devvm.proxy:61078` to the
  real proxy with the VM's password (`proxyauthfile`, as the listeners of
  transparent mode do), then passes bytes. It reads nothing of what the
  tool sends. No new program in the guest: the ateam Linux binary is not
  in a VM, `python3` is not sure to be there, `socat` is there already.
- **In the proxy** (`internal/vmproxy/proxy/relay.go`): a `CONNECT` to that
  reserved name, with the password, is answered 200, and what follows on
  the connection is served as a proxy connection of its own whose
  password is already checked: HTTP requests with absolute URLs,
  `CONNECT`, and SOCKS5 (with no authentication, or with any). The same
  code judges, limits and logs them as on the proxy's own port. The
  reserved name is refused inside a relayed connection (no nesting) and
  for anything but `CONNECT`.
- **SOCKS**: decided, the relay takes it too. Nothing of SOCKS had to be
  written in the guest, because the relay passes bytes and the proxy
  already tells SOCKS5 from HTTP by the first byte. `ALL_PROXY` loses its
  credentials with the others, so one rule holds: no variable has a
  password.
- **The variables** (`Machines.setupRelay`, root, each start, after
  transparent mode is up): Lima's config still holds the URL with the
  password, and Lima writes it to `/etc/environment` at each boot. ateam
  then puts the relay's URLs in their place in `/etc/environment` (for
  `sudo`, cron, a new ssh session: PAM reads it), and writes
  `/etc/profile.d/ateam-proxy.sh`, which gives a login shell the same
  values. The second is needed: `limactl shell` (so `ateam-vm-exec`) runs
  each command in a login shell over one ssh session opened before the
  change, whose PAM environment is the old one. The profile script does
  nothing without `/run/ateam/relay`, which ateam writes once the relay
  runs with this start's proxy: `/run` is emptied at boot, so nothing uses
  a relay that still names the last start's port.
- **What keeps the password**, and why:
  - Lima's config and the boot (`/etc/environment` until ateam's setup):
    the relay does not exist at an image's first boot, and its upstream
    port changes at each start. The image's build (`apt` in `provision`)
    and a provision script run at each boot work as before. Nothing the
    build uses changed: no image has to be rebuilt.
  - Docker's daemon in the VM (its systemd drop-in): a root service, told
    by ateam, no tool sees it.
  - A VM whose image lacks `socat`, `dnsmasq` or `nft` (a `clone_image`
    made elsewhere): no transparent mode and no relay. The variables keep
    the password, as before, and the start warns of it. A browser there
    needs the tool's own proxy option with the credentials. Not worth a
    second relay made of something else.
- **Containers**: nothing changes. Their loopback is not the VM's, they
  are given no variable, transparent mode carries them.
- **What it protects**: the proxy's listener on this machine keeps its
  password: a connection without it gets 407 as before, and the reserved
  name is only taken after the password. The relay listens on the VM's
  `127.0.0.1` alone: a container on a bridge does not reach it, and no
  port of the VM is published on this machine but those of `ports`, where
  61078 is refused. Inside the VM the password was never a secret (it was
  in `/etc/environment`, and is still in Lima's files and transparent
  mode's): the point is that a tool need not carry it.
- **It fails closed**: no relay, no listener, the connection is refused.
  The relay's own check at each start: `curl` through the variables gets
  the proxy's 403 for a host on no list.

**The relay: done, found, left** (2026-12-22)

- Built as designed: `internal/vmproxy/proxy/relay.go`, the listener in
  `internal/vmproxy/guest/transparent.sh`, `Machines.setupRelay` and the
  fourth check of a start in `internal/vm/machines.go`. Unit tests on the
  proxy's side (HTTP, CONNECT, SOCKS5 with and without a user, no nesting,
  407 without the password) and on the start's (what the guest is given,
  a VM without the programs, port 61078 refused in `ports`).
- Run for real on macOS, 2026-12-22: `make test-vm` passes, 75 checks, 11
  of them new (step 2c, and one in step 8 after the restarts). In the VM:
  a command's variables name the relay; `/etc/environment` and `sudo`
  hold no password; `curl` with the variables as they are, and a client
  that sends no credentials (https and http), reach a listed host and get
  the proxy's 403 for another; the proxy's own port answers 407 with no
  password; SOCKS by `ALL_PROXY`; a container with no variable. With the
  image kept from before: no image was rebuilt, and none has to be, since
  the script is put in the VM at each start. Not run: a from-scratch image
  build (nothing the build uses changed), a real Chromium, Linux.
  A second run, on the tree as committed (the first ran before the
  warning for a VM with no relay was added): 74 pass, 1 fails, in step
  10, on the start check of transparent mode ("names resolve to ''"):
  the fault 1.1 already notes, not the relay's check.
- Found: `limactl shell` runs each command in a login shell (`$SHELL -l`),
  and Lima ends the user's sessions at boot when `/etc/environment`
  changed, never after. So a change of `/etc/environment` by ateam alone
  would not reach `ateam-vm-exec`: hence the profile script.
- Found: nothing in the skill or the docs advised `--no-proxy-server`, so
  nothing was removed. planify's own `--no-proxy-server` (its
  `browser-connection.js` and `.playwright/cli.config.json`) can go; with
  it the browser still works, through transparent mode.
- Left, a known limit: a container that is handed the VM's variables by
  hand (`docker run -e HTTP_PROXY`, `--build-arg HTTP_PROXY=$HTTP_PROXY`,
  a compose file that passes them on) gets `127.0.0.1:61078`, which is
  its own loopback: refused. Before, the URL with the password worked
  from a container. A container needs no variable (transparent mode); the
  skill says so. If a project needs it: the relay could also listen on
  the stand-in address (`198.18.0.1`), which containers reach; it needs a
  rule in the nft table and a test.
- Left: a login shell that reads no `/etc/profile.d` (fish as the VM
  user's shell) keeps the session's variables, with the password, until
  the ssh session is opened again.
- Left: ssh through the relay (`ProxyCommand nc -X 5 -x 127.0.0.1:61078
  %h %p`) should now work in a VM with no helper: not tried.
- Not done: the same fault for a sandboxed command on this machine (its
  variables hold its proxy's password too, ISOLATION.md "The network of a
  command"). See "Later".

**Later: a browser in a sandbox on the Mac (a Playwright server).** Not
built. What it would need, and what today's design leaves open:

- The same shape: an endpoint with no password that only that sandbox
  reaches, which hands to a proxy with that sandbox's own list. The proxy
  side exists now (a relayed connection is a proxy connection whose
  password was checked), and is not tied to a VM.
- What is missing is the "only that sandbox reaches it" part. A TCP port
  of this machine's loopback is open to every sandbox that has localhost.
  Candidates: a Unix socket in a folder only that sandbox's rules open
  (Chromium takes no socket as a proxy, so a small forwarder would sit
  inside the sandbox), or a per-sandbox port with a Seatbelt rule that
  names it (nono and ateam-fence would both have to express it).
- Its own proxy, started for it, with its own allow list: a sandbox's
  launch has one already.

#### 1.6 Waiting on planify (owner, 2026-12-22)

Merged on main: the Docker profiles by name, ports (written and left to
ateam), a folder's VM from another VM, `ateam-vm-stop` and `ateam-vm-ls`,
the writable clone, the relay with no password. planify tries them next;
what it finds is written here.

planify's check (2026-12-22, second pass, a rebuilt VM; its file
`ateam_vm_feature_requests.md`):

- Works for real: the relay with a real Chromium and Playwright
  (`--no-proxy-server` removed, mouse input kept, its fast suite green in
  the VM); the folder writable after a restart; `ports = ["0:18080"]`
  (`ATEAM_VM_PORT_18080`, reached from the session, the same number after
  a restart); `ateam-vm-ls`, `ateam-vm-stop`, `ateam-vm-up`; systemd units
  back after a restart; file watching with `mountInotify: true` in the
  template.
- Not checked there: `capability/docker-project` (that checkout uses no
  Docker now), `ateam vm up BLOCK --from VM` (no second checkout yet).

Follow-ups from it:

1. **`ateam-vm-up` prints `DOCKER_HOST` and `DOCKER_CONFIG` for a VM whose
   block has no `export_docker_socket`.** A defect of ateam's, small.
2. **With `mountInotify`, a burst of new files written from the VM to the
   mount fails now and then** (`vite build`: `EACCES` one build in three;
   a fresh folder owned by root for a moment). Measured by planify: gone
   with Lima's guest agent stopped, gone with the output on the VM's own
   disk. So it is Lima's guest agent acting on the mount for the file
   events. Not ateam's code. To do: a line in CONFIG.md and the skill (build
   output on the VM's disk, as planify does with a bind mount), and a look
   at Lima's source for what the agent does there.
3. **A variable added to the VM's `/etc/environment` did not reach
   `ateam-vm-exec`**, though a login as the user had it. Not understood.
   Related: commands go through one ssh session opened at boot, and since
   the relay ateam writes the proxy variables in `/etc/profile.d` for that
   reason. To do: reproduce; until then the skill says not to count on
   `/etc/environment` for `ateam-vm-exec`.
4. The start check that fails now and then was not seen (one stop and
   start, 4 s apart).

Follow-up 1 was done wrongly on 2026-12-22 (the socket file is there for
a VM without Docker too) and rightly on 2026-12-23: the VM is asked (1.8).

From the review of the two days' commits (2026-12-22; fixed then: ports
compared as sets, an unusable profile gives a VM no hosts). Left, each a
decision or a larger change:

- A launch through a link is refused while a launch from the real path
  uses the VM: the two ask for different mounts (`withTypedPaths`,
  `syncMounts`). To decide: keep the VM's mounts and warn, or the refusal.
- `localhost:PORT` of a VM's port stays open to the launch while the VM
  is stopped: another local process that takes the port is reached. The
  design as decided; the warning could say it.
- `remountScript` and a mount path with a space: fstab writes `\040`, the
  script does not decode it, and the folder would stay read-only with no
  error. Not checked in a real VM.
- `ports = ["61078"]`, the relay's port, passes the configuration's check
  and fails every start.
- The ports check adds a flat 6 s to each confined start of a VM with
  ports.

Put off until planify has verified the above:

- Done for the first of the two below (2026-12-22): the check asks for
  the name up to ten times, a second apart, before it fails, and a failure
  then says how the guest's resolver is set. Not reproduced, so not shown
  to cure it: the next sighting says more.
- **The start check that fails now and then** ("names resolve to ''",
  transparent mode's check, seen on 2026-12-21 and 2026-12-22, each time
  at a start that follows a stop closely). A guess, not checked: the
  guest's resolver still holds its local DNS as failed when transparent
  mode's service starts again. To do then: reproduce it (stop and start
  in a loop), read the guest's resolver state at the failure, and either
  wait for it in the check or reset it in the set-up.
- **The relay on the address containers reach**, for a container that is
  handed the VM's proxy variables by hand: when a project needs it.

#### 1.7 A Linux VM for ateam's own development (2026-12-22)

So that Linux is tested from the Mac, by the agent that works on ateam,
and not by the owner on another machine.

- `vm "ateam-dev-linux"` and the profile `ateam-dev-macos`, in the
  owner's `~/.ateam/profiles/ateam-dev.hcl`: Ubuntu, Go, gcc, bubblewrap,
  tmux; the repository mounted read-only; Ubuntu's restriction of user
  namespaces turned off in it, for bubblewrap as a plain user.
- `scripts/in-linux-vm.sh` copies the repository to the VM's own disk and
  runs a command there:
  `ateam vm exec ateam-dev-linux -- sh scripts/in-linux-vm.sh make test`.
  A Linux build never replaces the Mac's `./ateam`.
- Run there, on Linux 7.0, arm64: `make test` and `make run-ci` pass;
  `make test-sandbox-ateam-fence` as a plain user: every suite passes but
  three checks of `base` that reach `example.com` and a port that is not HTTP (then `github.com:22`; since the same day `whois.iana.org:43`, not a code host),
  which the VM's hosts did not list (to add to the block's `domains`).
- Found by the first run, fixed: five proxy tests counted on `.test`
  names not resolving (in a VM of ateam's every name resolves), and a
  launch test needed a real `claude` on the PATH.
- Found by the probes there, fixed (2026-12-23): ateam's sandbox proxy
  connected directly, so a sandbox had no network when ateam itself was
  behind a proxy (in a VM of ateam's, or behind a company's). ateam's
  proxies now take `HTTPS_PROXY`/`HTTP_PROXY`/`NO_PROXY` of their own
  environment as upstream (`VM_DOCKER_PROXY_DESIGN.md`, section 15). With
  it `make test-sandbox-ateam-fence` passes whole in the VM.
- Not there yet: Docker in the VM (`make test-docker`), and Lima in the VM
  for `make test-vm` on Linux (the Mac's chip has nested virtualization;
  not tried).

#### 1.8 The second review (2026-12-23), of what followed the first

Fixed by it (0684dcd):

- `ateam vm up` printed the Docker variables when the socket file was
  there on this machine. Lima makes that file for a VM without Docker too
  (the dev VM has it). The VM itself is asked now (`HasDocker`).
- Behind a proxy, an allowed name that resolved to a local address was
  sent upstream when the list also held that address. Refused now, as
  without a proxy.
- A running VM that is used again kept its proxy while its config file was
  given another upstream: the file keeps the one in use, and a launch
  with other proxy variables says so.
- The upstream's URL, which may hold a company's password, is taken out
  of the proxy's config when a VM stops and after a failed start; a
  sandboxed command's config is deleted once its proxy has started.

Left, each a decision of the owner's:

1. **A VM outlives the shell that started it.** Started with a session's
   or a VPN's `HTTPS_PROXY`, it loses its network when that proxy goes; a
   later launch only warns. Options: keep it; start the VM's proxy again
   when the variables change; the upstream for VMs only where the
   configuration asks.
2. **A VM's proxy config holds the upstream's URL while the VM runs**
   (mode 600, in `~/.ateam`, closed to sandboxes). Options: accept; or
   `ateam secret` with the proxy's own `Upstream.Secret`.
3. **The warning for a proxy of a kind that cannot be used** (`socks5://`,
   `https://`) is printed by every command that looks at VMs, whether it
   starts a proxy or not.
4. Old config files of launches that were killed are left in
   `~/.ateam/state/proxy/` until the pruning (30 folders kept).

Seen by the simplify pass that followed (508bbf2), by reading, not
reproduced, not fixed; both in `startConfined`:

- When writing the ports record or the proxy's pid file fails, the
  upstream's URL is left in the proxy's config until the next stop or
  start. One cleanup on every failed exit would cover it.
- When writing the pid file fails, the proxy just started is not ended
  (its lifeline may end it: not checked).

Fixed on 2026-12-23, from the two reviews and this pass: both failed
exits of `startConfined` clean up (the upstream forgotten, the proxy
ended); the relay's port is refused when the configuration is read
(`runtime.VMRelayPort`); the remount reads the fstab through `findmnt`,
which decodes a path with a space (checked in the Linux VM).

Changed on 2026-12-23 (owner: "resolve the links and make it always
work"): a working folder reached through a link is no longer mounted a
second time under the typed path. It is mounted where it really is, and
ateam makes a link at the typed path inside the VM (`linkTyped`). A link
needs no restart, so a launch by either path uses the VM as the other
left it: the refusal the first review found is gone. A plain folder left
at the typed path on the VM's disk is moved aside and named.

Checked by it and found sound: no way for a sandboxed command to reach
what its list does not hold; the variables are those of ateam's own
environment, never the sandboxed caller's; the upstream's password is in
no log or error; localhost never goes upstream; only the exact address
`198.18.0.1` is taken as "no answer", and only with an upstream.

Not checked by it: a command with no `domains` gets no proxy of ateam's,
and may inherit the proxy variables of ateam's environment as they are.

### Phase 2: day-to-day use

#### 2.1 This folder's VM made from another VM

- Today `ateam vm up NAME --from VM` makes a VM literally named `NAME`.
  Typed with a block's name, it does not make this folder's VM of that
  block.
- Wanted: a second checkout starts from the first checkout's working VM,
  with its installed dependencies and its database.
- The workaround, cloning the working VM as the stopped VM `clone_image`
  names, replaces the base of every later checkout.

Proposed:

- `ateam vm up BLOCK --from VM`, where `BLOCK` is a `vm` block of this
  folder's configuration and the folder has no VM of it yet: this folder's
  VM of the block is made as a clone of `VM`.
- Its mounts, hosts and ports are those the configuration writes for the
  block, never the source's. `--mount` and `--domain` are refused with it.
- ateam records that the VM was made from `VM` on purpose, so that a
  launch does not say at each start that it is from another image than its
  block's.

Decided (owner, 2026-12-22):

- `up BLOCK --from VM` takes the new meaning: a block's name already
  means "this folder's VM of that block" in every other `ateam vm`
  command. A name that is no block keeps the meaning of before.
- A source that runs is refused, with a line that says to stop it. It is
  not stopped by ateam.

**Done (2026-12-22, branch `worktree-agent-a8f2ece563504cee3`).**

- `ateam vm up BLOCK --from VM [--profile NAME]...` (`cmd/vm.go`,
  `folderVMOfBlock`; `launchVM.upFrom` in `cmd/vm_launch.go`). The VM is
  planned by the code a launch plans its VM with, cloned from `VM`,
  started, leased and kept (`idle_stop`) like a launch's.
- The record: `~/.ateam/state/vm/NAME/made-from` holds the source's name.
  `sayStale` says nothing of a VM that has it.
- `make test-vm`, step 12.

Choices taken, to look at:

- **Which mounts, hosts and ports.** A block's use depends on the profile
  (a profile's `vm "NAME" {}` block adds to the definition's lists, and
  `domain_profiles = ["current"]` takes the launch's hosts), and
  `ateam vm up` knows no profile. So:
  - `--profile NAME`, repeatable, as for a launch: the VM gets what a
    launch with those profiles gives it. A profile with no block of that
    name is refused.
  - Without it: the block's own lists. The first launch then adds what
    its profile adds, as it does for any VM that exists: the hosts with
    no restart, the mounts and the ports with one.
  - Not done: finding the profile by itself. A folder has no profile of
    its own that `ateam vm up` could read.
- **A block's name wins over a VM named so.** `up docker --from X` no
  longer makes a VM named `docker`, in a folder whose configuration has
  the block (every folder, for the built-in `docker`).
- **The folder has a VM of the block already: refused**, with the
  `ateam vm rm` to type. Not started with a warning, as a VM by hand is:
  the user asked for the content of `VM`, and would not have it.
- **Refused with it**: `--image`, `--mount`, `--domain`, `--deny-domain`,
  `--port`, `--open`.
- `VM` is a VM's own name, as `ateam vm ls` shows it. Not a block's name
  with another folder: there is no way to name the other folder.

Left of 2.1:

- The run on Linux (a clone is a full copy there).
- A VM made that way is not marked in `ateam vm ls`.

#### 2.2 VM management from a session

Two things, not to mix (owner, 2026-12-21):

- **Running commands in the VM**: built. `ateam-vm-exec make test1 test2`
  is "ssh VM command": it runs in the launch's VM, in the working folder
  when it is mounted, and returns the output and the exit code. Under it
  is `limactl shell`, which is ssh. The agent needs no VM name.
- **The VM's life cycle** (stop, clone, remove, list): by hand in a
  terminal today. This section.

Background: a brokered `limactl` with a filter on its arguments
(2026-12-11) was set aside. Decided 2026-12-14: ateam does not handle
`limactl`; it gives the agent one VM, `ateam-vm-exec` and `ateam-vm-up`.

**Services that keep running** (a database, a dev server). Options, the
first two with nothing to build:

- A process put in the background with its output redirected survives
  the end of `ateam-vm-exec` (checked by planify). It is lost at a restart
  of the VM, and nothing starts it again.
- A systemd unit in the VM (`sudo systemctl enable --now NAME`, or
  `systemd-run --unit NAME CMD` for one made on the spot): it has logs
  (`journalctl -u NAME`), a status, a stop, and comes back at a restart
  of the VM. Recommended for Postgres and the app server; the unit files
  go in the image's provision script.
- To build only if those fall short: nothing known yet. The `ateam-vm`
  skill gets a paragraph on the two ways.

Proposed, first: two more outside commands that ateam adds to a launch
with a VM, for that launch's VM alone.

- `ateam-vm-stop`: with `ateam-vm-up`, a restart.
- `ateam-vm-ls`: the launch's VM, its state, its ports.

**Done (2026-12-22, branch `worktree-agent-a8f2ece563504cee3`).**

- The two are added with `ateam-vm-up` and `ateam-vm-exec`
  (`withVMCommands`): `ateam vm stop NAME` and `ateam vm ls NAME`, with
  the launch's VM as `NAME`, no sandbox, no argument taken. A place's VM
  gets none of the four, as before.
- `ateam vm ls [NAME]` is new for it: one VM's line of the list, then
  what it mounts (ateam's record, `state/vm/NAME/mounts`) and a line a
  port, with the port of this machine first.
- The skill names the two, says a stop ends what other sessions of the
  folder run in the VM, and that cloning and removing are the user's.
- `make test-vm`, step 8b.

Choices taken, to look at:

- `ateam-vm-stop` stops the VM whatever uses it, like `ateam vm stop` by
  hand. A VM is shared by the launches of a folder: another session's
  containers end with it. Not refused under another launch, as a change
  of mounts is: a restart is what the command is for.
- `ateam-vm-ls` shows the mounts as the last launch gave them. A VM made
  by hand has no such record, and gets no mounts line.

Answered (owner, 2026-12-22): what a clone is for.

- One set-up of planify needs one VM. For another feature built on the
  same machine, the first VM is cloned: the new environment is ready
  faster, and it shares `node_modules`, Playwright's browsers and the
  rest with the first as long as neither writes them (a clone's disk
  shares blocks on macOS).
- That is 2.1, "this folder's VM made from another VM": typed by the
  owner in a terminal, once per checkout. No clone and no removal from a
  session is asked for.

Decided (owner, 2026-12-22): `ateam-vm-stop`, and `ateam vm stop`, stop a
VM that other launches use, with a warning that counts them. Refusing
would make a VM that misbehaves or idles harder to stop, and a start is
one command. Built: the session's own launch is not counted (`--launch`).

#### 2.3 The clock and the services after a sleep

- Seen 2026-12-21: the Mac idled during a long test, the VM froze, and on
  resume chrony logged "Forward time jump". The tests timed out.
- A VM has no time server: its network is its proxy's port, and UDP is
  closed. So chrony corrects nothing by itself.

To find out first:

- What stepped the clock in that run. Lima's guest agent is the likely
  one. To confirm in Lima's source.
- Whether the tests failed on the jump or on the freeze. A freeze in the
  middle of a test cannot be hidden from it.

Proposed, after that:

- `ateam-vm-up`, and a launch that finds its VM running, compare the
  guest's clock with this machine's and set it when they differ.
- The docs say what a sleep does to a VM (1.3).
- To decide: whether ateam keeps the machine awake while a launch uses a
  VM. It costs battery.

#### 2.4 A provision script kept in a file

- Today a `provision:` script is text inside `create_template`. A script
  shared with a Dockerfile is copied into the HCL.
- planify's workaround: a bare system in the block, a base VM made by hand
  where the script is run from the mounted folder, then `clone_image`. It
  works.
- History: the first design had `provision = ["vm/base.sh"]`, paths beside
  the file that names them, their content part of the image's key. It was
  dropped on 2026-12-14 for `create_template`: Lima's own format, and a
  definition read whole in `ateam.hcl` in an audit.

Options:

- An attribute that names script files; ateam adds each as a `provision:`
  entry. The path stays under the folder of the file that names it. The
  content is part of the image's key. ateam can add the "leave when the
  work is done" test itself.
- An HCL function `file("path")` inside the template. The text of a script
  then has to be indented to fit the YAML around it: clumsy.

Recommended: the attribute. `ateam profile show --full` then has to print
the scripts, since the definition is no longer in one file. Last of this
phase: the workaround holds.

#### Run for real: 2.1, the port left to ateam, 2.2 (2026-12-22)

`make test-vm` on macOS, at a2efc30, in its own ateam home with the image
kept from before: 63 checks pass, none fails (steps 1 to 12, 3b and 3c
included).

- Step 8b: `ateam-vm-ls` and `ateam-vm-stop` from a session under
  ateam-fence; the restart with `ateam-vm-up`; a name given to
  `ateam-vm-ls` is refused.
- Step 12: a source that runs is refused and left running; the second
  folder's VM is made from the first one's, with its disk, this folder
  mounted and not the source's; its port `"0:8000"` was 22686 and
  answered; the launch after it got `ATEAM_VM_PORT_8000`, restarted
  nothing and said nothing of another image.
- The logs of Lima's host processes, looked at 45 seconds in and at the
  end: 45 KB at most.

Not run: Linux.

### Phase 3: prove what is built

- `make test-vm` gains: a block with `clone_image`, `ateam vm rebuild`,
  `ateam vm prune` for real, a change of mounts applied, and the tests of
  1.1.
- `make test-vm` on Linux (`meerdog`) at the commit that ends phase 1.
- One real Codex session with a VM: does it read
  `.agents/skills/ateam-vm`.

### Phase 4: later, each when a project needs it

| What | State |
|---|---|
| Input for an outside command (`psql < file`, a pipe into `ateam-vm-exec`) | A change of the broker's protocol, useful to every outside command. Low: planify passes file paths |
| ssh through the proxy: a small command of ateam's as `ProxyCommand`, set for git by `GIT_SSH_COMMAND` | Put off (owner, 2026-12-15). The proxy side is built: `HOST:22` in `domains`. `VM_DOCKER_PROXY_DESIGN.md`, section 10 |
| `.git` and `.ateam` protected from a VM that mounts the project; a check of `.ateam` around a command, like the git check | Put off: the important state leaves `.ateam` first. Accepted and documented (ISOLATION.md) |
| Mounts checked against the launch's file rules | Proposed by the review of 2026-12-11, not decided |
| Plain "proxy" names for "devvm" in the code; `internal/vmproxy` becomes `internal/proxy` | Decided 2026-12-15: a step of its own, no change of behaviour, `make test-vm` on both systems after |
| The ways out an allowed host leaves | `feature_egress_escape_hatches.md` |
| Tests on a random localhost port, on macOS | Not planned: `feature_sandbox_tests_random_port.md` |
| Faster VMs: overlay disks on Linux (a clone is a full copy there), folders shared read-only between VMs, a maintenance VM | Not started |
| Two VMs a launch | Refused today; the configuration holds a list |
| A Playwright server as a capability of its own | planify runs Playwright in its VM. To look at again after planify: with 1.1, a session reaches a server in the VM by `localhost:PORT` |
| Outside commands asked from inside a VM or a container | Discussed: `feature_outside_command_from_vm_and_identity_approaches.md` |
| The agent itself inside the VM (a container type `lima`) | Lowered: a VM tool's job |
| Secrets put in by the proxy | Last, by the owner's order |
| The files of Lima's host process | Not done, on purpose |
| `ateam vm doctor` | The first use says what is missing |
| The proxy's log (`network.jsonl`) is not known to be rotated | To check |
| fence's own proxies still run for a command with no host, and for `domains = ["*"]` | Open; fence work |

## 4. Decisions that hold

Kept from the replaced files, so that they are not opened again by
accident.

- A VM is a resource beside a launch, not a container. A command uses a
  VM; ateam controls it.
- A VM sees the folders written for it and no other. Never the home
  folder by default. What is mounted is open to the VM whole, `.git` and
  `.ateam` included.
- A VM reaches the hosts written for it and no other, by a rule on this
  machine that root in the VM cannot change. Checked from inside at each
  start; a VM that fails is stopped.
- Nothing ateam starts is a local service that sandboxes could reach each
  other through. Port mapping (1.1) is the first exception, and says so.
- No secret on a command line.
- ateam does not handle `limactl`. The agent is free inside its VM.
- A definition is read in one place for an audit (this bears on 2.4).
- A VM keeps running unless its block sets `idle_stop`. A VM that exists
  is kept when its definition changes.
- In a folder, a VM needs no name.
- One proxy, ateam's own code.

## 5. The trial in planify

- The owner runs planify's sessions: `~/projects/planify` is not a folder
  ateam's own development session writes.
- planify runs the ateam built from `main`. So each step lands on `main`
  when it passes `make run-ci` and `make test-vm`, and is tried in planify
  then, not at the end.
- After each step, written in this file: what worked, what was still typed
  by hand, the hosts refused (`ateam vm log --blocked`), what `clone_image`
  showed in its first real use.
- planify's two files stay in planify. A request done here is marked there
  by planify's side.

## 6. Order

| # | Step | Why there |
|---|---|---|
| 0 | 1.0 Docker and the working folder | planify's scripts get an empty folder today |
| 1 | 1.1 Port mapping | Blocks the browser, so the whole trial |
| 2 | 1.2 File watchers, 1.3 docs | Small; planify's daily loop needs the first |
| 3 | 2.1 This folder's VM from another VM, with the port of a second checkout | The second checkout |
| 4 | 2.2 `ateam-vm-stop`, `ateam-vm-ls` | Ends the terminal by hand for the simple cases |
| 5 | 2.3 The clock | After finding out what happened |
| 6 | Phase 3 | Before calling the VM work finished |
| 7 | 2.4 Script files | The workaround holds |
| 8 | 2.2 clone and removal from a session | Not wanted (owner, 2026-12-22): 2.1 is typed in a terminal |

Beside the fence work (`plans/fix_sandbox_refusal_fence_base_profile.md`):
the two do not share code. They share `defaults/ateam.hcl`, CONFIG.md and
ISOLATION.md, in different sections. The fence plan's item 2 changes every
ateam-fence launch on macOS: it lands after planify's phase 1 is tried, so
that the trial does not run on a sandbox that is changing under it.
