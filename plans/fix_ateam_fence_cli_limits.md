# Fix: the command-line limit of ateam-fence on macOS

Status: deferred by the owner on 2026-12-04. Today's clean refusal is
enough for now; the aim is profiles with far fewer paths. If that is not
enough, resume here and patch the fork.

## The limit

Under ateam-fence on macOS, a launch cannot carry more than about 300 to
430 paths in its policy.

Measured on macOS, 2026-12-04 (`make test-sandbox`, the `many` suite,
paths of 65 characters under the home):

| Backend | Passes | Fails |
|---|---|---|
| ateam-fence, macOS | 300 expanded paths | 500, refused by ateam at once |
| nono, macOS | 1,000 | 5,000 |
| ateam-fence, Linux (Docker) | 500 | 1,000 |

It matters for a profile whose wildcard rules match many files. No
built-in profile has a wildcard. The default error limit of ateam is 500
expanded paths (`wildcard_max_paths`), so under ateam-fence on macOS the
backend stops a launch before ateam's own limit does.

## The cause

The fence fork (`~/projects/fence`, branch `fork`, `302a52b`, the commit
ateam pins) builds one shell command that carries the whole Seatbelt
profile as an argument:

```
env VAR=... sandbox-exec -p PROFILE SHELL -c COMMAND
```

(`internal/sandbox/macos.go`, around line 998.) ateam runs that string
through `/bin/sh -c`. macOS accepts about 1 MB for the arguments and the
environment of one program (`kern.argmax`, 1,048,576). Each path of a
policy is several rules of the profile, and fence writes the first 100
characters of the command into every rule, so the size also depends on
the command.

A second effect of the same code: before a launch, ateam asks fence
about every rule (`CheckReadPath`, `CheckWritePath`), and fence re-reads
all rules at each question. The cost grows with the square of the number
of rules: 500 paths took 28 seconds in the first macOS run, of which the
walk was 11 ms.

## What nono does

nono does not put the profile on a command line. Its own error says so:

```
nono: failed to apply sandbox in supervised child: Sandbox initialization
failed: data object length 95042 exceeds maximum (65535)
```

- The profile is applied inside a child process, through the macOS
  sandbox API. Inferred from that message; nono's source was not read.
- So nono has no command-line limit: 1,000 paths start in 3 seconds.
- It still fails at 5,000, on a limit of macOS itself: a piece of the
  compiled profile may not exceed 65,535 bytes. Which piece is not known.

## What is built today

Nothing in the fork. In ateam (`cmd/sandbox_fence.go`,
`cmd/argmax_darwin.go`):

- When a launch with expanded wildcards is planned, ateam computes the
  size of the command line fence would run and refuses the launch if it
  does not fit in `kern.argmax` less 64 KB. Nothing is started.
- `ateam fence-exec` checks the real command line again before it runs.
- The message gives the size, the limit, the number of paths the
  wildcard rules match, and what to do: narrower rules, or the nono
  backend.
- The size is computed before fence is asked about each rule, so the
  refusal is immediate (0 s at 500 paths, run on macOS).

This is the check the owner asked for on 2026-12-04. It was already in
place, and both macOS runs of that day show the refusal.

## The fix, when it is needed

Two ways to remove the command-line limit in the fork:

| | A file: `sandbox-exec -f FILE` | In-process, as nono does |
|---|---|---|
| Change | Write the profile to a temporary file, change one argument, remove the file afterwards | Call the macOS sandbox API from Go: C bindings, and a change to how the command is started |
| Removes the 1 MB limit | Yes | Yes |
| Still bounded by macOS's own limit | Yes, the one nono hits | Yes, the same |

Recommended: the file. It is the smaller change and the in-process way
gains nothing more for this problem.

With it, the ceiling moves from about 300 paths to wherever macOS's own
limit lies for fence's rules. Expected in nono's range, above 1,000; to
measure with the `many` suite.

In the same change: the path check builds its policy once, and not once
per question. That removes the seconds spent before a launch with many
rules.

To decide then:
- Where the temporary file goes and who removes it: ateam runs fence's
  command through a shell and waits for it, so ateam can remove it
  after the command ends; a crash leaves a file behind.
- The file must not be readable or writable by the sandboxed command.
- Whether fence still writes part of the command into every rule.

## Steps, when resumed

1. In `~/projects/fence`, branch `fork`: the file, the single policy
   build, tests. Commit.
2. The owner pushes the fork.
3. In ateam: `make update-fence`, then restamp the `native` profiles of
   ateam-fence (`TestNativeStamps` fails until then) and check their
   lists against the new source.
4. ateam's planning check: drop it, or keep it for macOS's own limit
   once that one is measured.
5. The owner runs `make test-sandbox` on macOS: the `many` suite gives
   the new ceiling. Record it in `SANDBOX_DIFFERENCES.md`.
