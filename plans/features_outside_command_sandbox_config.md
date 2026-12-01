# Outside commands with a sandbox of their own: configuration

Status: design, decided with the owner 2026-11-30 ("Decided"). Nothing here is built.

Before this: `plans/feature_command_broker.md` (the broker, the shims, as built) and `OUTSIDE_COMMANDS.md` (the user doc).

## Goal

Today an outside command runs with no sandbox at all. That is the last resort.

Most commands a session needs outside its own sandbox can live in another sandbox: `gh` with one token and one host, a database client with one port, a signing tool with one key. For those, the entry names a profile and ateam starts the command under it.

- The default becomes: an outside command has a sandbox or a container.
- No sandbox is still possible, and must be asked for by name.

## Summary

- An entry is one string: `ASKED => RUN @ WHERE`. `=> RUN` is optional: without it the command runs as it is asked. `@ WHERE` is required.
- `WHERE` is a profile, or the word `unsandboxed`.
- A profile that resolves to no sandbox and no container is an error: no sandbox must be asked for by name.
- An entry may leave its last arguments open (`*`), with a profile or unsandboxed.
- The same string in the profile list and in the command line flag. No block form in this step.
- The broker starts the command through ateam's container abstraction: nono, fence, docker and docker-exec by one path.
- Shims, the log, the caller's identity and the working folder rule do not change.

## Names

Today: the list `outside_commands`, the flag `--outside`, the verb `ateam outside`, the variable `ATEAM_OUTSIDE`, the doc `OUTSIDE_COMMANDS.md`.

"Outside" alone is not a usual term, and with this feature it no longer means "no sandbox". It means: outside the session's sandbox, run by ateam.

Proposal: one term, **outside command**, spelled out wherever a user writes it.

| Where | Today | Proposed |
|---|---|---|
| Profile list | `outside_commands = [...]` | unchanged |
| Flag | `--outside "..."` | `--outside-command "..."` |
| Verb | `ateam outside -- CMD` | `ateam outside-command -- CMD` |
| Environment | `ATEAM_OUTSIDE=1` | `ATEAM_OUTSIDE_COMMAND=1` |
| Doc | `OUTSIDE_COMMANDS.md` | unchanged |
| Code | package `broker`, `outsideBroker` | unchanged: the broker is the mechanism, not a user term |

- No alias for the old flag and verb: ateam is before v1 and the owner is the only user.
- The verb is long, and that costs little: with shims a session types the command itself.
- "Brokered" stays out of the user's vocabulary.

## An entry

```
ASKED [=> RUN] @ WHERE
```

| Part | | Meaning |
|---|---|---|
| `ASKED` | required | The command line the session types, split on spaces. As today |
| `=> RUN` | optional | What ateam starts for it. Without it, `ASKED` runs as it is. As today |
| `@ WHERE` | required | Where it runs: one or several profiles (`tools/gh`, `sandbox/fence,dev/go`), or the word `unsandboxed` |
| `*` as the last word of `ASKED` | optional | Any further arguments |

```hcl
outside_commands = [
  "make test-sandbox @ unsandboxed",                    # today's meaning, now said
  "gh issue * @ tools/gh",                              # gh issue ..., in the tools/gh sandbox
  "gh pr view * @ tools/gh",
  "release-notes => cat /Users/x/private/notes.md @ tools/read-notes",
  "db-shell => psql --port 6543 app @ tools/db",
  "npm test @ docker",                                  # in the project's container
]
```

Rules:

- **`@` is required.** An entry without it is a load error that shows both spellings. An old entry (`"make test-sandbox"`) does not become unsandboxed by default, and does not silently change meaning.
- **`@ PROFILE` must give a sandbox or a container.** Its container type must be `nono`, `fence`, `docker` or `docker-exec`. A profile that resolves to `none` is an error that names the entry and the profile.
- **`*` is accepted with `@ unsandboxed` too** (owner, 2026-11-30). `"make * @ unsandboxed"` gives the session every target of that program with your access: ateam prints a warning for such an entry at the launch, as it does for a program the session can replace.
- **`*` is a suffix only.** `gh issue *` matches `gh issue` and anything after it. No pattern in the middle of a command line, no pattern on a single word.
- **With `=> RUN` and `*`**, the further arguments are appended to `RUN`.
- **Two entries that match the same command line** with different `RUN` or `WHERE` are a load error, as two right sides are today. `gh issue *` and `gh issue list` together are such a pair.
- `{{` stays reserved for secrets.

`@` and `*` are free: no profile name contains `@`, and `*` was reserved for exactly this.

## A block form: later

Not in this step. The string says everything an entry needs now.

A block per name (`outside_command "gh" { ... }`) comes back when an entry needs what a string cannot carry: a question before it runs (`ask`), a refusal with a reason (`deny`), a fixed answer, secrets, an output limit. Sketch: `plans/feature_command_broker.md`, "Remapping and rules". The string form then stays as the short form of a block, as the list is today.

