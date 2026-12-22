# Proxy design for the sandbox, the VMs and Docker

The reference design of ateam's network proxies: how they work today,
what each piece protects against, the direction decided with the owner,
and the future work. Started 2026-12-10, after the VM work was built.
**What runs today is in section 13** (one proxy for the sandbox and for
VMs, HTTP and SOCKS on one port) and section 14 (what a tool in a VM is
told: a relay with no password), with sections 11 and 12 for how it
came to be. Section 2 is the first state, with two proxies, kept for the
reasons. What is left to build: section 10 (ssh).

Related: `plans/feature_vm_remaining_work.md` (state of the VM work, what is left, the
decisions that hold). The record of what was built, with every real run,
is in the plans it replaced (git history).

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

## 2. The first state (2026-12-10, replaced: section 13)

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
| Programs in the VM | the VM's environment (Lima's config, `/etc/environment`). Since section 14: the relay's address, with no password | in the VM |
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

## 4. Direction (decided with the owner; built: sections 11 to 13)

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

## 5. The forwarder in the VM (built 2026-12-11: section 12)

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

## 6. Taking over from fence (built: sections 11 and 13)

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

## 7. Logs and commands (built: `ateam proxy logs`, section 11)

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

## 8. Decisions on the open questions (owner, 2026-12-10)

1. **A list for the VM alone**: delayed, with the exact design of the
   `docker {}` and `vm {}` blocks. Until then every proxy of a launch is
   seeded with the profile's `domains`.
2. **SOCKS: given up for now** (owner, 2026-12-10). **Reversed on
   2026-12-11: ateam's proxy gets SOCKS** (the critical review of that day,
   in git history). Built 2026-12-15 (section 13). What follows is the first
   decision. ateam's proxy is
   an HTTP proxy; the command gets no SOCKS proxy once ateam's takes
   over from fence's. What this costs: traffic that is not HTTP, from a
   tool that cannot go through an HTTP proxy's CONNECT, stops for the
   command. ssh is not lost: it goes through CONNECT with a small helper
   (section 10). For the record, fence's SOCKS proxy does filter by
   name, not by address alone: fence sets `ALL_PROXY=socks5h://...`,
   with which the client hands the name to the proxy.
3. **The forwarder in the VM**: undecided. Lima may gain network
   features of its own (the owner names lima-vm/lima pull 5813, not
   read here). Until decided, containers are told the proxy as today,
   through the Docker client's config.
4. **Logs**: one file per proxy, each line naming its proxy, and a
   command that merges them for display (`ateam proxy logs`).
5. **The brokered `ps` on macOS**: wait. Hiding arguments in ateam's
   `ps` is a weak guarantee: a program could ask the system for the
   same. Whether the sandbox itself keeps a process from reading other
   processes' arguments is to find out. The rule "no secret on a
   command line" stays for ateam's own code.
6. **The VM proxy's port, for the command on the host**: nothing to do.
   The risk is a sandbox that opens local ports and a process trying
   another VM's proxy with more hosts: it lacks that proxy's password.

## 9. Still open

1. The forwarder, or what Lima brings (8.3).
2. ~~Whether a sandboxed process on macOS can read other processes'
   arguments without `ps`~~: settled by the owner, 2026-12-11: assume
   it can. Command-line arguments are not secret, ever.
3. The blocks `docker {}` and `vm {}` and a VM's own list (8.1).

## 10. Future work: ssh

The owner wants a good ssh story: `git` and `ssh` to chosen hosts, with
a key of the project's own, from a sandboxed command and from a VM,
with scripts unchanged. It needs no SOCKS and no VM: it is a feature of
the proxy and of the command broker.

