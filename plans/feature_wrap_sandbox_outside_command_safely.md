# A command that sandboxes itself, as an outside command, safely

Status: design, 2026-12-21 (pattern C added the same day). Nothing is built, and no project file is changed. What the owner has to choose is in "To decide".

Before this: `OUTSIDE_COMMANDS.md` (the user doc, "What this opens"), `plans/feature_command_broker.md` (the broker), `plans/features_outside_command_sandbox_config.md` (places: `@ PROFILE`).

## Problem

- A command that sandboxes itself (`nono run ... -- TESTS`) cannot run in an ateam session: a sandbox does not start inside another one (Seatbelt does not nest).
- Today the only way is an outside command with no sandbox: `"make test-sandbox @ unsandboxed"`.
- The session can edit the Makefile and drop the wrapper. Its next request then runs its own code with the owner's access. The list guards against accidents, not against a session that tries (`OUTSIDE_COMMANDS.md`, "What this opens").

## Idea

- The command keeps its own sandbox by default: in a plain terminal it wraps itself as today.
- It drops that sandbox only when ateam's broker runs it in a sandbox of its own (`@ PROFILE`).
- The entry is `"make test-sandbox @ PROFILE"`, never `@ unsandboxed`.

What holds the guarantee is the place: a profile the owner wrote, which the session cannot change. The check in the command only decides whether the command runs. If the check is wrong, or removed by the session, the command still runs in the place, or does not run at all. It never runs with less than the place.

## Scope

| Kind | Examples | This scheme |
|---|---|---|
| The sandbox is a safety net for the tests | targy `make test-sandbox`, dotf `make test-sandbox` | Applies |
| The sandbox is the thing under test | ateam `make test-sandbox`, `test-probe`, `test-sandbox-live`, `test-vm` | Does not apply: dropping the wrapper is not testing it. An inner ateam would run in place and measure the place. These stay `@ unsandboxed`, or move to a VM (see "When the sandbox is the thing under test") |
| Starts a VM, or needs a value known only when it runs | dotf `make test-remote` (a Lima VM, its ssh port read from a file) | Not covered: a place cannot start the VM, and its profile cannot name a port chosen at run time |

## What exists

### targy and dotf

- `make test-sandbox` builds what it needs, then wraps the test step: `nono run -s --profile tests/sandbox/X-test.json --workdir "$(CURDIR)" --allow-cwd --block-net -- TESTS`.
- The nono profile grants the project read-only (`"workdir": {"access": "read"}`) and `$TMPDIR/X-tests` read-write, and not the real home. It sets `HOME`, `TMPDIR` and `X_TEST_SANDBOX=1` (dotf also the `XDG_*` folders, `DOTF_TEST_ROOT`, `DOTF_FENCE`).
- The tests refuse to run without it:
  - dotf: `TestMain` checks `DOTF_TEST_SANDBOX=1` and exits 2 ("run `make test-sandbox`"). `plans/design_test_env.md` in dotf, "Layer 3".
  - targy: `tests/conftest.py` skips the `files` tests, or fails with `TARGY_TEST_REQUIRE_SANDBOX=1`, unless `TARGY_TEST_SANDBOX=1` **and** `real_home_is_hidden()`. The second check looks at the confinement itself, not at a name.
- dotf builds its test binaries outside nono: the Go caches are not granted inside.

### ateam

- ateam sets `ATEAM_IN_SANDBOX=1` for every command it runs under a sandbox backend (`internal/sandboxpolicy/nono.go:257`, `fence.go:289`).
- An ateam started where it is set does not start a second sandbox: `ateam: already inside a sandbox (...): container ... is not started again, the outer rules apply` (`cmd/sandbox_launch.go:576`). ateam already applies this scheme to itself.
- Run 2026-12-21: `ATEAM_IN_SANDBOX=1 ateam run --profile sandbox/nono -- /bin/echo hi` prints that line (`env:ATEAM_IN_SANDBOX`), then `hi`, exit 0. The variable alone decides: nothing checks that a sandbox is there.
- Run the same day: `ATEAM_IN_SANDBOX=1 ateam run --profile does/not/exist -- ...` is an error, exit 1. ateam loads its configuration before it decides to run in place.
- The broker gives its commands ateam's environment without `ATEAM_IN_SANDBOX` and adds `ATEAM_OUTSIDE_COMMAND=1` (`broker.OutsideEnviron`). A place is started through the backend's prefix, which adds `ATEAM_IN_SANDBOX=1` again (`cmd/outside_launch.go`, `preparePlaces` and `command`).