## The command line

One flag, the same string as in the list:

```bash
ateam chat --profile sandbox/fence,dev/go \
    --outside-command "gh issue * @ tools/gh" \
    --outside-command "make test-sandbox @ unsandboxed"

ateam exec "triage the open issues" --profile sandbox/nono \
    --outside-command "gh issue * @ sandbox/fence,tools/gh"
```

- Repeatable, on every command that takes it today.
- The profile after `@` is composed like `--profile`: several names, in order.
- A profile for one command without a file: `ateam profile save tools/gh --profile sandbox/fence --domain api.github.com --read ~/.config/gh` exists already. No inline rules in the flag.

## Rejected

Looked at with the owner, 2026-11-30, and not taken.

| Approach | Example | Why not |
|---|---|---|
| Blocks only, no string | `outside_command "gh" { profile = "tools/gh"  allow = ["auth status"]  allow_prefix = ["issue"] }` | No new notation, and `allow_unsandboxed = true` reads well. But four lines for a one-off entry, and no form that fits a flag |
| Exact HCL in a flag | `--config 'outside_command "gh" { ... }'` | It is the config syntax, nothing invented. But HCL takes one attribute only in a one-line block, so a real entry is always a multi-line shell string |
| A one-line block with `;` or `,` between attributes | `gh { profile = "tools/gh" ; allow = [...] }` | Not HCL: the parser refuses both (checked). Accepting it would be a private extension of HCL, which is inventing syntax after all |
| An HCL object in a flag | `--outside-command 'gh = { profile = "tools/gh", allow = [...] }'` | Valid HCL on one line, but not the block spelling: two spellings of one thing |
| HCL's JSON form | `--config '{"outside_command":{"gh":{...}}}'` | Standard and one line, but heavy to type and to read |
| `WHERE=COMMAND` | `--outside-command "tools/gh=gh issue list"` | A second notation beside `=>`, with no place for `=> RUN` or `*` |
| Two flags | `--outside-command "gh issue list" --outside-profile tools/gh` | Which profile goes with which command depends on their order |

Since some notation was needed for the command line anyway, the one already in use (`=>`) was extended with `@`. One string, the same in a profile and in a flag.

`allow_unsandboxed = true`, the owner's wording for the block form, is `@ unsandboxed` here: the same rule, an entry with no sandbox and no container is an error unless it says so.

## How a command is started

Today the broker runs `exec.Command(entry.Run...)` in the launch's working folder, with ateam's environment.

Proposed: every entry has a container, built when the launch is planned by the constructor unattended runs use (`buildContainer`), and the broker starts the command through it.

| `WHERE` resolves to | Container | How the command starts |
|---|---|---|
| `nono`, `fence` | `SandboxContainer` | The backend's command line (`sandboxPrefix`) around the command |
| `docker` | `DockerContainer`, one-shot | `docker run` with the project mounted |
| `docker-exec` | `DockerContainer`, existing | `docker exec` into the named container |
| `unsandboxed` | none | As today |

- **Is this the case today? No**, but little is missing (looked at 2026-11-30):
  - The container interface already runs any command: `CmdFactory()(ctx, name, args...)` returns the process to start, for docker (`docker run`), docker-exec (`docker exec`) and the sandbox backends. An agent is only the command it is given.
  - What ties a container to an agent is in its construction, and only for the sandbox backends: `buildSandboxContainer` adds the `agent/<type>` profile, the agent's read and write paths and its config folder. With no agent those three are left out. The docker constructors do not read the agent block.
  - Credentials, the agent's environment and its mounts are added by the runner around the container, not in it: the broker does not call that code.
  - The broker knows no container today: it gets "a way to make the process" per entry in place of `exec.Command`.
- `chat`, `run` and `shell` refuse docker profiles for the session itself. That does not limit this: the broker is in the outer ateam, where docker is reachable, whatever the session runs in.
- One path for the four kinds, through `Container.Prepare` and `Container.CmdFactory`. The broker gets "a way to make the command", not a backend.
- The policy of a sandboxed entry is built by `buildSandboxPolicy`, with the launch's working folder as its working folder.
- A sandboxed entry gets no broker of its own: an outside command cannot ask for outside commands.
- Planning creates nothing. The backend profile of an entry is written, and an image built, when the first request for it arrives or when the launch starts (to decide).

To settle while building:

- The folder a command is asked from. A sandbox backend runs on the host: the folder is the process's own. Docker: it is a host path, to translate (`TranslatePath`) and to pass as the container's working folder; a folder the container does not mount is a refusal. This is the one part of docker that needs code of its own.
- Docker needs a project (the image, the mounts): an entry `@ docker` in a launch without one is an error.
- The working folder of a sandboxed entry is writable, as for any launch. A read-only working folder would need a profile attribute that does not exist.
- Starting a sandbox costs time on every call (nono: a fraction of a second; docker one-shot: more). Not measured.

## What does not change

