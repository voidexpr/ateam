# Sandbox differences

What each sandbox can express, per operating system. Used to decide which rules ateam can offer and where a profile must be refused. How to use the backends: [ISOLATION.md](ISOLATION.md). Where each one can start (Docker, CI, nested): [ISOLATION.md → Where a sandbox backend can start](ISOLATION.md#where-a-sandbox-backend-can-start).

Last checked: 2026-11-24. nono 0.82.0, fence 0.1.67 (upstream) and ateam's fork of it, Claude Code's documentation of 2026-11-23. The "home closed as a whole" row: 2026-11-25.

How sure each cell is:

| Mark | Meaning |
|---|---|
| **run** | Seen in a real run (`make test-sandbox` on macOS; on Linux a hand test for nono, and for fence the same probes on a desktop as a plain user and in a Debian container, `make test-sandbox-docker`) |
| src | Read in the tool's source |
| doc | From the tool's documentation, not run |
| ? | Not checked |

Cells for the Claude sandbox come from a summarised read of its documentation: check the page before relying on one.

## The two fences

- **Upstream**: `github.com/fencesandbox/fence`. Cells marked **run** for it were seen with v0.1.67, which ateam built with until 2026-11-24.
- **ateam's fork**: `github.com/voidexpr/fence`, branch `fork`, pinned in `go.mod` by a `replace` line (`302a52b` on 2026-11-24: upstream's main branch plus the carve-out changes and a fix to the macOS localhost rule). The changes: a literal `allowRead` path strictly inside a `denyRead` entry stays readable, and a literal `allowWrite` path strictly inside a `denyWrite` entry stays writable; the deepest path wins and a deny wins a tie. On macOS a denied path that is a link is denied as a link too.
- The mechanism and where a sandbox can start are the same in both. So are the network rules, with one exception on macOS, in the row "A program that ignores the proxy": the tables below have one fence column and say where the two differ.

