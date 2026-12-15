# Slow tests: where the time goes and what to do

Status: measured 2026-12-14. A1 and A2 are done the same day (section 6);
the rest is a list of options with their expected gain, to choose from.

## 1. What was measured

On the owner's Mac (16 cores), with `make test` (`go test -race ./...`).
The owner's CI was running at the same time, so absolute times are a little
high; the proportions hold.

### Per package

| Package | Time |
|---|---|
| `cmd` | 200 s |
| `internal/runtime` | 21 s |
| `internal/vmproxy/proxy` | 16 s |
| `internal/root` | 9 s |
| `internal/web` | 8 s |
| `internal/runner` | 8 s |
| every other package | 6 s or less, most of them cached |

- Packages run in parallel, so **`make test` lasts as long as `cmd`**:
  about 3 min 20 s. Nothing else matters until `cmd` is under 20 s.
- `cmd` imports nearly everything and embeds `defaults/`: any change
  re-runs it. The test cache never helps there.

### Inside `cmd`

- 332 tests, **none parallel**: the 203 s is the sum of the tests.
- No single cause among the tests. A long tail:

| Tests lasting | Count | Their total |
|---|---|---|
| 5 s or more | 4 | 42 s |
| 2 s or more | 24 | 101 s |
| 1 s or more | 50 | 141 s |
| 0.5 s or more | 103 | 176 s |

- The slowest: `TestShimTargetWhereverAteamIs` 23 s, `TestLookupEnvMatrix`
  7 s, `TestPlanLaunchFence` 6 s, `TestOutsideCommandsOfALaunch` 6 s.
- `TestShimTargetWhereverAteamIs` plans 48 launches (2 backends, 3 levels,
  4 places, 2 plans each): 23 s. So **one launch plan costs about 0.5 s**
  in a test. The tests of `cmd` call `planLaunch` from 89 places, many in
  loops.

### Inside one launch plan

Profile of six typical tests (`TestChatGetsTheClipboard`,
`TestPlanLaunchFence`, `TestProjectProfiles`, `TestThreeProfilesPerBackend`,
`TestAttendedLaunch`, `TestSocketFlag`):

| | Time |
|---|---|
| With `-race` | 21.6 s |
| Without `-race` | 5.5 s |

