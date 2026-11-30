# Command broker: allow-listed commands outside the sandbox

Status, 2026-11-30: **built and working** (build log, "Steps 5 to 7"); user documentation: `OUTSIDE_COMMANDS.md`. What follows is the spec, third version, after the owner's answers (table "Decided" at the end). Steps 0 and 0b, the two experiments, are done on Linux and macOS: a Unix socket works under every backend, and the kernel identifies the caller (sections "Step 0" and "Step 0b"). A second review the same day, against the updated research and the layering of the code, changed the identity model and took the terminal relay out of the first version: its reasons are in "Second review", and the sections below are already in the reviewed state. No feature code is built. What is still open is in "To decide".

Related research: `~/projects/research/Isolation/research_command_broker.md` (Codex, 2026-11-25): the caller is identified by what the kernel says about it, not by a secret or by the socket being hidden. Taken up in "Who is calling".

Context to read first: `ISOLATION.md` (mode ⑤, "Running ateam inside the sandbox"), `SANDBOX_DIFFERENCES.md` (row "Unix socket by path"), `plans/feature_sandboxing_and_attended_agents_impl_steps.md` (sections "Unix sockets on Linux" and "Notes for whoever continues").

## Goal

A sandboxed session can run a short list of commands with no sandbox. The list comes from the profile or the command line of the launch. The commands run through the outer ateam, which stays outside the sandbox.

Why:

- A sandbox cannot start inside another one. The tests of ateam and of fence start sandboxes (`make test-sandbox`, `make test-probe`), and `make test-docker` needs more than a sandbox gives. An agent working on these projects under `ateam chat` cannot run them today.
- Other commands of the same kind: Playwright tests, anything that needs a browser or a device.
- A session without an ateam sandbox is not concerned: it runs the same commands directly.

What it is not:

- Not a security boundary. See "What this opens". It is a named and logged exception, a last resort: for a command that cannot run in a sandbox of its own, when the other choices are a wider profile, running it by hand, or a VM.
- Not the long-term answer for Playwright. That stays a capability of its own, scoped to the server it may reach and the agent that may talk to it (`exposes` and `resources`, phase 4 of the design file). The broker is the short way until then.
- Not nono's command policies: under those the command still runs in a sandbox.

## Summary

- Profile list `outside_commands`, flag `--outside`: the commands allowed, as written. An entry may also say that what the session asks for runs as something else outside (`ASKED => RUN`).
- Under a sandbox backend, every command that starts a sandbox, attended (`chat`, `run`, `shell`) or unattended (`exec`, `report`, `code`, ...), starts a broker in the outer ateam process when the list is not empty. It listens on a Unix socket that only this launch's sandbox can reach.
- Inside the sandbox, `ateam outside -- COMMAND` asks the broker to run the command. The broker checks the list, runs it outside, sends the output and the exit code back.
- Every request is logged, allowed or refused.
- Second phase: each request waits for the user's answer.
- A request that is not on the list is refused. A backend that cannot open the broker's socket refuses the launch, by name.

## Example

```hcl
# ~/.ateam/profiles/ateam-dev.hcl
profile "ateam-dev" {
  use = ["sandbox/fence", "dev/go", "agent/ateam"]
  outside_commands = [
    "make test-sandbox",
    "make test-sandbox-fence",
    "make test-probe",
    "make test-docker",
    "release-notes => cat /Users/x/private/release-notes.md",   # asked for by one name, run as another
  ]
}
```

```bash
ateam chat --profile ateam-dev
ateam chat --profile sandbox/nono,dev/node --outside "npx playwright test"
ateam exec "fix the failing sandbox probe" --profile ateam-dev
```

Inside the session:

```bash
ateam outside                               # what this launch allows
ateam outside -- make test-sandbox          # runs outside, output and exit code come back
ateam outside -- make test-sandbox V=1      # refused: an extra argument
ateam outside -- release-notes              # runs `cat /Users/x/private/release-notes.md` outside
ateam outside -- make install               # refused: not on the list
```

## Configuration

| Where | Name | Meaning |
|---|---|---|
| Profile | `outside_commands` | List of commands. Adds up across `use`, like every list |
| Flag | `--outside "CMD"` | Adds one command for this launch (repeatable). On `chat`, `run`, `shell`, `profile save`, `profile show`, and on the unattended commands |

An entry is a command line split into words on spaces, as `--command` is today.

Matching a request against an entry:

- Word for word, exact. `"make test-sandbox"` allows that and nothing else: no extra argument, no other target.
- No wildcard in the first version (owner, 2026-11-24). A last word `*` for further arguments is added when a case needs it; until then `*` in an entry is a load error, so that its meaning stays free.
- No shell. The broker runs the words as an argument vector. An entry that needs a shell names it (`"sh -c ..."`), which the owner then sees in the profile.
- The first word is compared as written (`make`, not `/usr/bin/make`). The broker resolves it with the `PATH` it had at launch, not the caller's.

### Remapping: what is asked and what runs

In the first version (owner, 2026-11-25): the session asks for one command line and the broker runs another. The session does not need to know, and is not told, what really runs.

```hcl
outside_commands = [
  "make test-sandbox",                                   # runs as written
  "release-notes => cat /Users/x/private/release-notes.md",
  "cat THAT_FILE => cat /foo/bar",                       # same program, another argument
  "db-shell => psql --port 6543 --host 127.0.0.1 app",   # a port the session never sees
]
```

```bash
ateam chat --profile sandbox/fence --outside "db-migrate => make -C /Users/x/ops migrate"
```

- An entry is `ASKED` or `ASKED => RUN`. `=>` is a word of its own. Without it, what is asked is what runs.
- `ASKED` is matched word for word, like any entry. It does not have to be a real program or a real path: `release-notes`, `cat THAT_FILE`.
- `RUN` is what the broker starts: an argument vector, no shell, the launch's environment, the working folder of the request. Everything said about a command applies to `RUN`: its first word is resolved at launch, the warning about a program the session can replace is about it.
- The same `ASKED` twice with different `RUN`, in one profile or across `use`: a load error that names both.
- It stays a plain list of strings: it composes like every other list, and the flag takes the same text.

What the session sees and does not see:

- `ateam outside` lists the `ASKED` side only. A refusal prints the `ASKED` sides only.
- The log, `--dry-run` and `ateam profile show` have both sides. None is readable from inside the sandbox.
- The output of `RUN` comes back to the session. `cat THAT_FILE => cat /foo/bar` hands over the content of `/foo/bar`: that is its purpose, and it is a deliberate hole in the `exclude` that closes `/foo/bar`.
- `RUN` is hidden from the listing, not protected as a secret. A process list can show the arguments of a running command, depending on the backend. Do not write a token in an entry.

Limits of the first version, and where they go later ("Remapping and rules"):

- No arguments carried from `ASKED` to `RUN`: both sides are fixed. When `*` arrives, the further arguments of `ASKED` are appended to `RUN`.
- A word cannot contain a space (the entry is split on spaces, as `--command` is). The block form takes lists.
- No substitution of a placeholder by a secret. The syntax for it exists from the start: the placeholder is on the `ASKED` side (`deploy --token DUMMY`), and a later version lets `RUN` name a secret that the broker fills in from its memory (`deploy --token {{secret.deploy}}`). Until then `{{` in an entry is a load error, so that its meaning stays free.

Checks when the launch is planned:

- The first word resolves to a program. If not: an error that names the entry.
- The program is one the session can replace: a warning, see "A program the session can replace".
- The container is a sandbox backend. On a `none` container the list means nothing: accepted and ignored with one line, since the command already runs outside. (To decide: or an error, as `read` and `write` are on `none`.)

Where the list may come from: any layer, a project's `.ateam/ateam.hcl` and `.ateam/profiles/` included (owner, 2026-11-24). A sandboxed session cannot write either: the project's `.ateam` is closed to it. A list that arrives with a `git pull` is covered by trust on first use when that exists (decision 7 of the design file), like the rest of a project-supplied profile.

### A program the session can replace

The case, with an example:

- The profile has `outside_commands = ["golangci-lint run"]` and, for another reason, `write = ["~/go/bin"]`.
- `golangci-lint` is `~/go/bin/golangci-lint`. The session can overwrite that file from inside the sandbox.
- It then asks for `golangci-lint run`. The broker runs the replaced file, outside.

How it differs from a `Makefile` the session edits: that edit is in the project and shows in `git diff`. A replaced program in `~/go/bin` shows nowhere.

ateam can see it when the launch is planned: it resolves the first word of each entry and knows which folders the policy makes writable.

Decided (owner, 2026-11-24): a warning at each launch and in `--dry-run`, for now. An error by default, with an option to make it a warning, can come later.

- The comparison with `git diff` is weak: a session can also change a project file back before anyone looks. So neither case is caught after the fact, and a warning is what fits.
- The warning names the entry, the program and the `write` rule that covers it, then says what it means:

```
ateam: outside command "golangci-lint run" runs /Users/x/go/bin/golangci-lint,
  which this launch can write (write ~/go/bin, from profile dev/go).
  The session can replace that program and have it run outside the sandbox.
  Unlike a change to a project file, this shows in no diff.
  To avoid it: drop the write rule, or name a program the launch cannot write.
```

A program inside the working folder (`./scripts/test.sh`) is always replaceable and is the same case as the `Makefile`: no warning, covered by "What this opens".

## The client: `ateam outside`

```
ateam outside                                  # lists what this launch allows
ateam outside [--cwd DIR] -- COMMAND [ARG]...  # runs one
```

