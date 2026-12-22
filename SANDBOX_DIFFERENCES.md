# Sandbox differences

What each sandbox can express, per operating system. Used to decide which rules ateam can offer and where a profile must be refused. How to use the backends: [ISOLATION.md](ISOLATION.md). Where each one can start (Docker, CI, nested): [ISOLATION.md → Where a sandbox backend can start](ISOLATION.md#where-a-sandbox-backend-can-start).

Last checked: 2026-11-24; the `native`, closed-home, wildcard and many-paths results: 2026-12-04. nono 0.82.0, fence 0.1.67 (upstream) and ateam's fork of it, Claude Code's documentation of 2026-11-23. The "home closed as a whole" row: 2026-11-25.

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
- **ateam's fork**: `github.com/voidexpr/fence`, branch `fork`, pinned in `go.mod` by a `replace` line (`e6e71df` on 2026-12-07: upstream's main branch plus the carve-out changes, a fix to the macOS localhost rule, the per-user folder and the profile passed as a file). The changes: a literal `allowRead` path strictly inside a `denyRead` entry stays readable, and a literal `allowWrite` path strictly inside a `denyWrite` entry stays writable; the deepest path wins and a deny wins a tie. On macOS a denied path that is a link is denied as a link too. Since `e6e71df`, on macOS: the per-user folder `/var/folders/XX/YYY` is readable and writable whatever `TMPDIR` says, and the Seatbelt profile is passed as a file (`sandbox-exec -f`), not as an argument.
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
- A closed home ("read and write the working folder, everything else opt-in") is a profile built on `sandbox/BACKEND`, the closed starting point: `read_filter = "."`, `write_filter = "."`. The renderers grant nothing on their own: the home is readable when the read filter includes `~`, as `sandbox/BACKEND/open` does. Because the read filter excludes `/` (since 2026-12-04 a rule; before, any read include did it), fence gets `defaultDenyRead` and the listed paths, with no carve-out of the home; under nono the working folder comes through `workdir.access`, with no deny of the home around it. The `closed-home` suite, **run** 2026-12-04: nono on macOS 9 of 9 (it did not start before, as `--exclude ~`), fence on macOS 9 of 9, fence on Linux 9 of 9. With the home closed, git needs `~/.gitconfig` opened: on macOS a refused read of it is fatal.
- A grant written through a symbolic link, with the folder of the link closed (`sandbox/BACKEND/project`, `~/.claude` a link): nono holds the grant at the link's target, and the link itself is not readable, so the name leads nowhere (**run** on macOS, 2026-12-04: `~/.claude` not writable under `native` plus `agent/claude`). ateam adds a read of each link entry: a raw Seatbelt rule on the literal name under nono, an `allowRead` of the name under fence on macOS. **Run** on macOS, 2026-12-04 (suites `project` and `project-agent`, both backends): reads and writes through a linked folder and a linked file pass, and `~/.claude` is writable through its link. fence on Linux mounts every path where it really is (src: `NormalizePath`, `resolvePathForMount`), so the name does not exist in the sandbox (**run** in a container): reachable by the real path only, and ateam warns.
- `project` on macOS, **run** 2026-12-04: every check passes under ateam-fence; under nono 22 pass and 3 fail, all three git (`status`, `add`, `commit`): `fatal: unable to access '~/.gitconfig-...': Operation not permitted`, for a file an `includeIf` of `~/.gitconfig` names. Under ateam-fence the same commands pass: fence on macOS allows metadata reads everywhere (src: `(allow file-read-metadata)` in `generateReadRules`), so a check of the path succeeds there, where nono refuses it and git treats that as fatal. Whether git opens the file under fence when a condition matches was not seen. ateam now makes the files a readable global configuration includes readable too ([CONFIG.md](CONFIG.md#project)): **run** on macOS, 2026-12-05, at `897d262`: `project` passes 25 of 25 under nono and under ateam-fence, and nono lists the two included files as readable. With `agent/claude`: Claude starts (`2.1.337`), `claude doctor` exits 0, Codex starts, under both backends.
- `native`, what each backend grants with no file rule of ateam's (the suites `native` and `native-agent`; details in [CONFIG.md](CONFIG.md#native-the-closed-starting-point-and-open)):

| Under `native` | nono (macOS) | fence (macOS) | fence (Linux) |
|---|---|---|---|
| Reading the home | No, **run**: not readable, not listable. nono lists 38 system paths and nothing else | Yes, **run** | Yes, **run** |
| Reading `~/.ssh`, `~/.gitconfig` | No, **run** | Yes, **run** | Yes, **run** (`~/.gitconfig` did not exist) |
| Reading the working folder | No, **run** (`workdir.access` is `none`, and ateam does not pass `--allow-cwd`) | Yes, **run** | Yes, **run** |
| Writing the working folder | No, **run** | No, **run** | No, **run** |
| Writing elsewhere in the home | No, **run** | No, **run** | No, **run** |
| Reading and running the system | Yes, **run**: `/etc/hosts` is readable, system programs run | Yes, **run** | Yes, **run** |
| Writing `/tmp` | Yes, **run** | No, **run** | A private, empty `/tmp`, **run** |
| Writing `/usr/local` | No, **run** | No, **run** | No, **run** |
| `git status` in the working folder | No, **run** | Yes, **run** | Yes, **run** |
| ateam's own files closed, `.git/config` not writable | Yes, **run** | Yes, **run** | Yes, **run** |

- Under `native` plus `agent/claude` (suite `native-agent`), **run** 2026-12-04:
  - nono, macOS: `~/.claude` not writable (a link in the home there, and the home is not readable), the ateam binary not readable, `.bashrc` and `.profile` not readable, `~/.local/bin` readable, and `claude` not found in `PATH`. nono's denial line names `~/.config/git` and `~/.local/share/claude` (read) and suggests `--read` for both. So `agent/claude` alone is not enough under `sandbox/nono/native`: see [CONFIG.md](CONFIG.md#native-the-closed-starting-point-and-open).
  - fence, macOS: `~/.claude` writable; the ateam binary, `~/.local/bin`, `~/.local/share/claude`, `~/.gitconfig` and the shell startup files readable; `git status` works. `claude --version` starts (third run, 2026-12-04: `2.1.337 (Claude Code)`). It had started in the first run and not in the second, with nothing printed; the reason of that one failure is not known.
  - fence, Linux, in a container without Claude: `~/.claude` could not be created, since the home is not writable and fence binds only what exists.
- The judged suites on macOS, **run** 2026-12-04 at `4dceced`, the same counts under nono and under fence: base 27 of 27, carve 8 of 8, carve-write 3 of 3, outside 34 of 34, multiplexers 6 of 6, closed-home 9 of 9, native 5 of 5, wildcard 8 of 8, guards 5 of 5, and a folder the walk cannot read refuses the launch. `make test-probe` ran too; under `sandbox/nono/open,dev/go` it reports 4 RISK and 1 UNMET, the UNMET being `~/.cache/go-build`, which `dev/go` makes writable and that machine does not have.
- `ateam probe --start-sandbox --profile sandbox/nono/native`: the checks are run by ateam inside the sandbox, and the profile does not make its binary readable. Until 2026-12-07 ateam refused when the launch was planned, exit code 2 (**run**). Since then the probe reads that one file itself, as a launch with outside commands does, and the checks run there: `make test-probe`, 2026-12-07, 0 RISK, 0 UNMET, 216 ok, exit 0 (**run**).
- Linux, nono: needs the home listed entry by entry around every exclude and around nono's state. The list is taken at launch: an entry created later is not readable. No read-only path inside the working folder.
- Linux, fence fork: the project's `.ateam` is sealed (read-only, its open entries writable), so nothing can be planted in it. A protected path that does not exist yet elsewhere in a writable folder can still be created, and is said at every launch. With upstream fence the `.ateam` case is open too.

## What each sandbox opens and closes on its own

What a sandbox does with no rule of ateam's. The built-in profiles `sandbox/BACKEND/native/SYSTEM` hold these lists as filter rules, stamped with the version they were taken from (`backend_defaults`); ateam never sends them to the backend. ateam's backend built from the fork of fence is named `ateam-fence`.

Marks: **cmd** printed by the tool's own commands, no sandbox started; src; **run**.

### nono 0.82.0

Source: `nono profile show default --json` (the groups of the default profile) and `nono profile groups NAME --json` for each, run on macOS on 2026-12-04. `make test-sandbox-nono` prints the same lists at the start of its log: in the owner's run of 2026-12-04 they are the rules of `sandbox/nono/native/darwin` path for path (43 readable, 5 writable, 58 blocked), **run**.

| | macOS | Linux |
|---|---|---|
| Reading by default | Closed, **run** (suite `native`) | Closed, doc |
| Readable | **cmd**. `system_read_macos` (35): `/bin` `/sbin` `/usr/bin` `/usr/sbin` `/usr/libexec` `/usr/local/bin` `/usr/lib` `/usr/local/lib` `/usr/share` `/System/Library` `/Library` `/dev` `/var/db` `/etc` `/private/etc` `/var` `/private/var` `/private` `/tmp` `/System/Volumes` `/System/Cryptexes` `/Applications` `/cores` `/opt` `/run` `/nix` and paths inside these. `user_tools` (5): `~/.local/bin`, `~/.local/share/{applications,man,bash-completion,zsh}`. `homebrew_macos` (3): `/opt/homebrew`, `/usr/local/Cellar`, `/usr/local/opt` | **cmd**, read on macOS, not run on Linux. `system_read_linux_core` (70): the library and program folders (`/bin` `/sbin` `/usr/bin` `/usr/sbin` `/usr/local/bin` `/lib` `/lib64` `/usr/lib` `/usr/lib64` `/usr/local/lib`...), single files of `/etc` (`resolv.conf`, `hosts`, `passwd`, `group`, `ssl`, `ld.so.*`...), `/usr/share`, single devices of `/dev`, `/proc/self` and six files of `/proc`. `user_tools` (5). `homebrew_linux`: `/home/linuxbrew/.linuxbrew` |
| How many at launch | 49 listed; nono keeps those that exist: "+ 38 system/group paths" on the machine of the run, **run**, and 38 of the 49 exist there, **cmd** | ? |
| Writable | **cmd**. `system_write_macos` (6): `/tmp` `/private/tmp` `/var/folders` `/private/var/folders` `/dev` and `$TMPDIR`. Writing `/tmp`: **run** | **cmd**. `system_write_linux` (11): `/tmp`, eight devices of `/dev`, `/proc/self/fd`, `$TMPDIR` |
| Blocked whatever a profile grants (required groups) | **cmd**, 58 paths. `deny_credentials` (20): `~/.ssh` `~/.gnupg` `~/.aws` `~/.azure` `~/.config/gcloud` `~/.kube` `~/.docker` `~/.git-credentials` `~/.netrc` `~/.npmrc`... `deny_keychains_macos` (7): `~/Library/Keychains`, `/Library/Keychains`, the 1Password folders. `deny_browser_data_macos` (9). `deny_macos_private` (5): Messages, Mail, Cookies, Safari's container, MobileSync. `deny_shell_configs` (13): `~/.zshrc` `~/.bashrc` `~/.profile` `~/.env`... `deny_shell_history` (4) | **cmd**, 48 paths: `deny_credentials`, `deny_keychains_linux` (4), `deny_browser_data_linux` (7), `deny_shell_configs`, `deny_shell_history` |
| "N sensitive paths kept blocked inside your grants" in nono's launch line | **run**: not a constant, and not a list of nono's own. The launches of one run print 125, 124 and 123 depending on the profile, and the `many` suite prints 173, 223, 323, 423, 623, 1,123 and 5,123 for 50 to 5,000 more excluded paths. So the number is nono's blocks plus the excludes of that launch; the 138 seen earlier was one such launch | ? |
| The working folder | `workdir.access` is `none` in the default profile, **cmd**; not readable, **run** | ? |

- The full lists are the rules of `sandbox/nono/native/darwin` and `sandbox/nono/native/linux` in `defaults/ateam.hcl`: `ateam profile show sandbox/nono/native` prints those of this system.
- A path nono sets per launch (`$TMPDIR`) is not a rule there.
- ateam lifts a block for a path its own rules make readable (`bypass_protection`): under `sandbox/nono/open` the shell startup files are readable.

### fence (the fork ateam builds with, `v0.0.0-20261222132517-c162059933e3`)

Source: the code of the fork in the module cache, `internal/sandbox/dangerous.go`, `macos.go`, `linux.go`.

| | macOS | Linux |
|---|---|---|
| Reading by default | Open: `(allow file-read*)`, src; **run** | Open: the whole filesystem mounted read-only (`--ro-bind / /`), src; **run** |
| Readable once reading is denied by default (`GetDefaultReadablePaths`, one list for both systems) | src: `/bin` `/sbin` `/usr` `/lib` `/lib64` `/etc` `/proc` `/sys` `/dev` `/System` `/Library` `/Applications` `/private/etc` `/private/var/db` `/private/var/run` `/opt` `/run` `/tmp` `/private/tmp` `/usr/local` `/opt/homebrew` `/nix` `/snap`; in the home `.nvm` `.fnm` `.volta` `.n` `.pyenv` `.local/pipx` `.rbenv` `.rvm` `.cargo/bin` `.rustup` `go/bin` `.go` `.local/bin` `bin` `.bun/bin` `.deno/bin`. The fork adds the per-user folder `/var/folders/XX/YYY` (both spellings), src; unit tests of the fork, not yet seen in a run of ateam's. File names and sizes stay visible everywhere (`file-read-metadata`), src. A readable path gives its extended attributes too (`file-read-xattr`): the fork adds it, and without it restic reports every file as unreadable, **run** 2026-12-16 (probe suite `project`). A system program runs and `/etc/hosts` is readable, the working folder and the home are not: suite `closed`, **run** on macOS 2026-12-04, 11 of 11 (under nono too) | The same list, each path mounted read-only when it exists, src. Suite `closed`: **run** in a container, 2026-12-04 |
| Writable (`GetDefaultWritePaths`) | src: `/dev/{stdout,stderr,null,tty,dtracehelper,autofs_nowait}`, `/tmp/fence`, `/private/tmp/fence`, `~/.npm/_logs`, `~/.fence/debug`, and the per-user folder `/var/folders/XX/YYY` in both spellings, found with `getconf DARWIN_USER_TEMP_DIR` whatever `TMPDIR` says (upstream: the folder above `TMPDIR`, only when it is `/var/folders/XX/YYY/T`); writes to its `T/fence-profiles` are denied. Writing `/tmp`: no, **run** | src: a `/tmp` and a `/dev` of the sandbox's own (empty at start), `~/.npm/_logs`, `~/.fence/debug`. A private `/tmp`: **run** |
| Writes refused whatever a profile grants | src (`GetMandatoryDenyPatterns`): in the home and at any depth of the working folder `.gitconfig` `.gitmodules` `.bashrc` `.bash_profile` `.zshrc` `.zprofile` `.profile` `.ripgreprc` `.mcp.json`; at any depth of the working folder `.vscode`, `.idea`, `.git/hooks` | src: the same names, in the working folder down to three levels (`FindDangerousFiles`) and in the home |
| System values a command may read (`sysctl`) | src (`GenerateSandboxProfile`): a fixed list of names, about that of Apple's profile for sandboxed apps (`container.sb`); `macos.sysctl.read` adds names (ateam: `mac_sysctls`). It holds `security.mac.sandbox.sentinel`, which a write to a keychain reads: without it `security add-generic-password` fails with "Operation not permitted" while reading works, **run** 2026-12-14 (probe suite `keychain`) | No such list: these values are files under `/proc/sys`, which is readable |

- Upstream fence v0.1.67 (downloaded with `go mod download github.com/fencesandbox/fence@v0.1.67`): `dangerous.go`, which holds all these lists, is the same file as in the fork, and `macos.go` opens reading with the same lines. The defaults are the same but for the per-user folder (see the table); the fork differs in what reopens a deny (see "The two fences").
- fence cannot print these lists without its source: the drift warning for ateam-fence compares versions only. The version is the module ateam is built with, so it changes with `make update-fence`, and a test (`TestNativeStamps`) fails until the `native` profiles are stamped again, which is the moment to read the lists again.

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
| `*` (inside one name) and `**` (any depth) | macOS: yes. Linux: reads only, and not with a wildcard in the first part of the path (`/**/*.pem` is skipped); in `allowWrite` and `denyWrite` a trailing `/**` is dropped and any other glob is skipped | In `deny` entries (`**/*.env`). Advised against for `read` and `write` | **No, run**: the entry is taken as one path, which does not exist, and is ignored with a warning | Yes, every list | same | Yes. ateam expands the rule itself, once at launch, with the matcher of the filter library; the backend gets the literal paths matched. `**` directly under `~` or `/` is refused |
| `?` | macOS: yes | ? | No | Yes | same | No |
| A set, `[abc]` | macOS: yes | ? | No | Linux only. On macOS the brackets are matched as written, so the entry matches nothing useful | same | No |
| Alternatives, `{a,b}` | Not documented | ? | No | Linux only, and only in an entry that also has `*`, `?` or `[` | same | Yes, between literal names: ateam expands them before the backend |
| gitignore syntax (a bare name at any depth, `!` to negate) | Not in the sandbox lists. The `Read()` and `Edit()` permission rules use it and feed the sandbox; `!` is not documented | Not found | No | No. `**/name` does the "any depth" part; no negation | same | No bare name: a rule starts with `./`, `~/` or `/`; `./**/NAME` is the "any depth" form. `!` names an exception inside a folder (`exclude ./dist/!keep`). `f:` and `d:` choose files or folders on a wildcard rule |
| When a glob is resolved on macOS | When a file is accessed (a Seatbelt regex) | Not documented | not applicable | When a file is accessed (a Seatbelt regex): a file created later is covered | same | At launch, by ateam: a file created later is not covered |
| When a glob is resolved on Linux | At launch | At launch, to a depth of `glob_scan_max_depth`: a file created later is not denied | not applicable | At launch, against the files that exist: a file created later is not covered. `dir/**` is the folder itself and has no such limit | same | At launch, by ateam: the same |
| A glob with no folder in front (`**/*.pem`) | Linux: skipped | Under `:workspace_roots` | not applicable | macOS: any place. Linux: the working folder only | same | Refused: `./**/*.pem` is under the folder granted to the launch; `~/**/x` and `/**/x` are refused, a literal folder comes first |
| A path that does not exist yet | Linux: no effect, except an entry marked `literal` in a deny | ? | Ignored with a warning, **run** | macOS: yes. Linux: a mount needs the path | same; a missing carve-out in an existing denied folder refuses the start (read) or warns (write) | See "A protected path that does not exist yet" above |
| An allow inside a deny | Reads: the narrower path wins. Writes: the deny wins | The more specific entry wins; at the same path `deny`, then `write`, then `read` | A grant plus `bypass_protection` on the same path | No: the deny wins | A literal path only. A glob in an allow list never reopens | Yes, by a longer path: the closest rule decides and ateam writes what the backend needs. On exactly the same path it is an error, or an `override` line |
| A glob deny reopened | ? | ? | not applicable | No | By a literal allow that the glob matches. A glob that does not match it still applies under it | By a literal include on the path, in the same filter or in the other one: a rule written for a path wins over what a wildcard matched. Decided by ateam before the backend |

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

- The filters of a profile (`read_filter`, `write_filter`) take wildcard rules (2026-12-04), and the backends still get literal paths only: ateam expands each wildcard at launch, on every backend, with the matcher of the filter library. So one profile means the same thing under both backends, and nono, which has no pattern for a deny by name, needs none. The promise: a literal path always holds, also for a path created later; a wildcard covers what exists at launch. A `.env` in a repository cloned during the session is not covered.
- The walk starts at the literal folder in front of the first wildcard, does not follow links, and enters an excluded folder only where an include can match below it. Limits per launch: a warning above 100 paths and 10,000 entries visited, an error above 500 and 100,000 (`wildcard_max_paths`, `wildcard_max_entries` in a profile).
- Between two rules of a profile's filters the filter library decides before any backend: the closest rule wins, an include and an exclude on one path are an error, and an `override` line replaces the opposite rule on its path.
- An exclude of a `write_filter` inside a writable folder is a write deny that leaves reading open: `denyWrite` under fence, a raw Seatbelt rule under nono. A write include inside such a path works under the fence fork (the deeper path wins, checked by fence at launch) and is refused by ateam under nono (not checked).
- A backend's own globs are not used: fence on macOS could match a pattern at each access (a file created later would then be covered), but a set and alternatives do not work there, Linux expands at launch anyway, and nono has no pattern for a deny. A possible opt-in later.
- Measured for the expansion (the suites `wildcard` and `many` of the probes, 2026-12-04):
  - fence, macOS, **run**: a file matched at launch is unreadable, the file beside it readable, one created during the session readable. Renaming the folder above a matched file is refused: no folder needs pinning.
  - fence, Linux, **run**: the same for the three reads. Renaming the folder above a matched file is allowed and the file stays unreadable (the mount follows the file): no folder needs pinning there either.
  - fence, macOS, since the fork `e6e71df` (2026-12-07): the profile is a file (`sandbox-exec -f`), so the two measurements below of a ceiling near 400 paths no longer hold, and ateam no longer computes a size or refuses for it. A unit test wraps a command with 3,000 denied paths in a command line under 8 KB. No launch with that many paths was run since: whether Seatbelt has a limit of its own is not known. The time of the per-rule checks is unchanged.
  - fence, macOS, how many paths: 500 matched paths failed, **run**, with `fork/exec /bin/sh: argument list too long`. The fork passes the whole Seatbelt profile as one argument (`sandbox-exec -p PROFILE`, src: `WrapCommandMacOS`), inside the command line ateam gives to `/bin/sh -c`, and the system accepts 1,048,576 bytes for arguments and environment (`kern.argmax`). The fork also writes the first 100 characters of the command into every rule (`with message "CMD64_..."`, src: `GenerateSandboxProfile`), so the profile grows with the command too. Computed from the rendered command line, for the probe's paths (65 characters, under the home): 2,070 to 2,370 bytes per matched path with a command of 100 characters or more (1,134,350 bytes at 500 paths), 1,170 with a command of a few characters; twice that under `/tmp` or `/var`, which are written in two spellings. The ceiling is so about 370 to 430 paths for the probe, about 750 at best. ateam now renders the command line when the launch is planned and refuses above the limit less 64 KB, with the number of paths; `fence-exec` checks again on the real command line. The default error limit of 500 paths is above what fence takes on macOS. For the ceiling to go, the fork has to write the profile to a file and start `sandbox-exec -f FILE` (and could keep the command out of each rule).
  - fence, macOS, where the time goes (planning only, `--dry-run`): 100 paths 1.2 s, 300 paths 8 s, 500 paths 13 to 19 s. The walk is 11 ms and building the policy 0.2 s. The rest is the check ateam asks of fence for every rule (`CheckReadPath`, `CheckWritePath`): fence reads every rule again at each call, so the time grows with the square of the number of paths. The 28 s of the run with 500 paths are that check, the probe making its 500 files, and the exec that failed.
  - fence, Linux, **run**, in steps: 50, 100, 200, 300 and 500 matched paths start (9 s at 500 for the launch and its checks, in a container). 1,000 do not (30 s), nor 5,000 (11 minutes in the same check): fence refuses, "Linux bootstrap plan is 733240 bytes; maximum is 122880" at 5,000, about 800 paths at most.
  - nono, macOS, **run** 2026-12-04, how many paths: 50, 100, 200, 300, 500 and 1,000 matched paths start (0 to 3 s each). 5,000 fail after 37 to 55 s: `sandbox initialization failed: data object length 95042 exceeds maximum (65535)`. What counts toward that length is not known (nono's source was not read), so ateam refuses nothing there: it warns above 1,000 with these two numbers.
  - fence, macOS, **run** 2026-12-04, in steps: 50, 100, 200 and 300 start (1 to 6 s). 500 is refused by ateam when the launch is planned (about 1,376,449 bytes against 1,048,576), in under a second: the size is computed before the questions to fence (12 s in the first run, when it came after them).
  - nono, macOS, the rename, **run** 2026-12-04, twice. First run: a file matched at launch is unreadable, but `mv wild/sub wild/sub2` was allowed and `wild/sub2/secret.env` was then readable. nono closes a path by its name; the same held for a literal exclude inside a writable folder (it reaches nono as the same deny) and for ateam's own files under the project's `.ateam`. Since then ateam pins, with the raw Seatbelt rule it already used above a read-only path, every folder above an excluded path inside a writable folder, each folder once. Second run, with the pins: every rename is refused, under nono and under fence: the folder above a literal exclude, the one two levels above it, the project's `.ateam`, the folder above a wildcard match, the one two levels above it.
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
| One port of the host's localhost | `localhost:5432` | Yes, doc (`open_port`) | Yes, doc | Yes, **run** (ateam's fork, `allowLocalOutboundPorts`): the listed port answers, another does not. Upstream: all or nothing | Yes, **run** (`allowLocalOutboundPorts`): the listed port answers, another does not |
| The sandbox talks to what it starts, over localhost | a test that opens its own server | Only by opening all of localhost | ? | Only by opening all of localhost | Yes, **run**: a localhost of its own | No: all or nothing, doc | No, doc: the sandbox's localhost is not the host's |
| A port the sandbox listens on, reached from the host | a dev server on `:3000` | Yes, doc: with all of localhost | Yes, doc | Yes, **run** (ateam's fork, `allowLocalBindingPorts`): that port alone | Yes, **run** (a bridge per port, `listen`) | Yes, doc (`allowLocalBinding`) | Not documented |
| The same, reached from other machines | `0.0.0.0:3000` | ateam refuses it | ? | No, src: only localhost can be bound | Yes, src (not run) | ? | ? |
| Unix socket by path | `/var/run/docker.sock` | Yes, **run** (`filesystem.unix_socket`): the named socket answers, another is refused | Yes, doc (`af_unix_mediation`) | Yes, **run** (`allowUnixSockets`); refused without it | **No rule, run**: any socket whose file is visible can be connected to. ateam hides the control sockets (`sandbox/secrets`) | Yes, doc (`allowUnixSockets`) | No, doc: all or none |
| Network rules hold when a private network cannot be created | Docker without `NET_ADMIN`, CI | not applicable | ? | not applicable | No, doc: fence continues with the proxy variables only. ateam makes fence's own probe first and refuses, **run** | not applicable | ? |

Notes:

- **TLS trust on macOS differs between the backends** (**run**, 2026-11-25). Under fence, Apple's `curl` (`/usr/bin/curl`) verified `https://example.com` against the file `/etc/ssl/cert.pem` only and failed with "unable to get local issuer certificate". Under nono, and outside a sandbox, the same command passed. The host had renewed its certificate the day before (issuer "Cloudflare TLS Issuing ECC CA 3", SSL Corporation), and the file of that macOS version holds no 2022 SSL.com root. So outside the file, trust comes from the system's trust service, which fence does not let a command reach and nono does. That last step is an inference: which service is refused was not looked at. Tools that carry their own CA bundle are not affected. The probe's host checks use `curl -k` since then, so they test reachability only; an unjudged line reports whether the certificate verifies. To investigate: which service fence refuses, and whether Go programs, which verify through the system framework on macOS, are affected.

- ateam writes: hosts, denied hosts (fence), `localhost` and `localhost:PORT` (the profile lists `domains` and `deny_domains`, see CONFIG.md). On macOS nono also opens all of localhost whenever there is at least one host; ateam-fence does not (since 2026-12-16). Without any rule the network is closed, localhost included.
- "All of localhost" exists on macOS only, in every tool. "One port" exists on both systems in nono, and in ateam's fork of fence.
- Claude sandbox: listing `localhost` in `allowedDomains` only affects connections that go through the proxy; `localhost` is in `NO_PROXY`, so a plain `curl localhost` is a direct connection and is not covered by it.
- nono's method and path rules and its key injection are not used by ateam yet (phase 3).

## System services (macOS)

A Mach lookup: a program reaches a system service by its name. Checked 2026-12-07.

| | nono 0.82.0 | fence (both) | An ateam profile |
|---|---|---|---|
| Default | Every service, src (`(allow mach-lookup)` in the binary's profile text), less five keychain services | A fixed list of 20, src (`GenerateSandboxProfile`): logging, fonts, name lookups, configd, the security server | The backend's default, less the groups below |
| The clipboard (`com.apple.pasteboard.1`) | Open, src. With ateam's deny appended: refused, **run**; without it (`mac_services` lists `clipboard`): `pbpaste` works, **run** | Refused, **run** (`pbpaste`, in the system log) | Closed unless `mac_services` lists `clipboard`; `ateam chat` lists it |
| Disks (`diskarbitrationd`, `storagekitd`, `storagekitd.dm`), authorization (`authd`) | Open, src | Refused, **run** (`diskutil list`, `system_profiler`, `networksetup`) | Closed unless listed |
| Offering a service (`mach-register`): Chrome's `MachPortRendezvousServer` | Refused: no such rule in the binary, src | Refused, **run** (`bootstrap_check_in`, "Permission denied (1100)"); `macos.mach.register` opens it, **run** 2026-12-16 (probe suite `chrome`) | Closed unless `mac_services` lists `chrome`. Under nono Chrome still stops: its lock socket is refused, **run** |
| A setting to change it | Raw Seatbelt rules, appended after nono's own: a later deny wins, **run** | `macos.mach.lookup`: names, a prefix, or `*` | `mac_services`, by group |

- ateam under nono: one `(deny mach-lookup (global-name NAME))` per service of a group not listed. Under fence: the names of the groups listed, in `macos.mach.lookup`.
- A service outside ateam's groups: open under nono, refused under fence.
- `diskutil list` with the `disks` and `authorization` groups open, **run** 2026-12-07: lists the disks under nono (nono's footer names a refused `iokit-open-user-client (CoreStorageUserClient)`, which did not stop it), printed nothing under fence until `com.apple.storagekitd` joined the `disks` group, and lists them since, **run**. Still refused there without stopping it: `iokit-open-user-client CoreStorageUserClient`, `sysctl-read kern.iossupportversion`.
- A deny appended to nono's profile holds for a service, **run**: nono's footer names `mach-lookup (com.apple.pasteboard.1)` as blocked.
- nono's source gives no reason for the open default beyond "allow service resolution"; the keychain denies were added because the open lookup went around the file rules. The clipboard is the same kind of way around.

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

- `localhost` (all ports) and `localhost:PORT` (a server on the host) are separate forms. Each backend maps the forms it has and refuses the others by name: `localhost` under fence on Linux.
- nono: localhost without any host, and a denied host, are refused: what nono does with them was not checked.
- `listen` (2026-11-24): a port the command serves on. Linux under fence bridges it; fence on macOS opens that port alone; nono needs all of localhost open and refuses it otherwise.
- Unix sockets (2026-11-30): ateam writes one socket rule, for the command broker of a launch with `outside_commands` ([OUTSIDE_COMMANDS.md](OUTSIDE_COMMANDS.md)). A profile has no attribute for sockets.
- Terminal multiplexers (2026-11-29): their places are excluded and their variables removed, both backends, both systems ([ISOLATION.md](ISOLATION.md#terminal-multiplexers)). A multiplexer the profile reopens gets a socket rule for the socket its variable names: needed on macOS, where no socket connects without one; on Linux fence has no socket rule and the visible file is enough.
- Not built: a port on a host; method and path rules; an open network with denies.
- fence on Linux without a private network is refused, not accepted.
