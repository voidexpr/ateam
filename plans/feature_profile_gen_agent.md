# `ateam profile gen`: an agent writes a project's sandbox profile

Status: decided with the owner 2026-12-07. Built 2026-12-07 on branch `worktree-profile-gen` (steps 1, 2, 3, 5, 6). Step 4 skipped by the owner: medium effort and the $3.00 cap stay as they are. Run on minimon with Claude and with Codex. See "As built" at the end.

Before this: `ISOLATION.md` (the sandbox backends and the built-in profiles), `OUTSIDE_COMMANDS.md`, `cmd/profile.go` (`profile save`, `profile show`), `cmd/auto_setup.go` (an agent run that reads the project and prints its answer).

## Goal

The pattern for attended work becomes:

```bash
cd ~/projects/myproject && ateam chat --profile ../myproject.hcl
```

Writing `../myproject.hcl` by hand means knowing the project's languages and tools, where each tool keeps its caches and settings, which built-in `dev/*` profiles cover them, and what cannot run in a sandbox (Docker). `ateam profile gen` has an agent work this out and write the file, once per project. The file is then kept and synced with the rest of the user's workspace configuration, outside the repository. It is not generated again on each machine.

The generator itself runs under a strict sandbox: it reads the current folder only, writes nothing in it, and reaches no host but its agent's API.

## Summary