How DevVM does it (its code read 2026-12-09, not run; the full notes
are in `plans/feature_vm_docker_capability.md`, "How DevVM handles
ssh"). Two independent parts.

**Reaching the remote host.**

- ssh cannot connect by itself where there is no network.
- One line in the ssh config sends every connection through a helper
  (`ProxyCommand`, about 20 lines of shell).
- The helper asks the HTTP proxy for `CONNECT github.com:22`, with the
  proxy's password, and copies bytes both ways. A refusal shows the
  proxy's reason in ssh's own error.
- For the proxy it is a request like any other: a rule must name the
  host and the port (`github.com:22`), and the decision is logged. The
  proxy does not see inside the connection.

**Which key signs (the agent).**

- The private key never enters where the command runs. The command has
  a socket (`SSH_AUTH_SOCK`), not the key: it can use the key while
  connected, not copy it.
- In DevVM a relay stands behind that socket. It passes "list the keys",
  "sign" and the extension `session-bind@openssh.com`, and refuses the
  rest: the client cannot add, remove or lock keys.
- Behind the relay, a stock `ssh-agent`: the user's own, or one DevVM
  runs with the keys added to it (a lifetime, 12 hours by default; a
  confirmation at each use if asked).
- Its weak point: the relay does not filter by key, and DevVM's agent is
  shared by the VMs that use it. Not one key per project by
  construction.

**For ateam** (the owner's design: the key encrypted with age, opened
through keyit by ateam's broker after Touch ID; an agent that offers
that one key):

| Part | Take from DevVM | ateam's own |
|---|---|---|
| Reaching the host | The `host:22` rule on the proxy, logged; the `ProxyCommand` helper | The same helper for a sandboxed command on the host and in a VM |
| Where the key rests | | Encrypted with age to the project's identity; never a plain file |
| Who holds it open | | The broker of the launch, in memory, after Touch ID; gone when the launch ends |
| What the client may ask | The idea: list and sign only, and let `session-bind` through | No relay and no `ssh-agent`: the broker is the agent (`golang.org/x/crypto/ssh/agent` gives the protocol) |
| Which key a project gets | | Its own, by construction |
| Handing the socket to the command | A VM: Lima's agent forwarding | A host sandbox: the profile's `sockets` and `env` (`SSH_AUTH_SOCK`), both built |

A simpler first step the owner also named: an outside command that runs
`ssh` outside the sandbox with the key.

To check before building: that `ssh`, `git` and `scp` are content with
an agent that refuses everything but list and sign (DevVM's relay says
yes); the helper under ateam-fence on both systems.

## 11. Built from this design (2026-12-10)

Four things, in the order the owner asked for them.

**The URL says `ateam`, and each proxy has its own password.**

- `http://ateam:PASSWORD@HOST:PORT`. The name is a constant of the
  proxy and of what keeps a key out of logs (`redact`), both in the copy
  of DevVM's code: `scripts/sync-devvm-proxy.sh` now changes it in both,
  and in their tests, which pass.
- A password per proxy: one per VM (kept over its restarts), one per
  sandboxed command (made at its start).

**No secret on a command line.**

- A VM's proxy URL was in `limactl edit`'s arguments. limactl is now
  given a stand-in, which ateam replaces in the VM's `lima.yaml` by a
  file write.
- The start check and the provision scripts no longer carry the URL in
  their arguments: they read it in the VM, where Lima wrote it
  (`/etc/environment`).
- A test reads every command line of a confined start and wants the
  password on none.

**One log a proxy, each line naming its proxy; `ateam proxy logs`.**

- Each line had the proxy's name already (`vm`): a VM's name, or
  `FOLDER-ID-sandbox` for the commands of a working folder.
- `ateam proxy logs [--blocked] [-n N] [--json] [--all]` merges the logs
  of the current folder's proxies in time order. It does not follow
  (`ateam vm log NAME -f` follows one VM's).

**ateam's proxy takes over from fence's for a sandboxed command.**

- Started by `ateam fence-exec`, the process that starts the command
  under fence, and ended with it: one proxy a sandboxed command, also
  for a place's command and an unattended run. Planning and a dry run
  start nothing.
- Its port and password are made at that moment and never leave that
  process and the proxy's own config file (removed when it ends; its
  log stays).
- fence's lists are emptied and its `upstreamProxy` is set, with
  `defaultAction = "proxy"`: every HTTP and HTTPS request goes to
  ateam's proxy. fence's SOCKS proxy then refuses everything: SOCKS is
  closed for the command.
- **A change in the fence fork**: its CONNECT to an upstream proxy now
  sends the credentials of the upstream's URL (it did for plain HTTP
  only). Without it HTTPS gets a 407 from ateam's proxy.
