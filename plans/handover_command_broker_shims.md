# Handover: shims for outside commands

A prompt for the agent that continues. Written 2026-11-30, at `f4f68d8` plus the doc updates after it.

**State, 2026-11-29: the multiplexers (item 1 of "After the shims") are built too**, but for the `ateam probe` row and the owner's check on the Mac (spec, "Terminal multiplexers: closed by default").

**State, 2026-11-29: the shims are built** (`plans/feature_command_broker.md`, "Build log", step 8). The task of the prompt below is done; its rules, its verification notes and its list "After the shims" still stand for whoever continues.

```
You are continuing work on ateam's sandboxing. The command broker is built
and works: a sandboxed command has a listed command run with no sandbox,
through `ateam outside -- COMMAND`. Your task is the next step: shims, so
that the session types `make test-sandbox` and not
`ateam outside -- make test-sandbox`.

Read first, in this order:
1. OUTSIDE_COMMANDS.md: what the feature does for a user, its limits, when
   a request is refused.
2. plans/feature_command_broker.md: "Build log" (what is built and how it
   was checked), "Who is calling", "Where the files live", then "Later",
   point 2 (shims) and "nono's command policies, compared".
3. The code: internal/broker/ (entry.go, identity.go, broker.go, client.go),
   cmd/outside.go (the list of a launch, `ateam outside`),
   cmd/outside_launch.go (one broker per launch: planned, then started),
   cmd/sandbox_launch.go (planLaunch, sandboxPrefix, runGuarded),
   cmd/runner_setup.go (buildSandboxContainer, the unattended side).
4. CONCURRENCY.md before touching internal/container/ or internal/runner/.
5. For how nono does shims: ~/imports/nono,
   docs/cli/features/tool-sandbox.mdx and
   crates/nono-cli/src/tool-sandbox/shim.rs. Take the decisions and the
   test cases, not the code.

What a shim is here (the plan, not yet designed in detail):
- A folder INSTANCE/shims/ in the broker's instance folder, holding one
  link to the ateam binary per first word of an entry's ASKED side
  (`make`, `release-notes`, `db-shell`), put first in the sandboxed
  command's PATH.
- ateam started under another name asks the broker whether the call is an
  entry. Yes: it is served. No: the shim runs the real program in place,
  the next one in PATH, inside the sandbox. `make build` must keep working.
- A name that exists only through the broker (`release-notes`) becomes a
  command of the session.

What you will have to settle and build:
- The protocol: the client must tell "not on the list" (fall through to
  the real program) from every other refusal. Today a refusal is a text.
- main.go: act on the program's own name before cobra, and after
  fence.DispatchInternalHelper, which must stay first.
- The policy: the instance folder is closed to the sandbox but for the
  socket (sandboxpolicy.Input.Sockets). The shim folder must be readable
  and executable, not writable. Check it on Linux under fence, where a
  closed folder is hidden by a mount.
- PATH: it reaches the command through sandboxPrefix's env (`env NAME=VALUE`
  under nono, `ateam fence-exec --env` under fence), for attended and
  unattended launches alike.
- The real program: found in PATH without the shim folder; no loop when
  the real program is itself a shim of another launch.
- The existing link .ateam/cache/bin/ateam (root.EnsureCLIShim) is not
  the place: a sandboxed session can write that folder
  (plans/fix_project_discover_cmd_using_cache.md).
- Limits to state in OUTSIDE_COMMANDS.md: a full path (/usr/bin/make)
  skips the shim; so does a caller with an emptied environment; each call
  of a shimmed name costs one request to the broker.

Rules of this codebase that matter here:
- Fail closed. A rule a backend cannot express is an error that names it.
- A sandbox feature applies to attended and unattended launches by
  default: write it once, in what both share (the outsideBroker plan, the
  policy, sandboxPrefix). Leave one out only for a stated reason.
- Planning has no side effect: --dry-run, profile show, profile export and
  ateam probe plan a broker and start none.
- The runner, the agents and the prompt packages do not know a sandbox or
  a broker exists. Keep it so.
- No duplicated code; comments only where something is not obvious.

Verification:
- Your shell is sandboxed and a sandbox cannot start inside another one.
- You can run: unit tests, `make run-ci`, `make test-cli`,
  `SANDBOX_PROBE_DRY_RUN=1 make test-sandbox`, `make test-sandbox-docker`
  (the real fence probes on Linux, in a container), and
  `make test-sandbox-live` typed exactly so, alone on its line: the owner
  let that one command out of the sandbox. It runs the probes on macOS
  under nono and fence, then real agent turns with a cheap model.
- `make test-sandbox` and `make test-docker` are the owner's to run.
- Extend the probe suite `outside` (test/sandbox/sandbox-probe.sh,
  run-probes.sh) for the shims, and the live test if a real agent adds
  something.
- Never write a probe that modifies the owner's real files.

Working with the owner:
- Do not commit unless asked. Run `make run-ci` first. Add files by name.
- Ask before expanding scope or adding syntax, and say so before leaving
  out anything of a plan.
- He wants short answers, one thing at a time, in small chunks. Say what
  you verified and what you did not; when you were wrong, say it plainly.
- Keep OUTSIDE_COMMANDS.md, the spec's build log, ISOLATION.md, CONFIG.md
  and COMMANDS.md current with what you build.

After the shims, in the order the owner has given so far (each is its own
piece of work: propose it, do not start it unasked):
1. Terminal multiplexers closed by default on every system (tmux, Herdr,
   Rex): a `system/multiplexers` filter, the paths the launch's
   environment names, and those variables removed from the sandboxed
   command. The owner works in Herdr and called this important. Spec,
   "Terminal multiplexers: closed by default".
2. A sandbox of its own for a brokered command: an entry names a profile
   instead of running outside, with rules on arguments and remapping
   (`brokered` blocks). Preferred over "outside" whenever the command can
   live in a sandbox. Spec, "Remapping and rules" and "Later", point 1.
3. Asking before a command runs, through a helper the sandbox cannot
   reach. Spec, "Later", point 3.
4. Secrets: encrypted at rest, a passphrase when ateam starts, used by
   brokered commands (sign, decrypt) and by the proxy, never given to the
   session. Spec, "Later", point 4.
5. A second pass on attended and unattended launches, to move what is
   still written twice into the shared construction. Spec, "Attended and
   unattended: one construction".
Smaller, any time: `.ateam/cache/` writable by sessions
(plans/fix_project_discover_cmd_using_cache.md); `ateam probe` row for the
broker; `profile export` saying that it has no broker; trust on first use
for project-supplied profiles; `_remove` and `_replace` on profile lists;
on Linux a write grant whose path does not exist.

Open items that are not your task, to mention only if you touch them:
- Terminal multiplexers on Linux: Herdr's sockets
  (~/.local/state/herdr-core/) and a tmux socket in the home are reachable
  from a fence sandbox there; a `system/multiplexers` filter is planned
  (spec, "Terminal multiplexers: closed by default"). On macOS they are
  refused (checked for Herdr under fence, not under nono).
- Asking before each outside command; a sandbox of its own for a brokered
  command (`brokered` blocks); the terminal relay (deferred, with reasons).
- Claude's token refresh under fence failed once on the Keychain; not
  reproduced.
- `nono closed-home`, a probe suite that is not judged, does not start.
- Codex is opt-in in the live test and was never run.

Start by reading, then tell the owner in a few lines what you understood
and how you propose to build the shims, before writing code.
```
