# Proxy design for the sandbox, the VMs and Docker

Started 2026-12-10, from the discussion with the owner after the VM
work was built. **A design in progress: nothing in "Direction" is built
unless it says so.** It records how the proxies work today, what each
piece protects against, and the decisions taken so far, before they are
forgotten.

Related: `plans/feature_vm_followups.md` (state of the VM work, open
issues, other ideas), `plans/feature_vm_lima_build_spec.md` (what was
built, with every real run).

## 1. Words

- **Launch**: one `ateam run`, `shell`, `chat`, `exec` (or other
  unattended command).
- **The command**: the program a launch starts: an agent, or
  `make test-docker`.
- **The launch's sandbox**: the ateam-fence sandbox around the command,
  on the host. The command runs inside it.
- **The VM**: the Lima VM a profile gives a launch. ateam starts it
  outside any sandbox. The command does not run in it.
- **Docker client**: the `docker` program the command runs, on the
  host, inside the launch's sandbox. **Docker daemon**: inside the VM.
  They talk through a Unix socket.

## 2. Today (built)

### Two proxies

| | For the command (launch's sandbox) | For a VM |
|---|---|---|
| Whose | fence's own, inside `ateam fence-exec` | DevVM's, copied in `internal/vmproxy`; one process per VM |
| Protocols | HTTP proxy and SOCKS5 | HTTP proxy (CONNECT for the rest) |
| Rules | fence's allowed and denied domains | a policy file: `host`, `*.host`, `host:port`, `!deny` |
| Log | none kept | every decision: `~/.ateam/state/vm/NAME/logs/network.jsonl`; `ateam vm log NAME` |
| Password | none: the sandbox reaches only that port | one per VM |

Both are seeded with the same list, the composed profile's `domains`
(the VM's without the `localhost` entries).

### Enforced versus told

- **Enforced, with no cooperation**: a VM reaches one thing, the port of
  its proxy. The rule is on the host (macOS: a sandbox on Lima's host
  process; Linux: QEMU's `restrict=on`). Nothing in the VM, daemon or
  container, goes around it.
- **Told**: an HTTP proxy is not invisible. A program connects directly
  unless it is told the proxy (`HTTP_PROXY`, `HTTPS_PROXY`). In the VM a
  direct attempt fails. The setting never makes anything safe: it makes
  allowed requests succeed.

Who is told, and how:

| Who | How | Where the URL is |
|---|---|---|
| Programs in the VM | the VM's environment (Lima's config, `/etc/environment`) | in the VM |
| The Docker daemon (pulls) | a systemd drop-in ateam writes at each start | in the VM |
| Programs in containers and build steps (`apt-get`, `go mod download`, `npm`) | Docker's only built-in way: `proxies` in the **client's** `config.json`; the `docker` command then puts the variables in each container | on the host: `~/.ateam/state/vm/NAME/docker/config.json`, which the launch's sandbox reads (`DOCKER_CONFIG`) |

That last row is the only reason the Docker client knows of the proxy.

### The password

- 24 random bytes (48 hex characters), made when a VM's proxy config is
  first written, kept over restarts.
- Stored in `~/.ateam/state/vm/NAME/proxy.json`, mode 600.
- Carried in the proxy URL, `http://devvm:PASSWORD@HOST:PORT`; a client
  sends it in `Proxy-Authorization` with every request.
- The proxy compares it in constant time; without it, a 407.
- The proxy listens on the loopback, on a port chosen at each start.
- The VM reaches it at `192.168.5.2:PORT` on macOS (the host's
  loopback, which any process of the host can also connect to) and at
  `192.168.5.4:3128` on Linux (a pipe QEMU gives that VM alone).

To use a proxy a process needs both: a way to connect to its port, and
its password.

## 3. What protects against what

**A command that is given the Docker of a VM is root in that VM.** It
can mount any file of the VM into a container
(`docker run -v /etc:/x alpine cat /x/shadow`), run privileged
containers, and make any request the VM's proxy allows
(`docker run curlimages/curl https://host`).

Consequences, which the design must not pretend otherwise:

- **Nothing in the VM is secret from the command**: not a root-only
  file, not the environment of a container, not a forwarder's
  configuration.
- **The command has every host its VM reaches**, password or not. A VM
  with a wider list than the command's is not a barrier against that
  command: it widens what the command reaches, indirectly. A VM with a
  narrower list is a real restriction of what Docker builds and
  containers reach.
- So the password of a VM's proxy is **not** a defence against the
  command of that launch, and need not be hidden from it.

What the password is for: **keeping everything else out of this
proxy.**

| Who | Can connect to the port? | Has the password? | Result |
|---|---|---|---|
| The VM, its containers | yes (the only thing they reach) | yes | use the proxy: intended |
| The command of the same launch | only if its profile opens local ports | yes (the Docker config, or through Docker) | has the VM's hosts anyway, through Docker |
| A sandboxed command of another project | only if its profile opens local ports | **no**: this project's state is closed to it, and it has no Docker here | 407 |
| An unsandboxed process of the user | yes | yes, it can read `proxy.json` | not defended: same trust as the rest of `~/.ateam` |
| Another machine | no (loopback) | no | nothing |

The leaks that matter are therefore the ones that reach **another
project's sandbox**:

1. **A secret on a command line.** On macOS the built-in sandbox
   profiles run `ps` outside the sandbox (`tools/ps`: `ps` is setuid
   there and no sandbox runs it). A sandboxed command then sees the
   command lines of all the user's processes. ateam refuses the `ps`
   options that print environments; arguments stay visible. Today the
   password is in `limactl edit`'s arguments for a moment at each VM
   start. Not on Linux: `ps` runs inside the sandbox there.
2. **A secret in a file another sandbox can read.** Today none:
   `~/.ateam/state` is closed by default, and a launch is shown its own
   VM's Docker config only.

## 4. Direction (decided with the owner, not built)

1. **One proxy implementation: ours** (the one taken from DevVM). fence's
   own proxy is left behind.
2. **A proxy instance per entity**: one for the launch's sandbox (taking
   over from fence's), one for each VM. Each its own process, port,
   policy and password.
3. **Seeded with the same list today** (the profile's `domains`); more
   granular rules later (a list for a VM alone: 3.1 of the follow-ups).
4. **The URL says `ateam`, not `devvm`**: `http://ateam:PASSWORD@...`.
5. **Each proxy has its own URL and its own password**, also within one
   project: the sandbox's and each VM's.
6. **As few log files as possible, and each line says which proxy made
   it** (the sandbox's, or the VM by name).
7. The mental model: **a launch has a command broker and a proxy.**

Two rules that follow from section 3:

- **No secret on a command line, ever.** A VM's password goes into its
  Lima config by a file write, not through `limactl edit`'s arguments.
- **No secret in a file another project's sandbox can read.**

## 5. The forwarder in the VM (proposed, not built)

The owner's summary of the flow, which is correct:

1. Inside a VM there is a generic proxy address that holds no secret
   (for example `http://172.17.0.1:3128`, the VM's side of Docker's
   bridge, or a name).
2. Docker commands set `HTTP_PROXY` to that generic value: it is what
   the client's `config.json` holds and what containers receive.
3. In the VM a forwarder listens on that address. It reads the real
   proxy's address and password from a file in the VM and passes each
   request on, adding the password.

```
container ──HTTP_PROXY=http://172.17.0.1:3128──► forwarder (in the VM)
                                                   │ adds Proxy-Authorization
                                                   ▼
                              the VM's proxy on the host (allow list, log)
                                                   ▼
                                               the internet
```

**What it gives, and what it does not** (see section 3):

- It does **not** hide the password from the command: the command is
  root in the VM through Docker and can read the forwarder's file.
- It does take the password out of the Docker client's config and out
  of every container's environment: fewer places where it is written,
  none of them on the host outside `proxy.json`.
- Made **transparent** (the VM redirects the web traffic of its
  containers to the forwarder), it removes the need to tell anyone the
  proxy: tools that ignore `HTTP_PROXY` work, and the Docker client
  holds no proxy setting at all. This is the main reason to build it.

**A way without a forwarder**, where the VM has a private path to its
proxy and that path needs no password:

- Linux has it already: the pipe QEMU gives one VM. The proxy would
  accept that pipe without a password.
- macOS does not: the VM reaches a loopback port of the host, which is
  not private. A different transport would be needed; not looked into.

## 6. Taking over from fence (found, not built)

- fence can hand its traffic to another proxy as it is:
  `network.upstreamProxy` with `defaultAction = "proxy"` sends what its
  own lists do not decide to an upstream HTTP proxy. With empty lists,
  every HTTP and HTTPS request of the command goes to ateam's proxy,
  which decides and logs. fence stays as what holds the command to one
  port.
- Gap: fence's CONNECT to an upstream sends no credentials, and ateam's
  proxy wants its password. A small change in the fork.
- Gap: fence's SOCKS proxy (plain TCP, tools that use `ALL_PROXY`) has
  no upstream. That traffic would still be decided by fence alone, with
  no log. To decide: keep a list in fence for it, or close SOCKS.
- On ateam's side: a VM's proxy lives as long as the VM (its lifeline is
  Lima's host process). The sandbox's proxy must live as long as the
  launch.

## 7. Logs and commands (to design)

- Today: `~/.ateam/state/vm/NAME/logs/network.jsonl` (decisions) and
  `proxy.log` (the proxy's own messages); `ateam vm log NAME
  [--blocked] [-f] [--json]`, during a run and after. Nothing for the
  command's own requests.
- Wanted: refusals always logged, allowed requests optionally; a
  command that shows them without knowing a VM's name, during and after
  a launch; each line naming its proxy. For an unattended run, the log
  kept with the run's record.
- A launch could end with one line: how many hosts were refused, and
  the command that lists them.

## 8. Open questions

1. With one proxy per entity and one list today, when do the lists
   differ, and who writes the VM's (the `docker {}` and `vm {}` blocks
   of the follow-ups)?
2. SOCKS: kept in fence, or closed?
3. The forwarder: plain (an address containers are told) or transparent
   (nothing told)? Is it part of every image (`base`) or of `docker`?
4. One log file per launch with a tag per proxy, or one per proxy?
5. Should the brokered `ps` on macOS hide the arguments of processes
   that are not the launch's own? It is what lets one launch read
   another's command lines. Not specific to proxies.
6. Does the command of a launch need its VM's proxy port closed to it
   on the host? Section 3 says it gains nothing from it; closing it is
   still cheap where the profile opens no local port.
