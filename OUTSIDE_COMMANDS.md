# Outside commands

A sandboxed command can have a short list of commands run **outside its sandbox**, by ateam: in another sandbox, of their own (`@ PROFILE`), or with none (`@ unsandboxed`). The list is in the profile or on the command line of the launch. Nothing else gets out.

The session types a listed command line as it is (`make test-sandbox`), or asks for it by name (`ateam outside-command -- make test-sandbox`). Both are the same request to the same broker.

Prefer a sandbox of its own: a tool that needs one host, one folder or one credential gets them, and the session does not. `@ unsandboxed` is a hole in the sandbox by design, and a last resort: for a command that cannot run in a sandbox at all, when the other choices are a wider profile for everything, running it by hand, or a VM. The typical case is a test that starts sandboxes itself: a sandbox cannot start inside another one.

How the sandbox works: [ISOLATION.md](ISOLATION.md#-nono-sandbox). Profiles: [CONFIG.md](CONFIG.md#composable-profiles).

Built-in profiles with outside commands: `tools/ps` ([below](#ps-on-macos)), `dev/macos` and `dev/ios` for Xcode ([ISOLATION.md](ISOLATION.md#xcode-devmacos-and-devios)). `dev/macos` also shows `=>` and `@ PROFILE` together: `swift build * => swift build --disable-sandbox @ sandbox/ateam-fence/project,tools/swiftpm`.

## Quick start

```hcl
# ~/.ateam/profiles/ateam-dev.hcl
profile "ateam-dev" {
  use = ["sandbox/ateam-fence/open", "dev/go"]
  outside_commands = [
    "make test-sandbox @ unsandboxed",
    "make test-docker @ unsandboxed",
    "release-notes => cat /Users/x/private/release-notes.md @ sandbox/ateam-fence/open",
    "gh issue * @ sandbox/ateam-fence/open,tools/gh",
  ]
}
```

```bash
ateam chat --profile ateam-dev
ateam exec "fix the failing probe" --profile ateam-dev
ateam run --profile sandbox/nono/open --outside-command "make test-sandbox @ unsandboxed" -- make check
```

Inside the sandbox:

```bash
make test-sandbox                     # runs outside; output and exit code come back
release-notes                         # runs `cat /Users/x/private/release-notes.md` outside
gh issue list --limit 5               # runs in its own sandbox, with what tools/gh allows
make build                            # not on the list: the real make, inside the sandbox
ateam outside-command                         # what this launch allows
ateam outside-command -- make test-sandbox    # the same request, asked for by name
ateam outside-command -- make install         # refused, exit 126: not on the list
```

## The list

| Where | Name |
|---|---|
| Profile | `outside_commands`, a list. It adds up across `use`, like every list |
| Flag | `--outside-command "COMMAND @ unsandboxed"`, repeatable, on `chat`, `run`, `shell`, `exec`, `parallel`, `report`, `review`, `verify`, `probe`, `profile save` and `profile show` |

An entry is one string, split into words as a shell splits them, without running a shell:

```
ASKED [=> RUN] @ WHERE
```

`WHERE` is `unsandboxed`, or `PROFILE[,PROFILE]... [--FLAG VALUE]...`, after the last `@` of the entry.

- **`@ WHERE` is required**, last: where the command runs. An entry without it is an error: no sandbox is never the silent default.
  - `@ PROFILE`: in a sandbox of its own, with the rules of that profile. Several profiles compose, as for `--profile`: `@ sandbox/ateam-fence/open,tools/gh`. See [A sandbox of its own](#a-sandbox-of-its-own).
  - `@ current`: in a sandbox of its own, with the rules of this launch. See [The profile of the launch, and a little more](#the-profile-of-the-launch-and-a-little-more).
  - `@ unsandboxed`: with no sandbox.
- **Word for word.** `"make test-sandbox @ unsandboxed"` allows exactly that: no other target, no extra argument.
- **`{{VAR}}` resolves** as in the other lines of a profile (CONFIG.md, Template Variables): `"make -C {{PROJECT_FULL_PATH}} test @ unsandboxed"`. An unattended runner resolves its list when it starts, before a run has a role or an exec id. `{{SANDBOX_REFUSAL_TAG}}` and `{{SANDBOX_REFUSALS_PREDICATE}}` are for an entry that reads macOS's log of sandbox refusals: those of this launch under ateam-fence, every sandbox's under nono (see [Sandbox refusals](#sandbox-refusals)).
- **`*` as the last word: any further arguments.** `"gh issue * @ tools/gh"` allows `gh issue`, `gh issue list`, `gh issue view 12`. With `@ unsandboxed` it gives the session all of that program with your access, and ateam prints a warning for it at the launch. An unquoted `*` anywhere else is an error.
- **Quotes group words.** `'...'` keeps every character, `"..."` every one but `\"` and `\\`, and `\` keeps the next character: `"refusals => log show --predicate 'sender == \"Sandbox\"' @ unsandboxed"` runs `log` with `sender == "Sandbox"` as one argument. A quoted `@`, `=>` or `*` is a plain word: `"echo '*' @ unsandboxed"` allows `echo *` and nothing more.
- **No shell.** The words are run as they are: no variable, no glob, no pipe, also in the arguments a `*` lets through. An entry that needs a shell names it.
- **The program is found by ateam**, with the `PATH` ateam itself had, not the caller's. An entry whose program is not found is an error when the launch is planned.
- **`ateam` as the program of an `@ unsandboxed` entry is the ateam that started the launch**, not one of `PATH`: `"ateam ps @ unsandboxed"`.

`ateam run --dry-run` and `ateam profile show` list the entries of a launch, each with the profile it comes from.

### Asked for by one name, run as another

```hcl
outside_commands = [
  "cat THAT_FILE => cat /foo/bar @ unsandboxed",                       # same program, another argument
  "db-shell => psql --port 6543 --host 127.0.0.1 app @ unsandboxed",   # a port the session never sees
  "db * => psql --port 6543 --host 127.0.0.1 @ unsandboxed",           # db app -c "..." runs psql ... app -c "..."
]
```

- `ASKED => RUN`: the sandboxed command asks for the left side, word for word; ateam runs the right side. Without `=>`, what is asked runs as it is.
- With `*` on the left side, the further arguments follow the right side.
- The left side does not have to be a real program or a real path.
- The sandboxed command only ever sees left sides: in the listing and in a refusal. Both sides are in `--dry-run`, in `profile show` and in the log, none of which it can read.
- The output of what runs comes back. `cat THAT_FILE => cat /foo/bar` hands over the content of `/foo/bar`, even when the profile excludes it: that is what the entry is for.
- Two entries that allow the same command line and answer it differently are an error: two right sides for one left side, or `gh * => glab` beside `gh issue list`.
- The right side is hidden from the listing, not protected as a secret: do not write a token in an entry. `{{` in an entry is an error, kept for a later way to fill in a secret.

## Sandbox refusals

On macOS the system logs most of what a sandbox refuses, and `log` refuses to run inside a sandbox. The built-in `capability/dev-logs` gives a launch one fixed outside command for it:

```hcl
outside_commands = ["sandbox-refusals => ateam _sandbox-refusals --tag '{{SANDBOX_REFUSAL_TAG}}' @ unsandboxed"]
```

```
$ sandbox-refusals
21:50:30 cat(44507) file-read-metadata /Users/me/.ssh
21:50:31 say(44511) mach-lookup com.apple.speech.speechsynthesisd.arm64
```

- **One line per refusal**: the time, the process and its pid, the operation, what it was refused. `ateam _sandbox-refusals` (a hidden command) runs `log show --last 5m --style compact` and shortens each line. It leaves out the lines that follow a refusal without a time of their own: the message of the rule, which under ateam-fence is the tag (the launch's command in base64). `(3 more)` ends a line where the log folded three repeats of it. A line of another form is printed as it is.
- **Under ateam-fence**: the refusals of this launch alone. Every profile ateam-fence writes ends each refusal's message with a tag, `{{SANDBOX_REFUSAL_TAG}}`, and the predicate is `sender == "Sandbox" AND eventMessage ENDSWITH "<tag>"`.
- **Under nono**: the refusals of every sandbox of the machine (`sender == "Sandbox"`), thousands of lines on a busy machine. nono's refusals carry no tag of ateam's, and the tag given is empty.
- **One tag per ateam process.** The ateam that starts the launch makes it, resolves the entry and runs the broker; each sandbox is held by an `ateam fence-exec` it starts, which is given the tag. So the launch's command and the outside commands that have a sandbox of their own (`@ PROFILE`, `@ current`, under ateam-fence) show together, and all the runs of one unattended runner too.
- **Exact, on purpose**: no `*`. The whole log holds what other programs write there.
- **The predicate is ateam's.** `ateam _sandbox-refusals` takes `--tag` (letters, digits and `_`) and `--last` (a number, then `s`, `m`, `h` or `d`), and no predicate: whatever an entry gives it, it reads sandbox refusals and nothing else of the log.
- **Not everything is logged.** Several refusals leave no line: XPC service lookups, `cfprefsd`, `runningboard`. A launch with `--report-allowed` opens them all and has the system log what is used, as `PROCESS(PID) allow OPERATION TARGET` ([ISOLATION.md](ISOLATION.md#finding-what-a-tool-asks-for---report-allowed)).

A longer window is an entry of your own: `"refusals-1h => ateam _sandbox-refusals --last 1h --tag '{{SANDBOX_REFUSAL_TAG}}' @ unsandboxed"`. The log's own lines, whole, are an entry that runs `log`: `"refusals-raw => log show --last 5m --style compact --predicate '{{SANDBOX_REFUSALS_PREDICATE}}' @ unsandboxed"`.

## `ps` on macOS

On macOS, `ps` typed in a sandboxed command is run outside the sandbox by ateam. It is the one outside command a launch has without asking for it.

### Why

- `/bin/ps` is setuid root on macOS: it needs root to read the arguments of other users' processes.
- Seatbelt, the system's sandbox that both backends use, refuses to start a setuid program. Under nono and under ateam-fence `ps` fails with `Operation not permitted`; nono reports it as `forbidden-exec-sugid`.
- No profile rule lifts that: a path rule does not apply, and the one Seatbelt rule that lets a setuid program start runs it with no sandbox at all.
- Agents use `ps` all the time (is the server up, what holds the port, did the test leave a process). Without it they stall or guess.
- On Linux `ps` is an ordinary program that reads `/proc`. It runs inside the sandbox, and none of this applies.

### How it works

The built-in profile `tools/ps` holds one outside command:

```hcl
profile "tools/ps" {
  outside_commands = ["ps * => /bin/ps @ unsandboxed"]
}
```

- `sandbox/BACKEND/open` and `sandbox/BACKEND/project` use `tools/ps`. A profile built on `sandbox/BACKEND` (the closed starting point) adds it itself.
- So every launch under them starts a command broker, and gets a folder with a `ps` in it first in `PATH`: a link to ateam (a shim, see below).
- `ps aux` in the session starts that shim. It sends the command line to the broker, which runs `/bin/ps aux` outside the sandbox and sends the output and the exit code back.
- `ateam run --profile ... -- ps aux` goes the same way: a command that is a shim of its launch is started by its name.
- The output is that of a plain terminal: every process of the machine.

```bash
ateam chat --profile sandbox/ateam-fence/open,dev/go
$ ps aux          # runs outside: every process, as in a plain terminal
$ ps -axE         # refused, exit 126
```

What ateam refuses, and what it opens:

- **The environment options are refused**: `-E`, `-e` and `e` print the environment of your other processes, tokens included. The broker refuses them for any entry whose program is `ps`, whoever wrote the entry. It errs on the side of refusing: `ps -ueve` is refused, `ps -u eve` runs.
- **The session sees every process with its arguments.** An argument that holds a secret (`--token=...`) is in the list. A sandboxed command could not see the processes outside its sandbox before.
- No warning is printed for this entry's `*`; the same entry in a profile of yours draws the usual one.

Limits, as for every outside command:

- Asked from the launch's working folder or below it; `ps` typed in `/tmp` is refused.
- No input and no terminal: the width of the output is not your terminal's (`ps auxww` for full lines).
- `/bin/ps` typed with its path is the real program, in the sandbox: it fails as before.
- On macOS, a `ps` left in the background by a shell that has exited is refused ([When a request is not served](#when-a-request-is-not-served)).
- Where the broker's socket path would be too long for the system (a home or a project very deep in the tree), a launch whose only outside command is this one goes on without it and says so on stderr. `ps` then fails as it did.

### Turning it off

In `~/.ateam/ateam.hcl` (every project) or the project's `.ateam/ateam.hcl`:

```hcl
profile "tools/ps" {
  outside_commands = []
}
```

- A launch without any outside command starts no broker and gets no shim. `ps` then fails inside the sandbox with `Operation not permitted`.
- `ateam run --dry-run` and `ateam profile show` say which it is: a line `outside    ps * => /bin/ps @ unsandboxed (tools/ps)` and a line `shims      ps`, or neither.
- To keep `ps` for one project only, turn it off for all and add `tools/ps` to that project's profile, or the entry to `outside_commands` there.

Checked by unit tests (the refusals, the plan of a launch, the long socket path) and run on macOS (2026-12-07), under nono and under ateam-fence: `ateam run --profile sandbox/BACKEND/open -- ps aux` lists about 1,500 processes, and `ps -axE` is refused with exit 126. Not run: `ps` typed in an attended agent or in `ateam shell`.

## A sandbox of its own

```hcl
# ~/.ateam/profiles/tools.hcl
profile "tools/gh" {
  use     = ["sandbox/ateam-fence/open"]
  domains = ["api.github.com"]
  # sandbox/secrets excludes exactly this path: the override reopens it
  read_filter = "override include ~/.config/gh"
}
```

```bash
ateam chat --profile sandbox/ateam-fence/open,dev/go --outside-command "gh issue * @ tools/gh"
```

A place's profile says what it reads and writes itself: nothing comes from the code. One that names a sandbox container without `sandbox/BACKEND/open` gets no home and no working folder under nono, and under ateam-fence leaves every file readable until its read filter excludes `/` (ateam says so with a WARNING when the launch is planned). `sandbox/BACKEND` is the closed starting point for a place that needs little.

- The command runs under the profile after `@`, in a sandbox ateam starts for it, apart from the session's. The session's own rules do not apply to it, and its rules do not apply to the session: here `gh` reaches GitHub with your token, and the session reaches neither.
- The profile must give a sandbox or a container: `nono`, `ateam-fence`, `docker` or `docker-exec`. A profile that gives none is an error that names the entry.
- Its working folder is the launch's, writable, as for any launch. The command starts in the folder it was asked from.
- It has no outside commands of its own.
- `--dry-run` and `profile show` print one line per such place: the backend, what it may write and its network.
- The output still comes back to the session: a command that prints a credential hands it over.
- Each call starts a sandbox: a fraction of a second, not measured.

### The profile of the launch, and a little more

To keep the session closed and give one command a few extra things:

```hcl
outside_commands = [
  "make test-docker @ current,capability/docker-no-mounts",
  "gh issue * @ current --domain api.github.com --read ~/.config/gh",
  "make deploy-docs @ current --write ~/sites/docs",
]
```

- **`current`** is the profile of the launch: every profile it uses and the flags of its command line, `--exclude` included. It composes with others by comma. It is the launch's, not the profile the entry is written in: one entry in a shared profile adapts to each project.
- It is without what ateam adds for the agent of a chat or a run: its login, its `config_dir`, its API hosts, the clipboard, its `rw_paths` and `ro_paths`, the project's `sandbox_extra`. An `agent/claude` you listed yourself stays.
- **Flags after the profile** are those of the command line: `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--socket`. They work after any profile (`@ sandbox --domain example.com`), not after `unsandboxed`.
- A path flag replaces the opposite rule on exactly that path, in a profile or in a flag of the launch. `--read ~/.config/gh` opens what `sandbox/secrets` closes; `profile show` says what each flag replaced.
- A host the launch denies (`deny_domains`, `--deny-domain`) stays denied: `--domain` does not reopen it.
- A relative path is under the working folder of the launch. An entry is split on spaces: a path with a space needs a profile.
- **The extras are only as closed as the command.** If the session can change what runs (a Makefile, a test, a script), it can use them too. `gh issue *` gives that and no more; `make test-docker` avoids accidents, it does not stop an agent that edits the Makefile. This holds for every place.

In a Docker container (`"npm test @ docker"`):

- `docker`: a one-shot container (started for the command, removed after it) from the project's image, as for an unattended run. The image is built when the launch starts, before the session does, with a line saying so; a build that fails stops the launch. ateam's user directory, the agent's credentials and the ateam binary are not mounted: they are an agent's.
- **The project is read-only in a one-shot container**, `.ateam/` included. A command that writes into the project (a test cache, a coverage report) fails there. This is how it is built today, not a decision for good: a sandbox place can write the project with `.ateam/` and git's files protected, and a container should get the same when a command needs it.
- `docker-exec`: the command runs in the container that is running already, with the mounts its owner gave it. Its name comes from `docker_container` on the container, or the `CONTAINER_NAME` secret.
- It needs a project. The command starts in the folder of the container that is the folder it was asked from.
- Stopping the caller stops a one-shot container. A command started with `docker exec` keeps running in its container: Docker does not pass the signal on.
- Checked in `make test-docker`, with real containers: the folder, the read-only project, the exit code, a running container. Not yet from a sandboxed session through the broker.

## Typed as it is: shims

The first word of each entry (`make`, `release-notes`, `db-shell`) is a command of the launch: ateam puts a folder of links to itself, one per name, first in the sandboxed command's `PATH`.

| What is typed | What happens |
|---|---|
| A listed command line (`make test-sandbox`) | It runs outside, as with `ateam outside-command -- make test-sandbox` |
| The same name with other arguments (`make build`) | The real program runs in place, inside the sandbox, with its input and its terminal. Not a request, not in the log. When the words of an entry without `*` start the command line (`make test-sandbox V=1` for `make test-sandbox`), one line on stderr says so first, with the `*` to add |
| A name that is no program (`release-notes`) with other arguments | An error, exit 127 |
| A listed command line that is refused (asked from outside the working folder, a caller ateam does not recognise) | Refused, exit 126: the real program is not run instead |

- `ateam run --dry-run` and `ateam profile show` name the shims of a launch.
- A shim is a link to the ateam program, started inside the sandbox, which must read it. Where no rule of the profile reads that file (`sandbox/BACKEND` or `sandbox/BACKEND/project` with ateam installed under the home), a launch with shims is given it: that one file, for reading, listed in the summary (`readable PATH (ateam: ateam itself: ...)`). Not its folder. A launch without outside commands gets nothing, and an exclude that covers the file is kept: the launch is then refused.
- The real program is the next one of that name in `PATH`.
- No shim for an entry whose first word is a path (`./run.sh`, `/usr/bin/make`) or is `ateam`: ask for those with `ateam outside-command --`.
- A shim is a convenience, not a rule. `/usr/bin/make test-sandbox`, typed with its path, runs inside the sandbox. To close a program but for its listed command lines, exclude its path (`--exclude`, or an `exclude` line of a `read_filter`).
- Each call of a shimmed name asks the broker once, also the calls that run the real program.
- The session cannot change the folder: it is ateam's, readable only.

## What a command gets

| | |
|---|---|
| Sandbox | The profile's sandbox or container, with `@ PROFILE`. None with `@ unsandboxed`: such a command may start sandboxes of its own |
| Working folder | The folder it was asked from, which must be the launch's working folder or below it |
| Environment | The one ateam was started with, plus the `env` of the place's profile (`@ PROFILE`). Nothing from the caller: a session cannot set `PATH`, `LD_PRELOAD` or `MAKEFLAGS` for it. `ATEAM_OUTSIDE_COMMAND=1` is added |
| Input | None, and no terminal: test runs, not interactive programs |
| Output | Sent back as it comes, stdout and stderr apart, then the exit code |
| When the caller stops | The command and what it started are stopped (SIGTERM, then SIGKILL) |

Several requests are served at once.

## `ateam outside-command`

```
ateam outside-command                                   # list what this launch allows
ateam outside-command [--cwd DIR] -- COMMAND [ARG]...   # run one
```

- Exit code: the command's. `126` when the request is refused; the reason and the allowed list are printed.
- Outside an ateam sandbox it runs the command in place, after one line on stderr saying so. An instruction like "run `ateam outside-command -- make test-sandbox`" then works with and without the sandbox.

## What this opens

- **An allowed command usually runs files the session can write.** `make test-sandbox` runs the project's `Makefile` and test code. A session that edits them and then asks for the command runs its own code outside the sandbox. An entry like this gives the session your own access. The list guards against accidents and against a session that does not try, not against one that does.
- An unattended run has nobody watching: the same list is a wider grant there than in a chat.
- The output comes back to the session. A command that prints the environment or a credential file hands it over.
- **A program the session can replace.** If an entry's program lies in a folder the profile makes writable (`golangci-lint` in `~/go/bin`, with `~/go/bin` in a `write_filter`), the session can overwrite it and have it run outside. Unlike a change to a project file, that shows in no diff. ateam prints a warning at the launch, naming the entry, the program and the write rule. A program inside the working folder is always replaceable and draws no warning.
- What bounds it: the list is exact, the session cannot change it, the environment is not the caller's, and every request is logged.

### ateam as an outside command

An entry that runs ateam itself outside the sandbox, `"ateam run --profile NAME -- * @ unsandboxed"`, lets a command start another one under a fixed profile. That ateam loads its configuration from the folder it is asked from, and a sandboxed command can write `.ateam/` folders in the folders below the launch's (CONFIG.md, Directory Layout): from one it wrote, `NAME` would be its own. Pin the project, and end with `-- *` so that no flag can be added:

```hcl
outside_commands = ["ateam --project /path/to/project run --profile NAME -- * @ unsandboxed"]
```

`--project` makes ateam look for its layers from the project, not from the caller's folder. What stays closed to the sandbox then holds: `~/.ateam`, and the project's `.ateam/` (`ateam.hcl`, `profiles/`, `filters/` and what exists there at the launch). A folder above the project that the sandbox can write (a write include of a parent folder) could still hold a `.ateam/` of its own: give no such include to a profile that has this entry.

## When a request is not served

"Refused" is an answer from ateam, with a reason, exit code 126 and a line in the log.

**By the rules**

| Case | What happens |
|---|---|
| The command is not on the list, or has one argument more, less or different | Refused; the list is printed |
| It is asked for from a folder outside the launch's working folder | Refused |
| The launch has no list | `ateam outside-command` says that the launch allows no outside command |
| The launch has no sandbox of its own (a `none` or Docker container, an agent shorthand, ateam already inside a sandbox) | Nothing is served by this launch, and ateam says so. Without any sandbox the command runs in place. Inside an outer ateam sandbox, the outer launch's list applies |

**Because ateam does not recognise the caller**

ateam asks the system who is on the other end of a request: it follows the caller's parent processes up to the sandboxed command it started. It trusts nothing the caller says about itself, and a copied socket path gives nothing.

| Case | What happens |
|---|---|
| A process of another launch, or of no launch | Refused. Two launches in one folder each have their own list |
| On macOS, a command left in the background by something that has already returned | Refused: see below |

The refusal you may meet, on macOS:

- What it looks like: an agent's tool runs `ateam outside-command -- make test-sandbox &` and returns at once. The shell that started the command exits; the system hands the command over to `launchd`. Nothing links it to the launch any more.
- Why it stays that way: the two things that survive on macOS are the chain of parents, which is cut, and the session, whose leader was that shell and is gone. A caller whose shell is still running is recognised through it.
- What works: run it in the foreground; or use the agent's own way of running a command in the background, which keeps its shell alive; or, in `ateam shell`, a normal background job (`ateam outside-command -- ... &`), whose shell stays.
- On Linux this case is served: the command stays under the sandbox's own process tree.

**Because the request does not arrive**

| Case | What happens |
|---|---|
| The caller's environment was emptied (`env -i`, a tool that passes a fixed environment) | `ATEAM_BROKER` is gone, so `ateam outside-command` cannot find where to ask. It runs the command in place, where it fails as it would without this feature, and says on stderr that it did so. The shims are gone with `PATH`: a listed command line is the real program's |
| The caller's `PATH` was rebuilt with the program's own folder first (a shell startup file) | The real program runs, inside the sandbox. `command -v make` shows which one is found; `ateam outside-command -- make test-sandbox` asks whatever `PATH` is |
| A shim cannot reach the broker | It says so on stderr and runs the real program in place |
| The request comes from a further sandbox or container inside the launch | The socket is not reachable from there: a connection error |
| An attended launch has ended and a process it left behind asks later | Nothing answers |
| A caller connects and sends no request for 10 seconds | Refused, and the connection is closed. A command that then runs for an hour is not concerned |

**When the launch is planned**: an entry that cannot be read, or whose program is not found, is an error that names it. So is a launch with shims whose profile excludes the ateam program itself: a shim is a link to ateam, started inside the sandbox, which must be able to read it. The error names the path and the rule; an include of that path (`--read PATH`, or a line of a `read_filter`) fixes it.

## Log

One JSON line per request, allowed or refused, in `broker.log`: in the project's `.ateam/state/`, or in `~/.ateam/state/sandbox/` without a project (and for a project whose path is too long for a socket). A sandboxed command cannot read or change it.

```json
{"time":"2026-11-30T01:42:11Z","instance":"41213.1","profile":"ateam-dev","run":"exec 12","caller":41388,"by":"ancestors","workdir":"/Users/x/projects/ateam","cwd":"/Users/x/projects/ateam","asked":["make","test-sandbox"],"ran":["make","test-sandbox"],"entry":"make test-sandbox @ unsandboxed","where":"unsandboxed","decision":"allowed","exit":0,"seconds":212.4}
```

- `run`: the unattended run that asked (`exec N`), or `attended`.
- `by`: how the caller was recognised, `ancestors` or `session leader`.
- `decision`: `allowed`, or `refused: ` and the reason.

At the end of an attended launch that used it, ateam prints how many commands ran and were refused.

## How it works

- A command with `@ PROFILE` is started by the broker through the backend, with a profile rendered for that place when the launch starts: the code a launch uses for the session itself.
- The broker is part of the ateam process that started the sandbox, which is itself outside it. It listens on a Unix socket in a folder of its own, `state/PID.N/`, closed to the sandbox except for the socket.
- The sandboxed command gets the socket's path in `ATEAM_BROKER`, and the profile rendered for the backend lets it connect to that one socket (`unix_socket` for nono, `allowUnixSockets` for ateam-fence).
- The shims are in `state/PID.N/shims/`, beside the socket: links to the ateam binary, readable by the sandbox, made when the launch starts and removed with it. ateam started under one of those names sends the command line to the broker; told that it is no entry, it replaces itself with the real program. Two launches in one project each have their own folder.
- One broker per launch. An unattended command that runs several agents has one per profile, shared by the runs of that profile; a request is tied to its run through the process the runner started for it.
- Nothing is started for `--dry-run`, `profile show` or `profile export`. An exported profile has no broker.

## Limits

- A one-shot Docker container has the project read-only (current implementation, to change when a command needs to write).
- No pattern on a word or in the middle of a command line: `*` is the last word only.
- No input and no terminal for the command.
- No question to you before a command runs: what is listed runs.
- `ateam code` and `ateam run-all` do not take `--outside-command`: list the commands in the profile of their sub-runs.
- A listed command line called by the program's full path, or from a shell that rebuilt `PATH`, runs inside the sandbox: a shim is found through `PATH` only. `ateam outside-command -- ...` always asks.