- `ateam profile gen` runs the unattended agent of its own built-in profile (`profile-gen`: the agent's default model, medium effort) once, with an embedded prompt.
- It prints the profile on stdout. `--out FILE.hcl` also writes it.
- The file is the profile plus its reasoning: markdown in `//` comment lines above the block, a `# reason` on filter lines. A later run reads it back and starts from it.
- Every launch flag (`--profile`, `--read`, `--write`, `--exclude`, `--domain`, `--deny-domain`, `--listen`, `--outside-command`, `--agent`, `--model`) is about the generated profile, as in `profile save`. They are content the output must hold; the agent adds to them.
- The generator's own run is chosen with `--gen-profile` and `--gen-model`.
- Default base of the output: `sandbox/ateam-fence/project`.
- The output covers macOS and Linux by default (`--os`).
- ateam checks the result before writing: it loads, it holds the flags given, a lint names the risky grants, the launch plans on this machine.
- `--probe` runs `ateam probe --start-sandbox` on the result.

## Command line

```
ateam profile gen [--out FILE.hcl] [--name NAME] [--force | --print-only] [--fresh]
                  [--profile P,...] [--read PATH]... [--write PATH]... [--exclude PATH]...
                  [--domain HOST]... [--deny-domain HOST]... [--listen PORT]...
                  [--outside-command "ASKED [=> RUN] @ WHERE"]... [--agent A] [--model M]
                  [--os darwin,linux] [--probe]
                  [--gen-profile P] [--gen-model M] [--timeout MIN]
                  [--pre-prompt TEXT] [--post-prompt TEXT] [--dry-run]
```

| Flag | Meaning |
|---|---|
| `--out FILE.hcl` | Also write the file. Without it, stdout only |
| `--name NAME` | The profile's name. Default: the current folder's name. Unlike `profile save`, which names a file target after the file: here the folder name is what the user writes, as `profile "minimon"` in `minimon_sandbox.hcl` |
| `--force` | Replace an existing `--out` file. A diff is printed on stderr |
| `--print-only` | Write nothing, even with `--out`. The existing file is still read back as context |
| `--fresh` | Do not read the existing file back |
| Launch flags | What the generated profile must hold. Registered with `addLaunchFlags`, as for `profile save` |
| `--os` | The systems the profile is written for. Default `darwin,linux` |
| `--probe` | After writing, run `ateam probe --start-sandbox --profile FILE` and print its table |
| `--gen-profile`, `--gen-model` | The generator's run. Default `--gen-profile profile-gen` |
| `--dry-run` | Print the assembled prompt, with the context ateam gathered, and run nothing |

### The base profile

`--profile` composes as everywhere else. When none of the profiles listed gives a sandbox container, `sandbox/ateam-fence/project` is put first. So:

- no `--profile`: `use = ["sandbox/ateam-fence/project", ...]`
- `--profile dev/go`: `use = ["sandbox/ateam-fence/project", "dev/go", ...]`
- `--profile sandbox/nono/project,dev/go`: as given.

The agent may add profiles after these, never remove or reorder them.

### An existing file

Checked before the agent starts, so no run is paid for nothing:

| `--out` exists | Flags | What happens |
|---|---|---|
| no | | Write it |
| yes | none | Error: `FILE exists; --force replaces it, --print-only prints without writing` |
| yes | `--force` | Read back as context (unless `--fresh`), replaced, diff on stderr |
| yes | `--print-only` | Read back as context (unless `--fresh`), nothing written |
| yes, holds more than one profile | any | Error: `profile gen` replaces the whole file |

The file is read by ateam on the host. The generator's sandbox does not read it (it is outside the current folder).

Hand edits in the file: the prompt tells the agent to keep every rule the project does not contradict, and to say in the notes what it changed and why. That is an instruction, not a guarantee: the diff on stderr is what the owner checks.

### Amount of code for the `--gen-*` split

Small. The launch flags are already one struct (`launchFlags`) registered by `addLaunchFlags`, used as is by `profile save`. The generator takes two strings into `RunnerSpec` (`Profile`, the model through `Overrides`). New code is the check that the output holds the flags given (see Checks).

## The generator's run

### Its sandbox

A new built-in profile. Also meant for its own use: auditing a code base that is not trusted yet (`ateam exec "audit this repository" --profile sandbox/ateam-fence/readonly`), or any read-only reviewer.

```hcl
// The working folder readable, nothing writable, no host. On the closed
// starting point: nothing else of the home is readable.
profile "sandbox/ateam-fence/readonly" {
  use         = ["sandbox/ateam-fence", "sandbox/secrets", "sandbox/private-files"]
  read_filter = "."
}
```

- No `write_filter`: nothing in the project is writable.
- What an unattended run adds on its own (`unattendedProfile`, `cmd/runner_setup.go`): the agent's profile (`agent/claude`: its files, its API hosts), its `config_dir`, the run's output folder. So "nothing writable" means: nothing of the project; the agent's own folders stay writable.
- Network: the agent's API hosts only. No `--domain` for the generator.
- Works with and without a project (`buildRunner`'s scratch mode).

### Its profile: `profile-gen`

Everything about the generator's run is in a built-in profile, the default of `--gen-profile`: the sandbox, the agent, the model, the effort, the budget, the agent's arguments. The code holds none of these defaults.

```hcl
// The run of `ateam profile gen`: the project read-only, no host but the
// agent's API, the agent's default model at medium effort. Declare a
// profile "profile-gen" in ~/.ateam/ateam.hcl to change it for every run.
profile "profile-gen" {
  use              = ["sandbox/ateam-fence/readonly"]
  agent            = "claude"
  effort           = "medium"
  max_budget_usd   = "3.00"
  // WebFetch would need a host, which the sandbox does not open: disabled
  // so the agent does not spend turns on it. Web search runs on the
  // provider's side.
  agent_extra_args = ["--disallowedTools", "WebFetch"]
}
```

- The container comes from `use` (`ateam-fence`), not from a `container` line.
- A `--gen-profile` that resolves to no sandbox container (nono or ateam-fence) is an error: the generator reads the project and must not run unsandboxed. ateam checks nothing more of its rules: a user profile that opens more is the user's choice. `--dry-run` prints them.
- No `--gen-agent`: `agent_extra_args` belong to one agent, and `--gen-agent codex` on top of `profile-gen` would pass Claude's `--disallowedTools` to Codex. Another agent is another profile (`profile-gen/codex`, step 6), chosen with `--gen-profile`. To revisit (below).
- No model pinned: the agent CLI's default, which follows its releases.
- Medium, not low: the output is a sandbox configuration. Low effort tends to stop at the first build file and to write paths it has not checked; the scripts, CI files and Dockerfiles are where the grants beyond the toolchain come from, and the other system's paths need care. The run happens once per project, so the cost difference is small.
- `max_budget_usd` is a ceiling against a runaway run, not an expected cost. $3.00 is a guess until step 4.
- A profile of its own: the generator is tuned in one place without changing a profile other commands use.

### Web access: search only

- Claude's WebSearch runs on Anthropic's side: the API host is enough.
- WebFetch runs on this machine and needs each host. It is not given: an open network with the project readable is a way out for the source, and a fetched page is untrusted input. The sandbox is what refuses it; `profile-gen`'s `agent_extra_args` and the prompt only save the wasted turns.
- To check: WebSearch works with only `agent/claude`'s hosts open.

### What ateam gives the agent

Gathered by ateam on the host, before the run, put in the prompt:

| Context | Why |
|---|---|
| The flags given, as "must hold" | The output is checked against them |
| The base profiles, composed (the text of `profile show`) | What the base already allows |
| Every profile of every layer: name, `use`, filters, domains. Not the `*/native/*` ones | So `dev/*` and the user's own (`tools/gh`) are picked instead of rewritten |
| The filter syntax: `./`, `~/`, include, exclude, override, wildcards, `# comments` | A short excerpt kept in the prompt file, from CONFIG.md |
| OS and arch of this machine, the `--os` list | What to write paths for |
| Host facts (below) | What the sandbox hides |
| The existing file, unless `--fresh` | Start from the last result |

Host facts: under the generator's sandbox the agent cannot see where tools keep their settings and caches (`~/go`, `GOENV`, `~/.cargo`). ateam collects a fixed, short list:

- `command -v` and the version of a fixed list of tools: go, cc, clang, gcc, make, cargo, rustc, node, npm, pnpm, bun, deno, python3, uv, docker, podman, git, gh.
- `go env GOPATH GOMODCACHE GOCACHE GOENV GOBIN` when go is found; the matching locations for the other toolchains where one command gives them.
- No command runs in the project folder: a project file must not decide what runs outside the sandbox. They run in a temporary folder with `GOTOOLCHAIN=local` (in the project folder, a newer `go.mod` makes `go env` download a toolchain).
- Only paths and versions; they go to the model provider.

### The prompt

`defaults/prompts/profile_gen.prompt.md`, overridable per layer like the others. `--pre-prompt` and `--post-prompt` through `addPromptWrapFlags`.

It asks the agent to:

- Find the languages, build tools, test tools, what the build and the tests read and write outside the project, the hosts they reach, and what cannot run in a sandbox. Evidence: build files, CI files, Dockerfiles, scripts, docs.
- Prefer a built-in or user profile over its own paths.
- Write paths for each system of `--os`. A path not seen on this machine is listed under "Not verified".
- Keep the profile minimal: a project's own folder is already writable; no grant for a command only the owner runs (`sudo`, install targets).
- Name what it does not cover, and why.
- Answer with the file only.

## The output

```hcl
// # minimon: sandbox profile
//
// Generated by `ateam profile gen` on 2026-12-07, darwin/arm64, claude sonnet.
// For: darwin, linux. Review before use: `ateam profile show ../minimon.hcl`.
//
// ## Stack
// - Go 1.26 (go.mod), cgo on darwin (internal/sys/*_darwin.go)
// - C helper built with cc (helper/minimon-helper.c, Makefile)
// - Docker for the Linux helper builds (Makefile: build-all, Dockerfile.build)
//
// ## Decisions
// - dev/go: module and build caches, Go hosts.
// - The C compiler and its caches are system paths, readable by the base.
// - make build-all needs the Docker socket, which no sandbox profile grants:
//   an outside command.
//
// ## Not covered
// - sudo targets (install, dev, helper-update): run by the owner.
//
// ## Not verified
// - Linux: the compiler's caches.
profile "minimon" {
  use              = ["sandbox/ateam-fence/project", "dev/go"]
  outside_commands = ["make build-all @ unsandboxed"]
}
```

- The note sections are fixed (Stack, Decisions, Not covered, Not verified), so a later run can compare.
- Grants are written active, not commented out: the file is reviewed by a human before use. Risky ones are named by the lint at generation time.

## Checks before writing

In order. A failure prints the reason and the agent's answer, and writes nothing. The run stays in `ateam ps` / `ateam inspect`.

1. **Extract**: the final message, code fences stripped.
2. **Load**: written to a scratch `.part` file and loaded with the configuration layers, as `saveProfile` does. Exactly one profile, named NAME. Shared with `saveProfile` (factor the check).
3. **Holds the flags**: each `--profile` in `use`, in order, first; each `--domain`, `--deny-domain`, `--listen`, `--outside-command` in its list; each path flag as a filter line on its path; `--agent`, `--model` as given.
4. **Attributes**: only `use`, `read_filter`, `write_filter`, `domains`, `deny_domains`, `listen`, `outside_commands`, and `agent`, `model`, `agent_extra_args` when given by a flag. Anything else (`container`, `command`, `ateam_files`, `effort`, `max_budget_usd`) is an error.
5. **Lint**: one WARNING line on stderr per risky grant, naming it:
   - an `override` line (it reopens what a profile closes, e.g. `sandbox/secrets`)
   - a write outside the project that no used profile already writes
   - `~` or `/` in a filter's includes
   - an outside command `@ unsandboxed`, or ending in `*`
   - `use` of a `*/open` profile or `agent/ateam`
6. **Plan**: the launch is planned on this machine (`planLaunch`, as `profile show` does): paths, carve-outs, backend checks.
7. **Write**: stdout, then `--out` unless `--print-only`.
8. **Probe**: print the command `ateam probe --start-sandbox --profile FILE`. With `--probe`, run it (the scratch file with `--print-only`).

A fix-up turn on a failed check (resume the agent with the error) is left out of the first version. To check first: whether the runner supports a second turn in one command.

## Both systems from one machine

- Default `--os darwin,linux`: the profile is generated once and used on both.
- Paths of the other system are not checked by step 6, and the host facts are this machine's only. The agent relies on known places (XDG folders, the `dev/*` profiles, which list both) and lists the rest under "Not verified".
- To check: a profile holding the other system's paths launches on each system. A path that does not exist: macOS backends take it; ateam-fence on Linux refuses to start for a missing read carve-out inside an existing excluded folder (SANDBOX_DIFFERENCES.md, "A path that does not exist yet"). `dev/go` already holds `~/Library/...` paths: run it under `make test-sandbox-docker` to see what ateam does with them on Linux, before relying on it.

## Codex

Claude first. Before the feature is closed:

- Codex's web search has to be turned on for `codex exec`: find the flag or config key.
- Its hosts come from `agent/codex`.
- Extraction of the final message from its stream.

## Steps

1. `sandbox/ateam-fence/readonly` in `defaults/ateam.hcl`. Check with `ateam probe --start-sandbox`: nothing writable in the project, no host but the API.
2. `cmd/profile_gen.go`: flags, the early file checks, the context (host facts, profile catalog, existing file), the run (the `auto-setup` pattern, scratch mode allowed), the checks, the write, `--probe`. The prompt file.
3. Tests with the mock agent (`profile "test"`): extraction, load, flags held, attributes, lint, the existing-file table, `--dry-run`. `make test`, `make test-cli`.
4. Real runs on three projects: minimon (Go, C, Docker), listmanager, a Node or Python project. Each at `--gen-profile` effort low and medium: compare the outputs (missed tools, unchecked paths), the cost and the time. Switch the default to low if the outputs match. Set `profile-gen`'s budget to about twice the most expensive run.
5. Docs: COMMANDS.md, ISOLATION.md (Profiles: `sandbox/ateam-fence/readonly` in the built-in table, with the audit use), CONFIG.md, README.md (one line).
6. Codex.

## To check (not run yet)

- A sandboxed run with nothing writable in the working folder: no code refuses it, not run.
- WebSearch with only the API hosts open; WebFetch disabled by flag. Codex: `-c web_search=live` with only `agent/codex`'s hosts.
- Paths of the other system (above).
- `profile-gen`: medium against low effort, and the budget ($3.00 is a guess), in step 4.

## Related, later

- **Docker in a sandbox of its own.** The right entry for Docker is `make build-all @ tools/docker`: a sandbox that reaches the Docker socket and nothing else. A profile has no attribute for a Unix socket today (ateam writes one only for the broker and the multiplexers). Needs:
  - a profile attribute for sockets
  - rootless Docker or equivalent restrictions against privilege escalation through Docker. Lima already limits the folders a container can mount on this machine.
  - network rules for what the containers reach.
  Until then the generator writes `@ unsandboxed` for Docker and the lint names it.
- A nono variant of the generator's sandbox (`sandbox/nono/readonly`).
- A fix-up turn on a failed check.

## To revisit when the work is done

- `--gen-agent`: dropped because a profile's `agent_extra_args` belong to one agent. Revisit once `profile-gen/codex` exists: a `--gen-agent NAME` that picks `profile-gen/NAME`, or agent-specific arguments that do not travel with a profile (`agent_extra_args` per agent type).

## As built (2026-12-07)

Where the build differs from the design above, or adds to it:

- `sandbox/ateam-fence/readonly` has no excludes of secret files in the project (`.env`, `*.pem`, `*.key`): dropped by the owner, secrets are not supposed to be in a project. The walk they cost at every launch drew a warning on ateam's own tree (42,000 entries, over 10,000), and the default limit (100,000) would refuse a project with a large `node_modules`.
- `ateam probe --start-sandbox` now reads its own binary when the profile does not (a closed home: `sandbox/ateam-fence/project`, `readonly`), as a launch with outside commands does; an exclude over it still refuses. Before, it refused with a request to add `--read`, so `profile gen --probe` failed on every generated profile.
- `profile-gen/codex`: `agent = "codex"`, `effort = "medium"`, `agent_extra_args = ["-c", "web_search=live"]`. `codex exec` has no `--search` (a TUI flag); the `web_search` config key takes `disabled`, `cached`, `indexed`, `live` (codex-cli 0.163.0, from its own error message). No `max_budget_usd`: Codex has no spend cap.
- `-- AGENT_ARG...` is accepted, as for `profile save`: the generated profile's `agent_extra_args`, the only way `agent_extra_args` is allowed in the output.
- The catalog given to the agent leaves out `sandbox/*` (the base is chosen on the command line and shown composed), `agent/*` (ateam adds them to every launch) and `profile-gen*`.
- The lint also names a `*/native` profile in `use`.
- The lint names every write include the agent added outside the project, not only those "no used profile already writes": an agent-written line is not one of a used profile's.
- `--force` without `--out`, `--force` with `--print-only`, an `--out` not ending in `.hcl`, a profile file in `--profile`: refused before anything runs.
- An existing `--out` file that does not parse is refused unless `--fresh`.
- `--dry-run` prints the whole prompt, not the shortened one `exec --dry-run` prints: what ateam gathered is the point.
- `TestBuiltinProfilesUnchangedByComposition` skips `profile-gen`: the first built-in profile without a `/` that is built on a sandbox profile on purpose.
- Code: `cmd/profile_gen.go` (command, run, write), `cmd/profile_gen_check.go` (requirements, parse, checks, lint, extraction), `cmd/profile_gen_context.go` (prompt context, profile catalog, host facts). `saveProfile` shares `loadProfileFile`. The prompt: `defaults/prompts/profile_gen.prompt.md`.
- Real runs, minimon, 2026-12-07, Claude with no model pinned: the first $0.89, 47 s, 5 turns (the CLI picked `claude-fable-5-2`); again with `--force` from the written file $0.23, 18 s, 2 turns (`claude-opus-5-5`). The second kept the notes, dropped the `~/go/bin` write after the prompt rule on folders of programs, and said so under Decisions. `ateam probe --start-sandbox` on the result: 0 RISK, 0 UNMET.
- Codex on minimon, 2026-12-07. Two problems, outside `profile gen` itself:
  - The owner's `~/.codex/config.toml` sets `default_permissions = "locked"`, whose rules name `/Volumes/safe2023`. Codex resolves those paths at startup; `sandbox/secrets` closes `/Volumes`, so Codex stopped ("failed to normalize file:///Volumes/safe2023: Operation not permitted"). Unattended Codex used `~/.codex` because no `config_dir` was set for it. Fixed by the owner with `ateam setup --agent-config home --agent codex && ateam login --agent codex`. The same separate dir also avoids `sandbox/secrets` closing `~/.codex/auth.json`. With `--agent-config none` that file stays closed: `agent/codex` has no `override include ~/.codex/auth.json` (open question).
  - Codex then ran, but every command failed with `sandbox-exec: sandbox_apply: Operation not permitted`: without a `--sandbox` flag `codex exec` starts its default read-only sandbox, which cannot nest in ateam-fence. It wrote a profile with only the base and "Stack: Unknown", which the checks accepted. Fixed: the `codex` agent's `inside_container` block adds `--dangerously-bypass-approvals-and-sandbox --skip-git-repo-check` (every Codex run inside a container or an ateam sandbox; Docker modes included: `make test-docker` to run). And the prompt asks an agent that cannot read the project to answer `ERROR: ...`, which ateam refuses instead of writing a profile.