- Who may ask: the caller is identified by the kernel, as today.
- The working folder rule: the launch's folder or below.
- No input, no terminal for the command.
- Shims: one per first word. A call that matches no entry runs the real program inside the session's sandbox.
- The environment is ateam's, never the caller's.

The log line gets two fields: `where` (the profile, or `unsandboxed`) and `container` (its type).

`--dry-run` and `profile show` print, per entry, where it runs. An unsandboxed entry is printed in capitals, as the warnings are.

## No check that an unsandboxed command brings its own sandbox

Given up (owner, 2026-11-30).

The idea was to watch the processes an unsandboxed command starts and record which are sandboxed (Linux: `/proc/PID/status` and namespaces; macOS: `sandbox_check`). It would show that some process ran in a sandbox, after the fact, and not that everything did: `make test-sandbox` runs `make`, a shell and `go build` unsandboxed before its first probe. Evidence, not a boundary, and a session that cheats starts one sandbox to be seen.

## Build steps

| # | Step | Checked by |
|---|---|---|
| 1 | Names: flag, verb, variable. Docs. **Done, 2026-11-30** | unit tests, `make test-cli` |
| 2 | `@ WHERE` in entries, required; `*` suffix; errors that name the entry. **Done, 2026-11-30**: only `@ unsandboxed` runs; `@ PROFILE` is read and refused as not built, until step 3. Two entries that allow one command line are an error only when they answer it differently (the design said always): profiles that add up may repeat each other | unit tests; suite `outside` (28 checks) on Linux fence and macOS nono and fence; four real agent runs |
| 3 | The broker starts a command through a container; nono and fence. **Done, 2026-11-30**: `outsideBroker.places`, one per `WHERE`, planned with the launch (profile resolved, policy built), its backend profile written when the broker starts; the command is the backend's command line, then `sh -c 'cd CWD && exec'`, then what runs. Through `sandboxPrefix`, not yet through `buildContainer`: step 4 moves it there for docker | suite `outside` of the probes, both systems; `make test-sandbox-live` |
| 4 | docker and docker-exec: the same path, plus the folder a command is asked from. **Done, 2026-11-30**: a Docker place is the container `buildContainer` makes, without the agent's mounts (user directory, credentials, ateam binary) and with the project read-only; prepared when the broker starts, before the session (a first version built the image at the first request: the build printed over the session and could not be stopped); the command is `CmdFactory` around `sh -c 'cd INSIDE && exec'`. A sandbox place stays on `sandboxPrefix`: `buildSandboxContainer` plans a broker and a git check of its own, which an outside command must not have. Two constructors, one shape (`outsidePlace`). Checked in `make test-docker` (`cmd/outside_docker_test.go`, real containers in Docker-in-Docker): a one-shot container runs the command in the matching folder, with the project read-only, nothing of an agent's and the exit code back; a running container (docker-exec) runs it in the matching folder with its own mounts. The broker starting an entry through its place: a unit test in `internal/broker`. Not checked: a request from a sandboxed session all the way to a container (the probes have no Docker). A first try on the host failed for a reason of this machine: its Docker VM does not show `/tmp` or the cache folder inside a container | `make test-docker` |
| 5 | Docs: `OUTSIDE_COMMANDS.md`, `CONFIG.md`, `COMMANDS.md`, `ISOLATION.md` | `make check-docs` |
| later | The block form | |

Each step leaves the feature working. Steps 1 and 2 change what an existing profile must say: the owner's profiles are edited in the same step.

## To change later

- **A one-shot Docker container has the project read-only** for an outside command, `.ateam/` included (owner, 2026-11-30: keep it so for now, change it when needed). The way to make it writable without giving up ateam's files: the project mounted writable, with `.ateam/`, `.git/config` and `.git/hooks` mounted read-only on top, which is what a nono or fence place gives. Limit to expect: a mount needs the path to exist, so a repository without a `.git/hooks` folder is not covered, as under fence on Linux.

## Decided

| What | Decision |
|---|---|
| The syntax (owner, 2026-11-30) | One string, `ASKED => RUN @ WHERE`. `=>` optional: without it the command runs as asked. `@` required |
| No sandbox (owner, 2026-11-30) | Asked for by name, after `@`. An entry whose profile gives no sandbox and no container is an error |
| Blocks, `--config`, other flag forms | Rejected for this step: "Rejected" |
| Containers (owner, 2026-11-30) | An outside command can run through any container of the abstraction, docker and docker-exec included, in this work |
| The word for no sandbox | `unsandboxed` |
| Names | `--outside-command`, `ateam outside-command`, `ATEAM_OUTSIDE_COMMAND`; the list stays `outside_commands`. No alias for `--outside` and `ateam outside` |
| `*` | The last word of `ASKED`: any further arguments. Also with `@ unsandboxed`, with a warning at the launch |
| Existing profiles | An entry without `@` is a load error. The owner's profiles are edited in the same step |
| Checking that an unsandboxed command starts a sandbox | Given up |

## To decide

Nothing open.