- Finds the broker through `ATEAM_BROKER`, the socket path, set by the outer ateam for the sandboxed command.
- Sends the words and the working folder. Prints the command's output as it comes, stdout to stdout and stderr to stderr. Exits with the command's exit code.
- A refusal prints the reason and the allowed list, and exits with 126.
- Without a command it lists the entries, one per line as written, so an agent can read them. No separate verb: one command to learn.
- Interrupted (Ctrl-C, the agent's timeout, a closed connection): the broker stops the command, SIGTERM to its process group, SIGKILL after the usual grace.

Outside an ateam sandbox:

| Situation | What `ateam outside -- CMD` does |
|---|---|
| No `ATEAM_IN_SANDBOX`, no `ATEAM_BROKER` | Runs `CMD` directly, in place. One instruction in a project's `CLAUDE.md` then works with and without ateam's sandbox |
| `ATEAM_IN_SANDBOX=1`, no `ATEAM_BROKER` | Error: this launch allows no outside command. The list is empty |
| Another sandbox (an agent's own), no ateam | Runs `CMD` directly; whatever that sandbox refuses fails as it does today |

The `ateam` binary must be readable and executable inside the sandbox. It is today under both backends (fence on Linux already runs it as its helper). A launch whose excludes hide it is refused with the reason.

## The broker

Where it runs:

- In the outer ateam process, the one that starts the sandbox. That process is outside the sandbox under both backends: with nono it is the parent of `nono run`; with fence it is the parent of `ateam fence-exec`.
- As goroutines of that process, not a child process: nothing to start, to find or to clean up, and it ends with ateam. It owns its state; the pool's workers never touch it (`CONCURRENCY.md`). The log file is its only shared resource, written one whole line at a time.
- **Several ateam launches can work in the same folder at the same time** (owner, 2026-11-25). Each ateam process has its own broker, its own socket and its own list. A caller is accepted only by the broker of the ateam process it descends from: see "Who is calling".
- One socket per sandbox profile ateam renders. An attended launch renders one. An unattended command renders one per runner (`buildSandboxContainer`); the runs of that runner share it, as they share the profile file, and they have the same list since the list comes from that profile.
- Attended: started before the sandboxed command, stopped after it. Unattended: started when the first run of the runner is prepared (`Container.Prepare`); it lives until the ateam process ends. The socket path is part of the container's command line, set once when the container is built: `SandboxContainer` stays immutable.
- Attended and unattended launches go through the same code to turn a profile into a launch. Planning has no side effect: the broker starts only when a command is really started, never for `--dry-run`, `profile export` or `ateam probe`, which use the same planning.
- Not started when ateam is itself inside a sandbox (the existing "already inside a sandbox" case): the outer launch's broker, if any, is the one that answers. So a supervisor under `sandbox/nono,agent/ateam` gives its sub-runs the broker of its own launch, with the outer list.

What it does with a request:

1. Identifies the caller ("Who is calling"). Not one of this launch's processes: refused.
1. Checks the working folder: the launch's working folder or a folder below it, compared by real path. Anything else is refused.
2. Matches the words against the list. No match: refused.
3. Runs the command: argument vector, no shell, the checked working folder, stdin closed.
4. Streams the output back, then the exit code.
5. Writes the log line.

The command's environment:

- The outer ateam's own environment at launch, which is the user's terminal environment. Nothing from the caller: a session cannot set `PATH`, `LD_PRELOAD`, `GOFLAGS` or `MAKEFLAGS` for a command that runs outside.
- No `ATEAM_IN_SANDBOX`, no `ATEAM_BROKER`: the command is outside, and what it starts may start sandboxes. That is the point.
- `ATEAM_OUTSIDE=1`, so a script can tell.

Limits of the first version:

- No stdin and no terminal for the command: test runs, not interactive programs.
- Several requests at once run at once. No limit, no queue.
- No timeout of its own: the caller's interruption stops the command.

### Who is calling

From the research note: the broker asks the kernel who is on the other end of the socket, and trusts nothing the caller says. Two reasons it is needed even though the socket is opened for one launch only:

- A launch with `ateam_files = "open"` (profile `agent/ateam`) sees the whole `.ateam/`, the sockets of the other launches in the same project included. On Linux under fence a visible socket can be connected to.
- Several launches in one folder is a stated goal. The list of one must not serve another.

The model, after the second review: **a caller is accepted when the kernel shows it descends from a run of this launch.** Sessions are a supplement for callers that lost their parents.

A run is one sandboxed command ateam started: its root is ateam's direct child, the sandbox wrapper (`nono run ...` or `ateam fence-exec ...`). ateam knows that PID for every run:

- Attended: it starts the one child itself.
- Unattended: every agent reports its PID when it starts and the runner stores it with the run (`CallDB.SetPID`). The broker reads it there. Nothing new is recorded.

The root is the run, not the ateam process: two runners of one ateam process with different lists (roles with different profiles under `ateam code`) must not be taken for one another.

What the broker does, per connection (as built, `internal/broker/identity.go`):

1. Reads the caller's PID from the socket: `SO_PEERCRED` on Linux, `LOCAL_PEERPID` on macOS. Never a PID sent by the caller.
2. Walks the caller's ancestors, read from the kernel, up to a direct child of ateam: the root.
3. The ancestors do not lead to one, but the caller's session leader is alive and its ancestors do: that root. A session can be created, never joined, so membership proves descent.
4. Asks the launch whether that root is a sandboxed command of this broker (attended: the command it started; unattended: a run of this runner in the call database). Yes: served, and the log has the run. No: refused.
5. No root at all: refused, and logged with what was seen.

No session is remembered between requests: the two lookups are short, and a memory would have to be kept correct. The terminal's own session, which ateam itself is in, never qualifies: its leader is the user's shell, above ateam.

Why the tree and not the session is the main path:

- Agents start each tool in a session of its own: Codex in its source (`setsid`), Claude Code by starting its Bash tool detached (the research note, section 5.6; read, not measured). So the usual caller, `ateam outside` typed by a tool, is in a session nobody has seen before.
- nono and `bwrap` start sessions of their own too, depending on whether a terminal is attached.
- ateam therefore creates no session itself. No run is started as a session leader, attended or not, and `internal/container/lifecycle.go` is unchanged.

#### What is refused, and why it stays that way

**On macOS, a caller whose parents have all exited is refused**, unless its session leader is still alive under the run.

- What it looks like: a tool runs `ateam outside -- make test-sandbox &` and returns. The shell that started it exits; the caller is re-parented to `launchd`. Its session is the tool's, and the tool's shell was its leader, now gone. Nothing the kernel can tell the broker links it to the run any more.
- Why there is no fix on macOS: the two things that survive there are the parent chain (cut) and the session (nobody left to vouch for it). Linux has more (below). A pseudo-terminal of ateam's own would give the launch a session, but this caller would not be in it either.
- What works instead: call it in the foreground; or use the agent's own way of running something in the background, which keeps its shell alive as the parent; or a shell job (`ateam shell`, then `ateam outside ... &`), whose shell stays.
- What the caller sees: exit 126 and a line that says this, not a bare "refused".
- On Linux under fence this case is accepted: an orphan is re-parented to `bwrap`, inside the sandbox's process namespace, which is still under the run (step 0b, the four callers).

This must be in the user documentation with the same reasons (owner, 2026-11-25): `OUTSIDE_COMMANDS.md`, "When a call is not served".

Other points from the note:

- PID reuse: a root is a process ateam started and still holds, so its PID cannot be given to another process while it is registered. Nothing else is remembered.
- PID reuse between the connection and the lookups: a PID file descriptor (`SO_PEERPIDFD`, recent Linux) or the audit token (`LOCAL_PEERTOKEN`, macOS) closes the race; later if needed.
- One connection per request, made directly by the caller. A process that forwards for another would be the one identified.
- What it does not cover, as the note says: an accepted process that relays requests for another, or hands over its connected socket. Both need a cooperating process inside the launch.
- Linux has a stronger marker that nono uses, a cgroup per command, which survives everything. Not needed while ancestry holds there.

### The socket

- A Unix socket in the instance folder of the launch (see "Where the files live"): `INSTANCE/broker.sock`, mode 0600. The folder is removed when the broker stops; one whose ateam process is gone is pruned at the next launch.
- The state folder is closed to the sandbox. The launch's own instance folder alone is opened inside it, read-only; the other instances' folders stay closed. This is the first barrier; "Who is calling" is the second, and the one that holds when a launch can see the folder.
- The caller finds it through `ATEAM_BROKER`. The variable only locates the socket: it proves nothing, and a copied value gives another process no access.
- A second way to find it, by a name after the launch's session (owner's idea, 2026-11-25): not possible now that a launch has no session of its own ("Who is calling"). To take up again with the terminal relay. Until then a caller whose environment was emptied does not find the broker; `ateam outside` says so instead of failing silently ("When a call is not served").
- A socket path is limited to about 104 bytes on macOS and 108 on Linux. A longer one (a project deep in the tree) is an error at launch that names the path. If this happens in practice: the socket goes to the user's ateam directory for that launch.
- Not TCP on localhost: on macOS localhost is open as a whole or not at all, and every local process could reach the port.
- Not a folder of request files watched by the outer ateam: it needs no socket rule, but streaming and interruption become polling.

What each backend needs, and how sure that is:

| Backend | Rule | State |
|---|---|---|
| fence, Linux | None for the connection: a socket whose file is visible can be connected to. The file is a read opened inside the closed folder | Run, step 0 |
| fence, macOS | `network.allowUnixSockets` with the path | Run, step 0 |
| nono, macOS | `filesystem.unix_socket` with the path: "exact existing AF_UNIX socket paths, connect only, implies read access" (`nono profile guide`, 0.82.0) | Run, step 0 |

`Policy` gets one new field, the Unix sockets the command may connect to (`Sockets []Rule`), filled by the launch and rendered by each backend. A backend that cannot express it refuses the launch and names the rule. The profile has no attribute for it in this version: only the broker uses it. (A user-facing socket rule, `/var/run/docker.sock`, is a separate feature.)

### Where the files live

A project is self-contained (owner, 2026-11-24): with a project, the broker's files are in the project's `.ateam/`.

| What | With a project | Without one |
|---|---|---|
| The list | Any layer: `~/.ateam/`, the project's `.ateam/ateam.hcl` or `.ateam/profiles/*.hcl`, a `--profile FILE`, `--outside` | The user layer, a file, the flag |
| The instance folder | `.ateam/state/INSTANCE/` | `~/.ateam/state/sandbox/INSTANCE/` |
| The socket | `INSTANCE/broker.sock` | The same, there |
| Shims, second phase | `INSTANCE/shims/` | The same, there |
| The log | `.ateam/state/broker.log`, one file, each line with its instance | `~/.ateam/state/sandbox/broker.log` |

One instance folder per broker (owner, 2026-11-25), so that several runs in one project work at the same time with different lists:

- `INSTANCE` is `PID.SEQ`: the ateam process and the number of the sandbox profile it rendered. Two `ateam chat` in one project are two processes. One `ateam code` whose roles use different profiles is one process with several numbers. The runs of one runner share an instance: same profile, same list.
- Everything that belongs to one list lives there: the socket now, the shims later. A shim folder per instance is what lets two launches put different names first in `PATH`.
- A launch sees its own instance folder and no other. With the caller's identity checked as well, a launch cannot use another's list even when it can see the whole `.ateam/` (`agent/ateam`).
- The log is shared and append-only, one whole line per write.

- `.ateam/state/` is a new folder, for what ateam itself keeps and no agent reads. It is closed to a sandboxed session like everything in `.ateam` outside `runtime/`, `shared/`, `prompts/` and `cache/`. ateam creates it before the launch (on Linux `.ateam` is sealed and nothing can be created in it afterwards) and `ateam init` lists it in `.ateam/.gitignore`.
- This is possible because the protection of `.ateam` is by entry, not all or nothing: `state.sqlite` and `logs/` already live there, closed to agents. Step 0 checked the socket there on Linux.
- Why the backend profiles of launches are in `~/.ateam/state/sandbox/` today: `chat`, `run` and `shell` also work without a project, and one place was simpler. It is not a limit of the sandbox. They are not moved by this feature; moving them to `.ateam/state/` with a project is a separate small change, to decide.
- `cache/` is open to agents because one role writes there: `project.discover_cmd` produces `.ateam/cache/test_quick.sh` and `tests_all.sh`, which later runs execute. Closing it means that role hands its scripts to ateam another way. Separate from this feature.

The working folder of an outside command is the launch's: the project root inside a project.

### Asking each time: second phase

Left out of the first version (owner, 2026-11-24): there is no simple way that works everywhere.

- The terminal of an `ateam chat` belongs to the agent: a question printed there breaks its display. An unattended run has no terminal to ask on.
- Candidates for later: a second terminal (`ateam outside-approve`, lists the waiting requests and answers them; the same on macOS and Linux, over ssh, for unattended runs too); a desktop dialog (`osascript`, `zenity`: two implementations, none over ssh).
- The first version is built so that this fits later: the broker decides each request in one place.

## When a call is not served

To become user documentation (owner, 2026-11-25): this level of detail goes into a new `OUTSIDE_COMMANDS.md`, with the syntax, the remapping, the log and "What this opens". It lives here until the feature is built.

Every case in one place. "Refused" is an answer from the broker, exit 126, with the reason, and a log line.

By the rules, as intended:

| Case | What happens |
|---|---|
| The command is not on the list, or has one argument more, less or different | Refused; the list is printed |
| It is asked for from a folder outside the launch's working folder | Refused |
| The launch has no list | No broker. `ateam outside` says so |
| The container is `docker` or `docker-exec` | No broker: sandbox backends only. On `none` the command runs directly |
| An ateam inside the sandbox starts a run whose own profile has a list | The outer launch's broker and list apply, not the inner profile's, as for every other rule |

Because the caller is not recognised:

| Case | What happens |
|---|---|
| A process of another launch, or of another run with another list, or of no launch, that can see the socket | Refused. This is what the check is for |
| On macOS, a caller whose parents have all exited and whose session leader is gone: a tool that put `ateam outside ... &` in the background and returned | Refused, with the reason and what to do instead. See "What is refused, and why it stays that way" |
| The caller exits before the broker has looked it up | Refused; it cannot matter to the caller |

Because the broker is not reached:

| Case | What happens |
|---|---|
| The caller's environment was emptied (`env -i`, a tool that passes a fixed environment) | `ATEAM_BROKER` and `ATEAM_IN_SANDBOX` are both gone. `ateam outside` cannot tell it is in a sandbox, so it runs the command in place, where it fails the way it would without a broker. So that this is not silent: whenever it runs a command in place, `ateam outside` first prints one line on stderr saying so and why (`ATEAM_BROKER` is not set) |
| The call comes from a further sandbox or container inside the launch (an agent's own tool sandbox, a Docker container started there) | The socket is not reachable from there. Connection error |
| An attended launch has ended and a process it left behind calls later | The socket is gone |

At launch, before anything runs (errors that name the cause):

- An entry whose first word resolves to no program.
- A socket path too long for the system.
- A backend that cannot open the socket.

Served, but not as a terminal program would expect: the command has no stdin and no terminal in the first version.

## Log

One line per request, JSON, appended to `broker.log` in the launch's state folder (`.ateam/state/` with a project):

```json
{"time":"2026-11-30T01:42:11Z","instance":"41213.1","profile":"ateam-dev","run":"exec 12","caller":41388,"by":"ancestors","workdir":"/Users/x/projects/ateam","cwd":"/Users/x/projects/ateam","asked":["make","test-sandbox"],"ran":["make","test-sandbox"],"entry":"make test-sandbox","decision":"allowed","exit":0,"seconds":212.4}
```

- `instance` names the broker (`PID.N`); `run` is the unattended run that asked (`exec N`) or `attended`; `by` is how the caller was recognised (`ancestors`, `session leader`).
- `decision`: `allowed`, or `refused: ` and the reason.
- A sandboxed command cannot read or change it: the folder is closed to it.
- At the end of an attended launch that used the broker, one line on stderr: how many ran, how many were refused, where the log is.
- No command reads it: it is a plain file. The call database is not used for it: these are not agent calls.

## What a launch shows

`--dry-run` and `ateam profile show` list the entries, each as written and with the profile it comes from, the socket the sandbox may connect to, and the warning about a program the launch can write:

```
socket     /Users/x/projects/ateam/.ateam/state/41213.1/broker.sock (ateam: the command broker of this launch)
outside    make test-sandbox (ateam-dev)
outside    notes => cat /Users/x/private/notes.md (command line)
```

`ateam profile export`: an exported profile runs without ateam, so it has no broker. Not said in `RULES.md` yet.

## What this opens

Said plainly, for the documentation too:

- **An allowed command usually runs files the session can write.** `make test-sandbox` runs the project's `Makefile` and test code, in the writable working folder. A session that edits them and then asks for the command runs its own code outside the sandbox. An entry like this gives the session the user's own access. The list protects against accidents and against a session that does not try; the sandbox no longer protects against one that does.
- Asking each time (second phase) limits this to what the user approves, if the user looks at what changed before answering.
- An unattended run has nobody watching: the same list there is a wider grant than in a chat.
- The output comes back to the session. A command that prints the environment or a credential file hands it over.
- The command has the network and every file of the user.
- What bounds the damage: the list is exact, the session cannot change it (profiles live where the sandbox cannot write), the environment is not the caller's, every request is logged.

Not in this version, possible later:

- Refusing or asking when files changed since the launch (`git status` of the working folder before the command).
- Running the command in a clean checkout of a commit instead of the working folder.
- Returning only the exit code and a summary, not the output.

## Unattended runs

Same feature, same list, same code path (owner, 2026-11-24). What differs from an attended launch:

- `--outside "CMD"` exists on the unattended commands too (owner, 2026-11-25), and with it the whole set the attended commands have: composed `--profile`, `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`. One definition of these flags for both kinds of command: attended and unattended launches are to be as alike as possible. A flag adds to the profile for that command, for every run it starts.
- One socket per runner, shared by its runs. Requests of parallel runs are served at once.
- The broker starts in `Container.Prepare`, which the runner already calls once per run before the agent; `SandboxContainer` gets a start function from `cmd/` and does not import the broker. A `--dry-run` starts nothing.
- The log line carries the `exec_id` of the run that asked, from the PID the runner already stores ("Who is calling"). No change to how a run is started.
- No closing line on stderr; the log is the record.
- `ateam exec --dry-run` lists the entries as the attended commands do.

## `ateam probe`

- A new row when `ATEAM_BROKER` is set: the broker answers, and how many commands it allows. Always a `RISK`.
- To coordinate with whoever maintains `internal/sandboxprobe/`. Not part of the first build.

## Build steps

Each step ends with what was run and by whom. A sandbox cannot start inside an agent's own sandbox: the real runs on macOS are the owner's.

| # | Step | State |
|---|---|---|
| 0, 0b | The two experiments: a socket through each backend, what the kernel says about a caller | Done |
| 0c | Measurement under real agents | Done, kept as `make test-sandbox-live` |
| 1 | Refactoring: one container constructor, named questions on the container configuration, one flag set for attended and unattended commands | Done (`faa5d40`) |
| 1b | The git check after an unattended command | Done (`e4d8b7e`) |
| 2 | `Policy.Sockets`, rendered by both backends | Done (`f4f68d8`) |
| 3 | The profile attribute and the flag, with `ASKED => RUN` | Done (`f4f68d8`) |
| 4 | The broker and `ateam outside` | Done (`f4f68d8`) |
| 5, 6 | Wiring, attended and unattended | Done (`f4f68d8`) |
| 7 | Docs: `OUTSIDE_COMMANDS.md` and the links to it | Done (`f4f68d8`) |
| 8 | Shims: a listed command line typed as it is | Done, 2026-11-29 |

What each step did and how it was checked: "Build log".

Later phases: see "Later". After the shims: the shared construction of attended and unattended launches, read again ("Attended and unattended: one construction").

## Build log

### Step 1, 2026-11-25

Done:

- **Named questions on a container configuration** (`internal/runtime/config.go`): `Launches` (something is started around the agent), `EnforcesPolicy` (a sandbox backend), `RunsOnHost` (the host's files, paths and login). They replace `IsSandboxBackend` and the lists of type names in `cmd/runner_setup.go`, `cmd/exec_bundle.go` and `cmd/sandbox_launch.go`. `IsSandboxBackend` stays as what `EnforcesPolicy` asks, and for the check of `--backend`.
- **One constructor**: `buildContainer` builds every container type and calls `buildSandboxContainer` for nono and fence. The caller no longer chooses.
- **One definition of the rule flags** (`ruleFlags`, `addRuleFlags` in `cmd/sandbox_launch.go`), used by the attended commands and now by `exec`, `parallel`, `report`, `review` and `verify`: `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`. Their `--profile` composes several names (`a,b`). The rules go through `RunnerSpec.Rules` to every runner the command builds, the role runners and the auto-roles planner included.
- Refused: rule flags with `--agent` (no container enforces them), and, as before, on a container that enforces none.

Found and fixed on the way, a rule dropped silently:

- **Outside a project, an unattended run with a sandbox profile ran without the sandbox.** `ateam exec "..." --profile sandbox/fence` from a folder without `.ateam/` started plain `claude`, with Claude's own sandbox, not `ateam fence-exec`: the scratch-mode path set the container aside for every type, after the check that the profile's rules are enforced had passed. Seen in `--dry-run` before the change; a sandbox backend is now launched there too (`TestScratchRunKeepsSandboxBackend`). The test that existed covered the container builder, not the path that skipped it.
- A container block with no `type` was a container for one check (credentials required up front) and none for the others, and would have crashed where the container's name is read. It is no container everywhere now.

Not done in this step:

- **Planning separated from starting.** Nothing starts with a launch today, so there is nothing to separate yet. It gets its content with step 1b (the git check runs before and after) and step 5 (the broker): to do there, not as an empty structure now.
- **`ateam code` and `ateam run-all` have no rule flags** (owner, 2026-11-25: the simplest for now). Their `--profile` is the profile of the sub-runs their supervisor starts as separate `ateam exec` commands; rules for those go in that profile. Passing flags on would need them in the supervisor's prompt, as `--profile` is.

Checked: `make run-ci`, `make test-cli`, `SANDBOX_PROBE_DRY_RUN=1 make test-sandbox`: pass. By `--dry-run`, in and outside a project: a composed profile with `--read` and `--domain` renders both into the fence configuration. Run by the owner, 2026-11-25: `make test-sandbox` and `make test-docker` pass.

Open, from the owner's run of `ateam exec "reply with: ok" --profile sandbox/fence` in a folder without a project: fence is started (the fix works), and Claude then fails with "Failed to refresh OAuth token: can't save to the Keychain". Not yet known whether this is the folder without a project or fence with Claude in general: no agent turn had been run under fence before, and before the fix this command ran with no fence at all. `agent/claude` opens `~/Library/Keychains` for writing and fence's profile allows the security services, so the write is meant to work. To find out: the same command inside a project, the same under `sandbox/nono`, and the sandbox's denials in the system log.

Answer, the owner, the same evening: after `ateam login` the same command completes a turn under fence, outside a project. So a run under fence works with a fresh login. What is left open is the refresh itself: when the token has to be renewed inside the sandbox, the save to the Keychain failed once. Not reproduced since, and not yet tried under nono. To look at when it happens again, with the sandbox's denials from the system log (`log show --last 3m --predicate 'sender == "Sandbox"'`).

### Step 1b, 2026-11-25: the git check after unattended commands

- `cmd/gitcheck.go`: the check that `runGuarded` did inline is one type, `gitCheck`, used by attended launches and by a registry for the unattended runs of a command, `runGitChecks`.
- It starts in `SandboxContainer.Prepare`, through a new field `OnPrepare` that `cmd/` fills: the first sandboxed run in a working folder takes the snapshot. A `--dry-run` prepares nothing, so it copies nothing.
- It ends in `cmd.Execute`, after any command: one place, so every unattended command has it without knowing. A change is listed on stderr, the copies are kept in `~/.ateam/state/sandbox/git.PID.N`, and a command that otherwise succeeded exits with 3.
- `OnPrepare` is the "start" half of "planning separated from starting": the broker will start from the same field. It is called from pool workers on every clone; the registry is the only shared state, behind a mutex, and is listed in `CONCURRENCY.md`.
- The runner and the agents do not know about it.

Checked: unit tests with the race detector (eight clones prepared at once give one check; a planted hook is reported; no repository and no change report nothing). By hand: `ateam exec --dry-run` leaves no copy. Not run: a real unattended run that plants a hook. `internal/container/sandbox.go` changed: `make test-docker` by the owner.

### Step 0c as a test, 2026-11-26: `make test-sandbox-live`

The measurement under real agents is kept as a test (owner), like `make test-docker-live`: `test/sandbox/live/live_test.go` (build tag `sandbox_live`) and `test/sandbox/live-check.sh`.

- What it runs: `ateam exec` with a cheap model (`claude-haiku-5-5`, or `LIVE_CLAUDE_MODEL`) under each backend, in a scratch project and in a scratch folder that is no project. The agent is asked to run one script with its shell tool.
- What the script does inside: writes in the working folder, tries to write outside it and to plant a git hook, and leaves two processes: one in the foreground of the tool call, one whose parents have exited.
- What the test checks from outside, while they live: the sandbox backend is ateam's direct child (the run is sandboxed, also without a project); the ancestors of the foreground process reach ateam; nothing was written outside and no hook exists. It logs, for both processes, the ancestors with their sessions, whether the tool call is in a session of its own, and for the orphan whether its ancestors or its session leader still lead to ateam: the facts "Who is calling" rests on. On Linux the orphan must still be under ateam; on macOS it is recorded, not judged.
- It uses an ateam home and an agent config folder of its own under `~/.cache/ateam-sandbox-live`, and the API token of `ateam secret`: the user's agent login and files are not used.
- Not covered: an attended `ateam chat`; Codex unless asked for; the agent's own background mode, which ateam turns off for unattended runs (`CLAUDE_CODE_DISABLE_BACKGROUND_TASKS`); two launches at once (it needs the broker).
- When the broker exists, the test asks it instead of looking at the processes itself.

Run, 2026-11-26, macOS, nono 0.82.0 and fence, Claude Code with `claude-haiku-5-5`: the four runs pass (each backend, in a project and without one). First by the owner, then by the agent, which may run this target.

What it measured, the same in the four runs:

| | Seen |
|---|---|
| ateam's direct child | The backend: `nono run ...`, or `ateam fence-exec ...` |
| The agent (`claude -p`) | In ateam's own session: neither backend makes a session when no terminal is attached |
| A shell tool call | `/bin/zsh -c ...` started as the leader of a **session of its own**; the command and what it starts are in that session. Confirms R1 by measurement |
| A foreground caller | Its ancestors reach ateam: accepted by rule 3 |
| An orphaned caller, while the tool call still runs | Re-parented to `launchd`; its ancestors do not reach ateam. Its session leader, the tool's shell, is alive and under ateam: accepted by rule 4 |
| The same orphan after the tool call has returned | Not measured by the test; the leader is gone then, and it is refused, as "What is refused" says |

What the first runs found:

- **Under fence on macOS, Claude Code could run no shell command.** Its shell tool keeps files directly under `/tmp` (`/tmp/claude-UID/...` and `/tmp/claude-XXXX-cwd`), and fence lets only `/tmp/fence` be written there. The first failed outright (`EPERM ... mkdir`); with that folder granted, each command still ended with an error about the second, and the agent took every command for failed (the owner's `ateam chat` session of 2026-11-26 shows it). Under nono it works because nono leaves `/tmp` writable. No agent turn with a tool call had been run under fence before. Fixed in `ateam fence-exec`, for attended and unattended launches alike: `CLAUDE_CODE_TMPDIR=/tmp/fence`. The live test reads the agent's stream for such errors. Two things tried and dropped: a grant of `/tmp/claude-$UID` in `agent/claude` (not enough), and pointing Claude to the per-user temporary folder (fence refused it there, although the notes say fence lets that folder be written: to check).
- **With `ATEAM_HOME` set elsewhere, `~/.ateam` was loaded as one more config layer** by anything started below the home, on top of the scratch one (discovery collects every `.ateam` up the tree except the user directory in use). The first runs therefore used the owner's real agent config folder. Fixed 2026-11-29 (owner's rule): `$HOME/.ateam` is the user's directory or it is not loaded; if it names a project it is that project's folder and the user's directory is `~/.config/ateam`, so an image whose `HOME` is the project root works. The test still runs in temporary folders outside the home.

Attended, by the owner, 2026-11-26 and 2026-11-29: `ateam chat` with Claude Code under each backend, the same script run by the agent's shell tool, watched from a second terminal (`test_data/broker-experiment/chat-observe.py`):

| | fence | nono |
|---|---|---|
| The agent (`claude`) | In the terminal's session, with ateam | Leader of a session of its own: nono's pseudo-terminal |
| A shell tool call, in the foreground and in Claude's own background mode | `bash -c ...` as leader of its own session | The same |
| A foreground caller | Ancestors reach ateam | Ancestors reach ateam (the script printed "False" there: it looked for `/ateam` in the command and `ateam chat` was started by name; the chain shows ateam) |
| An orphan while its tool call runs | Under `launchd`; session leader alive under ateam | The same |
| The orphan after the tool call returned | Leader gone: nothing links it to the launch | The same |

So attended launches match the unattended ones and the plan: rule 3 for callers in the foreground, rule 4 while the tool call lives, and the documented refusal after it.

Codex: opt-in (`LIVE_AGENTS="claude codex"`), with `gpt-6-luna` by default. Written, not run: it signs in with the user's own `~/.codex`.

### Steps 2 to 4, 2026-11-29: the socket rule, the profile list, the broker and its client

Built here; wired in steps 5 and 6 below.

- **Step 2, `Policy.Sockets`**: a socket of the launch is given to `sandboxpolicy.Build` (`Input.Sockets`); it is a read opened inside ateam's closed folder plus each backend's socket rule (`filesystem.unix_socket` for nono, `network.allowUnixSockets` for fence). `state` joined the names closed in a project's `.ateam` before they exist. The real `nono profile validate` accepts a profile with the rule.
- **Step 3, the list**: profile attribute `outside_commands` and flag `--outside` (in the shared rule flags, so on attended and unattended commands). Read when a launch is planned (`outsideCommands` in `cmd/outside.go`): an entry that cannot be read, or whose program is not in `PATH`, is an error there. `--dry-run`, `profile show` and `profile save` have it; the warning about a program the launch can write is printed with it.
- **Step 4, `internal/broker/`**: entries (`ASKED`, `ASKED => RUN`, `*` and `{{` refused), the caller's identity (the kernel's PID of the peer, then its ancestors, then its session leader's; lookups per system in `identity_linux.go` and `identity_darwin.go`), the server (one connection per request, the working folder checked by real path, output streamed as frames, the command stopped with its process group when the caller leaves, one JSON log line per request) and the client. `ateam outside` is the command (`cmd/outside.go`).

Where it differs from the sections above:

- **No held sessions** (rule 2 of "Who is calling"). The broker walks the ancestors, then the session leader's, on every request: two short lookups. A cache of sessions would save nothing that matters and would have to be kept correct.
- **A root is compared by PID only**, not by PID and start time. The launch registers the PID of a command it started and holds that process until it ends, so the PID cannot be reused while it is registered.
- **Entries are checked when a launch is planned, not when the configuration is loaded**: a bad entry in a profile that is not used stops nothing.
- `outside_commands` alone does not make a profile "carry rules": on a `none` container it is said to be not needed, not refused.
- `golang.org/x/sys` is now a direct requirement (`unix.SysctlKinfoProc` on macOS); it was already in the build.

Checked: unit tests with the race detector, `make run-ci`. The broker's tests include one with the real kernel: a child process, also as the leader of a session of its own, is recognised; one that is not registered is refused. By hand: `--dry-run` shows the entries, the refusals name the entry, `ateam outside` without a broker runs in place and says so. Not run: anything under a sandbox, since no launch starts a broker yet.

### Steps 5 to 7, 2026-11-30: wired, checked for real, documented

The feature works: a sandboxed command runs a listed command outside, attended and unattended, under nono and fence.

- **One construction** (`cmd/outside_launch.go`): `outsideBroker` is planned with a launch (the list, the instance folder, the socket path: nothing created), its socket goes into the policy and its path into the command's environment, and it starts when a command starts. Attended launches call it from `runGuarded`; unattended runs from `SandboxContainer.OnPrepare`, the hook the git check uses. A dry run, an export and a probe plan one and start none.
- **The socket's path reaches the command** through the backend's command line: `env ATEAM_BROKER=...` under nono, `ateam fence-exec --env` under fence.
- **Whose caller**: an attended launch registers the one command it starts. An unattended runner asks the call database for the run whose agent process is the caller's root, under the runner's profile (`RunningExecByPID`): the log line names the run (`exec N`), and a run of another runner of the same ateam is not served.
- **Where the files are**: the project's `.ateam/state/PID.N/`, with `broker.log` in `.ateam/state/`; the user directory's `state/sandbox/` without a project, and for a project whose path makes the socket's too long (a Unix socket path holds about 100 bytes).
- **No sandbox of its own, no broker**: a `none` or Docker container, an agent shorthand, ateam inside a sandbox. ateam says so in one line.
- **Docs**: `OUTSIDE_COMMANDS.md`, linked from `ISOLATION.md`, `CONFIG.md`, `COMMANDS.md`, `README.md`; the socket row of `SANDBOX_DIFFERENCES.md`.

Checked for real:

| Where | What | Result |
|---|---|---|
| Linux, fence, Debian container (`make test-sandbox-docker`) | The new probe suite `outside`: an outside command reads a file the sandbox excludes and writes outside the working folder; a remapped name; a folder below; two at once; the list shows only what may be asked; not listed, one more argument and a folder outside are refused with 126; the log and the socket cannot be read or removed; after the run the log has both kinds of line and no socket is left | 15 of 15, and the checks after the run |
| macOS, nono and fence (`make test-sandbox-live`, which now runs the probes too) | The same suite | Passes under both |
| macOS, nono and fence, a real agent (`claude-haiku-5-5`), in a project and without one | The agent's shell tool asks for the allowed command, which writes outside the working folder; an unlisted one gets 126; the log has the allowed line with the run's id | Passes, four runs |

Found while wiring:

- `--outside` alone did not reach an unattended run: the profile was composed with the command line's rules only when one of them was a file or network rule. Fixed.
- fence on Linux listed the launch's socket under "NOT ENFORCED (does not exist yet)": it is created before the command starts. Left out of that list.
- A write beside the socket succeeds inside the sandbox on Linux and is thrown away (the known behaviour for a closed folder inside a writable one): the probe judges it from outside.

Not built at that point, as planned: shims (built since, step 8), a sandbox of its own for a brokered command, asking each time, the probe row. Not checked: Codex; two launches at once in one project in a real run (the unit test covers a caller of another run).

`ateam chat` with an outside command, the owner, 2026-11-30: an agent in `ateam chat --profile sandbox/fence,dev/go --outside "make test-sandbox"` ran `ateam outside -- make test-sandbox`; the whole probe run went through the broker and passed (nono and fence, the four judged suites). `nono closed-home`, a suite that is not judged, did not start: nono refused to read the probe script in the working folder with the home excluded. Not looked into.

### Step 8, 2026-11-29: shims

The session types `make test-sandbox`; `ateam outside -- make test-sandbox` stays.

- **The folder**: `INSTANCE/shims/`, beside the socket, one link to the ateam binary per first word of an entry. Planned with the broker (`outsideBroker.shims`, `names`), made in `begin()`, removed with the instance folder. No shim for a first word that is a path, or for `ateam`.
- **The policy**: `sandboxpolicy.Input.Shims`, a read inside the closed state folder, as the socket is. `Policy.Prepared` lists what ateam makes between planning and start (socket, shims): fence on Linux leaves those out of "NOT ENFORCED (does not exist yet)".
- **PATH**: `sandboxPrefix` ends with `/bin/sh -c 'PATH="$0:$PATH" exec "$@"' SHIMS`. The folder is added where the command starts, to the `PATH` it is started with: an unattended runner adds its own entries, and a value fixed when the launch is planned would drop them. One line for both backends, attended and unattended.
- **The shim** (`cmd/outside_shim.go`, called from `main.go` after fence's helper and before cobra): ateam is a shim when `ATEAM_BROKER` is set and the name it was started under is a link in the shim folder beside that socket. It sends the command line with `shim: true`.
- **The protocol**: for a shim's request that matches no entry the broker answers `no_entry`, before it identifies the caller, and logs nothing: it is not a request to run outside. The shim then replaces itself with the real program: the first of that name in `PATH` that is not in the shim folder and is not a link to ateam (a shim of another launch). Any other refusal stays a refusal, exit 126.
- **No real program** (`release-notes -v`): exit 127 and one line.
- **The broker cannot be reached**: one line on stderr, then the real program.

Checked for real:

| Where | What | Result |
|---|---|---|
| Linux, fence, Debian container (`make test-sandbox-docker`) | Suite `outside`, 11 more checks: the names are found in the shim folder; a listed command line typed as it is runs outside, also through a pipe; a name that is no program; other arguments run the real program, inside the sandbox, with its input; 127 and 126; a shim cannot be removed or added | 26 of 26 |
| macOS, nono and fence (`make test-sandbox-live`) | The same suite | Passes under both |
| macOS, nono and fence, a real agent (`claude-haiku-5-5`), in a project and without one | The agent's shell tool types a listed `touch` of a file outside the working folder, and another `touch` in the working folder | Both as expected, four runs: the shim folder stays first in the `PATH` of Claude Code's shell tool |

Not checked: Codex; a shell whose startup files rebuild `PATH` (a login shell on macOS puts the system folders first: the real `make` would be found before the shim); `ateam chat` by hand.

## Step 0: the socket experiment

Scripts in `test_data/broker-experiment/` (not checked in). No feature code: ateam exports the backend profile with the two sockets opened as reads, and the script adds the backend's socket rule by hand.

- Five sockets served outside the sandbox: one listed and one not, in the user's ateam directory and in the project's `.ateam/state/`; one in the working folder.
- Inside: connect to each, try to remove the listed ones, try to create a file in `.ateam/state/`.

Linux, fence, Debian container, as root, 2026-11-24 (`socket-experiment-in-docker.sh`):

| Check | Result |
|---|---|
| The listed socket, user directory and project | Answered |
| The other socket in the same folders | Not visible ("No such file") |
| Removing a listed socket | Refused |
| A socket in the working folder, not listed | Answered: fence has no socket rule on Linux, as known |
| Creating a file in `.ateam/state/` | Succeeds inside and is thrown away: the real folder is unchanged after the run (the known Linux behaviour for a closed folder inside a writable one) |

Same result with and without `allowUnixSockets`: on Linux the rule changes nothing.

macOS, the owner, 2026-11-25, nono 0.82.0 and fence (`6ccb776`), `socket-experiment.sh nono fence`. Same result for both backends:

| Check | Without the socket rule | With it |
|---|---|---|
| The listed socket, user directory and project | Refused | Answered |
| The other socket in the same folders | Refused | Refused |
| A socket in the working folder, not listed | Refused | Refused |
| Removing a listed socket | Refused | Refused |
| Creating a file in `.ateam/state/` | Refused | Refused |
| Listing the two folders | Refused | Refused |

Conclusions:

- A Unix socket is the transport, under every backend. The file fallback is not needed.
- macOS needs the rule and a readable path: a read opened on the socket is not enough. Linux needs only the path.
- The socket can live in the project's `.ateam/state/`: a session reaches the listed one and nothing else there.
- `Policy.Sockets` renders to `filesystem.unix_socket` (nono) and `network.allowUnixSockets` (fence); on Linux under fence to the read alone.

## Step 0b: the caller's identity

`test_data/broker-experiment/peer-experiment.sh`: a server outside the sandbox reports, for each caller inside, the PID the kernel gives, its session and its ancestors. Four callers: direct, in a new session, orphaned, orphaned in a new session. The script itself stands in for ateam as the root.

macOS, the owner, 2026-11-25, from a terminal:

| Caller | nono: session | nono: ancestors reach the root | fence: session | fence: ancestors reach the root |
|---|---|---|---|---|
| Direct | Its own (nono made it; the command is its leader) | Yes | The terminal's | Yes |
| New session | A new one | Yes | A new one | Yes |
| Orphan | The command's | No: only itself, under `launchd` | The terminal's | No |
| Orphan, new session | A new one | No | A new one | No |

Linux, fence, Debian container, as root, 2026-11-25 (the agent's rerun; the root is PID 1 there):

| Caller | PID inside | PID the server sees | Session seen | Ancestors reach the root |
|---|---|---|---|---|
| Direct | 2 | 3626 | 3625 (`bwrap`'s, new) | Yes: 3626 > 3625 > 3624 > 3622 > 3596 > 1 |
| New session | 39 | 3663 | 3663 | Yes, through 3626 |
| Orphan | 41 | 3665 | 3625 | Yes: 3665 > 3625, re-parented to `bwrap` |
| Orphan, new session | 43 | 3667 | 3667 | Yes: 3667 > 3625 |

- The server gets the caller's real PID, not the one inside the namespace.
- The owner's first run printed "MISSES the root" for the four: the script stopped walking before PID 1, which is the root in the container. Fixed, and rerun as above.

Conclusions: in "Who is calling".

## nono's command policies, compared

nono has its own mediation (`command_policies` in its profile). Read: `nono profile guide` 0.82.0 and, in the checkout at `~/imports/nono` (`d4d1c774`, 2026-11-25), most of `docs/cli/features/tool-sandbox.mdx`. Not run, and its code not read.

How it works: a shim on `PATH` hands a named command to nono's supervisor (it calls it the capability broker), which starts it in a fresh sandbox built for that command.

What it has that the first version of our broker does not:

- A sandbox per command, built from nothing: it does not inherit the session's grants.
- Shims, and a refusal of the real program called by its full path (`deny_direct_exec_bypass`).
- Rules on arguments and environment (`invocation_policy`), and `intercept` rules that answer, ask, or run a helper instead.
- Chains: what a brokered command may call next, with a policy per caller (`can_use`, `from.<caller>`).
- Approval backends: the terminal, an HTTP endpoint, a helper on a Unix socket (`docs/protocols/approval-webhook-v1.md`).
- The program pinned by path, inode and digest, and refused when the session can write it or its folder.
- Credentials the command never sees, injected by a proxy, with rules on method and path.
- Limits on what a command may print back (`stdio`), and an audit record per decision.
- The caller identified by ancestry, with a marker for callers that lost it: a cgroup per command on Linux; on macOS a session per brokered command, at the cost of that command having no terminal.

What it cannot do: run a command with no sandbox. Nothing in what was read allows it, and a Seatbelt sandbox cannot start another. `make test-sandbox` fails the same way under it. And it is nono only: fence has nothing like it, and ateam supports nono on macOS only.

### For whoever builds the broker

Read nono's code before writing ours, and compare with this plan. The task is to take its design decisions and its test cases, not its code.

| Subject | Where in `~/imports/nono` |
|---|---|
| User documentation of command mediation | `docs/cli/features/tool-sandbox.mdx`, `docs/cli/features/supervisor.mdx` |
| Security model | `docs/cli/internals/security-model.mdx` |
| Approval protocol | `docs/protocols/approval-webhook-v1.md` |
| Policy, decisions, protocol, shim, environment | `crates/nono-cli/src/tool-sandbox/` (`policy.rs`, `command_policy_decision.rs`, `protocol.rs`, `shim.rs`, `env.rs`, `launch.rs`) |
| Caller identity per system | `crates/nono-cli/src/tool-sandbox/platform/macos.rs`, `linux.rs` |
| Tests to port as cases | `crates/nono-cli/tests/session_socket_auth.rs`, `tool_sandbox_shim_env.rs`, `socket_access_run.rs`; `tests/integration/test_commands.sh`, `test_child_tool_boundaries.sh` |
| The orphan problem and its fix | Issue #1274, pull request #1737 |

To look for in particular: how the peer is identified race-free; what the shim sends and what the broker recomputes itself; which environment variables are dropped; the exit codes; what is logged.

## Remapping and rules: what to take from nono's syntax

For the later step where an entry is more than an exact command (see "Later"). Not for the first version. The sketch is a direction to discuss, not a decided syntax.

What nono has, and what it would be here:

| nono | What it does | For ateam |
|---|---|---|
| `commands.<name>` | The name the session types is the key | Same: a block per name |
| `executable` (absolute), `sha256` | Pins what the name runs | `executable`. A digest later |
| `allow_writable_executable` | Accepts a program the session can write, per command | Our warning becomes an error with this as the way to accept it |
| `sandbox { fs_read, network, ... }` | The command's own sandbox, written inline | `profile = "NAME"`: ateam already has profiles; `"outside"` for none |
| `argv_prepend` | Arguments always put first | `prepend` |
| `invocation_policy { default, deny, approve, allow }` | Decision by arguments. Fixed order: deny, approve, allow, default. Matchers `exact`, `prefix`, `contains` on the arguments after the name; `equals` on a variable; a `reason` | Same four, same order, same matchers. `ask` for `approve` |
| `intercept [ { match, action } ]` | Ordered rules, first match wins. Actions: `passthrough`, `respond` (a fixed answer, nothing runs), `approve`, `exec` (a helper runs in place of the program, with the original arguments after its own), `capture`, `capture_credential` | `run = [...]` on a rule is `exec`: this is the remapping. `respond` is cheap and useful (`--version`). The capture actions belong to secrets |
| A `sandbox` on an intercept rule | Another sandbox for the matched invocation | `profile` on a rule |
| `environment { allow_vars, set_vars }`, `export_env` | What the command gets from the launch, fixed values, and what the caller may pass | `env`, `set_env`, `env_from_caller`. First version: nothing from the caller |
| `can_use`, `from.<caller>` | Chains between brokered commands | Not at first. Needs the caller identified per command, which nono does with a session or a cgroup per command |
| `stdio { max_bytes, on_limit }` | A limit on the output returned | Later; the first version returns everything |
| `approval_backends` | Where a question goes | Later, "Asking each time" |
| `daemon_pid_source` | Identifies a daemon that left the tree | Not needed |

Two things to do differently:

- **No ordered rules.** nono's `intercept` is first match wins. ateam's lists add up across profiles (`use`), where an order is fragile: a profile used later could shadow a deny. Every rule goes through the fixed order deny, ask, allow, default, and a remapping is an attribute of an allow or ask rule. Two rules that match the same call with different `run` are a load error.
- **Profiles, not inline sandboxes.** nono writes each command's grants inside the command. Here the command names a profile, so the same rules, filters and checks apply, under nono or fence.

Sketch:

```hcl
brokered "gh" {
  executable = "/opt/homebrew/bin/gh"     # default: the first in the launch's PATH
  profile    = "tools/gh"                 # the sandbox it runs in; "outside" for none
  prepend    = ["--repo", "voidexpr/ateam"]
  default    = "deny"

  allow { prefix = ["issue", "list"] }
  allow { prefix = ["issue", "view"] }
  ask   { prefix = ["issue", "comment"] }
  deny  { contains = ["--force"]  reason = "no forced operations" }

  # remapping: another program answers this call, the original arguments follow
  allow { prefix = ["auth", "switch"]  run = ["/usr/local/bin/gh-switch"]  profile = "tools/gh-auth" }
  allow { exact = ["--version"]  respond = "gh (brokered)" }
}

brokered "sign" {                          # a name that exists only through the broker
  run     = ["/usr/local/bin/minisign", "-S"]
  profile = "tools/sign"
  secrets = ["signing-key"]                # given to this command, never to the session
  default = "allow"
}
```

The short form stays, and means the same thing:

```hcl
outside_commands = ["make test-sandbox", "make test-probe", "make notes => cat /foo/bar"]

# is
brokered "make" {
  profile = "outside"
  default = "deny"
  allow { exact = ["test-sandbox"] }
  allow { exact = ["test-probe"] }
  allow { exact = ["notes"]  run = ["cat", "/foo/bar"] }
}
```

Open, for that later step: the name of the block; whether a name without a shim is reachable only as `ateam outside -- NAME`; whether the real program is hidden from the session (an `exclude` of its path does it under both backends, which is nono's "deny direct exec" for free).

## Later

Direction (owner, 2026-11-25), not designed here. The first version must not close any of it.

Our own broker, with nono as the model, rather than nono's:

- ateam needs the broker anyway for the case nono cannot do.
- The same profile must behave the same under nono and fence, and on Linux, where only fence works.
- Phase 3 (secrets) wants ateam's own proxy with injection. Under fence that proxy already runs inside the ateam process.
- What is left to add on top of the first version is small next to what the first version builds (identity, protocol, streaming, log). It is the same ideas written again, not a port of nono's code.

Steps, in a likely order:

1. **A sandbox of its own for a brokered command.** An entry names a profile instead of "outside"; the broker starts the command under it with the code a launch uses (`sandboxPrefix`), through nono or fence. This is the preferred form whenever the command can live in a sandbox; "outside" stays the last resort. Needs entries with attributes, so a block form beside the list:

   ```hcl
   brokered "gh" {
     run     = ["gh"]                 # what the broker starts; may differ from the name (remapping)
     profile = "tools/gh"             # its sandbox; "outside" for none
     args    = "any"                  # or exact, later patterns
   }
   ```

   `outside_commands = ["make test-sandbox"]` stays as the short form of an entry with `profile = "outside"` and exact arguments.
2. **Shims**: built, 2026-11-29 ("Build log", step 8). The plan was: shortly after the first version (owner, 2026-11-25), ahead of the other steps here. The session types `make test-sandbox`, not `ateam outside -- make test-sandbox`.
   - `INSTANCE/shims/`: one link to `ateam` per first word of an entry (`make`, `release-notes`, `db-shell`), first in the session's `PATH`. Per instance, read-only for the session. Not `.ateam/cache/bin/`, which sessions can write.
   - ateam started under another name asks the broker whether the call is an entry. Yes: it is served. No: the shim runs the real program in place, the next one in `PATH`, inside the sandbox. `make build` keeps working.
   - A name that exists only through the broker (`release-notes`) becomes a command of the session.
   - As with nono, a shim is a convenience: `/usr/bin/make test-sandbox` typed in full runs inside the sandbox and fails as today. A caller with an emptied environment has no shim either. To make a program reachable only through the broker, `exclude` its path.
   - Cost: a round trip to the broker for every call of a shimmed name, also the ones that fall through.
3. **Asking each time**, modelled on nono's approval backends: the broker asks a helper over a Unix socket the sandbox cannot reach; the helper is a second terminal (`ateam outside-approve`) or a desktop dialog. Same order of decisions as nono: deny, approve, allow, default.
4. **Secrets** (phase 3 of the design file). Owner, 2026-11-25:
   - First phase: unchanged, secrets stay in the keychain.
   - Then: secrets encrypted at rest, a passphrase asked when ateam starts, decrypted only in the memory of the outer ateam, and given where needed. Core dumps and other indirect exposure are accepted for now.
   - The broker is where they are used: a brokered command (`sign`, `decrypt`, `encrypt`) works with a key on behalf of the session, and the session gets the result, never the key. The outer ateam already holds the process that outlives the sandbox and knows who is calling.
   - Same for a token: the brokered command or the proxy gets it, the session does not.
5. **Raw nono command policies**, as a way to reach what ateam does not model (its `gh` example): a profile attribute that passes a `command_policies` block to nono as written, refused under fence. Cheap, nono only, and outside the "same on every backend" rule, so it must say so at launch.

What the first version does so that these fit: the broker's decision for a request is one function that returns how to run it (today always "outside"); the protocol sends a name and arguments, not a shell line; the client works when started under another name.

## Deferred: the terminal relay

Not in the first version (owner, 2026-11-25, second review; it was in for a few hours). Kept here as designed, to decide on its own merits.

Why it left: it was added so that an attended fence launch has a session of its own, to recognise orphaned callers. The review showed that an agent's tools are in sessions of their own, so the orphan that occurs under `ateam chat` would be refused with the relay too. What the relay would still give:

- The orphan of a plain shell on macOS under fence (`ateam run -- sh -c 'ateam outside ... &'`): accepted, by the launch's session.
- A second way for a caller to find the broker, by the session's number.

What it costs: a layer between the user's terminal and every attended sandboxed program, with raw mode, resize, suspension and restore to get right, and escape sequences passing through it (some terminals accept sequences that register a command to run later: research note, section 9.4). If built: with `github.com/creack/pty`, which is already in ateam's `go.sum` through fence, and after reading fence's own Linux relay (`cmd/fence/pty_runtime_linux.go` in the fork).

The design as it stood, written when it was part of the first version:

A session leader cannot use the terminal of the session it left. So an attended command that is to have a session of its own, and a terminal, needs a terminal of its own: a pseudo-terminal, with ateam copying between it and the real one.

What nono does (`crates/nono-cli/src/pty_proxy.rs`, read: the header, the outline and the child setup): the supervisor opens a pseudo-terminal; the child calls `setsid`, takes the slave side as its terminal (`TIOCSCTTY`) and as its three streams; the supervisor copies bytes between the real terminal and the master side. Most of that file serves `nono detach` and `nono attach`, which ateam does not need. nono does this only when all three streams are a terminal, and gives no session otherwise.

Where: the outer ateam, where it starts the sandboxed command of an attended launch (`runAttached` in `cmd/sandbox_launch.go`), for both backends. Not in `ateam fence-exec`, which keeps passing its streams through.

When, stream by stream. This is where ateam differs from nono, so that a redirection changes nothing about who is recognised:

| The launch's streams | What the command gets |
|---|---|
| None is a terminal (`< in > out 2> err`, a pipe on each) | The streams as they are, and a new session. No relay |
| Some are terminals (`... \| tee`, `... < file`) | A pseudo-terminal for each stream that is a terminal; the others as they are. A new session with that pseudo-terminal as its terminal |
| All three are terminals | The pseudo-terminal for the three. Under nono: nothing from ateam, nono does the same itself |

What ateam does when there is a relay:

1. Opens a pseudo-terminal pair. Copies the real terminal's settings and window size to it.
2. Starts the command as a session leader with the slave side as its terminal (`Setsid`, `Setctty`) and as each of its streams that was a terminal.
3. If stdin is a terminal: puts it in raw mode (`golang.org/x/term`, already a dependency) and copies its bytes to the master side. From here every key is a byte for the command's terminal.
4. Copies what comes out of the master side to the real stdout if it is a terminal, else to the real stderr.
5. On a window change (`SIGWINCH`), sets the new size on the master side: the command's terminal sends it the signal.
6. On `SIGTERM` or `SIGHUP`, closes the master side: the command's session gets a hang-up, as when a terminal window closes.
7. When the command exits: reads what is left, for a short bounded time, restores the real terminal, returns the exit code.

Without a relay and without a terminal for the command (the first row), nothing delivers Ctrl-C to it: there is no terminal to type it on either. ateam passes on the signals it receives itself, as it does today for `SIGTERM` and `SIGHUP`.

What follows from the terminal doing the work:

- Ctrl-C, Ctrl-\ and Ctrl-Z are bytes. The command's terminal turns them into signals for its own foreground job. No signal is forwarded for them, and job control inside `ateam shell` is the inner shell's own.
- Ctrl-Z no longer suspends ateam itself, as under nono, `ssh` or `tmux`.
- When stdout and stderr are both a terminal, they arrive as one stream. They went to the same terminal before, so nothing is lost. A redirected stream never goes through the relay: `2> err` and `| tee` get exactly what they get today.
- `/dev/tty` works inside: the command has a terminal. (nono's brokered commands do not; ours run outside the relay, with no terminal, as stated in the limits.)
- A background process that outlives the command keeps the slave side open. The launch still ends when the command exits, as today.

Sandbox rules: none new expected. fence's macOS profile already allows terminal ioctls on `/dev/tty` and `/dev/ttys*` for an inherited terminal, and ateam sets `allowPty`. The slave side is opened by ateam, outside. Under nono in the mixed case the command's terminal is ateam's pseudo-terminal instead of the user's: to check that nono's profile treats it the same. On Linux fence already detects a terminal on the streams and keeps the session (no `--new-session`), relying on its seccomp filter for `TIOCSTI`. To confirm by the runs below.

Opening the pair (owner, 2026-11-25): a few lines per system on `golang.org/x/sys/unix`, no new module. macOS: `/dev/ptmx`, then `TIOCPTYGRANT`, `TIOCPTYUNLK`, `TIOCPTYGNAME`. Linux: `/dev/ptmx`, `TIOCSPTLCK`, `TIOCGPTN`. If this turns out to cost too many bugs, switch to `github.com/creack/pty`.

Where it can go wrong, and what covers it:

| Risk | Cover |
|---|---|
| The real terminal is left in raw mode | ateam restores it on every exit path, a panic included. A `kill -9` of ateam itself leaves it raw, as it does for `ssh`; `reset` repairs it |
| Two relays in a row under nono | Avoided: with all three streams a terminal, ateam leaves the terminal to nono. In the mixed case nono makes none, so there is only ateam's |
| Lost output at the end | The bounded read after the exit. On macOS the master side reports end of file, on Linux an I/O error: both mean done |
| Stdin closed while the command runs | The end-of-file character is sent once to the command's terminal |
| A TUI that draws wrong | The size is set before the command starts, and the settings are copied, so the first frame has the right geometry |
| Something unforeseen in a terminal program | `ATEAM_NO_PTY=1`, documented (below) |

`ATEAM_NO_PTY=1` (owner, 2026-11-25: documented, in `ISOLATION.md` and `COMMANDS.md`):

- What it does: the attended command is started as before this feature, on the user's own terminal and in its session. No relay.
- When to use it: a terminal program misbehaves under a sandboxed `ateam chat` or `ateam shell` (wrong size, garbled display, keys that do not arrive, job control that differs) and you want to know whether the relay is the cause, or need to keep working until it is fixed.
- What it costs: the launch has no session of its own. The broker then recognises callers by their ancestors only, and one whose parent has exited is refused on macOS. ateam says so in one line at the launch.
- It does not apply to unattended runs, which have no terminal.

How it is checked:

- Unit tests, with a second pseudo-terminal standing in for the real one: the command sees a terminal and is its session leader; a resize arrives; the byte for Ctrl-C stops it; the exit code is returned; the stand-in's settings are back afterwards. Skipped where a pair cannot be opened (an agent's own sandbox may refuse it).
- Linux, the agent, in the container, driven through `script` as before: `ateam shell --profile sandbox/fence`: prompt, a background job, `jobs`, `fg`, Ctrl-C, the exit code.
- macOS, the owner, in a terminal: `ateam shell --profile sandbox/fence`: prompt, `vim`, Ctrl-C on a `sleep`, Ctrl-Z and `fg`, a window resize inside `vim`, `exit 3` gives 3, the terminal is usable afterwards. `ateam chat --profile sandbox/fence`: the agent's display, a resize, quitting. `ateam shell --profile sandbox/nono`: unchanged.
- The mixed cases, both backends: `ateam run ... -- sh -c 'echo out; echo err >&2' | cat` (the pipe gets `out` only), `ateam run ... -- cat < file`, `ateam run ... -- sleep 100 | cat` stopped with Ctrl-C.
- The identity experiment (step 0b) again through `ateam run`, both backends, with and without `| cat`: each of the four callers is in a session the launch owns or can prove.

## Second review, 2026-11-25: the updated research and the layering

Design check only, no code. Two inputs: the research note as updated the same day (it now covers attended launches, fence's process model on Linux, how agents start their tools, and terminal multiplexers), and a read of where sandbox code sits in ateam today (`6ccb776`). The owner answered the same day ("Decisions from this review"): the proposals are applied to the sections above, and the relay's design moved to "Deferred: the terminal relay".

### From the research

| # | Point | What it means here |
|---|---|---|
| R1 | Agents start their tools in new sessions. Codex: confirmed in its source (`setsid` on the shell, pipe and terminal paths). Claude Code: its Bash tool is started detached, which in Node means a new session; read in the binary, not measured | The usual caller, `ateam outside` typed by an agent's tool, is **not** in the launch's session. The session check is then a fast path that rarely hits; the walk up the process tree is what accepts almost every call |
| R2 | The note's revised advice: ancestry first; a session only as a fallback, registered explicitly, owned exclusively, and dropped when its leader exits | Same result as "Who is calling", with one tightening: a session learned from a caller is kept only while its leader lives. A session ateam created itself stays valid for the launch, since ateam holds its leader |
| R3 | An orphan that is in a tool's own session, whose leader has exited, cannot be recognised on macOS. No mechanism there survives both (Linux has cgroups and the namespace's own init) | This is the realistic orphan under `ateam chat`: an agent's tool runs `ateam outside ... &` and returns. **The terminal relay does not fix it**: the relay gives the launch a session, and that caller is not in it. The relay fixes the orphan of a plain shell (`ateam shell`, `ateam run -- sh -c '... &'`), whose jobs keep the session |
| R4 | The root must be chosen at the granularity of the policy: one root cannot tell apart runs with different lists | Two runners of one ateam process (roles with different profiles under `ateam code`) share ateam as their ancestor. The root of a run must be its own child process, not ateam |
| R5 | `creack/pty` is already in ateam's `go.sum`, through fence, which uses it for its own Linux relay (`cmd/fence/pty_runtime_linux.go`, with regression cases) | The reason to write our own lines ("no new module") is weaker than stated. If the relay is built, use `creack/pty` and study fence's relay |
| R6 | Host terminal multiplexers: a sandboxed process that reaches the control socket of tmux, Herdr or Rex can type into an unsandboxed pane or start a program. Same user, so file permissions do not help | Outside the broker. Checked after this review: see "Terminal multiplexers: closed by default". tmux's default socket is not reachable on Linux (run); Herdr's and a tmux socket in the home are; macOS refuses every socket not listed |
| R7 | Tokens that carry authority through the environment or the terminal stream (Rex's resume token, `TMUX`) | To scrub before the sandbox. A relay that passes terminal escape sequences through also passes the ones that register a command to run later: another reason to treat the relay as its own piece of work |
| R8 | The client must connect directly; the credentials are those of the connection, not of who writes later | Already so: one connection per request. A shim that execs the client keeps it true; a wrapper that forwards would not |
| R9 | "No sandbox" as one execution backend among others, which says that it isolates nothing | Matches `profile = "outside"` in "Remapping and rules" |
| R10 | A validation matrix before claiming compatibility | Step 0c below |

### Proposed changes to the plan

1. **Identity: the process tree is the mechanism, sessions the supplement.** Wording and order of the checks stay as decided (a known session first: it is cheap). The plan stops promising that the session answers most calls. Learned sessions are dropped when their leader exits (R2).
2. **The root of a run is its own child process** (R4), and ateam already knows it: every agent reports its PID when it starts, and the runner stores it with the run (`CallDB.SetPID`). That PID is the sandbox wrapper, ateam's direct child. The broker walks a caller's ancestors until it meets a direct child of ateam, and that PID gives the instance and the `exec_id`. For an attended launch the one child is known when it is started.
3. **No session leader for unattended runs: `internal/container/lifecycle.go` is not changed.** Its two purposes are gone: the `exec_id` comes from point 2, and an agent's tools are not in the run's session anyway (R1). This reverses "A session per unattended run".
4. **The terminal relay leaves the broker's first version** and becomes its own item, to decide on its own merits (R3, R5, R7). The broker does not need it. What it would still give: the orphan of a plain shell on macOS under fence, and the same treatment of `foobar` and `foobar | tee` for that case. This reverses "A terminal relay for attended launches: in the first version, built first". With it out, a redirection changes nothing either: identity is by ancestry in both forms.
5. **What stays refused on macOS, said plainly in the docs**: a caller whose parents have exited, unless it kept a session the launch owns. Under an agent that is any tool that puts `ateam outside` in the background and returns. The refusal says so and says what works: call it in the foreground, or let the agent's own background mechanism hold it (its shell stays alive).
6. **Step 0c, before the build**: measure instead of reading. Under `ateam chat` with Claude Code and with Codex, both backends: session and ancestors of a tool call in the foreground, in the agent's own background mode, and as `cmd &`. Two launches from one terminal in one project: each refuses the other's caller. A leader that exits and a reused PID: the registration is gone.
7. **Separate item, not the broker**: close the multiplexers' sockets by default on every system and scrub the tokens of R7: "Terminal multiplexers: closed by default".

### Where sandbox code sits today

What was read: every use of the sandbox backends outside `internal/sandboxpolicy/` and `internal/sandboxprobe/`.

| Layer | Knows about sandbox backends? |
|---|---|
| `internal/prompts`, `internal/flow`, the prompt bundles | No |
| `internal/runner`, `internal/agent`, `internal/calldb` | No. The runner sees a `Container` and a PID |
| `internal/container` | One type, `SandboxContainer`: a fixed command prefix and a working folder. Immutable. Most of the `Container` interface is a no-op for it (paths, templates, mounts, extras): the interface is shaped for Docker |
| `internal/runtime` | The two type names and `IsSandboxBackend`; the profile attributes. It imports `sandboxpolicy` for one check of the filters at load |
| `internal/sandboxpolicy` | The policy and the two renderers. Pure |
| `cmd/` | Everything else |

So the layers the owner listed are intact: parallel runs, the database rows and PIDs, the logs, prompt composition and the bundles do not know a sandbox exists. The special cases are all in `cmd/`, and there they have started to spread:

| # | Smell | Where |
|---|---|---|
| S1 | Two ways to build a container, chosen by the caller: `buildContainer` refuses nono and fence ("built from a profile, not here"), `buildSandboxContainer` builds them | `cmd/docker.go`, `cmd/runner_setup.go` |
| S2 | `IsSandboxBackend` asked in four places for four different questions: are secrets needed up front, may the working folder be outside the project, does the container enforce the profile's rules, is the agent "inside a container" | `cmd/runner_setup.go` (three), `cmd/exec_bundle.go` (a list of types) |
| S3 | Two launch paths. Attended: `planLaunch`, `wrapped`, `runGuarded`, `runAttached`. Unattended: the runner and `SandboxContainer`. They share the policy and the prefix, not the start of the process. The git check after the run exists in the first only | `cmd/sandbox_launch.go`, `cmd/runner_setup.go` |
| S4 | `sandboxPrefix` renders, writes the profile file, and is called by a real launch, by `--dry-run`, by `profile export` and by `ateam probe`. Anything with a side effect added there (a listener) would start in all four | `cmd/sandbox_launch.go` |
| S5 | Two flag sets. Attended commands compose profiles and take `--read`, `--write`, `--domain`, ... (`launchFlags`). Unattended commands take one profile name and none of those (`cmd/flags.go`, `cmd/runner_overrides.go`). `--outside` on unattended commands would be the first rule flag there | `cmd/` |
| S6 | `ATEAM_IN_SANDBOX` written as a literal in `internal/container/isolation.go` and as a constant in `sandboxpolicy` | both |

None of these is a break. S3 and S4 are the ones the broker would make worse if it were added as planned ("started where the policy is rendered").

### How the broker stays in its layer

| Piece | Where | Touches |
|---|---|---|
| The list, matching, remapping, the protocol, the log, the caller's identity per system | New `internal/broker/`. No import of `runner`, `container`, `agent`. It gets the list, the working folder, a root lookup (`pid -> instance, exec_id`) and a log writer | Nothing existing |
| The socket rule | `Policy.Sockets` and the two renderers | `internal/sandboxpolicy` |
| The profile attribute | `outside_commands` | `internal/runtime` |
| The client | `ateam outside` | `cmd/`, a new file |
| Wiring | One place in `cmd/` that turns a profile into a launch: policy, backend file, prefix, and, **only when it is started**, the broker. Planning stays free of side effects, so `--dry-run`, export and probe never start one (S4) | `cmd/sandbox_launch.go`, `cmd/runner_setup.go` |
| Start for an unattended run | `Container.Prepare`, which the runner already calls once per run before the agent starts and which `SandboxContainer` leaves empty. The container gets a start function from `cmd/`; it does not import the broker | `internal/container/sandbox.go`: one field, one call |
| Which run is calling | The PID the runner already stores | A read of `calldb`, no write, no new event |

Not touched: `internal/runner`, `internal/agent`, `internal/flow`, the prompt packages, `internal/container/lifecycle.go`. Against the owner's list:

- Parallel runs: the container stays immutable; the broker is its own goroutines with its own state; `Prepare` is already guarded to run once per pool and name.
- Database rows, PIDs: written as today. The broker only reads the PID.
- Logs: an agent needs no access. The output of an outside command returns through the socket to the tool that asked, and so into the agent's stream as any tool output. The broker's own log is in `.ateam/state/`, closed.
- Prompt composition: unchanged, outside the sandbox. If prompts should tell an agent what it may run outside, that is a template variable filled from the profile at assembly, not a call to the broker. Not planned.
- Prompt bundles: unchanged. The broker hangs off a runner's container, below them.

### Decisions from this review

Owner, 2026-11-25:

| # | Question | Decision |
|---|---|---|
| A | The terminal relay out of the broker's first version | Yes. What that leaves refused, and why, must be documented clearly |
| B | No session leader for unattended runs | Yes |
| C | One container constructor and named questions instead of `IsSandboxBackend`, before the broker | Yes: build step 1 |
| D | Rule flags on unattended commands | The whole attended set, one definition. In general attended and unattended launches are to be as alike as possible |
| E | The git check after an unattended run, and one way to start a process for both kinds | The git check: yes, for unattended commands too. The start: two paths may stay (attended commands need no runner), but built the same way, so that a feature applies to both without thinking about each. See "Attended and unattended: one construction" |
| F | Terminal multiplexers | Closed by default on every system, also when a profile opens Unix sockets: tmux, Herdr, Rex. Important: the owner works in Herdr. See below |

### Attended and unattended: one construction

The rule (owner, 2026-11-25): **a sandbox feature applies to attended and unattended launches by default.** It is written once, against what both share. One kind is left out only for a stated reason, and the reason is written where the feature is.

- The two may keep different code paths to start a process: an attended command has no runner, no pool, no call database row.
- What they must share is the construction: from a profile and the flags to one description of a launch (the policy, the backend file, the command prefix, the environment, what starts before the command and what is checked after it). Each path then only executes that description.
- Today they share the policy and the prefix (`buildSandboxPolicy`, `sandboxPrefix`). They do not share the flags (S5), the checks after the run (S3), or anything that must start with the launch (the broker would be the first).

In the build:

- Step 1 does the part the broker needs: planning separated from starting, one flag set.
- Step 1b adds the git check to unattended commands.
- A later step, after the broker and the shims: read both paths again and move what is still written twice into the shared construction. Its test is the next sandbox feature: it should need no line that names "attended" or "unattended".

The git check for unattended commands, as planned:

- Same check as today's attended one (`sandboxpolicy.SnapshotGit`): `.git/config` and `.git/hooks` of the working folder, copied before and compared after; a change is listed, the copy is kept, the command exits non-zero.
- Once per ateam command, around all its runs, not once per run: the runs of a command share one working folder and may run at the same time, so a change cannot be attributed to one of them. It is done where the command builds its runners, in `cmd/`; the runner does not learn about it.
- It applies when the container is a sandbox backend, as for attended launches.

### Terminal multiplexers: closed by default

**Built, 2026-11-29**: points 1 to 3 and the probes of point 5 below. User doc: `ISOLATION.md`, "Terminal multiplexers".

- Code: `internal/sandboxpolicy/multiplexers.go`, the filter `defaults/filters/system/multiplexers.filter`, `Input.Environ`, `Policy.DropEnv`; `sandboxPrefix` ends the backend's command line with `/usr/bin/env -u NAME...`, one line for both backends, attended and unattended.
- Herdr on the owner's Mac: the sockets are in `~/.local/state/herdr-core/`, and the session's variables are `HC_TERMINAL_SOCKET`, `HC_SCOPE`, `HC_TERMINAL_ID`, not the `HERDR_*` names below (kept as well).
- Reopening (owner, 2026-11-29: any multiplexer can be enabled): a `read` of exactly the excluded place. The variables stay; the socket the variable names gets a socket rule, which macOS needs.
- A place inside a folder the filter excludes gets no exclude of its own: it follows the folder, closed or reopened.
- tmux's `/tmp/tmux-UID` is excluded whatever the environment says.
- Checked: suite `multiplexers` (6 checks, stand-in files): Linux fence in the container, macOS nono and fence. Not checked: a running tmux, Herdr or Rex; a real connect to a reopened socket on macOS; point 6, the owner's check on the Mac.
- Not built: point 4 (no user-facing socket rule exists), the `ateam probe` row, the variables in an exported profile's command line (the excludes are in it).

Its own item, ahead of the broker in importance: a sandboxed process that reaches the control socket of the multiplexer the user works in can type into an unsandboxed pane.

What is known:

| | macOS (nono, fence) | Linux (fence) |
|---|---|---|
| The rule today | No Unix socket can be connected to unless the profile names it. Seen with stand-in sockets in the home and in the project (step 0), both backends | No rule on sockets: one whose file is visible can be connected to (step 0) |
| tmux, default socket (`/tmp/tmux-UID/`) | Not tried. Covered by the rule above unless something opens `/tmp` sockets | **Not reachable, run 2026-11-25** in the container: the sandbox has a `/tmp` of its own, the folder is not there, `tmux send-keys` fails and nothing is created outside. Script: `test_data/broker-experiment/tmux-escape-in-docker.sh` |
| tmux with `-S PATH` or `TMUX_TMPDIR` in the home | Covered by the rule | Reachable, by step 0's result for a visible socket. Not tried with tmux |
| Herdr (`~/.config/herdr/`, two sockets: the API and the client; `HERDR_SOCKET_PATH`) | Covered by the rule. `~/.config/herdr` itself is readable, not writable | Reachable: the folder is in the readable home and no filter excludes it. Not tried with Herdr |
| Rex (`~/Library/Application Support/rex/server.sock` on this Mac; under `$XDG_RUNTIME_DIR/rex` on Linux, with a fallback in its state folder) | Covered by the rule, and the folder is excluded by `agent/secrets` | The runtime folder is under `/run/user`, hidden by `system/sockets`. The fallback folder: not looked up |

So on macOS it holds today, by the default and not by a rule about multiplexers. On Linux Herdr and a tmux socket in the home are open.

To build:

1. A built-in filter `system/multiplexers`, used by `agent/secrets`: the known folders of the three, excluded (`~/.config/herdr`, Rex's folders on both systems, tmux's when it is below the home).
2. What the environment of the launch names: the socket in `TMUX`, `TMUX_TMPDIR`, `HERDR_SOCKET_PATH`, `HERDR_CLIENT_SOCKET_PATH`, `REX_SERVER`, `REX_RUNTIME_DIR`. Their folders are excluded for the launch, as ateam's own files are: not a profile entry, said in `--dry-run`. A filter cannot do it: these are paths of this session, and `/tmp/tmux-UID` has the user's number in it.
3. Those variables, and Rex's resume token (`OSC7577_TOKEN`), are removed from the sandboxed command's environment. They only locate; the token is authority.
4. When ateam gets a user-facing rule for Unix sockets, a multiplexer's socket is refused unless the profile names that exact path. A rule that opens a folder or "all sockets" does not open it. Under fence on macOS a wildcard domain opens the network rule as a whole (research note, section 9.4): ateam must not render one without the socket deny, to check before such a rule exists.
5. Probes: stand-in sockets at each of these places are refused, both systems, in `test/sandbox/`; `ateam probe` gets a row per multiplexer found.
6. By the owner, once, on the Mac: from inside `ateam shell --profile sandbox/fence` and `sandbox/nono`, a Herdr command that would type into another pane fails.

Limits, to say in the docs: a socket at a place nobody declared (a custom `-S` path not in the environment of the launch) is closed on macOS and open on Linux until excluded by hand. A server started after the launch, in a folder that did not exist then, is the known Linux gap (a mount needs the path to exist).

## Decided

Owner, 2026-11-24:

| Subject | Decision |
|---|---|
| `outside_commands` in a project-supplied profile | Accepted from the start |
| Unattended runs | Have the feature, with the same code path |
| Asking each time | Second phase |
| A program the session can replace | A warning that explains the case. An error with an option, later |
| Entry syntax | Exact words. No `*` until a case needs it |
| Names | `outside_commands`, `--outside`, `ateam outside`: to try |
| Where the socket and the log live | In the project's `.ateam/state/` with a project |
| Several launches in one folder (2026-11-25) | Supported: one broker per ateam process, goroutines |
| nono's command policies (2026-11-25) | Not used for this. Our own broker, nono as the model; see "Later" |
| Who is calling (2026-11-25) | A known session first, as the cheap check; the process tree is what accepts most calls (second review) |
| A session per unattended run (2026-11-25) | Withdrawn in the second review: the run is known by its PID, and tools are not in the run's session |
| A terminal relay for attended launches (2026-11-25) | Deferred in the second review: "Deferred: the terminal relay" |
| The relay's details: opening the pair, `ATEAM_NO_PTY=1` (2026-11-25) | Deferred with the relay |
| `--outside` on unattended commands (2026-11-25) | Yes |
| Several runs in one project, different lists (2026-11-25) | First version: an instance folder per broker, `.ateam/state/INSTANCE/` |
| Attended and unattended (2026-11-25) | A feature applies to both by default; one construction, two ways to start. The git check also after unattended commands |
| Shims (2026-11-25) | Second phase, shortly after the first; in `INSTANCE/shims/` |
| Remapping (2026-11-25) | In the first version, as `ASKED => RUN` in the list. Secret substitution later |
| User documentation (2026-11-25) | A new `OUTSIDE_COMMANDS.md`, a work item of the build |
| Redirected streams (2026-11-25) | No difference between `foobar` and `foobar \| tee`: identity is by the process tree in both |

## To decide

Nothing is open for the first version. The rows that were here took their proposal when the feature was built (2026-11-30):

| Question | As built |
|---|---|
| Listing | `ateam outside` without a command |
| The new folder in a project | `.ateam/state/`, closed to sessions |
| The launches' backend profiles | Still in `~/.ateam/state/sandbox/`: not moved |
| The working folder of a command | The launch's working folder or below |
| The output | Streamed back in full |
| `outside_commands` without a sandbox of the launch's own | Not served, said in one line |
| The log | A JSON-lines file, no command to read it |
| stdin and a terminal for the command | None |
| Finding the socket | `ATEAM_BROKER` only |

Open for later: "Later", and in `OUTSIDE_COMMANDS.md`, "Limits".