- Differences a user sees: a host with no port is ports 443 and 80
  (fence took any port); nothing but HTTP and HTTPS leaves the sandbox;
  `domains = ["*"]` stays fence's, not logged. The nono backend is
  untouched: its network is nono's own.
- The proxy's child must be confined, as for a VM: a command whose
  proxy cannot confine its child does not start.

Run for real:

- Linux, in a container (`make test-sandbox-docker`), with the fork's
  change: an allowed host is reached, another refused, a direct
  connection refused.
- macOS, by the owner, 2026-12-11, at 44f2a3b:
  `make test-sandbox-ateam-fence` and `make test-vm` (all eight checks)
  pass. The sandbox proxies ran with their child confined (`full
  seatbelt`).
- Linux (`meerdog`), by the owner, 2026-12-11, at 1d9be60:
  `make test-vm`, all eight checks pass.
- An agent under the new proxy, macOS, by the owner: `ateam exec` in
  minimon with a VM profile ran `make build-all` to the end.

After that run, `ateam proxy logs` takes a folder
(`ateam proxy logs FOLDER`, from anywhere) and says when there is no
decision to show: a command that asks the network for nothing (the
`docker` client talks to a socket) has a proxy and an empty log.

## 12. Transparent mode: the forwarder, built (2026-12-11)

The forwarder of section 5 exists in DevVM already, in two halves, and
ateam uses both as they are.

- **In the proxy** (copied before, `internal/vmproxy/proxy/transparent.go`):
  a reserved CONNECT target, `transparent.devvm.proxy:PORT`. The proxy
  reads the host in the connection's first bytes (a TLS server name, or
  an HTTP request's Host) and judges it as it judges `CONNECT host:PORT`.
  A connection that names no host is refused.
