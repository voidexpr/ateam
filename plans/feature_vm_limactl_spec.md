# Spec (draft): `limactl` for the command of a launch

**Replaced, 2026-12-14**: the owner chose a simpler way
(`plans/feature_vm_followups.md`, "A VM as a capability for an agent"):
one VM given by ateam, a command to run things in it, and the agent
free inside it; no handling of `limactl` by ateam. What follows is kept
for the record.

Draft, 2026-12-11, to decide with the owner. Nothing here is built.
It is item c of the order of work in `plans/feature_vm_followups.md`,
and the second goal of the VM work: a whole VM as a capability for an
agent, not Docker alone.

## Goal

A command whose profile gives it a VM can type `limactl` as it knows
it, and work in that VM: run commands in it, stop it, start it again.

- It reaches **the VM of its launch and no other**.
- It **cannot change what the VM is**: its mounts, its network, its
  sizes, its image. Or only to narrow it (later).
- A start always goes through ateam, so the VM is **always confined**.

Agents know `limactl`. Nothing new to teach them but the VM's name.

## How it works

The same way as `ateam-vm-up` today: an outside command ateam adds to a
launch whose profile has a VM.

```
the command (in its sandbox)          outside the sandbox
  limactl shell VM -- make test  ──►  broker ──► ateam _vm-limactl VM ...
                                                   │ reads the arguments
                                                   │ refuses what is not allowed
                                                   ▼
                                       limactl, LIMA_HOME=~/.ateam/lima
                                       or ateam's own stop / confined start
```

- The entry: `limactl * => ATEAM _vm-limactl VMNAME @ unsandboxed`. The
  sandbox gets a `limactl` shim first in its `PATH`, as for `ps`.
- `ateam _vm-limactl` is ateam's code, outside the sandbox. It is given
  the VM's name by ateam, not by the command: the command cannot name
  another.
- It parses the command line itself. A verb, a flag or a VM it does not
  know is refused with a line that says why. Nothing is passed through
  unread.

## What the command may type

| Typed | What happens |
|---|---|
| `limactl shell VM [--workdir DIR] [--shell SH] [--] CMD...` | Run in the VM, as its user (who has sudo there). `--start=false` is forced: a shell never starts a VM |
| `limactl list` / `ls` | The launch's VM alone, in limactl's own format (`--json`, `--format`, `-q` kept) |
| `limactl stop VM` | ateam's stop: the VM, its proxy, its keeper |
| `limactl start VM` | ateam's confined start, never limactl's own. No flag |
| `limactl restart VM` | The two above |
| `limactl info`, `--version`, `--help` | As they are |

Refused, each with its reason:

| Typed | Why |
|---|---|
| Another VM's name, or none where one is needed | The launch has one VM |
| `edit`, `create`, `clone`, `delete`, `rename`, `factory-reset`, `disk`, `snapshot`, `protect`, `unprotect`, `autostart`, `template`, `prune` | They change what the VM is, or make and remove VMs |
| `copy` | It reads and writes files of the host with the user's access, outside the sandbox. The VM's mounts are the way to pass files |
| `tunnel`, `network`, `sudoers`, `show-ssh`, `screenshot`, `watch` | They open a path to the host, or are not a command's business |
| `shell --start`, `--preserve-env`, `--sync`, `--reconnect` | A start must be confined; the host's environment and folders are not the VM's |
| `start` or `stop` with flags | A start's flags change the VM (`--mount`, `--set`, `--cpus`...) |

`VM` is the launch's VM by its real name, which the launch is told in a
variable (`ATEAM_VM`) and in its summary. `default`, which agents type
by habit, is taken as that VM too.

## What it gives, and what it does not

- **It gives root in the VM.** That is the capability: a Linux machine
  to install, build and test in. A profile with the built-in `docker`
  image already gives as much through Docker.
- **The VM is the boundary, not `limactl`.** What runs in it sees the
  profile's mounts and reaches the profile's hosts, whoever runs it.
  The filter on `limactl` protects the host and the VM's definition, not
  the inside of the VM.
- **No more network than the VM has.** Transparent mode makes tools in
  the VM work without proxy settings; the proxy's list is the same.

## Limits of the first version

- **No input, no terminal.** The broker gives a command no input:
  `limactl shell VM -- cmd` works, `echo x | limactl shell VM -- cat`
  and an interactive shell do not. A later change to the broker.
- **No narrowing.** `edit` is refused whole. Later: fewer mounts, a
  mount made read-only, fewer CPUs or less memory, each checked against
  what the VM has now.