| Where a command runs | `ATEAM_IN_SANDBOX` | `ATEAM_OUTSIDE_COMMAND` |
|---|---|---|
| A plain terminal | unset | unset |
| The session of an ateam launch | `1` | unset |
| An outside command `@ PROFILE` (a place) | `1` | `1` |
| An outside command `@ unsandboxed` | removed | `1` |

The session row is seen in `ateam run --dry-run`. The two outside rows are from reading the code, not from a run.

## The switch: both variables

The command drops its wrapper only when both variables are `1`: run by the broker, in a sandbox of its own.

`ATEAM_IN_SANDBOX` alone is also set in the session. `make test-sandbox V=1` typed there is not an entry: the shim runs the real make in the session, which would skip nono and run the tests under the session's rules, wider than the test profile's. With both variables, nono is tried there and cannot start.

| Case | The switch | Result |
|---|---|---|
| A plain terminal | wraps | nono's test sandbox |
| The broker, `@ tests/targy` | skips the wrapper | the place's sandbox |
| The broker, the session removed the switch or the wrapper | anything | the place's sandbox |
| The broker, the check broken (it does not skip) | wraps | macOS: nono cannot start, nothing runs. Linux: probably runs under both (Landlock stacks; not checked) |
| The session, typed with other arguments (not an entry) | wraps | macOS: nono cannot start, nothing runs |
| The session sets both variables itself | skips the wrapper | the session's own sandbox: nothing it did not have already. The test guards below still apply |
| A plain terminal, both variables set by hand (or exported by an edited Makefile) | skips the wrapper | no sandbox with A and B: only the test guards remain. Pattern C checks the process and refuses |
| The broker, an entry written `@ unsandboxed` | wraps | nono's sandbox until the session edits the Makefile: no guarantee |

The last row is why the entry must name a place. The scheme protects nothing with `@ unsandboxed`.

## Pattern A: a condition in the Makefile

```make
# Run by ateam's broker (make test-sandbox @ tests/targy), ateam's sandbox
# takes the place of this one: nono cannot start inside it. Everywhere
# else, the agent's own session included, nono wraps the tests.
ifeq ($(ATEAM_IN_SANDBOX)$(ATEAM_OUTSIDE_COMMAND),11)
TEST_SANDBOX :=
else
TEST_SANDBOX := nono run -s --profile tests/sandbox/targy-test.json --workdir "$(CURDIR)" --allow-cwd --block-net --
endif

test-sandbox:
	mkdir -p ...
	$(TEST_SANDBOX) "$(CURDIR)/.venv/bin/python" -m pytest -q -p no:cacheprovider -m files tests
```

- Six lines per Makefile, and the wrapper moves away from the line it wraps.
- A second wrapped target with other nono flags needs a second variable.

## Pattern B: a wrapper script

One word in front of the existing line, no condition in the Makefile:

```make
test-sandbox:
	mkdir -p ...
	tests/sandbox/sandbox-run nono run -s --profile tests/sandbox/targy-test.json --workdir "$(CURDIR)" --allow-cwd --block-net \
	  -- "$(CURDIR)/.venv/bin/python" -m pytest -q -p no:cacheprovider -m files tests
```

```sh
#!/bin/sh
# sandbox-run WRAPPER... -- COMMAND [ARG]...
#
# Runs the line as it is: WRAPPER (nono run ..., fence ...) sandboxes
# COMMAND. Run by ateam's broker in a sandbox of its own (an outside
# command @ PROFILE), runs COMMAND alone: that sandbox takes the wrapper's
# place, and the wrapper could not start inside it. The first -- of the
# line ends the wrapper's arguments.
set -eu
if [ "${ATEAM_IN_SANDBOX:-}${ATEAM_OUTSIDE_COMMAND:-}" = 11 ]; then
    while [ $# -gt 0 ] && [ "$1" != "--" ]; do shift; done
    if [ $# -lt 2 ]; then
        echo "sandbox-run: no command after --" >&2
        exit 2
    fi
    shift
    echo "sandbox-run: in a sandbox of its own from ateam, $1 runs without its wrapper" >&2
fi
exec "$@"
```