- **In the VM** (`internal/vmproxy/guest/transparent.sh`, DevVM's
  `assets/guest/transparent.sh`, copied by the sync script and
  embedded): `dnsmasq` answers every name with one stand-in address,
  `198.18.0.1`, and asks no server; `nftables` sends what connects to
  that address (ports 80, 443 and those the VM's rules name) to a
  `socat` listener, which makes it a CONNECT to the VM's proxy for the
  reserved target, with the VM's password. DNS from containers goes to
  the same `dnsmasq`.

What ateam does:

- `base.sh` installs `dnsmasq-base`, `socat` and `nftables` (the
  program of dnsmasq alone: its package would start a service).
- At each confined start, after the VM is up: the script is put in the
  VM and run as `setup 198.18.0.1 transparent.devvm.proxy`, the proxy's
  URL on its input (not on a command line). Exit 3 (an image without the
  programs) is not an error: that VM has no transparent mode.
- With it, **the Docker client's config holds no proxy and no
  password**: containers and build steps are told nothing and work. The
  Docker daemon is still told its proxy, in the VM.
- The start check changed: a connection by number must fail; a name on
  no list must be refused both through the proxy as told and with no
  proxy told (which shows transparent mode carries to the proxy).
- The password is in the VM (a file of the forwarder's user, the VM's
  environment). As section 3 says, that is no secret from a command that
  has the VM's Docker; it is no longer in anything the launch's sandbox
  reads on the host.

What it is not: a boundary. Root in the VM can remove it. The VM is held
to its proxy from outside either way; transparent mode only makes tools
that are told no proxy work, and takes the proxy out of Docker's client.

First real run (owner, macOS, 2026-12-11): the image build stopped on
the new check, "a tool that is told no proxy does not reach the proxy",
curl saying the name did not resolve. The fault was the check's: it
asked for `ateam-self-check.invalid`, and the VM's resolver
(systemd-resolved) answers `.invalid` itself, without asking any server,
so dnsmasq was never asked. The check now resolves an ordinary name and
wants the stand-in address, then connects to that address with the
unlisted host in its `Host` header and wants the proxy's 403.

**Run again by the owner, macOS, 2026-12-11, at be611b1**: `make
test-vm` passes, all nine checks, the new one included: a container
that is told no proxy reaches a listed host, and not another. The
blocked list no longer holds snapd's requests. Linux (`meerdog`), at
821bfaa: the same nine checks pass.

Tested with stand-ins (what the guest is given, the order, the config
without a proxy, the three failures of the check, an image without the
programs). Not run for real: `make test-vm` has a new check, a container
that is told no proxy and reaches a listed host.

## 13. One proxy, HTTP and SOCKS on one port; fence runs none (built 2026-12-15)

What sections 2, 4 and 6 describe as two proxies in a row for a sandboxed
command (fence's, then ateam's) is one now.

- **The proxy's code is ateam's own** (`internal/vmproxy`, first copied
  from DevVM). It is edited as needed; nothing is synced.
- **SOCKS5 on the same port as HTTP** (`internal/vmproxy/proxy/socks.go`).
  The first byte of a connection tells the two apart. A SOCKS request is
  handed on as the `CONNECT` it means, so the rules, the limits and the
  log are the same code. It takes the proxy's user and password. Its log
  lines carry `"via":"socks"`.
- **A name that resolves to a loopback, private or link-local address is
  refused**, whether or not the address is listed. The address is
  reached by an entry that is the address itself. The reason, in the
  refusal: whoever answers for the name could point it at this machine
  or its network.
- **fence starts no proxy when ateam's runs** (`Manager.SetExternalProxy`
  in the fork). It is given the port, holds the command to it (macOS:
  one line of the profile; Linux: the command's own network namespace,
  with one port carried to ours), and sets no proxy variable. ateam sets
  them in the command's environment, with the password: never on a
  command line.
- **What changed for the command:** it now sees the proxy's password, in
  its own environment. Before, fence's proxy added it. The password is
  made for that one command and opens only that command's own list.
- **Where fence's own proxies remain:** a command with no host (they
  refuse everything) and `domains = ["*"]` (every host, no log).
- **A host with a port, an address, a range** in a sandboxed command's
  `domains`: fence's file holds names alone, so ateam gives these to its
  proxy when the command starts (`ateam fence-exec --reach`).
- **localhost is the sandbox's rule, not the proxy's**: it holds for any
  protocol. On macOS one port at a time or all (2026-12-16); it limits
  what a sandbox reaches and hides no service from the others, which
  share the same localhost (ISOLATION.md).
- **A VM** is told `ALL_PROXY` beside `HTTP_PROXY`, the same port.
- **Not built:** ssh through the proxy (section 10). ssh does not read
  `ALL_PROXY`, and `nc -X 5` has no SOCKS password: it needs a small
  command of ateam's as its `ProxyCommand`. In a VM the relay of section
  14 asks no password: `ProxyCommand nc -X 5 -x 127.0.0.1:61078 %h %p`
  is enough there (not run for real).

## 14. In a VM, a tool is told a relay that asks no password (built 2026-12-22)

