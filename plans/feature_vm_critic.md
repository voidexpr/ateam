# VM and proxy work: a critical review

Written 2026-12-11, at commit 1d9be60, from a discussion between the
owner and Claude. The owner's doubt: ateam is building a lot around VMs
and proxies that another project may already do. This file keeps the
findings, what the owner decided, and what is only proposed.
**Nothing here is built.**

Related:

- `VM_DOCKER_PROXY_DESIGN.md`: the reference design of the proxies.
- `plans/feature_vm_followups.md`: state of the VM work, open issues.
- `plans/feature_vm_docker_capability.md`: why Lima, why DevVM's proxy,
  the smolvm runs and its security record.
- `plans/agent-vm-shortlist.md`: the owner's survey of VM tools.
- Outside the repository, the owner's research on network proxies
  (Airlock, smolvm, DevVM, OpenShell, OpenSandbox, sing-box).

What was read for this review: those files, the commit log,
`internal/vm/confine.go`, `internal/vm/seatbelt.go`,
`internal/vm/qemu.go` (start), `cmd/vm_launch.go` (mounts),
`internal/vmproxy/guest/transparent.sh` (header). The VM code was not
reviewed line by line. Airlock was not tried.

## 1. Three things, not two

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

## 2. Findings in today's code

### 2.1 What a Lima VM can touch

- **The guest** sees the profile's `mounts` and nothing else of the
  host (`--mount-only`, `--mount-none`).
- **Lima's host process on macOS** runs under `(allow default)` with
  the network closed (`internal/vm/confine.go`). The whole home is open
  to it. Known: follow-up item 1.
- **On Linux**, no file confinement of QEMU was found in `internal/vm`.
  Only its network is held (`restrict=on`).

### 2.2 Mounts go around the profile's file rules (a hole)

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

### 2.3 Anything mounted is reachable by whatever runs an editable file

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
  rule is on the mount, not on the command line (3.1).
- The same holds for the network: a VM that reaches more hosts than
  the command gives the command those hosts.

### 2.4 What the VM's network filtering does today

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

## 3. Decisions and proposals

### 3.1 Check mounts against the launch's policy (proposed, first)

`Policy.Access` (added with `ateam filter access`) answers what a path
gets. For each mount:

- refuse a mount the command could not read;
- refuse a writable mount that holds a read-only or an excluded path.

Lima cannot leave a subpath out of a mount. The working folder would
then be mounted read-only, or as the subfolders a build needs, or the
build copies its context (`docker build` and `docker cp` need no
mount). To design: what `tools/docker-vm` mounts by default once
`./:w` is refused in a git repository.

### 3.2 Confine Lima's host process for files (proposed)

Follow-up item 1, on both systems. On macOS a profile that reads and
writes the VM's Lima folder and the mounts, not the home.

### 3.3 Simplify the VM code (owner agrees with the direction)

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

### 3.4 The `vm {}` block: two tiers (owner: "seems ok")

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
by default, each checked as in 3.1. Patterns were what made a common
model of the sandboxes fail; a VM mounts little, so it does not need
them. An external VM gets the project or a part of it, and no more
(owner).

The attribute names are examples, not decided.

### 3.5 `limactl` for an agent (owner's use case)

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

### 3.6 The proxy: own it (owner torn, Claude's recommendation)

- It is the one place where the rules, the log and later the secrets
  are the same for the sandbox and for a VM.
- "No true DNS allow list" is not a gap for HTTP and TLS: see 2.4.
- Secret injection and an ssh agent relay are in the copied code, not
  wired. Wiring and a secret store are the work, not a new design.
- No local change to the copy beyond `scripts/sync-devvm-proxy.sh`.

### 3.7 SOCKS (owner's direction; reverses section 8.2 of the design)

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

### 3.8 Tools that honour no proxy at all

After outside commands, environment variables, the HTTP proxy and
SOCKS, what is left:

- In the native sandbox, such a tool fails. Accepted.
- In a Lima VM, HTTP and TLS work without settings (2.4). What does
  not: 2.4's list.
- For that rest the owner's idea: run the command in smolvm or
  Airlock, which filter at the network layer and start a command fast,
  as an outside command wrapper. That is `network = "own"` of 3.4, with
  the file rule of 3.4 (the project or a part of it, nothing else).
- Not to build before a real project needs it.

### 3.9 Playwright (not designed)

The owner's sketch: an independent server per project, a secret for
its clients, reachable by this project only, held to the hosts under
test, wrapped as ateam commands that a profile can hold. Waits for the
secrets of 3.6.

A goal that frames all of the above (owner): each project has one
`.hcl` that lists every restriction and capability, to audit it and to
sign it against tampering. A capability enforced by another tool must
show as such there.

## 4. smolvm, judged by its architecture

The owner's point: many filed issues are a good sign, and ateam's own
code has had less scrutiny. Agreed: the count of advisories is not the
argument. What is architectural, from
`plans/feature_vm_docker_capability.md` (a sub-agent's reading, not
checked by us):

- The allow list is by address (#2282, open).
- On macOS the VM's host process is not confined (#2288). ateam can
  close that itself, with its own sandbox.
- One main author, a fork of libkrun, several releases a day.

## 5. Always-on agents (not started)

Monitoring production, curation, checks of backups and configuration.
They do not need macOS.

- ateam unattended on a small Linux host or VM, started by cron or a
  systemd timer. No daemon of ateam's.
- Production: ssh as an outside command with a fixed list of read-only
  command lines. The key stays outside the sandbox and the agent gets
  no shell there. Stricter than an ssh agent, and built already.
- Network: the inference hosts, through the proxy and its log.
- A personal assistant: later; it needs the secrets of 3.6.

The owner's cases, in the order of sensitivity:

- A monitor of production servers: no network beyond inference and
  search, narrow ssh without seeing the keys, very narrow file access;
  a loop that audits periodically and is triggered by events.
- Less sensitive: curation lists from saved content, a travel plans
  database, automatic fixes of backups, health checks, configuration
  checks, file integrity in production.
- A personal assistant on some mailboxes, with limited contact with
  the outside. Not a priority.

## 5b. Also said, for the record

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
  one proxy port (2.4), and GPLv3.
- **Lima-aware or VM-aware**: both, as the two tiers of 3.4. What
  holds a VM's network is particular to each tool and cannot be made
  generic.

## 6. Order proposed

1. Mount check against the policy (3.1).
2. File confinement of Lima's host process (3.2).
3. Simplify: images, idle stop, commands (3.3).
4. SOCKS listener (3.7).
5. Secrets in the proxy (3.6).
6. The `vm {}` block with `up` (3.4), `limactl` for an agent (3.5).

## 7. Open

- What `tools/docker-vm` mounts once `./:w` is refused (3.1).
- Whether idle stop is needed (3.3).
- Whether a sandboxed `limactl` holds on Linux (3.5).
- Which VM tools can be held to one host port (`network = "ateam"`,
  3.4): not checked for smolvm or Airlock.
- Whether the copy of DevVM's proxy can stay unedited once SOCKS and
  secrets are wired.