Reproducing a cell: `ateam probe --start-sandbox --profile sandbox/BACKEND ...` runs the same checks inside each backend and prints one row per path and host; `--json` gives a document per system to compare ([COMMANDS.md](COMMANDS.md#ateam-probe)). `make test-probe` keeps the outputs in `test_data/probe-runs/`. The rows on renames, on a write that is thrown away and on a port reached from the host are not covered by it yet: `make test-sandbox` still is the reference for those.

## Mechanism

| | macOS | Linux |
|---|---|---|
| nono | Seatbelt | Landlock (a list of allowed folders; no deny), seccomp |
| fence | Seatbelt | `bwrap`: a private view of the filesystem built from mounts, and a private network; `socat` connects the proxy to it. Landlock and seccomp on top |
| Claude sandbox (the agent's own) | Seatbelt | `bwrap`, private network, proxies on the host |

What the mechanism decides:

- Seatbelt takes allow and deny rules on paths; the last matching rule wins. Anything can be expressed; what a tool offers depends on the order it writes its rules in.
- Landlock only allows. A deny inside an allowed folder cannot be expressed.
- Mounts can hide a folder (an empty one mounted over it) and make a path read-only (a read-only mount).

## File rules

The examples use the home as the readable area, as ateam profiles do.

Two fences are compared: **upstream** (v0.1.67, what the `fence` command of the project does) and **ateam's fork** (`github.com/voidexpr/fence`, the one compiled into ateam; see "The two fences" above). "same" means the fork does what upstream does.

| Rule | Example | nono macOS | fence upstream macOS | fence fork macOS | nono Linux | fence upstream Linux | fence fork Linux |
|---|---|---|---|---|---|---|---|
| Deny inside a grant | the home, except `~/.ssh` | Yes, **run** | Yes, **run** | same | No, **run**: refuses to start | Yes, **run**: the folder is seen empty | same |
| Read allowed inside a deny (read carve-out) | `~/.ssh/config` with `~/.ssh` closed | Yes, **run** | No, **run**: denies are written last and win | Yes, **run**: the allow is written after the deny | Only by granting entry by entry, doc | No, src: its mount planner forbids it | Yes, **run**: the file is mounted back over the hidden folder |
| What a listing of that folder shows | `ls ~/.ssh` | Refused | Refused | Refused, **run** | not applicable | An empty folder, **run** | The opened entries only (`config`), **run** |
| Write allowed inside a folder closed for reads and writes (write carve-out in an excluded folder) | `--write ~/.ssh/known_hosts` with `~/.ssh` closed | Yes, **run** | No | Yes, **run**: the allow and the unlink allow are written after the denies | not applicable | No | Yes, **run**: the path is mounted back read-write over the hidden folder |
| Write allowed inside a folder closed for writes only | `.ateam` read-only, `.ateam/shared` writable | Yes (raw Seatbelt rules), not used | No, **run** | Yes, src | not applicable | No, **run** | Yes, **run**: a writable mount after the read-only one |
| The home as one grant | `read ~` | Yes, **run** (with `allow_parent_of_protected`) | Yes, **run** | same | No, **run**: it holds nono's own state | Yes, **run** | same |
| The home closed as a whole, paths opened inside it (probe suite `closed-home`, not judged) | `--exclude ~ --read ~/lib --write ~/out`, the working folder under the home | **No, run**: the working folder is writable and not readable, so the command cannot read its own script. ateam puts the opened paths in `bypass_protection` and not the working folder | No: it is a read carve-out, see above | Yes, **run**: the working folder and the opened paths work, the rest of the home is closed, a listing of the home shows nothing. `git status` fails: `~/.gitconfig` is refused, which git takes as fatal | not applicable: ateam refuses nono on Linux | No: it is a read carve-out, see above | Yes, **run** (Debian container, as root): the working folder and the opened paths work, the rest of the home is closed, `git status` works, a listing of the home shows one entry |
| Read-only inside a writable folder | `.git/hooks` in the working folder | Yes, **run**: raw Seatbelt rules added by ateam | Yes, **run**: `denyWrite` | same | No: Landlock has no deny | Yes, **run**: read-only mount | same |
| A read reopened inside an excluded folder of the working folder stays read-only | `--read private/readme.txt` | Yes, **run** | not applicable | Yes, **run** | not applicable | not applicable | Yes, **run** |
| Rename of a folder above a protected path refused | `mv .git .git2` | Yes, **run**: ateam pins each folder | Yes, **run**: fence does it itself | same | ? | Yes, **run**: only because ateam binds each such folder onto itself; not without | same |
| A protected path that does not exist yet cannot be created | `.ateam/profiles/` missing, in the working folder | Yes, **run** | Yes, **run** | same | ? | **No, run**: a mount needs the path to exist | Yes for the project's `.ateam`, **run**: ateam seals it (read-only, its open entries writable). Still no elsewhere (a missing `.git/hooks`) |
| A write into an excluded folder inside a writable one | `echo x > private/token` | Refused, **run** | Refused, **run** | same | not applicable | Succeeds and is thrown away; the real file is untouched, **run** | same |
| An excluded path that is a link | `~/.ssh` kept in a synced folder | Link and target closed, **run** | Target closed; the link's name and target stay visible, **run** | Link and target closed, src | ? | ? | ? |
| Reads the tool blocks on its own | credentials, keychains, shell configs | Yes; ateam lifts each one the profile does not exclude | None | same | Yes, 5 required groups, **run** | None, src | same |
| Writes the tool refuses on its own | `.vscode/`, `.mcp.json`, shell startup files | None left | Yes, a fixed list no setting lifts | same | None left | Yes, src | same |
| The profile is checked before the run | | `nono profile validate`; does not catch the Linux refusals, **run** | fence is asked about every rule (`CheckReadPath`, `CheckWritePath`) | same, and the check knows the carve-outs | same as macOS | same as macOS | same as macOS |

Consequences for ateam:

- macOS, nono: every rule of a profile.
- macOS and Linux, fence fork: every rule of a profile. `dev/go` works (it reads one folder inside an excluded one); an unattended run's own folders are opened inside the excluded `~/.ateam`.
- With upstream fence, a read inside an excluded folder stays closed: a `fence.json` exported by ateam and run with the upstream `fence` command is stricter than the same file under ateam, never looser.
- A closed home ("read and write the working folder, everything else opt-in") is not a mode of ateam: both renderers grant the home (`RenderFence`, `RenderNono`) and a profile subtracts with the excludes of its `read_filter`. `--exclude ~` is accepted and reaches the backend as a deny of the home with the working folder and the opened paths as carve-outs. That works with the fence fork on macOS and Linux (**run**), and not with nono on macOS (**run**): the working folder is not among the paths ateam reopens. The `closed-home` suite prints the answer per backend and does not fail the run. With the home closed, git needs `~/.gitconfig` opened: on macOS a refused read of it is fatal (on the Linux run the file did not exist). Landlock and fence's `defaultDenyRead` could express a closed home natively, without carve-outs, if ateam left the home out of the grants.
- Linux, nono: needs the home listed entry by entry around every exclude and around nono's state. The list is taken at launch: an entry created later is not readable. No read-only path inside the working folder.
- Linux, fence fork: the project's `.ateam` is sealed (read-only, its open entries writable), so nothing can be planted in it. A protected path that does not exist yet elsewhere in a writable folder can still be created, and is said at every launch. With upstream fence the `.ateam` case is open too.

## Path syntax of a file rule

What can be written in an entry that allows or denies a path. Checked 2026-12-01. Codex is listed here only: it is not in the other tables.

Sources and how sure:

- fence, both: read in the source (`GlobToRegex`, `ContainsGlobChars`, `ExpandGlobPatterns`, `NormalizePath`). The two have the same syntax; the fork differs on what reopens a deny (last rows).
- nono 0.82.0: its documentation, and one **run** of `nono why` on macOS with a glob as a grant.
- Claude sandbox and Codex: a summarised read of their documentation (Claude: the sandboxing and permissions pages and the README of `sandbox-runtime`; Codex: its permissions page and configuration reference). Not run, quotes not checked against the pages.

| | Claude sandbox | Codex | nono | fence upstream | fence fork | An ateam profile |
|---|---|---|---|---|---|---|
| A literal path | Yes | Yes | Yes | Yes | Yes | Yes |
| What a literal folder covers | The folder and what is under it | The same | The folder and what is under it for `allow`, `read`, `write`; one file for `allow_file`, `read_file`, `write_file` | The folder and what is under it | same | The folder and what is under it |
| `~` | Yes | ? | Yes; also `$HOME`, `$WORKDIR`, `$TMPDIR`, `$XDG_*` in a profile | Yes | same | Yes: `~/x` is under the home, `~` alone is the home |
| A relative path | The working folder (`./src`) | Under a token: `:workspace_roots`, `:tmpdir`, `:minimal`, `:root`. A key is otherwise an absolute path | Made absolute at launch | The working folder | same | Yes, in a filter: `./x` is under the folder granted to the launch (the project root, not the current folder). `--read x` on the command line is under the current folder. A path with no anchor (`x`) is refused |
| `*` (inside one name) and `**` (any depth) | macOS: yes. Linux: reads only, and not with a wildcard in the first part of the path (`/**/*.pem` is skipped); in `allowWrite` and `denyWrite` a trailing `/**` is dropped and any other glob is skipped | In `deny` entries (`**/*.env`). Advised against for `read` and `write` | **No, run**: the entry is taken as one path, which does not exist, and is ignored with a warning | Yes, every list | same | No: a load error |
| `?` | macOS: yes | ? | No | Yes | same | No |
| A set, `[abc]` | macOS: yes | ? | No | Linux only. On macOS the brackets are matched as written, so the entry matches nothing useful | same | No |
| Alternatives, `{a,b}` | Not documented | ? | No | Linux only, and only in an entry that also has `*`, `?` or `[` | same | Yes, between literal names: ateam expands them before the backend |
| gitignore syntax (a bare name at any depth, `!` to negate) | Not in the sandbox lists. The `Read()` and `Edit()` permission rules use it and feed the sandbox; `!` is not documented | Not found | No | No. `**/name` does the "any depth" part; no negation | same | No. The filters of ateam (`read_filter`, `write_filter`) are the shared filter syntax, version 2, with literal paths only: a wildcard, `!` and a type prefix are refused |
| When a glob is resolved on macOS | When a file is accessed (a Seatbelt regex) | Not documented | not applicable | When a file is accessed (a Seatbelt regex): a file created later is covered | same | not applicable |
| When a glob is resolved on Linux | At launch | At launch, to a depth of `glob_scan_max_depth`: a file created later is not denied | not applicable | At launch, against the files that exist: a file created later is not covered. `dir/**` is the folder itself and has no such limit | same | not applicable |
| A glob with no folder in front (`**/*.pem`) | Linux: skipped | Under `:workspace_roots` | not applicable | macOS: any place. Linux: the working folder only | same | not applicable |
| A path that does not exist yet | Linux: no effect, except an entry marked `literal` in a deny | ? | Ignored with a warning, **run** | macOS: yes. Linux: a mount needs the path | same; a missing carve-out in an existing denied folder refuses the start (read) or warns (write) | See "A protected path that does not exist yet" above |
| An allow inside a deny | Reads: the narrower path wins. Writes: the deny wins | The more specific entry wins; at the same path `deny`, then `write`, then `read` | A grant plus `bypass_protection` on the same path | No: the deny wins | A literal path only. A glob in an allow list never reopens | Yes, by a longer path: the closest rule decides and ateam writes what the backend needs. On exactly the same path it is an error, or an `override` line |
| A glob deny reopened | ? | ? | not applicable | No | By a literal allow that the glob matches. A glob that does not match it still applies under it | not applicable |

### When a path is resolved

Two moments:

- **At launch**: the tool reads the entry once, when the sandbox starts, and turns it into something fixed. What happens to the files afterwards does not change the rule.
- **At each access**: the kernel compares the path of every file operation with the rule. A file created after the launch is covered.

The mechanism decides, not the tool. Seatbelt (macOS) keeps the rule as text, a path or a regex, and compares at each access. Mounts and Landlock (Linux) are attached at launch to files that exist.

What "launch" means differs: the Claude sandbox and Codex start a sandbox for each command the agent runs, so their launch-time steps are redone at every command and see the files made by earlier ones. nono and fence, as ateam uses them, wrap the whole session: launch is once, before the agent starts.

| | `~`, variables, a relative path | A link in the entry | Does the path have to exist at launch | A literal rule is applied | A glob is applied | A path created after the launch |
|---|---|---|---|---|---|---|
| Claude sandbox, macOS | At launch | ? | Not documented | At each access | At each access | Covered, by the mechanism; not documented |
| Claude sandbox, Linux | At launch | ? | Yes, doc: an entry for a missing path has no effect, except a deny marked `literal` | At launch (mounts) | At launch | Not covered within that command; the next command sees it |
| Codex, macOS | At launch | ? | ? | At each access | At each access, doc: no scan is needed there | Covered, by the mechanism; not documented |
| Codex, Linux | At launch | ? | ? | At launch (`bwrap`) | At launch, doc: when each sandboxed process starts, to a depth of `glob_scan_max_depth` | Not denied for that process, doc |
| nono, macOS | At launch, doc: made absolute, `..` removed | Followed at launch, doc. A denied link: link and target closed, **run** | A grant: yes, **run**: a missing one is ignored with a warning. A deny: no, **run**: a missing protected path cannot be created | At each access | no globs | A deny covers it. A grant was dropped at launch |
| nono, Linux | At launch | Followed at launch, doc | Yes: Landlock attaches a rule to an existing file or folder | At launch | no globs | Under a granted folder: covered. The home listed entry by entry: a new entry is not readable |
| fence, macOS (both) | At launch, src | Followed at launch when the path exists, src (`NormalizePath`); not for a glob. `/tmp` and `/var` are written in both spellings | No, src: the rule is text | At each access | At each access (a regex) | Covered. If it is a link made later, the rule holds the name and not the target |
| fence, Linux (both) | At launch, src | Followed at launch, src. A mount cannot sit on a link: the target is hidden, the link stays readable | Yes for a mount. A missing deny is skipped; the fork refuses to start for a missing read carve-out and warns for a missing write carve-out | At launch (mounts, then Landlock) | At launch, src: expanded to the files that exist | Under a mounted folder: follows that folder. Matching a glob only: not covered |
| ateam, before the backend | At launch: the anchors `./` and `~/`, the filters of the profiles combined, the places named by the variables of a terminal multiplexer | The working folder is resolved (`filepath.EvalSymlinks`); the entries of a profile are handed over as written | Checked at launch for the protected paths, which is how a missing one is reported | not applicable | no globs | The policy is planned once per launch and not revised |

Consequences for ateam:

- The filters of a profile (`read_filter`, `write_filter`) take literal paths only: a wildcard or a type prefix is a load error ("a sandbox rule names one path for now"). nono has nothing else, and that keeps one profile meaning the same thing under both backends.
- Between two rules of a profile's filters the filter library decides before any backend: the closest rule wins, an include and an exclude on one path are an error, and an `override` line replaces the opposite rule on its path.
- An exclude of a `write_filter` inside a writable folder is a write deny that leaves reading open: `denyWrite` under fence, a raw Seatbelt rule under nono. A write include inside such a path works under the fence fork (the deeper path wins, checked by fence at launch) and is refused by ateam under nono (not checked).
- Globs could be offered under fence only. The limits to say with them: a set and alternatives do not work on macOS; on Linux a file created after the launch is not covered, which matters for a deny (`**/*.env`); a glob never reopens a denied folder.
- A deny by name at any depth ("every `.env`") has no nono form: on macOS nono writes Seatbelt rules, which could express it, but its profile has no key for a pattern.
- A `fence.json` or a Claude settings file written by hand may hold globs; ateam does not write any.
- On Linux a rule is fixed at launch, and ateam's launch is the whole session. A path a profile names must exist before the session starts; a secret file created during the session is closed only if it sits under a folder that was already closed.
- On macOS a rule is text compared at each access, so a deny holds for a path created later. Links are followed once, at launch: a link created or redirected during the session is not followed by the rule.

## Network rules

All three filter hosts with a proxy outside the sandbox and refuse direct connections. A program that ignores the proxy variables reaches nothing.

| Rule | Example | nono macOS | nono Linux | fence macOS | fence Linux | Claude macOS | Claude Linux |
|---|---|---|---|---|---|---|---|
| A program that ignores the proxy reaches nothing | `curl --noproxy '*' https://example.com` | Yes, **run** | ? | Upstream: **no** when localhost is open, src: its localhost rule also matched a direct connection to any host. ateam's fork: fixed (`098e514`), **run** | Yes, **run**: a private network | ? | ? |
| Close everything | no host listed | Yes, **run** (`network.block`; open when left out) | Yes, doc | Yes, **run** | Yes, **run** (another host is refused) | Yes, doc | Yes, doc |
| Allow a host | `github.com` | Yes, **run** | Yes, doc | Yes, **run** | Yes, **run** | Yes, doc | Yes, doc |
| Wildcard host | `*.github.com` | Yes, doc | Yes, doc | Yes, src | Yes, src | Yes, doc | Yes, doc |
| Deny one host inside a wildcard | `*.example.com` but not `internal.example.com` | ? | ? | Yes, src (`deniedDomains`) | Yes, src | ? | ? |
| Host with a port | `example.com:8443` | ? | ? | ? | ? | Yes, doc | Yes, doc |
| Method and path on a host | `GET api.github.com/repos/*` | Yes, doc (`--allow-endpoint`) | Yes, doc | No | No | No | No |
| All of the host's localhost | `localhost` | Yes, doc (`open_port` 0) | No, doc | Yes, src (`allowLocalOutbound`) | No, **run**: ateam refuses the rule there | Yes, doc (`allowLocalBinding`) | No, doc |
| One port of the host's localhost | `localhost:5432` | Yes, doc (`open_port`) | Yes, doc | No: all or nothing | Yes, **run** (`allowLocalOutboundPorts`): the listed port answers, another does not |
| The sandbox talks to what it starts, over localhost | a test that opens its own server | Only by opening all of localhost | ? | Only by opening all of localhost | Yes, **run**: a localhost of its own | No: all or nothing, doc | No, doc: the sandbox's localhost is not the host's |
| A port the sandbox listens on, reached from the host | a dev server on `:3000` | Yes, doc: with all of localhost | Yes, doc | Yes, src: with all of localhost | Yes, **run** (a bridge per port, `listen`) | Yes, doc (`allowLocalBinding`) | Not documented |
| The same, reached from other machines | `0.0.0.0:3000` | ateam refuses it | ? | No, src: only localhost can be bound | Yes, src (not run) | ? | ? |
| Unix socket by path | `/var/run/docker.sock` | Yes, **run** (`filesystem.unix_socket`): the named socket answers, another is refused | Yes, doc (`af_unix_mediation`) | Yes, **run** (`allowUnixSockets`); refused without it | **No rule, run**: any socket whose file is visible can be connected to. ateam hides the control sockets (`sandbox/secrets`) | Yes, doc (`allowUnixSockets`) | No, doc: all or none |
| Network rules hold when a private network cannot be created | Docker without `NET_ADMIN`, CI | not applicable | ? | not applicable | No, doc: fence continues with the proxy variables only. ateam makes fence's own probe first and refuses, **run** | not applicable | ? |

Notes:

- **TLS trust on macOS differs between the backends** (**run**, 2026-11-25). Under fence, Apple's `curl` (`/usr/bin/curl`) verified `https://example.com` against the file `/etc/ssl/cert.pem` only and failed with "unable to get local issuer certificate". Under nono, and outside a sandbox, the same command passed. The host had renewed its certificate the day before (issuer "Cloudflare TLS Issuing ECC CA 3", SSL Corporation), and the file of that macOS version holds no 2022 SSL.com root. So outside the file, trust comes from the system's trust service, which fence does not let a command reach and nono does. That last step is an inference: which service is refused was not looked at. Tools that carry their own CA bundle are not affected. The probe's host checks use `curl -k` since then, so they test reachability only; an unjudged line reports whether the certificate verifies. To investigate: which service fence refuses, and whether Go programs, which verify through the system framework on macOS, are affected.

- ateam writes: hosts, denied hosts (fence), `localhost` and `localhost:PORT` (the profile lists `domains` and `deny_domains`, see CONFIG.md). On macOS "all of localhost" is also opened whenever there is at least one host, so a command can talk to what it starts. Without any rule the network is closed, localhost included.
- "All of localhost" exists on macOS only, in every tool. "One port" exists on Linux in nono and fence, and on macOS in nono only. No tool has both forms on both systems.
- Claude sandbox: listing `localhost` in `allowedDomains` only affects connections that go through the proxy; `localhost` is in `NO_PROXY`, so a plain `curl localhost` is a direct connection and is not covered by it.
- nono's method and path rules and its key injection are not used by ateam yet (phase 3).

## Upstream issues

nono's tracker, all open on 2026-11-23. Only the issue texts were read, not the discussions.

| Issue | Subject | Row above |
|---|---|---|
| [nono #2296](https://github.com/nolabs-ai/nono/issues/2296) | Blocking a project's `.env` on Linux: the guide's supervised-mode advice does not work | Deny inside a grant, nono Linux |
| [nono #2086](https://github.com/nolabs-ai/nono/issues/2086) | A grant above nono's own state folder is refused | The home as one grant, nono Linux |
| [nono #2046](https://github.com/nolabs-ai/nono/issues/2046) | Read-only access to the root folder refused because of the protected state (title only, not read) | The home as one grant, nono Linux |
| [nono #2310](https://github.com/nolabs-ai/nono/issues/2310) | A write-deny for a subpath, with a nested re-allow | Read-only inside a writable folder; carve-out |
| [nono #2157](https://github.com/nolabs-ai/nono/issues/2157) | Protect `.git`, `.git/hooks` first, by default | Read-only inside a writable folder |
| [nono #1652](https://github.com/nolabs-ai/nono/issues/1652) | Localhost: port 0 works on macOS only; port ranges | All of the host's localhost |

fence: its tracker was not searched. The carve-out limit is documented behaviour there ("denyRead always wins").

## What ateam's network rules do with this (built 2026-11-23)

- `localhost` (all ports) and `localhost:PORT` (a server on the host) are separate forms. Each backend maps the forms it has and refuses the others by name: `localhost` under fence on Linux; `localhost:PORT` under fence on macOS unless all of localhost is open already.
- nono: localhost without any host, and a denied host, are refused: what nono does with them was not checked.
- `listen` (2026-11-24): a port the command serves on. Linux under fence bridges it; macOS backends need all of localhost open and refuse it otherwise.
- Unix sockets (2026-11-30): ateam writes one socket rule, for the command broker of a launch with `outside_commands` ([OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md)). A profile has no attribute for sockets.
- Terminal multiplexers (2026-11-29): their places are excluded and their variables removed, both backends, both systems ([ISOLATION.md](ISOLATION.md#terminal-multiplexers)). A multiplexer the profile reopens gets a socket rule for the socket its variable names: needed on macOS, where no socket connects without one; on Linux fence has no socket rule and the visible file is enough.
- Not built: a port on a host; method and path rules; an open network with denies.
- fence on Linux without a private network is refused, not accepted.