The problem (planify's report, `plans/feature_vm_remaining_work.md` 1.5):
the VM's variables were `http://ateam:PASSWORD@192.168.5.2:PORT`. A
browser takes the host and the port and drops the rest, the proxy
answers 407, and a headless Chromium then loses its mouse input with no
error. Every project would have had to find a flag per tool.

- **The variables name a relay**: `HTTP_PROXY`, `HTTPS_PROXY` =
  `http://127.0.0.1:61078`, `ALL_PROXY` = `socks5h://127.0.0.1:61078`. No
  user, no password.
- **In the VM**: one more `socat` listener of transparent mode's service
  (`internal/vmproxy/guest/transparent.sh`), on `127.0.0.1:61078`. Each
  connection becomes a `CONNECT relay.devvm.proxy:61078` to the VM's
  proxy, with the VM's password from the same file transparent mode
  uses. It reads nothing of what the tool sends.
- **In the proxy** (`internal/vmproxy/proxy/relay.go`): what follows
  that `CONNECT` is served as a proxy connection whose password was
  checked: absolute-form HTTP, `CONNECT`, SOCKS5 with no authentication.
  Same rules, limits and log as the proxy's own port. The reserved name
  is not taken without the password, nor inside a relayed connection.
- **Who writes the variables**: Lima's config keeps the URL with the
  password, and Lima writes it to `/etc/environment` at each boot: the
  image's build and the boot need a proxy before any relay runs. At each
  start, once the relay runs, ateam puts the relay's URLs in their place
  in `/etc/environment` and writes `/etc/profile.d/ateam-proxy.sh` for
  login shells (Lima's shell runs every command in one, over an ssh
  session opened before the change). The profile script does nothing
  until `/run/ateam/relay` exists, which ateam writes at each start.
- **What still holds the password**: Lima's config, the files of
  transparent mode and of the relay, Docker's daemon in the VM. A VM
  whose image has no `socat` has no relay and keeps the old variables.
- **What the password protects is unchanged.** The proxy's port on this
  machine asks it of every connection. The relay is on the VM's
  loopback: no container on a bridge and nothing on this machine reaches
  it, and 61078 is refused in `ports`. Inside the VM the password was
  readable before and still is: the change is that a tool need not
  carry it.
- **A start checks it**: through the relay, with no password, a host on
  no list gets the proxy's 403.
- **Not covered**: a sandboxed command on this machine. Its variables
  hold its proxy's password (section 13), so a browser started in a
  sandbox has the same fault. A relay there needs an endpoint only that
  sandbox reaches, which a port of this machine's loopback is not
  (`plans/feature_vm_remaining_work.md` 1.5, "Later").

## 15. ateam behind a proxy: an upstream from the environment (built 2026-12-23)

Found by running ateam's sandbox probes inside a VM of ateam's: the
sandbox's proxy connected directly, and reached nothing.

- A proxy of ateam's (a sandbox's, a VM's) takes the proxy of ateam's own
  environment as its upstream: `HTTPS_PROXY` for tunnels, `HTTP_PROXY` for
  plain HTTP, `NO_PROXY` for what goes directly (`vm.EnvUpstream`, read by
  `cmd`'s `envUpstream`). The upstream code is the one that came with the
  proxy; ateam did not configure it before.
- The list is applied by ateam's proxy before anything is sent upstream.
- A name sent upstream is resolved there. ateam's proxy still asks this
  machine's resolver, and refuses a name that resolves to a local address.
  In a VM of ateam's the resolver gives every name the address of
  transparent mode: that is taken as no answer, and such a name goes
  upstream only when the list names it, as for a name that does not
  resolve (`floorUpstream`).
- Only an `http://` proxy can be an upstream. Another kind is named in a
  warning and not used.
- A proxy reads its upstream at its start alone. A VM that runs keeps the
  one it was started with; a launch or `ateam vm up` that finds other
  variables says so, and a stop then a start takes them.
- The upstream's URL may hold a company's password. It is in `proxy.json`
  (mode 600): for a VM until it is stopped, for a sandboxed command only
  while its proxy starts. The proxy's logs name the upstream by host and
  port.
- Run for real: `make test-sandbox-ateam-fence` in the Linux VM of ateam's
  own development, where every check now passes as a plain user.
