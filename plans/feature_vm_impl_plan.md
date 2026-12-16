# Implementation plan: the simpler VM design and one proxy

**Done, 2026-12-16, but for ssh (I3) and the later cleanup of names.**
Steps A1 (0dd1119), A2 to A5 (782bc07), A6 and B1, B3 (49ec2d9), B2
(8035752), D (b0e60dc) are built and pass on macOS and Linux. What is
left, and the limits of what is built, are in
`plans/feature_vm_followups.md`, "Status". Where the build left this
plan:

- One VM a launch, not several.
- `vm build` and `vm prune` went; `vm prune` came back for the images
  nothing uses, because two folders may define one block differently.
- SOCKS is in the proxy itself, on the HTTP port: no separate listener,
  no second port for a VM.
- The proxy's code is edited directly: the rule below that forbids it is
  void, and `scripts/sync-devvm-proxy.sh` is deleted.
- A name that resolves to a local address is refused; the refusal does
  not name the address it resolved to.
- `make test-sandbox` and `make test-vm` can be run by the agent on the
  owner's Mac.

Written 2026-12-14 at commit 991074c. **What to build, in what order,
and how to know each step is done.** The decisions and their reasons
are in `plans/feature_vm_followups.md` (section 0: "Decided, to
implement", "The simpler VM design", "SOCKS: the rules decided") and in
`VM_DOCKER_PROXY_DESIGN.md`. This file does not repeat the reasons.

Where the code is today: DEV.md, "VMs: where the pieces are".

## Rules for whoever builds this

- Never commit without the owner saying so. `make run-ci` before each
  commit. No `git -C`, no worktree, no `$()` in a commit message.
- The agent's own sandbox cannot start a VM or a nested sandbox. Real
  runs are the owner's: give ONE command. `make test-vm` is the real
  test (macOS, and Linux on `meerdog` after a push).
- ~~`internal/vmproxy/` is DevVM's code, never edited by hand.~~ Void
  since 2026-12-14: it is ateam's own.
- No secret on a command line, ever. No secret in a file another
  project's sandbox can read.
- Each step below leaves the tree building, `make run-ci` passing, and
  the behaviour of the steps before it intact.
- The owner works in this repository too. Before a step, look at
  `git status` and `git log`: a change that is not this work's is the
  owner's, and is left alone. `make test` now runs with `-short`
  (820c9f0): see CLAUDE.md for which target runs what.

## The three work packages

| | What | Depends on | Size |
|---|---|---|---|
| A | The VM refactoring (I4) | nothing | large, six steps |
| B | One proxy with HTTP and SOCKS, fence's own gone (I2) | nothing; joined with A at the end | medium |
| D | After A and B: `ateam vm exec`, the skill that tells the agent; ssh documented (I3) | A, B | small |

**Not in this work (owner, 2026-12-14): any protection of `.ateam`.**
The check of `.ateam` around a command (I1) is put off: handling it
properly needs deeper changes, the important state moved out of that
folder so that it cannot be tampered with. For now it is accepted and
documented: a VM that mounts the project mounts its `.ateam` too, which
goes around the sandbox's rules because a VM's mounts are cruder, so an
agent can tamper with its own project's state. What limits it: the
profile an agent is started with is usually kept outside the project,
so that part is safe; and between the agent's sandbox and the VM's
listed mounts, it reaches nothing else. ISOLATION.md says so already;
step A6 makes that text say it in these words.

A and B touch different files and can be built side by side:

- A: `internal/vm/`, `internal/runtime/vm.go`, `cmd/vm.go`,
  `cmd/vm_launch.go`, `defaults/`.
- B: a new package for the SOCKS side, `cmd/sandbox_proxy.go`,
  `cmd/sandbox_fence.go`, the fence fork.

## A. The VM refactoring

### A1. A driver interface, and Lima behind it (no change of behaviour)

- `internal/vm/driver.go`: the interface, with its contract in comments,
  **including what a driver must do to hold a VM's network and the two
  command lines the Lima driver runs for it** (follow-ups, "What a
  driver must do to hold a VM's network").

  ```go
  type Driver interface {
      Name() string
      Check(ctx context.Context, name string) error          // the tool is there, new enough
      List(ctx context.Context) ([]Instance, error)
      CreateBase(ctx context.Context, name string, def BaseDefinition) error
      Clone(ctx context.Context, from, to string, mounts []Mount) error
      SetMounts(ctx context.Context, name string, mounts []Mount) error
      CanHold(inst Instance) error                           // why this VM's network cannot be held here
      // Start starts a stopped VM with its network held to the proxy of
      // hold (nil: the technology's own network), and says how the VM
      // names its proxy.
      Start(ctx context.Context, inst Instance, hold *Hold) (Facts, error)
      CheckHeld(ctx context.Context, name string) error      // seen from this machine (Linux: QEMU's command line)
      Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error)
      Stop(ctx context.Context, name string) error
      Delete(ctx context.Context, name string) error
      PIDFile(name string) string       // the VM's host process: the proxy's lifeline, the identity of a start
      DockerSocket(name string) string
      LookCommand(name string) string   // for an error message
  }
  type Hold struct { Listen, URL, StateDir string }
  type Facts struct { ProxyInVM string }
  ```

  As built (A1), where it differs from the first sketch: the stand-in of
  the proxy URL is the Lima driver's own business, so `Hold` carries the
  real URL and the contract says it goes on no command line; the Docker
  socket and the identity of a start are asked of the driver by name
  (`DockerSocket`, `PIDFile`), because a VM that already runs is reused
  with no start; `CanHold` and `CheckHeld` carry what was Lima-specific
  in the core (the system, QEMU only on Linux, QEMU's command line).
  For A1 `BaseDefinition` is a Lima template name with sizes, or a VM to
  copy (today's image layers); A3 replaces it.

- `internal/vm/lima/`: today's `lima.go`, `qemu.go`, `confine.go`
  moved there and made to fit, with the held start in `start.go`
  (`up.go` turned out to be the same for any driver and stays). What is Lima's moves with
  them: the stand-in of the proxy URL replaced in `lima.yaml`, the
  `hostResolver`, `dns` and `portForwards` edits, the ssh port, the
  `sock` folder's `chmod`, `ha.pid` as the identity of a start.
- `internal/vm/machines.go` keeps what is common: the proxy, the root
  setup through `Exec` (transparent mode, Docker's proxy), the start
  check, stop, remove, the keeper. It holds a `Driver`, not a `*Lima`.
- Tests: `fakeLima` becomes a fake `Driver`. The tests of Lima's own
  command lines stay with the Lima driver.
- Done when: `make run-ci` passes and `make test-vm` passes unchanged on
  macOS and Linux.

### A2. The new `vm` block and the profile's `vm` block

- `internal/runtime/vm.go`, top-level block: `driver` (default
  `"lima"`), `create_template` or `clone_image` (one of the two),
  `build_domains`, `idle_stop` (default `"never"`),
  `export_docker_socket`, `mounts`, `domains`, `deny_domains`. Gone:
  `template`, `from`, `provision`, `cpus`, `memory`, `disk` (sizes are
  the template's).
- Profile: a block `vm "NAME" { mounts, domains, deny_domains }`. Lists
  add up across `use` and on top of the definition's. Gone: the profile
  attributes `vm` and `mounts`. A config that still has them gets an
  error that says what to write instead.
- A VM's hosts are its blocks' `domains`, not the profile's.
- `defaults/ateam.hcl`: `vm "docker"` with a `create_template` (Lima's
  format, as text) that does what `vm/base.sh` and `vm/docker.sh` do
  today, each part leaving at once when its work is done (Lima runs it
  at every boot); `export_docker_socket = true`; Docker Hub's three
  hosts. Without `sshfs`. Profiles: `capability/docker` (`vm "docker"
  {}`, no mount), `capability/docker-host-danger` (today's
  `tools/docker`). `tools/docker` and `tools/docker-vm` go. `sandbox`
  and `dev/...` keep their names.
- Done when: the config tests cover the block, its errors, the adding up
  of lists, and the built-in definitions load.

### A3. One base image a block, rebuilt when its definition changes

- `internal/vm/image.go`: the key is a hash of the driver's name, the
  template text and the build hosts. The base image is `img-BLOCK-KEY8`.
- Build: `Driver.CreateBase` from the template (Lima: the text written
  to a file, `limactl create --mount-none --containerd=none FILE`, then
  ateam's own edits), one confined start with `build_domains` (Lima runs
  the template's scripts and returns when they are done), stop, the
  `built` mark. The block's former base image is removed.
- `clone_image`: no build; the source is the named stopped VM.
- A VM records the image it was cloned from. When the block's image is
  another now, the launch says so once and keeps the VM
  (`ateam vm rm NAME` to get the new one).
- `ateam vm rebuild [VM]`: the base image built again.
- Gone: the chain, the keys by layer, ateam's script runner,
  `defaults/vm/*.sh`.
- Done when: unit tests (the key follows the template and the hosts; a
  second use builds nothing; a changed template builds anew and removes
  the old; a failed build leaves no mark), and a real build of
  `vm "docker"` on macOS.

### A4. The launch

- `cmd/vm_launch.go`: a launch's VMs come from the profile's `vm`
  blocks. `DOCKER_HOST`, `DOCKER_CONFIG` and the socket only for a VM
  with `export_docker_socket`; at most one such VM a launch.
- The keeper only for a block that sets `idle_stop`.
- Done when: `make test-vm` passes with the script moved to the new
  profile syntax (its idle check sets `idle_stop` in its profile file).

### A5. The commands

- Names optional: none is this folder's VMs, a block's name is this
  folder's VM of that block, a full name is that VM, `--all` is every
  folder's. For `up`, `stop`, `rm`, `log`, `rebuild`. `ls` puts this
  folder's first and marks them.
- `ateam vm build` and `ateam vm prune` go. `ateam vm proxy` becomes
  `ateam proxy run`.

### A6. Docs

- COMMANDS.md, CONFIG.md, ISOLATION.md, DEV.md ("VMs: where the pieces
  are"), CLAUDE.md. A short note for a config written before: what
  `vm = "docker"`, `mounts`, `tools/docker-vm` become.

## B. One proxy: HTTP and SOCKS, for a sandbox and for a VM

To find out first, and write down before building (half a day):

1. What the copied proxy does with an address in a rule and in a
   request, and with a name that resolves to a local address
   (`internal/vmproxy/proxy/policy.go`, `dial.go`: not read yet). The
   rules decided are in the follow-ups, "SOCKS: the rules decided".
2. Where a SOCKS listener can live without editing the copy. The likely
   way: a small listener of ateam's own, beside each proxy, that takes
   SOCKS5 requests and opens each as `CONNECT name:port` to that proxy
   with its password. The proxy then judges and logs as for any request.
3. How fence stops running its own two proxies: a mode in the fork where
   it is given the ports to hold the command to, and starts none.

### Found out (2026-12-14, by reading the code; nothing was run)

**1. Addresses and local names in the copied proxy
(`internal/vmproxy/proxy/policy.go`, `proxy.go`, `dial.go`).**

- It already does most of what was decided. An address is allowed only
  when an address rule lists it. A name that resolves to a loopback,
  private or link-local address is refused: 403, and a `blocked` event
  with the reason `it resolves to an internal address; allow the address
  itself to reach it`.
- No rebinding hole: the name is resolved again when dialed, checked
  again, and the addresses are dialed, never the name.
- Rule forms it reads: `host`, `*.host`, `10.0.0.5`, `10.0.0.0/8`,
  `[v6]:port`, `:PORT`, `:*`, `!` for a refusal. With no port: 443 and
  80 only, so `10.0.0.5` alone does not open 5432.
- Gaps against the decision:
  - The refusal's text is DevVM's (`devvm network allow HOST`) and names
    neither the address nor the entry to write. The copy is not edited:
    ateam says it where it reads the log (`cmd/proxy_logs.go`).
  - A name that resolves to a local address goes through when that
    address is also listed. The decision was "refused". Closing it is a
    change in DevVM. **Open: accept it, or ask upstream.**
  - `localhost:5432` cannot be an entry (the name resolves to loopback):
    it is written `127.0.0.1:5432`. ateam's `PolicyText` refuses any
    `localhost` entry today and refuses a range (`/`): to change in B.
  - HTTPS to an address: the proxy wants no TLS name, or the address
    itself. A SOCKS client that resolves the name itself and then does
    TLS is refused. In practice only `socks5h` (the name sent to the
    proxy) works for TLS.

**2. Where a SOCKS listener lives.**

- The copy has no SOCKS server. The way planned holds: a small listener
  of ateam's own turns each SOCKS5 request into `CONNECT host:port` to
  the proxy, with `Proxy-Authorization: Basic ateam:PASSWORD`. The proxy
  judges and logs.
- Limits: a SOCKS answer is a code with no text; the proxy answers 403
  for a refusal and for a failed connection alike (only the text of the
  body differs). The listener answers "not allowed" for a 403 and the
  log says which.
- For a sandboxed command: threads of `ateam fence-exec`, which runs
  outside the sandbox and already holds the proxy's URL in memory. No
  new process, nothing on a command line. It reads bytes from the
  sandboxed command with the user's access and is not confined like the
  proxy's child: it must stay small and open only the proxy's port.
- It must not be a service any local process can use: the listener asks
  for the proxy's user and password (SOCKS5 username/password) and hands
  them on. It then holds no secret. Cost: `nc -X 5` has no SOCKS
  password, so ssh uses the HTTP proxy's CONNECT
  (`ProxyCommand nc -X connect ...` with a password does not exist
  either: **the ssh recipe needs its own small command, `ateam proxy
  connect HOST PORT`, reading the URL from the environment**).
- For a VM: the VM reaches one port of this machine, by ateam's own
  rule (macOS profile, QEMU `guestfwd`). Two ways: a second port (two
  rules, two checks), or the listener inside the VM beside transparent
  mode (needs a Linux program in the guest). **Open: which.** Transparent
  mode covers neither port 22 nor address rules.

**3. fence with no proxy of its own (`~/projects/fence`).**

- `Manager.Initialize` always starts both proxies; no setting turns them
  off. The smallest change: a mode where the caller gives the two ports;
  fence starts none and passes those ports to the code that already
  takes `httpPort` and `socksPort`.
- macOS: per port one profile line
  (`allow network-outbound (remote ip "localhost:PORT")`).
- Linux: the command is in its own network namespace; two `socat` on
  the host carry a Unix socket to `localhost:PORT`, and fence's helper
  in the sandbox listens on `127.0.0.1:3128` and `:1080`. It only needs
  ports: pointing it at ours works unchanged.
- In that mode fence must not write the proxy variables: on both systems
  it puts them on a command line (`env VAR=... sandbox-exec`,
  `bwrap --setenv`). ateam sets them in the command's environment, as it
  does today.
- Without fence's proxy between, each tool must send the password of
  the proxy URL itself. A tool that ignores it gets 407. Not checked
  tool by tool.
- A `*` list is left to fence's own proxy today
  (`cmd/sandbox_proxy.go`): with none, an open list needs its own rule
  in ours (`**`). To decide in B2.

### Decided after the findings (owner, 2026-12-14)

- **The proxy's code is ours.** There is no upstream: `internal/vmproxy`
  is edited as needed, and "devvm" leaves the names, headers and
  messages. This replaces the rule "never edit the copy" and the
  workarounds above that followed from it.
- **A name whose local address is also listed is refused**, as decided:
  changed in the proxy itself.
- **SOCKS on the same port as HTTP, in the proxy itself.** The first
  byte of a connection tells the two apart (a SOCKS5 request starts
  with the byte 5, an HTTP request with a letter). So: no separate
  listener, no second port for a VM, no second rule or check, nothing
  new in `ateam fence-exec`. SOCKS5 with user and password (the
  proxy's), by name (`socks5h`) or by address. The refusal's text and
  the log line are ateam's own, and the log says a request came by
  SOCKS.
- B1 becomes: SOCKS in the proxy (same port), the local-address rule,
  the texts. B2 (fence starts no proxy, both variables point at the one
  port) and B3 (a VM: `ALL_PROXY` beside `HTTP_PROXY`) get simpler.

- **Later cleanup, decided (owner, 2026-12-15): plain "proxy"
  everywhere.** `scripts/sync-devvm-proxy.sh` is deleted. What still
  says "devvm" inside the code goes: the package path
  (`internal/vmproxy` to `internal/proxy`), comments, the reserved host
  names (`devvm.proxy`, `transparent.devvm.proxy`, in the proxy and in
  `guest/transparent.sh`, which must change together), the `devvm-` VM
  names of test data, and the features ateam does not use (the Nix
  cache, links, agents' logins), each looked at before it is removed. A
  step of its own, after packages B and D: hundreds of lines, no change
  of behaviour meant, `make test-vm` on both systems after it.

Then:

- B1. The SOCKS listener (new package, tests against a real proxy
  process in a test: allowed name, refused name, an address that is
  listed, one that is not, a name that resolves to a local address and
  its error text).
- B2. The fence fork's mode, pinned in `go.mod`; `ateam fence-exec`
  starts ateam's proxy and its SOCKS listener and gives fence their
  ports. `ateam proxy run` starts both.
- B3. For a VM: the same listener started with the VM's proxy, and the
  VM told of it.
- B4. Docs: the address caveat, why a name is not followed to a local
  address, ssh through the proxy (`GIT_SSH_COMMAND` with a
  `ProxyCommand`, a `ProxyCommand` for plain ssh) (I3).
- Done when: `make test-sandbox-ateam-fence`, `make test-sandbox-docker`
  and `make test-vm` pass, and a check added to one of them shows a
  SOCKS client reach a listed host and be refused another.

## D. After A and B

**Built 2026-12-15**, but for ssh: `ateam vm exec`, the outside command
`ateam-vm-exec`, the skill mechanism (`internal/skills`, texts in
`defaults/skills/`) with the VM's skill as the first.

- Settled while building the skill: it is installed for Claude Code
  (`.claude/skills/`) and for Codex (`.agents/skills/`, the folder its
  docs name; one OpenAI page still says `.codex/skills`, and no real
  Codex session was run to check), the same file; the file is ateam's and written
  again at each launch that has a VM; its folder holds a `.gitignore`
  that ignores the folder, so the project's own is not touched; it stays
  after the launch, because other launches of the folder may use it, and
  its text tells the agent to check that `ateam-vm-exec` exists.
- **ssh through the proxy is a work item of its own, put off (owner,
  2026-12-15).** What is known: ssh does not read `ALL_PROXY`; `nc -X 5`
  has no SOCKS password; so it needs a small command of ateam's as
  `ProxyCommand` (it reads the proxy's URL from the environment and
  opens `CONNECT host:22`), set through `GIT_SSH_COMMAND` for git. The
  proxy side is built: port 22 is carried when `HOST:22` is in `domains`.

What was planned:

- `ateam vm exec [VM] -- CMD...`, and the outside command
  `ateam-vm-exec` ateam adds beside `ateam-vm-up`: a command run in the
  launch's VM, as its user.
- **A skill file tells the agent** (owner): ateam puts a skill in the
  project's `.claude/skills/` when a launch has something to say. Built
  as a general means, not for VMs alone: a small registry in ateam of
  skills it can install (a name, a text, when it applies), so that
  others follow, for one a skill that helps an agent work out what its
  sandbox refused it (nono, ateam-fence). The first skill: "you have a
  Linux VM", with `ateam-vm-exec` and `ateam-vm-up`.
  - To settle when building: where the file goes for an agent that is
    not Claude; that the file is ateam's and is replaced, not edited;
    that it is left out of git (`.gitignore`); what happens to it when
    the launch ends.

## Settled with the owner, 2026-12-14

1. The agent is told by a skill file, built as a general means (D).
2. More than one VM in a profile is allowed if it costs nothing with
   what exists; else one VM a profile is an acceptable limit. At most
   one exports a Docker socket.
3. A config written before gets an error that says what to write. The
   old form is not read.
4. The fence fork may be changed again for B (its own proxies not
   started), committed and pushed by the owner, then pinned.

## Order

1. A1 (a move with no change of behaviour).
2. A2, A3, A4, in that order; B's three questions beside them.
3. A5, A6; B1 to B4.
4. D.

The owner's real runs: after A1, after A4, after B2, after B3.