- **No snapshot.** It would let an agent try something and go back.
  Lima has it for QEMU only; later.
- **`lima`**, the short form of `limactl shell`, could be a second shim.

## What changes in ateam

- `cmd/vm_limactl.go`: the hidden command and its reading of a
  `limactl` command line, a table of verbs and flags. All of the safety
  is in that table: it gets the tests.
- `withVMUp` adds the entry beside `ateam-vm-up`, and `ATEAM_VM` to the
  launch's environment.
- `make test-vm`: from inside a sandboxed session, a command runs in
  the VM; `delete`, `edit`, `copy` and another VM's name are refused;
  `stop` then `start` gives a confined VM (the proxy's refusal still
  holds after).
- Docs: COMMANDS.md (`ateam vm`), ISOLATION.md.

## Decided and left open (owner, 2026-12-11)

**This spec is set aside**: what the VM is allowed to see of the host
comes first (`plans/feature_vm_followups.md`, section 0). To pick up
again after.

1. **Who gets `limactl`: only a profile that asks.** The direction to
   explore is profiles as capabilities, easy to audit:
   `capability/lima`, `capability/docker`, `capability/playwright`.
   - A capability that needs only outside commands, file rules, socket
     rules and domain rules is a plain profile: nothing special.
   - Where that is not enough: variable substitution in a profile (as
     done for containers); and only if that is not enough either, a
     block or a flag.
   - Not settled for this case: a direction.
2. **`copy`: refused.**
3. **The VM's name.** `default` is acceptable only if each agent sees
   its own VM under it. Several agents must each be able to have a VM of
   their own: a unique name each, `ateam-PROJECT` by default, and a way
   to name one. To design: how a launch asks for its own VM and not the
   folder's shared one (today one VM per working folder and `vm` block,
   shared by every launch there). Teaching the agent the name through a
   skill added to the project's `.claude/` is to avoid if it can be.
4. **Input for `shell`: open.** What it is about: the command broker
   hands a command its arguments and gives back its output, and no more.
   It does not carry what is typed or piped into the command. So
   `limactl shell VM -- make test` works, and `cat file | limactl shell
   VM -- sh` or an interactive shell does not. Carrying input is a
   change to the broker's protocol, useful to every outside command.
5. **The working folder: a wider question, to settle outside this
   spec.** Likely the project's working folder by default, written with
   the variable substitution ateam has elsewhere, if a variable for it
   exists (to check in COMMANDS.md and CONFIG.md).

## A second approach, from the critical review (owner, 2026-12-11)

To weigh against the brokered filter above, or to have beside it
(`plans/feature_vm_followups.md`, section 4, R3.5).

The owner's use: an agent was given `limactl`, unsandboxed, and
rehearsed a production upgrade in VMs, the bootloader that unlocks LUKS
volumes included. Wanted: the same, with strict file and network rules.

- `limactl` itself is an outside command that runs **in a sandbox
  profile of its own**: its only network is the proxy, its files one
  Lima folder and the allowed mounts.
- The agent makes **any VM it wants** there, with any template and any
  config: all of them are held by that sandbox, whatever they are. No
  filter of `limactl`'s arguments.
- What is known: on macOS, plain Lima starts under a sandbox profile of
  ateam's own with a filtering proxy (experiment of 2026-12-09, and what
  `ateam vm up` does). It does not start under ateam-fence or nono. On
  Linux this shape is not tried, and a `limactl` left to itself starts
  QEMU without ateam's wrapper: nothing holds its network.
- **Worth doing even on macOS alone** (owner): agents get Linux
  machines to experiment in.
- If it holds, part of `internal/vm/machines.go` becomes that profile.

The two approaches differ in what they give: the filter gives one VM
that ateam defines and the agent uses; the sandbox gives a place where
the agent defines its own VMs.

## To decide (as first proposed)


1. **Every profile with a `vm` gets `limactl`**, or only one that asks
   for it (an attribute, or the `vm { }` block of the later design)?
   Suggested: every one. A VM without a way in is of little use, and
   Docker gives as much already.
2. **`copy`**: refused, as above, or allowed for paths under the
   launch's writable folders? Suggested: refused; the mounts do it.
3. **`default` as a name for the launch's VM**: accept it, or want the
   real name? Suggested: accept.
4. **Input for `shell`** (the broker passing standard input): part of
   this work, or after? Suggested: after; most uses are a command line.
5. **A working folder**: `limactl shell` starts in the folder it was
   typed from when the VM mounts it. Keep that, and start in the VM
   user's home otherwise? Suggested: yes.