- It works for any wrapper whose command follows `--`: `nono run`, `fence`, `ateam run`.
- A line without `--` run by the broker is an error, not a run without the wrapper.
- A shell script, not an ateam subcommand: `/bin/sh` is readable in every place, and the ateam binary may not be (a place gets no shims, and a closed profile does not read ateam's install folder).
- Where it lives does not change the guarantee: the place holds it either way.
  - In the project (`tests/sandbox/sandbox-run`): the project stays self-contained. About 15 lines per copy.
  - Shared (`~/dotfiles/bin/sandbox-run`, as targy already uses `~/dotfiles/bin/make-fda-app.sh`): one copy. A copy the session cannot write protects only the owner's own terminal runs from an edited script, and the session can still edit the Makefile line around it.

Worth it? Yes once two targets or two projects use it, which targy and dotf already do: the rule is written and checked once, and each Makefile line still reads as the nono line it was. For a single target, pattern A is enough.

## Pattern C: `ateam run` as the wrapper, with a flag

The Makefile sandboxes the tests with ateam instead of nono, and asks it to step aside only in a place:

```make
test-sandbox:
	mkdir -p ...
	ateam run --profile tests/targy --nested place -- "$(CURDIR)/.venv/bin/python" -m pytest -q -p no:cacheprovider -m files tests
```

The entry is `"make test-sandbox @ tests/targy"`: one profile, used by the terminal and by the broker. No nono JSON, no drift between two definitions.

### Today, without a flag

`ateam run` already runs in place when it is inside a sandbox (see "What exists"). Three problems for this use:

1. **The variable alone decides.** In a plain terminal where `ATEAM_IN_SANDBOX=1` is set, the command runs with no sandbox, with one line on stderr. The variable can come from a shell set up by hand, a parent process, or a Makefile the session edited (`export ATEAM_IN_SANDBOX=1`). An edited Makefile can do worse anyway, but this edit is one line that looks harmless, and nothing fails.
2. **Any outer isolation counts**: the session's own sandbox (`make test-sandbox V=1` typed there), a Docker container. The command then runs under rules that are neither the profile's nor the place's.
3. **ateam reads its configuration before it decides.** A closed place cannot read the user's ateam directory: ateam closes it in every launch. Expected to fail there; not run in a place. Opening it with `ateam_files = "open"` gives the place ateam's files to read **and write**: the profiles and the configuration of every later launch. **That would be the large hole**, and it is the one thing pattern C must not need. A read include of the one profile file is smaller, and still makes the place depend on ateam's configuration.

### The flag

`--nested MODE` (the name is open): what `ateam run` does when it is already inside an isolation.

| Mode | Runs the command in place when | Already isolated, but not that way |
|---|---|---|
| `outer` (default, today's behavior) | ateam detects any outer isolation | (none) |
| `place` | ateam's broker runs it in a place, and a check of the process confirms a sandbox | Refused, with the reason |

With `place`:

- **ateam decides before loading its configuration**, then replaces itself with the command (`exec`). The place needs no ateam file, only the ateam binary readable (here `~/dotfiles/bin/ateam`, a link to `~/projects/ateam/ateam`: a literal include follows the link).
- **The checks**, all of them:
  - `ATEAM_IN_SANDBOX=1` and `ATEAM_OUTSIDE_COMMAND=1`.
  - The process is confined, whatever `sandbox_detection` says: the probe of ateam's sandbox detection (macOS: the Seatbelt probe; Linux: user namespace, seccomp, no-new-privs), and a canary, the user's ateam directory not readable. Every sandboxed launch closes that directory. The directory is found from the user database, not from `ATEAM_HOME` or `HOME`, which the caller sets.
  - Optional, with `ATEAM_PLACE` (see "Possible changes"): the place is the profile `--profile` names. Catches an entry that names another place by mistake (`@ current`).
- The variables then only narrow what happens. Set by hand in a plain terminal, they get the command refused, not run unsandboxed.
- **Already isolated but not in a place** (the session, a container): refused, with a line saying to ask for the entry (`ateam outside-command -- make test-sandbox`).
- **Not isolated** (a plain terminal): the sandbox starts as usual, from the profile.

### Holes, reviewed

| Risk | Today's `ateam run` | `--nested place` |
|---|---|---|
| The variables set in a plain terminal | Runs with no sandbox (run 2026-12-21) | Refused: the check of the process fails |
| Typed in the session, not an entry | Runs under the session's rules | Refused |
| A closed place | Expected to fail: ateam's configuration is not readable there | Runs: only the binary is read |
| ateam's files opened to the place to make it work | Needed: the place could change the profiles and the configuration | Not needed |
| An entry written `@ unsandboxed` | The broker removes `ATEAM_IN_SANDBOX`, so ateam starts the sandbox. The session can still edit the Makefile | Same |
| The session replaces the ateam binary | Every launch trusts it already | Same, not new here. `~/projects/ateam/ateam` is rebuilt by `make build` in that checkout: a session working there can replace it |
| The Linux probe's false positives (systemd-hardened services) | Not used | The variables and the canary must also be wrong |

No large hole with the flag, the decision made before loading the configuration, and the check of the process. Without them, the large hole is opening ateam's files to the place.

### Compared with pattern B

- C: one definition of the test sandbox. The checks live in ateam, tested once, and include a check of the process, which a 15-line shell script does not do. Needs the ateam change, and ateam installed wherever `make test-sandbox` runs.
- B: works with today's ateam. Two definitions, and a check by variables only.
- Unchanged by the choice: the place profile's open points (the scratch folder, no `{{TMPDIR}}`), the dotf build, the guards in the tests.
- The check of the process could also guard today's default `outer`, which trusts the variable alone for `agent/ateam` too (`ateam exec` inside `ateam shell`). A separate change.

## The place profile

One per project (`tests/targy`, `tests/dotf`), in `~/.ateam/profiles/` or the project's `.ateam/profiles/`: both closed to the session. In words, as no syntax is settled here:

- Uses `sandbox/nono` or `sandbox/ateam-fence`, the closed starting point.
- Reads the project, and what the tests run: the venv's Python and where uv installed it, `dvgo` for targy. What nono's `default` profile grants on its own was not compared with `sandbox/nono`.
- Writes the tests' scratch folder.
- No network host.
- `env` sets what the nono profile sets: `HOME`, `TMPDIR`, `X_TEST_SANDBOX=1`, and for dotf the `XDG_*` folders, `DOTF_TEST_ROOT`, `DOTF_FENCE`.

Found while checking (`ateam run --dry-run`, 2026-12-21):

- A place on `sandbox/nono` or `sandbox/ateam-fence` prints `writes nothing` and `network closed`. One on `sandbox/ateam-fence/project` prints `writes .`. So in a closed place the project is read-only, as the nono profiles want.
- `OUTSIDE_COMMANDS.md` says of a place: "Its working folder is the launch's, writable, as for any launch". The doc or the summary is out of date. To settle with a real run.
- An `ateam run` launch on `sandbox/nono` or `sandbox/ateam-fence` prints `write nothing` and `read nothing more` for its folder. A profile that reads `.` and writes only the scratch folder gives what nono's `workdir.access: read` gives (pattern C).

Open:

- No `{{TMPDIR}}` among the template variables of a profile. The scratch folder is `$(TMPDIR)/X-tests` in the Makefiles. Either a fixed folder in both (`~/.cache/X-tests`), or a new variable.

## Build steps run in the place too

- Through the broker, the whole target runs in the place: `mkdir`, `cp dvgo`, and for dotf `go build` and `go test -c`.
- dotf builds outside nono because the Go caches are not granted inside. Two ways:
  - Split: `test-sandbox-build`, run by the agent in its own session (which has `dev/go`), and the entry `"make test-sandbox-run @ tests/dotf"`. `make test-sandbox` runs both in a plain terminal.
  - Or the place gets the Go caches (`dev/go`): one entry, a place wider than the tests need.
- targy's steps (`mkdir`, `cp`) need only the scratch folder writable and `dvgo` readable.

## The guards in the tests stay

- They check the test profile's own variable, not ateam's. A wrong switch alone does not make the tests run unconfined: the variable and the guard would both have to be wrong.
- targy checks the confinement itself (`real_home_is_hidden()`). dotf checks only `DOTF_TEST_SANDBOX=1`: give its `TestMain` the same check.
- The place must set that variable and hide the real home, or targy's tests are skipped. A place made too wide is then caught by the tests.

## Two definitions of one sandbox

The nono JSON for a plain terminal, the ateam profile for the broker. They can drift.

1. Keep both. Two small files. A difference shows as tests that behave differently in a terminal and through the broker.
2. The ateam profile only: pattern C. Without its flag, ateam runs in place under the session's rules when typed there, and needs its configuration readable in the place ("Pattern C", "Today, without a flag").
3. Generate the JSON with `ateam profile export tests/X --backend nono` at make time. It writes absolute paths and the paths a wildcard matched at that moment: not a file to commit.

## What this does not cover

- The owner's own runs: the session can edit the Makefile so that a later `make test-sandbox` in a plain terminal runs with no sandbox. That is the general case of running code an agent edited, unchanged here. The test guards limit it as far as the session leaves them alone.
- The output still comes back to the session, as for every outside command.
- An entry written `@ unsandboxed` is still possible.

## Possible changes in ateam (none made)

1. A section "A command that sandboxes itself" in `OUTSIDE_COMMANDS.md`: the two variables, `@ PROFILE`, the chosen pattern. The two variables become a stable contract; today they are internal.
2. Settle the working folder of a place: the doc sentence or the `--dry-run` summary.
3. For pattern C: `ateam run --nested place`, decided before the configuration is loaded, with the check of the process ("Pattern C", "The flag").
4. Optional: the place's profiles in a variable (`ATEAM_PLACE=tests/targy`), so a switch or `--nested place` can ask for its own place.
5. Optional: the check of the process for today's default too (`--nested outer`), which trusts `ATEAM_IN_SANDBOX` alone.
6. Optional: a setting that refuses `@ unsandboxed` entries for a project, so that the safe form is the only one.
7. Optional: `{{TMPDIR}}`, or another way to name the scratch folder in a profile.

## When the sandbox is the thing under test

For ateam's own sandbox targets, from the same discussion, kept here for reference. None is decided.

- **Protect the harness**: the entry makes `Makefile` and `test/sandbox/` read-only for the session, as `.git/hooks` is, and compares them after the command. `make` reads `GNUmakefile` and `makefile` first: remap to `make -f Makefile`. Does not cover the code under test, which the target builds and runs with the owner's access.
- **Snapshot at launch start**: requests run from the tree as it was when the launch started. Tests the old code.
- **Hash at launch, refuse on change**: cheap, racy (a script edited while it runs), an accident guard only.
- **Approve on change**: the request waits when the tree differs from the last one the owner approved, `ateam outside-approve` in a second terminal shows the diff. Run from a snapshot of the approved tree. The base is recorded by ateam: HEAD is not, since commits work in the sandbox. The only option that still runs the agent's new code with a real guarantee: "only reviewed code runs with your access".
- **Move the boundary**: a container on Linux (`make test-sandbox-docker` exists), a macOS VM for Seatbelt (heavy), or a sandbox the broker starts for the caller, bounded by the caller's own policy.
- **Record what ran**: the commit, a dirty flag and a tree id in each `broker.log` line. Prevents nothing.

## To decide

1. Pattern A, B or C. Proposed: C, if the ateam change is accepted (one definition, a check of the process). B, one copy per project, works with today's ateam.
2. dotf: split the build out of the place, or give the place the Go caches.
3. With A or B: one definition of the test sandbox or two. C settles it.
4. Which of the ateam changes above, if any.

## Steps, once decided

1. ateam, for C: `--nested place` and its checks, with unit tests for each row of "Holes, reviewed" that a test can reach (variables without a sandbox, a sandbox without the variables, both). Then `make test-sandbox` for the real runs.
2. targy: the profile `tests/targy`, the Makefile line (C, or `sandbox-run` for B), the entry `"make test-sandbox @ tests/targy"` in the profile targy is worked on with (`targy_sandbox`). Check four cases: a plain terminal (sandboxed), through the broker (the place), the variables set by hand in a plain terminal (C: refused; B: runs, as noted), `make test-sandbox V=1` typed in the session (refused or nothing runs).
3. dotf: the same, the build split or not, and the confinement check in `TestMain`.
4. ateam: the doc section, and the other changes chosen.