- **The race detector multiplies the time by 4.**
- Where the time goes, with `-race`:
  - **The configuration is loaded twice per plan**
    (`runtime.LoadWithFiles`): once through `lookupEnv` → `root.Resolve`,
    once in `composeLaunch`. 18% of the time.
  - Two thirds of a load is `sandboxpolicy.Filters.Check`: every filter
    of every built-in profile is resolved again at each load. The rest is
    parsing and merging the built-in `ateam.hcl` (1,800 lines).
  - **fence resolves links for every path rule**
    (`checkFenceConfig` → fence's `newPathRule` → `EvalSymlinks`): 15%,
    all of it `lstat` calls.
  - The rest is the race detector's own work and the allocator.
- This is not only a cost of the tests: **every real `ateam` launch pays
  the two loads and the link resolution**, without the race detector.

## 2. Options

Sorted by gain for the effort. The gains are estimates from the numbers
above, not measured.

### A. How the tests are run (no change to ateam's code)

| # | What | Gain | Cost |
|---|---|---|---|
| A1 | `make test` without `-race`; `-race` stays in `make check` and `make run-ci` | `cmd`: 200 s → about 50 s | One line. A race is found before a commit, not at each run |
| A2 | Run `cmd` in shards: N processes, each with a share of the test names (`go test -list`, then `-run`) | With 4 shards, about a quarter of the time: 50 s with `-race`, 15 s without | A script in `test/`. Each process has its own temporary home already (`TestMain`), so the tests need no change |
| A3 | `make run-ci` runs `test`, `lint`, `vuln` and `deadcode` side by side (`make -j`) | The lint and scan time, hidden behind the tests | The outputs mix: each step to a file, a summary at the end |
| A4 | A target that tests only the packages a change touches (`git diff` → `go list` of what depends on them) | Seconds, for a change outside `cmd` and its imports | Small script. No gain for a change in `cmd`, `defaults/` or `internal/runtime` |

A1 and A2 together: `make test` in about 15 s, with no change to a test.

### B. A launch plan that costs less (helps real launches too)

| # | What | Gain | Cost |
|---|---|---|---|
| B1 | Load the configuration once per launch: `planLaunch` reuses what `root.Resolve` loaded | About 10% of `cmd` | A change of signatures in `cmd`; to check which callers need a fresh load |
| B2 | Parse the built-in `ateam.hcl` once per process, and merge the layers on a copy | A third of a load | The embedded file never changes in a process. Care: the merged result must not be shared and changed by two callers |
| B3 | Check the filters of the built-in profiles once per process (or in a unit test only), and at each load only those a layer adds or redeclares | Two thirds of a load | Decide what "redeclares" covers: a user layer can change a filter a built-in profile uses |
| B4 | In the fence fork, resolve each folder once per policy (a cache in `newPathPolicy`) | About 15% of `cmd` | A change in fence, a new version here |

B1 to B4 together: a plan at about half of today's cost.

### C. The tests themselves

| # | What | Gain | Cost |
|---|---|---|---|
| C1 | `TestShimTargetWhereverAteamIs`: 48 plans. Test the rule on the policy for the 4 places, and plan a launch for one backend and level | 20 s | Small. To check that no case is lost |
| C2 | The same review for the other tests over 3 s (12 of them, 75 s) | 20 to 40 s | An afternoon |
| C3 | Parallel tests in `cmd` (`t.Parallel`) | Up to the number of cores | Large: 57 uses of `t.Chdir` and `t.Setenv`, and package variables set by the tests (`psOutside`, `ownExecutable`, the detection switches). A2 gives the same gain without it |
| C4 | Move the planning of a launch out of `cmd` into a package of its own | Go runs packages side by side: `cmd` splits in two or three | A refactor of `cmd/sandbox_*.go`, good for the structure too, but not a quick win |

### D. Not proposed

- `internal/vmproxy/proxy` (16 s): DevVM's code, copied; not ours to
  change.
- `make test-sandbox`, `test-docker`, `test-vm`: real launches, minutes
  each. They are run on purpose, after specific changes. Running the two
  backends of `test-sandbox` side by side is possible, and not looked at.

## 3. Proposed order

1. **A1 and A2**: `make test` under 20 s, no risk to a test. `make check`
   keeps `-race`, with the shards.
2. **C1**: 20 s for a small change.
3. **B1 and B3**: the largest part of a plan's cost, and real launches
   start faster.
4. **A3**: `make run-ci` at the length of its longest step.
5. B2, B4, C2 as time allows. C3 and C4 only if the above is not enough.

Also to correct once done: `CLAUDE.md` says of `make test` "always use,
they run quickly".

## 4. Open questions

- Is a race found only at `make check` acceptable, or must `make test`
  keep `-race`? With the shards alone (A2), `-race` stays and `make test`
  takes about 50 s.
- How many shards: a fixed number, or half the cores?
- B3: are the built-in profiles' filters checked by a unit test today? If
  not, that test comes first.
- Does `ateam` at launch need both loads (B1), for a reason not seen in
  the profile?

## 5. How this was measured

```
go test -race -json ./cmd/            # per-test times
go test -race -run 'SIX TESTS' -cpuprofile cmd.prof -o cmd.test ./cmd/
go tool pprof -top -cum cmd.test cmd.prof
```

A target that prints the 20 slowest tests would keep this visible.

## 6. Done: A1 and A2 (2026-12-14)

- `make test`: no race detector, `cmd` in several processes
  (`test/go-tests.sh`; half the cores, 8 at most; `TEST_SHARDS=N`).
- `make test-race`: the same under the race detector. `make check`, and so
  `make run-ci`, and `make test-all` run this one: a commit is still
  checked for races.
- No test was changed or left out: the 332 tests of `cmd` are listed from
  the test binary and each goes to one process.

Measured on the same machine, from an agent's sandbox:

| | Before | After |
|---|---|---|
| `make test` | about 205 s (with `-race`) | 22 s |
| `make test-race` | about 205 s | 56 s |

- What sets the time now: the slowest share of `cmd` (18 s without
  `-race`, 49 s with: the one holding `TestShimTargetWhereverAteamIs`),
  then `internal/vmproxy/proxy` (14 s) and `internal/runtime` (9 s; 24 s
  with `-race`).
- Next by gain: C1, then B1 and B3.

## 7. Done: a short mode, and test-all in two parts (2026-12-14)

- `make test` runs under `-short`. Two tests over a matrix keep to the
  main cases there and run in full under `make test-race`:
  - `TestShimTargetWhereverAteamIs`: the four places under the default
    profile (8 plans) and not under every backend and level (48).
  - `TestLookupEnvMatrix`: 24 of its 40 cases; the deepest folder is left
    out.
- Two tests that were skipped under `-short` already are now skipped by
  `make test` and run by `make test-race`: the process-tree kill in
  `internal/agent`, the stress test in `internal/flow`.
- The backend loops (nono, ateam-fence) are left whole in `make test`: a
  quick run that tried one backend would hide a break in the other.
- `make test`: 22 s → 20 s. The gain is small: the shares of `cmd` already
  ran side by side, and building the test binary and the other packages
  now set the time. More from here needs section 2, B and C.
- `test-all` is `test-thorough` (no API cost) then `test-live` (the two
  targets that run a real agent).
