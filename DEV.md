# ATeam Development Guide

> **Commands and general dev info live in [CLAUDE.md](CLAUDE.md)** — build (`make build-all`), test tiers (`make test` / `test-cli` / `test-docker` / `test-docker-live` / `test-all`), quality (`make check`, `make run-ci`, `make fmt`, `make tidy`, `make install-hooks`), and git workflow. CLAUDE.md is loaded automatically in every agent session and is also the right starting point for humans. This file covers internals: what those commands actually do, on-disk layout, runner contract, prompt-assembly internals, legacy migration, compat shims.

Requires Go 1.26+. Optional runtime dependency: `tmux` (needed by the `codex-tmux` agent; `internal/tmuxctl` unit tests skip when tmux is absent).

## Test harness internals

### Docker integration tests (`make test-docker`)

Tests run inside Docker-in-Docker so nothing touches your host Docker daemon. They verify:

- Image building and caching (`EnsureImage`)
- Mount layout: source → `/workspace` (rw), `~/.ateam` → `/.ateam-home` (rw, with `ATEAM_HOME` pointing at it)
- File permission matrix: rw read/write, ro read/write-denied, unmounted inaccessible
- Env var forwarding into containers
- `CmdFactory` produces correct `docker run` commands

Build tag: `docker_integration`. The DinD image is built from `test/Dockerfile.dind`.

### Live agent tests (`make test-docker-live`)

Runs real Claude (haiku) inside Docker containers to verify end-to-end agent behavior:

- Agent reads a mounted file
- Agent writes a file visible on host
- Agent reads home config from the `~/.ateam` mount
- Agent cannot access unmounted host paths

Build tag: `docker_live`. Requires one of these auth methods (`CLAUDE_CODE_OAUTH_TOKEN` takes precedence if both are set):

**Option A — OAuth token** (reuses your Claude Code login):

Authenticate Claude Code if you haven't already (`claude` will prompt on first run), then:

```bash
export CLAUDE_CODE_OAUTH_TOKEN="$(cat ~/.claude/.credentials.json | grep -o '"accessToken":"[^"]*"' | cut -d'"' -f4)"
```

**Option B — API key** (recommended for CI):

Create a key at https://console.anthropic.com/settings/keys, then:

```bash
export ANTHROPIC_API_KEY=sk-ant-...
```

The Makefile checks for auth before starting and fails with setup instructions if neither is set. The tests themselves also fail (not skip) when auth is missing — this catches configuration issues in CI.

## CI and checks before a commit

GitHub Actions (`.github/workflows/ci.yml`) is `workflow_dispatch`-only — triggered manually from the Actions tab, not on push or pull request. Its single step runs `make run-ci`, which expands to `check + vuln + deadcode` where `check = test + fmt-check + check-tidy + check-docs + lint`.

`lint`, `vuln` and `deadcode` find their tool with `scripts/go-tool.sh`: the first one in `PATH`, `.cache/bin` or `$GOPATH/bin` built with a Go no older than `go.mod`'s, else one installed into `.cache/bin`. A tool built with an older Go refuses the module, so a Go upgrade reinstalls them. They fail when a tool cannot be installed or `govulncheck` cannot reach its database; they never skip.

Because nothing auto-gates push or PR, contributors and agents must run `make run-ci` locally before committing. `make check` is the quicker subset, without `vuln` and `deadcode`.

A separate workflow (`.github/workflows/docker-tests.yml`) runs `make test-docker`. It is also `workflow_dispatch`-only.

There is no git hook, on purpose: hooks run code silently at commit time, which is also how malware persists in a repository, so the checks are explicit `make` commands instead. `ateam` treats `.git/hooks` the same way inside its sandboxes: read-only. If an older checkout still has `.git/hooks/pre-commit` from the removed `make install-hooks`, delete it.

## Docker binary resolution

Docker containers need a linux ateam binary (matching the host's CPU arch — `ateam-linux-<arch>`, e.g. `arm64` on Apple Silicon) mounted at `/usr/local/bin/ateam`. The `findLinuxBinary()` function resolves it with this search chain:

1. **Host is linux** — uses the running binary directly (it is already linux/`<host arch>`)
2. **Build directory** — `build/ateam-linux-<arch>` from `make companion`
3. **Companion binary** — `ateam-linux-<arch>` next to the host `ateam` binary (e.g. from a release archive)
4. **User cache** — `~/.ateam/state/cache/ateam-linux-<arch>` from a prior auto cross-compilation
5. **Cross-compile** — builds automatically if `go` and `go.mod` are available
6. **Warning** — prints a message and returns empty (Docker mount is skipped)

For developers building from source, cross-compilation happens automatically (step 5). Release archives should include both `ateam` (host) and `ateam-linux-<arch>` so Docker mode works without a Go compiler.

## Adding a new role

1. Create `defaults/prompts/report/<name>.prompt.md` (the role's main report body)
2. Optionally add `defaults/prompts/code/<name>.prompt.md` for code-action support
3. Run `make build` — the prompt tree is embedded via `defaults.FS`, so the role is discoverable from the embedded anchor
4. Run `make docs` to regenerate `ROLES.md` from the embedded role set — required for `make check` / `make run-ci` to pass, since `check-docs` diffs against this file
5. Enable it in a project: `ateam init --role <name>` or add `role "<name>" { status = "on" }` to `.ateam/ateam.hcl`

The user-facing assembly model (anchor chain, filename patterns, `FirstMatch` vs `AllMatches`, template variables) is documented in **[CONFIG.md → Prompt Composition](CONFIG.md#prompt-composition)** and **[CONFIG.md → Template Variables](CONFIG.md#template-variables)**. The sections below cover the dev-only deltas.

### Assembly internals — code pointers

- `(*Assembler).Assemble` (`internal/prompts/assembler/assemble.go`) walks the anchor chain and joins the slots described in CONFIG.md.
- `assembler.BuildAnchors(projectDir, layerDirs, embedded)` (`internal/prompts/assembler/anchors.go`) builds the project → ancestor layers (nearest first) → home → embedded chain, wired up by `(*ResolvedEnv).Assembler()` (`internal/root/resolve.go`), which passes `ConfigLayers()` (every config layer except the project, lowest precedence first). Anchor names, as reported in `Match.Anchor` and in assembler errors: `project`, `layer <dir>` for each ancestor `.ateam/`, `home` for `~/.ateam`, `embedded`.
- Prompt-file `{{namespace.key}}` directives are resolved by `internal/prompts/assembler/template.go` (the engine) and the `Vars` resolver supplied by the caller — `internal/flow/runtime.go::runtimeVars` for live execution, `internal/prompts/assembler::MapVars` for tests. Only the dotted form is recognized in prompt bodies; ALL_CAPS legacy tokens pass through verbatim (the prior `varmap.go` compat shim was removed in the bundle-aware refactor). New prompt-side variables are added in the relevant `Vars` implementation (start at `runtimeVars.Resolve`).
- `ateam.hcl` ALL_CAPS `{{VAR}}` placeholders (agent CLI args, container fields) are a *separate* substitution pass handled by `TemplateVars.Replacer()` in `internal/runner/template.go`. Add new placeholders there. Do not conflate the two systems.
- The `ATeam Project Context` header, the previous-report block, and the reports-manifest block are NOT appended by hand — they are wired in as dynamics (`{{dynamic.project_info}}`, `{{dynamic.previous_report}}`, `{{dynamic.review_reports}}`, `{{dynamic.code_mgmt_review}}`) and resolved during `Prompt.Resolve` against `ctx.Dynamics()`. See "Architecture: prompt resolution" below.

### CLI override surface (`AssembleOptions`)

`Assemble` takes an `*AssembleOptions` (`internal/prompts/assembler/assemble.go`) carrying caller-supplied overrides; `nil` means no overrides. Each field is rendered through the same template engine as anchor content; whitespace-only values are dropped.

- `ReplaceRoleMain` — swaps in caller text as the role's main body; all surrounding framing (pre/post fragments, CLI wrappers) still composes.
- `PrePrompt` — wrapped at the very front, before any anchor content (`--pre-prompt`).
- `PostPrompt` — wrapped at the very end, after every anchor section (`--post-prompt`).

Canonical wrap order:

```
anchors → dir-level _pre/_post → role-level pre/post → --pre-prompt (head) / --post-prompt (tail)
```

The standardized flag set and usage strings live in `cmd/prompt_wrap_flags.go` (single source of truth).

### Code action prompts vs. supervisor code phase

Three top-level prompts cover the code workflow; each addresses a different layer:

- **Implementer body** — `code.prompt.md` (top-level singleton) carries the generic instructions every per-task sub-run needs: minimal blast radius, baseline tests, commit format, clean failure. Reachable via `ateam prompt --action code --post-prompt @task.md`, which composes `code.prompt.md` with the per-task description and emits the prompt the implementing agent will read.
- **Supervisor body** — `code_management.prompt.md` (top-level singleton) drives the orchestrator that splits the review into tasks. Reachable via `ateam prompt --action code_management`. Both the live `ateam code` verb and the preview path build through `NewCodeBundle` (`cmd/code_factory.go`); the review block is woven in by `{{dynamic.code_mgmt_review}}` (no separate `assemble*` helper).
- **Per-task wiring** — Phase 3 of `code_management.prompt.md` pipes the implementer body into `ateam exec`: `ateam prompt --action code --post-prompt @SEQ_SLUG_task.md | ateam exec --action code --batch {{exec.batch}} {{exec.subrun_args}}`. The supervisor never generates a per-task prompt by hand; the framing comes from `code.prompt.md` and the task body is the per-task file the supervisor wrote during Phase 2.

Sub-run flag propagation (profile, agent, project, home, work-dir, model, effort, budgets) flows through `{{exec.subrun_args}}`, rendered by `buildSubRunArgs` in `cmd/code.go`. Excluded by design: manager-only flags (`--management`, `--review`, `--timeout`), mode controls (`--dry-run`, `--force`, `--print`), and supervisor I/O flags (`--verbose`, `--quiet`, `--format`, `--progress-fd`, `--agent-args`, `--docker-auto-setup`). Each new `ateam code` flag added later must be classified explicitly there.

Role-specific code bodies (`code/<role>.prompt.md`) are no longer shipped — the `code/` namespace was retired in favor of the single top-level `code.prompt.md`. User-installed overrides at `.ateam/prompts/code/<role>.prompt.md` are still loaded by `assembleRoleCode` for backward compat, but operate without dir-level framing; new projects should put customizations in `.ateam/prompts/code.post.extra.md` instead.

## Project on-disk layout (runner contract)

The user-facing directory tree is in **[CONFIG.md → Directory Layout](CONFIG.md#directory-layout)**. This section is the runner-internal contract — who writes what, when, and the per-action promotion rules.

Per-run artefacts are keyed by `agent_execs.id` (`<exec_id>`):

```
.ateam/
  state.sqlite                                # per-project agent_execs DB
  ateam.hcl, prompts/, …                      # config

  logs/<exec_id>/                             # forensic, runner-owned
    agent.jsonl                              # raw agent stream events
    bundle.jsonl                             # per-bundle flow lifecycle events (bundle_start / pre_exec_* / agent_exec_* / post_exec_* / bundle_end); schema in internal/flow/bundle_events.go
    stderr.out                                # captured stderr
    settings.json                             # rendered sandbox settings
    prompt.md                                 # rendered prompt
    cmd.md                                    # `#`-level (runner): # Runtime / # Run details / # Command / # Env / # Settings / # Files Copy; `##`-level (flow, appended): ## Bundle
  logs/.layout-v2                             # migration sentinel

  runtime/<exec_id>/                          # agent-writable output area
    report.md | review.md | verify.md | …     # whatever the agent wrote via {{OUTPUT_FILE}} / {{OUTPUT_DIR}}

  roles/<role>/                               # canonical, post-run promote target
    report.md                                 # latest report
    history/<TS>.report.md                    # archived outputs (kept across runs)
  supervisor/
    review.md, verify.md                      # canonical
    history/<TS>.review.md, …                 # archived outputs
    code/<exec_id>/<file>                     # `code` action canonical (per-exec_id)
```

The user-facing `--format jsonl` event stream (same vocabulary as `bundle.jsonl`) is documented in **[COMMANDS.md → Structured event stream (jsonl)](COMMANDS.md#structured-event-stream-jsonl)**.

Per-action canonical destinations (where `runtime/<exec_id>/` files are promoted to on success):

| Action       | `CanonicalDestDir`                          | Source                  |
|--------------|---------------------------------------------|-------------------------|
| `report`     | `roles/<role>/`                             | `cmd/report.go`         |
| `review`     | `supervisor/`                               | `cmd/review.go`         |
| `verify`     | `supervisor/`                               | `cmd/verify.go`         |
| `code`       | `supervisor/code/<exec_id>/` (per-exec_id)  | `cmd/code.go`           |
| `exec`       | _none_ (no promotion)                       | `cmd/exec.go`           |
| `parallel`   | _none_                                      | `cmd/parallel.go`       |
| `auto-setup` | _none_                                      | `cmd/auto_setup.go`     |

Key invariants:

- `logs/<exec_id>/` is forensics. The runner writes it; agents must not.
- `runtime/<exec_id>/` is the agent's writable scratch. The directory is created only when the action has an `OutputKind` — `report`, `review`, `verify`, `execution_report`, `setup_overview` (`internal/runner/runner.go` mkdir gate; `internal/runner/template.go::OutputKind*` / `PrimaryOutputName`). `exec`, `parallel`, `auto-setup`, `auto-debug` get no runtime dir.
- On success the runner clones every non-`*_prompt.md` file from `runtime/<exec_id>/` to the action's canonical destination (`roles/<role>/`, `supervisor/`, `supervisor/code/<exec_id>/`, …). Source remains in `runtime/<exec_id>/`. See `promoteRuntimeFiles` in `internal/runner/runner.go`. There is no filename-level filtering beyond the `*_prompt.md` exclusion — per-action behaviour is set entirely by `RunOpts.CanonicalDestDir` in `cmd/*.go`.
- When the action has no canonical destination (`exec`, `parallel`, `auto-setup`), nothing is promoted: files persist in `runtime/<exec_id>/` and are viewable via `ateam cat <exec_id>`. Each file gets the note `SKIPPED (action has no canonical destination)` in `cmd.md`.
- On failure, no clone happens; `cmd.md` lists what landed in `runtime/<exec_id>/` with the note `SKIPPED (run failed; not promoted)` via `listRuntimeForReport` (`internal/runner/runner.go`).
- Clones use `cp -pc` on Darwin (APFS clonefile) and `cp -p --reflink=auto` on Linux (btrfs/xfs/zfs reflink) to avoid double disk usage; falls back to a regular byte copy.
- `cmd.md` is written twice: once before the run (Run details "(pending)"), once at finalize with the actual exit code, status, and `# Files Copy` log.
- Per-action `*_error.md` files no longer exist — failure context lives in `logs/<exec_id>/{cmd.md, stderr.out, agent.jsonl}`.

### Migration of legacy projects (`internal/root/migrate_logs.go`)

Pre-`<exec_id>` projects used a flat layout: `logs/{roles/<id>,parallel,run,supervisor}/<TS>_<ACTION>_{agent.jsonl,stderr.log,settings.json,exec.md}` plus history-dir prompts and per-action `*_error.md` files. `MigrateLogsLayout` runs lazily on the first DB open (both `openProjectDB` and `requireProjectDB`), is sentinel-guarded by `logs/.layout-v2`, and is idempotent.

For each `agent_execs` row whose `stream_file` ends in `_stream.jsonl`:

1. `os.Rename` `<TS>_<ACTION>_stream.jsonl|_stderr.log|_settings.json|_exec.md` into `logs/<id>/{agent.jsonl,stderr.out,settings.json,cmd.md}` (cmd.md content untouched).
2. Locate the matching `<TS>.<action>_prompt.md` in `roles/<role>/history/` or `supervisor/history/` via `findClosestHistoryFile` (within `legacyPromptMatchWindow = 60s` of `started_at`); rename to `logs/<id>/prompt.md`. Started_at is parsed as RFC3339 and used directly — **no `.Local()`** — so DST/TZ moves don't break matching.
3. Set `agent_execs.stream_file = "logs/<id>/agent.jsonl"` and (when a matching `<TS>.<kind>.md` archive exists in history) `agent_execs.output_file = "<role>/history/<TS>.<kind>.md"` so the web run-page output link still resolves.

Then: delete canonical `report_error.md` / `review_error.md` / `verify_error.md` / `code_error.md` / `auto_setup_error.md`, remove `runner.log`, prune empty legacy log subdirs. Unmatched orphan files (no DB row, or skew >60s) are left in place — never destroyed.

### ALL_CAPS template warner (`internal/runtime/allcaps_check.go`)

Companion stderr warner for ateam.hcl, separate from the migrator's prompt-body scan. Called from `mergeHCLFile` (`internal/runtime/config.go`) for every HCL source it loads; the call site lives after the file read so the embedded defaults — which never go through `mergeHCLFile` — stay quiet, and only operator-edited `ateam.hcl` layers can trip the warning. `detectStrayAllCaps` matches the bare `{{NAME}}` shape against a closed `knownRunnerTemplates` set mirroring `runner.TemplateVars.Replacer()`; anything outside that set is reported with a one-line "engine no longer rewrites ALL_CAPS; switch to dotted form" hint.

### Compatibility shims (remove after legacy data ages out)

These exist so users with pre-migration databases keep working. Each has a clear marker for future removal:

| Shim | Where | When to remove |
|---|---|---|
| `root.IsLegacyStreamFile` (`stream_file` ends in `_stream.jsonl`) | `internal/root/resolve.go` | When no `agent_execs` row in any deployed project still has a `_stream.jsonl` stream_file. |
| Legacy branch in `cmd/inspect.go::logFilesForRun` (prefix-strip + `_exec.md`/`_settings.json`/`_stderr.log` suffixes) | `cmd/inspect.go` | Same condition as above. |
| Legacy branch in `cmd/resume.go::cmdMDPath` (returns `_exec.md` instead of `cmd.md`) | `cmd/resume.go` | Same. |
| Legacy branch in `cmd/pool_status.go::streamFilePrefix` (returns `<prefix>*` glob) | `cmd/pool_status.go` | Same. |
| Legacy branch in `internal/web/handlers.go::resolveRunFiles` and `handleRunFile` | `internal/web/handlers.go` | Same. |
| `internal/web/handlers.go::resolveHistoryFile` + `resolvePromptFile` + `resolveOutputFile` (±5s fuzzy match against `<role>/history/<TS>.<kind>.md` for runs with empty `output_file`) | `internal/web/handlers.go` | When all runs have a populated `agent_execs.output_file`. |
| `internal/web/history.go::discoverHistory` + `mergeHistory` (filename-scan fallback merged into the DB-driven view) | `internal/web/history.go` | When `<role>/history/<TS>.<kind>.md` is no longer present in any deployed project. |
| `internal/runner/template.go::EXECUTION_DIR` template alias (legacy alias for `OUTPUT_DIR` used by older `code_management_prompt.md`) | `internal/runner/template.go` | When all in-tree and user-overloaded prompts use `{{OUTPUT_DIR}}`. |
| Streamed-text fallback that seeds `runtime/<id>/<primary>.md` when the agent didn't `Write` | `internal/runner/runner.go` (after the event loop) | When all default prompts reliably use the `Write` tool and we sandbox-deny stray writes. |
| `internal/runtime/allcaps_check.go` stray-`{{ALL_CAPS}}` warner (`detectStrayAllCaps` + `warnStrayAllCaps`) and the `mergeHCLFile` call site | `internal/runtime/allcaps_check.go`, `internal/runtime/config.go` | When operator-authored `ateam.hcl` files in deployed projects no longer reference legacy ALL_CAPS variable names. |

Search for `legacy` in those files to find the relevant blocks.

## Architecture: Runtime / Agents / Containers / Profiles

The configuration surface (HCL syntax, the 4-level resolution chain, agent/container/profile fields, `[container-extra]`, built-in profile catalogue) is documented in **[CONFIG.md → Runtime Configuration](CONFIG.md#runtime-configuration)**. The Docker mount layout, Dockerfile fallback chain, secret resolution, and the four execution modes are in **[ISOLATION.md](ISOLATION.md)**. For the concurrency contract that governs parallel pool execution see **[CONCURRENCY.md](CONCURRENCY.md)**.

The remainder of this section covers contributor-only details — the Go-side surface and the agents whose internals don't fit cleanly in CONFIG.md.

### `internal/flow` (composition framework)

The spine of every agent-running cmd (`exec`, `parallel`, `verify`, `review`, `auto_setup`, `code`, `report`). A `Step` is one of three types: `PromptBundle` (leaf — one agent invocation, with `PreExec` / `PostExec` `Action` hooks), `Pipeline` (sequence; stops on first errored step, skip results don't stop the chain), `Parallel` (fan-out with bounded workers and per-step panic recovery; does not short-circuit on errors). Cmds enter through `flow.Run`, which always returns `PipelineResult`; single-bundle callers use `flow.RunBundle`.

**Responsibilities:**

- The lifecycle: `Run` (Verify → Prepare → Resolve → Execute → PostExec), `Walk`, `Verify`.
- The carriers: `Runtime` (satisfies `prompts.ResolveContext`), `PromptBundle` (Prompt + RunOpts + hooks), `Pipeline` / `Parallel`.
- The `exec.*` namespace dispatch — `runtimeVars` resolves `exec.id` / `exec.batch` / `exec.output_dir` / `exec.output_file` / `exec.prompt_file` etc. against typed `Runtime` fields populated by `Prepare`. Unknown keys error in both modes; in `ModePreview` known keys render as the `{{AT RUNTIME:exec.<key>}}` sentinel.

**Does not know about:**

- How a prompt body is composed — delegates to `prompts.Prompt.Resolve(rt)`.
- Verb semantics (review vs verify vs code) — every verb is a `PromptBundle`; the factory in `cmd/<action>_factory.go` is the only verb-specific code flow runs.
- Agent execution mechanics — talks to `runner.Executor` via `Prepare(opts) → PreparedRun` then `ExecutePrepared(prepared, text)`. The runner does NOT re-substitute the prompt body.

**Boundary interfaces:** `prompts.Prompt`, `prompts.ResolveContext`, `runner.Executor`.

Carriers worth knowing:

- `RunCtx` carries the per-execution session: `context.Context`, `*calldb.CallDB`, `*root.ResolvedEnv`, and the `Reporter`. Threaded unchanged through every Step.
- `RuntimeEnv` is the "where & how to invoke the agent" config (executor, workdir, role, action, dry-run, batch, prompt-dir) and is freely rebound at composition boundaries via `Pipeline.Env` / `Parallel.Env` / `PromptBundle.Env`.
- `Reporter` is the single observability seam — bundle/stage lifecycle, agent progress events, skipped-step notifications. Cmd-layer TUIs and JSON reporters implement it; `NoopReporter` is the default.

### `internal/prompts` (resolver)

Owns the `Prompt` interface and three impls:

- `RawTextPrompt` — bytes-through, no engine. `ateam exec --raw` wraps the body in this.
- `PromptText` — engine-expanded inline text (vars + dynamics, no anchor walk). Default for `ateam exec` and `ateam parallel`.
- `PromptFile` — anchored composition. Two `Path` shapes, detected by the shared `prompts.IsFilesystemPromptPath` predicate (also used by cmd-layer dispatch):
  - **Logical-name mode** — bare name like `review`, `report/security`, or any path *not* ending in `.prompt.md`. Resolved by the standard anchor walk through the configured `project → ancestor layers → home → embedded` chain (see `BuildAnchors` above).
  - **Filesystem-path mode** — ends in `.prompt.md` AND contains a `/` or starts with `.`. The file's parent dir is injected as a temporary `external` anchor at the front of the chain; the role is `basename(Path)` minus `.prompt.md`, so sibling `<basename>.pre.*.md` and dir-level `_pre.*.md` fragments next to the file compose alongside the inherited framing.

  The factory just sets `{Path, PrePrompt, PostPrompt, CustomBody}` — the assembler and vars are sourced from `ctx.Env().Assembler()` and `ctx.Vars()`.

**Responsibilities:**

- The resolver contract: `ResolveContext.{Env, Vars, Mode, Dynamics}`. `Vars()` returns a resolver that dispatches by namespace (`exec.*` from flow's `Runtime`, everything else from `BaseVars`).
- Dynamics: `PromptDynamicFunction = func(ctx, args...) (string, error)`. Mode-aware: branch on `ctx.Mode()` to return a sentinel in `ModePreview` and a real value in `ModeReal`.
- Env-shaped bridge helpers: `BuildEngine`, `ProjectInfoDynamic` — take `*root.ResolvedEnv` as a parameter, not as a closure capture.

**Does not know about:**

- When or how often a prompt resolves — flow's job.
- Agent execution — runner's job.
- Data / role metadata (`AllRoleIDs`, `WriteOrgDefaults`, `FormatProjectInfo`, etc.) — those live in `internal/promptdata` so that `internal/root` can import them without creating a cycle.

**Boundary interfaces:** consumes `*root.ResolvedEnv` (project paths, config) and `assembler.Assembler` (anchor walk).

Package layering: `cmd → flow → prompts → root → promptdata`. The arrow is one-way; the cycle that previously blocked `ResolveContext.Env()` was broken by extracting data helpers into `internal/promptdata`.

### Architecture: prompt resolution

`PromptBundle.Prompt.Resolve(rt)` is the **single substitution pass** on the prompt body. The runner does NOT re-substitute — `runner.ExecutePrepared` runs after `Resolve` and only fills `TemplateVars`-shaped placeholders in `RunOpts` args / container fields / canonical-dest paths.

Two modes:

- `ModePreview` (verify, `ateam prompt --action X`, dry-run): generated-artifact dynamics return preview sentinels (`{{AT RUNTIME: review-reports block}}` etc.). `exec.*` renders as the `{{AT RUNTIME:exec.<key>}}` sentinel.
- `ModeReal` (live `flow.Run` between Prepare and Execute): everything resolves to real values; an unpopulated load-bearing `exec.*` field is a wiring bug (`flow.execute` forgot to set it) and surfaces as an error.

### Adding a new action

1. **Prompt file** in `defaults/prompts/<action>.prompt.md` (or `report/<role>.prompt.md` for per-role). Reference dynamics with `{{dynamic.X}}`.
2. **Factory** in `cmd/<action>_factory.go`: `New<Action>Bundle(in <Action>BundleInput) *flow.PromptBundle` returning `{Prompt: PromptFile{Path}, BaseVars, Dynamics, RunOpts, PreExec, PostExec}`.
3. **Dynamics** (if needed): closures of `prompts.PromptDynamicFunction` that branch on `ctx.Mode()` — sentinel in `ModePreview`, real value in `ModeReal`.
4. **Verb cmd** in `cmd/<action>.go`: build the bundle, call `flow.Run(*bundle, rtEnv, rc)`. Dry-run calls `bundle.ResolvePreview(env, workDir)`.
5. **`ateam prompt --action <action>`** wiring: add to `promptFactories` map and `bundleForInspection` switch in `cmd/prompt.go` — preview and live share the same factory.

### Executing a prompt with `exec` / `parallel`

1. **Build bundle** — `cmd/exec_bundle.go::buildArgPrompt` is the single source of truth for the three-way Prompt dispatch:
   - `--raw` set → `prompts.RawTextPrompt` (bytes-through, no engine).
   - `@PATH` where PATH ends in `.prompt.md` → `prompts.PromptFile{Path: PATH}` (filesystem-path mode; sibling framing fragments compose around the body).
   - Otherwise (literal text, `@PATH` not ending in `.prompt.md`, `@-` stdin) → `prompts.PromptText` (engine-expanded inline text).

   `staticBundle(name, role, action, prompt, opts)` then returns `flow.PromptBundle`.
2. **Verify** — `flow.Run` calls `bundle.Prompt.Resolve(rt)` in `ModePreview`. Catches typos and broken dynamics before any agent runs.
3. **Prepare** — `runner.Prepare(opts)` allocates `exec_id`, runtime dir, output paths → returns `PreparedRun`. `flow.execute` populates `rt.{ExecID, Batch, OutputDir, OutputFile, PromptFile}` from it.
4. **Resolve** — `bundle.Prompt.Resolve(rt)` in `ModeReal` produces the final text. Single substitution pass; the runner does not touch the prompt body afterward.
5. **Execute** — `runner.ExecutePrepared(prepared, text)` runs the agent; `PostExec` hooks fire (artifact promotion, print, etc.).

Design rationale: [`plans/feature_prompt_cmd_bundle_aware.md`](plans/feature_prompt_cmd_bundle_aware.md). The pre-Phase-G `internal/stage` package has been removed; do not reference it.

### Agent and container Go surface

- Each agent under `internal/agent/` implements the `Agent` interface (`Run`, `ParseStreamFile`). Built-in agent blocks: `claude`, `claude-auto`, `claude-no-sandbox`, `claude-isolated`, `codex`, `codex-tmux`, `mock`; model variants are profiles (`cheap`, `high`, `codex-high`, …).
- Each container under `internal/container/` implements the `Container` interface. Built-ins: `none`, `docker`, `docker-exec`.
- Agents receive a `CmdFactory` from the container layer. When set, they use it to spawn subprocesses instead of `exec.CommandContext` directly. This is how Docker execution works transparently — the agent code is unaware.

### `internal/runtime` config engine

Checklist for changes to `internal/runtime/config.go`, `context.go`, `settings.go` and their callers in `cmd/`.

- **Layer order.** `Load(layerDirs)` merges the embedded `defaults/ateam.hcl` (layer `built-in`), then `<dir>/ateam.hcl` for each layer dir, lowest precedence first: `~/.ateam`, ancestor `.ateam/` dirs (outermost first), the project's `.ateam/` (`root.Resolve` builds `env.Layers`). `$HOME/.ateam` is never an ancestor layer: `discover` skips it, so with `ATEAM_HOME` or `--home` naming another directory it is not loaded at all. When its `ateam.hcl` names a project it is that project's folder and `runtime.HomeDir` returns `~/.config/ateam` (`runtime.FallbackHomeDir`). A later layer overrides only the attributes it writes on a same-name block; `env` maps merge per key; lists replace, and `*_prepend` / `*_append` wrap the final list (prepends nearest layer first, appends in layer order). Inheritance, model-pattern / profile / container-type validation and the profile list additions run once after the last layer.
- **Parse once.** `root.Resolve` loads the layers into `env.Runtime`; read-only callers go through `loadRuntime(env)` (`cmd/resolve_env.go`), which returns it. Callers that mutate agent blocks (the runner constructors in `cmd/runner_setup.go`, whose credential isolation edits `Env`) call `runtime.Load` for their own copy. Do not add other re-parses.
- **Inheritance.** `resolveInheritance` copies every attribute no layer set on the child from the already-resolved `base` (`env` per key), recording it in `Sources` with layer `agent "<base>" (base)`. The child's own `args_prepend` / `args_append` wrap whichever list it ended with. Context blocks inherit attribute by attribute (`inheritOverlay`); the base's block `args_prepend` / `args_append` are taken only when the child sets no `args` of its own.
- **Context-block overlay.** `ForContext(ac, inside)` applies `inside_container` or `outside_container`: block attributes replace the agent's, the block's `args_prepend` / `args_append` wrap `Args`, `env` merges per key, and `Context` names the block applied. `AgentForRun(prof, ac, inside)` is `ForContext` plus the profile pins (`model`, `effort`, `max_budget_usd`), which win over the agent's. `inside` comes from `runInsideContainer(cc)` (`cmd/exec_bundle.go`), or `container.IsInContainer()` where no profile container applies.
- **Apply once, in cmd.** Context blocks are applied once in cmd; the runner must not re-derive container args (`internal/runner` never calls `ForContext`). `ForContext` is not idempotent: calling it twice doubles `args_prepend` / `args_append`. Every path that turns an `AgentConfig` into a runner, login target, resume command or report calls `AgentForRun` / `ForContext` exactly once — today `cmd/runner_setup.go::buildRunnerFromBlocks` (every runner constructor; `checkModelConfig` and `printDryRunSecrets` reuse the blocks it returns), `cmd/exec_bundle.go::resolveProfileAgent` (dry-run and `ateam env` model reports), `cmd/login.go`, `cmd/resume.go`. One exception today: `cmd/setup_model.go::setupModelPins` builds its `ModelReport` from the unapplied `rt.Agents` entry.
- **Provenance key grammar** (`Config.Sources`, `ateam env --trace`): `<block>.<name>.<attr>` for `agent` / `container` / `profile` (`<block>.<name>.name` records the block header); `agent.<name>.env.<KEY>`; `agent.<name>.<inside_container|outside_container>.<attr>` and `.env.<KEY>` inside it; list additions under `<list>_prepend` / `<list>_append` next to the list key (`agent.claude.args_append`); singleton settings blocks as `<block>.<attr>` (`project.`, `supervisor.`, `sandbox_extra.`, `container_extra.`, with `container_extra.env.<KEY>`); `role.<id>.<attr>`; top-level scalars bare (`pricing_as_of`, `sandbox_detection`, `docker_detection`, `expensive_output_per_mtok`). The last `Contribution` in a chain is the effective value; `AttrSource` resolves through the applied context block first.
- **Adding or retiring an agent attribute** — touch, in `internal/runtime/config.go`: `hclAgent`, `AgentConfig`, `agentFromHCL`, `copyAgentAttr` (inheritance and provenance rendering). If a context block may override it, also `hclOverlay`, `AgentOverlay`, `overlayFromHCL`, `overlayAttrNames`, `copyOverlayAttr` and the switch in `applyOverlay` (`context.go`); if a mode block (`attended` / `unattended`) may, `hclModeBlock` and the conversion in `mergeAgent` too. If a profile may pin it, `hclProfile`, `ProfileConfig`, `mergeProfile` and `AgentForRun`. For pricing attributes, `hclPricing` / `hclModel` and `RenderPricingSection` (`pricing.go`). Then the consumers (runner construction in `cmd/runner_setup.go`, `ModelReport` in `report.go` for model / effort), `CONFIG.md`, and the attribute list in the header comment of `defaults/ateam.hcl`. Blocks other than the top level reject unknown attributes, so retiring one breaks every user `ateam.hcl` that still sets it, and adding one to `defaults/ateam.hcl` breaks `--refresh-models` on older binaries — see [Embedded defaults and the pricing refresh contract](#embedded-defaults-and-the-pricing-refresh-contract).

### Codex parity caveats

The codex agent matches claude on cost accounting, cache-token tracking, context utilization, verbose tool detail, and `ateam resume`. A few items are intentionally claude-only — a future contributor shouldn't try to "fix" them:

- **OAuth login** (`claude setup-token`). OpenAI ships no equivalent; auth uses `OPENAI_API_KEY` or `~/.codex/auth.json` directly.
- **Sandbox `--settings` JSON.** Codex CLI ships its own sandbox model (`workspace-write` / `read-only` plus approval policies). Codex sandbox flags belong in `agent "codex" { args = [...] }` in ateam.hcl, not in a settings JSON.
- **Multi-turn turn count.** ateam invokes codex via `exec --json`, which is one-shot, so `Turns: 1` is hardcoded. There is no `turns` field to read.

### codex-tmux design notes

User-facing usage is in [CONFIG.md → `codex-tmux`](CONFIG.md#codex-tmux-experimental). Internals worth knowing if you touch the agent:

- **Host-only in v1.** Rejected with an actionable error in `cmd/runner_setup.go` (`buildRunnerFromBlocks`) when a profile binds it to a non-`none` container, and in `rejectCodexTmuxWithoutStateDir` when no state directory resolves. Container support would require tmux+codex inside the image plus host↔container path translation that isn't wired up.
- **Per-`EXEC_ID` socket and session naming.** The tmux socket lives under `<ProjectDir>/cache/tmux/` and the session name embeds the `EXEC_ID`, so concurrent runs in the same workdir don't collide.
- **Token/cost data is sourced from `$CODEX_HOME/sessions/...`** (the rollout JSONL Codex writes itself), not from a streamed JSON channel — the TUI doesn't emit one. The agent live-tails that rollout into `agent.jsonl` and archives it to `codex-session.jsonl.gz` on completion.
- **`ateam resume` works** because the live-tailed rollout translates `session_meta` into a `thread.started` line in `agent.jsonl`, carrying the same session id the `codex` CLI uses. Resume runs `codex resume --include-non-interactive <id>`, identical to the regular `codex` agent.
- Original design rationale: [`plans/feature_codex_tmux_agent.md`](plans/feature_codex_tmux_agent.md) — historical, not normative.

### Container `extra_volumes` (HCL example)

CONFIG.md lists `ExtraVolumes` in the template-vars table but doesn't show the HCL example. To give the agent access to directories outside the standard mounts, use `extra_volumes` on a container definition (paths can be relative to the project source dir for portability) and/or `container_extra_args` on a profile.

```hcl
// .ateam/ateam.hcl — extend the default docker container with custom mounts
container "docker-with-data" {
  type        = "docker"
  dockerfile  = "Dockerfile"
  forward_env = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"]
  extra_volumes = [
    "../shared-data:/data:ro",       // relative to project source dir
    "/opt/tools:/tools:ro",          // absolute paths work too
  ]
}

profile "docker-data" {
  agent     = "claude"
  container = "docker-with-data"
  container_extra_args = ["--cpus=2", "--memory=4g"]
}
```

Relative host paths in `extra_volumes` are resolved from the project source directory, making the config portable across machines. `container_extra_args` passes raw flags to `docker run` for resource limits, network modes, or capabilities that don't have dedicated config fields.

## Sandbox launches: where the pieces are

User docs: ISOLATION.md, OUTSIDE_COMMANDS.md. Design and build log: `plans/feature_command_broker.md`.

| Piece | Code |
|---|---|
| A profile and the command line composed into one (`--profile a,b`, `--agent`, `--model`, rule flags) | `runtime.ComposeProfiles`; attended `composeLaunch` (`cmd/sandbox_launch.go`), unattended `agentOnProfile` and `resolveRunProfile` (`cmd/runner_setup.go`) |
| The filters of a launch: `read_filter` and `write_filter` of every profile used, combined by the filter library (`filterrules` of autoversion, version 2), with the path flags as override lines | `runtime.Config.FilterSource`, `sandboxpolicy.Filters.Resolve` (`internal/sandboxpolicy/filters.go`). `Filters.Check` runs when the configuration loads. Warnings travel in `ResolvedFilters.Warnings` to `Policy.Warnings` |
| Wildcard rules expanded at launch into the paths that exist, with the library's matcher; listings shared per configuration (`Config.Walks`) | `internal/sandboxpolicy/expand.go` |
| What a backend is told follows from the rules: `Policy.DecidesRead` (the read filter excludes `/`), `Policy.WorkDirAccess`, no path added by a renderer | `internal/sandboxpolicy/policy.go`, `nono.go`, `fence.go` |
| The rules that describe a backend (`backend_defaults` of the `native` profiles): kept apart from the rules sent to it (`ResolvedFilters.BackendRead`, `Policy.BackendRead`...), and the drift warning | `internal/sandboxpolicy/filters.go` (`bindSide`), `drift.go`; `installedBackend` in `cmd/sandbox_launch.go` |
| The policy of a launch, the same for both kinds | `buildSandboxPolicy` → `sandboxpolicy.Build`; rendered by `RenderNono` / `RenderFence` |
| The backend's command line, with the environment added and removed and the shim folder first in `PATH` | `sandboxPrefix` (`cmd/sandbox_launch.go`) |
| The command broker: list, caller identity, protocol, client | `internal/broker/` |
| One broker per launch: planned (no side effect), started with the command, ended with it | `outsideBroker` (`cmd/outside_launch.go`); attended `runGuarded`, unattended `SandboxContainer.OnPrepare` |
| Shims: ateam started under the name of an outside command | `cmd/outside_shim.go`, called from `main.go` before cobra |
| Terminal multiplexers closed | `internal/sandboxpolicy/multiplexers.go`, the profile `sandbox/secrets` in `defaults/ateam.hcl` |

Rules: a sandbox feature is written once, in what attended and unattended launches share (the plan of the broker, the policy, `sandboxPrefix`). Planning creates nothing: `--dry-run`, `profile show`, `profile export` and `ateam probe` plan and start nothing. The runner, the agents and the prompt packages do not know a sandbox or a broker exists.

## VMs: where the pieces are

A profile's `vm "NAME" {}` block gives a launch a Lima VM of its own, and with `export_docker_socket` its Docker ([`ateam vm`](COMMANDS.md#ateam-vm)). The state of the work, what is left and the decisions that hold are in `plans/feature_vm_remaining_work.md`; the record of each real run is in the plans it replaced (git history, at e0f9102).

| What | Where |
|---|---|
| The `vm` block and a profile's `vm "NAME" {}` block (`ProfileVM`): layering, checks (`ParseVMPort`, `CheckVMPorts`), the errors for the attributes of before, `LaunchVMs` | `internal/runtime/vm.go` |
| A profile's `vm` blocks read and added up across `use`; the profile attributes `vm` and `mounts` of before, refused | `internal/runtime/config.go`, `profile_compose.go` |
| The built-in `vm "docker"` block (one Lima template), the profiles `capability/docker-project`, `capability/docker-no-mounts` and `capability/docker-host-danger` | `defaults/ateam.hcl` |
| `Driver`, the interface of a VM technology, and what a driver must do to hold a VM's network | `internal/vm/driver.go` |
| What is the same for any driver: a confined start (the proxy, the setup in the guest, the start check), stop, remove | `internal/vm/machines.go`, `up.go` |
| The Lima driver, over `limactl` (no Lima library) | `internal/vm/lima/lima.go` |
| Lima: a held start (the VM's config told its proxy, closed to this machine but for the ports listed) | `internal/vm/lima/start.go` |
| A VM's ports: the record, the refusal of a taken port, the check from this machine at a start (an unlisted port does not answer; the listed ones are not touched) | `internal/vm/machines.go` (`Ports`, `portsFree`, `checkPorts`) |
| A port of this machine left to ateam (`"0:GUEST_PORT"`): its number, from the VM's name (`AutoPorts`); the variables `ATEAM_VM_PORT_*` of a launch (`launchVM.grant`) | `internal/vm/driver.go`, `cmd/vm_launch.go` |
| Lima on macOS: the sandbox of Lima's host process | `internal/vm/lima/confine.go` |
| Lima on Linux: the QEMU wrapper (`_vm-qemu`) and the pipe to the proxy (`_vm-pipe`) | `internal/vm/lima/qemu.go` |
| Images: one a block (`img-BLOCK-KEY`), its key (driver, template, build hosts), the build by one confined start, the images nothing uses (`ateam vm prune`) | `internal/vm/image.go` |
| Leases and the keeper (`_vm-keeper`) | `internal/vm/keeper.go` |
| The proxy's config and policy; its child's macOS sandbox | `internal/vm/proxy.go`, `policy.go`, `seatbelt.go` |
| The proxy itself (HTTP and SOCKS5 on one port): ateam's own code, first copied from DevVM | `internal/vmproxy/`, SOCKS in `proxy/socks.go` |
| The VM of a launch and of a place: plan, grants, create, up; the outside commands `ateam-vm-up`, `ateam-vm-stop`, `ateam-vm-ls` and `ateam-vm-exec` (`withVMCommands`) | `cmd/vm_launch.go` |
| A folder's VM made from another VM (`ateam vm up BLOCK --from VM`): planned like a launch's (`folderVMOfBlock`), cloned from the VM (`launchVM.upFrom`), recorded in `made-from` | `cmd/vm.go`, `cmd/vm_launch.go` |
| Skill files ateam installs for an agent (the VM's is the first): the mechanism, and the texts | `internal/skills/`, `defaults/skills/*.md` |
| `ateam vm ...` and the hidden commands | `cmd/vm.go` |

On disk:

- `~/.ateam/lima/NAME/`: Lima's own folder of a VM (`LIMA_HOME=~/.ateam/lima`). `img-BLOCK-KEY` is an image, anything else a VM.
- `~/.ateam/state/vm/NAME/`: ateam's files for it.
  - `proxy.json` (with the proxy's password and, while it runs, the URL of the proxy ateam is behind, which may hold one), `policy`, `proxy.pid`, `proxy.confined`: the proxy.
  - `logs/`: `network.jsonl` (the decisions), `proxy.log`, `keeper.log`. The one folder the proxy's child reads and writes: the config must stay out of it, the proxy checks.
  - `sandbox.sb` (macOS) or `qemu` (Linux): what holds the network.
  - `started`: the pid of Lima's host process as ateam started it. A VM whose `ha.pid` differs was started another way and is refused.
  - `docker/`: the Docker client config handed to a launch (`DOCKER_CONFIG`).
  - `leases/PID`, `keeper.pid`, `idle_stop`: who uses the VM, and what stops it.
  - `ports`: the ports of the VM published on this machine at its last confined start, `HOST:GUEST` a line. Read back by a start that names none, by `ateam vm ls`, and by a launch to know whether to restart.
  - `mounts`: what the VM was made to see. `image`: the image it was cloned from; `image-told`: the newer image a launch last said it is not a clone of. `built`: an image whose build ended well.

Rules that are easy to break:

- Planning a launch makes nothing (`planLaunchVM`): a dry run and `profile show` plan one too. The VM is made in `create` and started in `up`.
- A confined start fails closed: any error after `limactl start` stops the VM and its proxy.
- Ports are not part of a VM's Lima config between starts: every confined start writes `.portForwards` again from the hold (the socket forwards, the listed ports, then the rules that forward nothing, in that order: Lima takes the first that matches). On macOS each listed port is one more `network-bind` of the host process's sandbox (`confine.go`). A port's rule keeps Lima's default guest address, `127.0.0.1`, which also matches a server on `0.0.0.0`.
- On Linux ateam is built without cgo (`make build`), or the proxy's child cannot confine itself and `up` refuses.
- Real runs: `make test-vm`, from a plain terminal.

## Adding a probe

`ateam probe` has two kinds of checks.

**Passive checks** are Go, in `internal/sandboxprobe/`. A file, a network destination or a variable needs no new code: add an entry to the list of its group in `defaults.go` (`secretChecks`, `agentChecks`, `networkChecks`, ...), with the permissions that are safe. A check is one `Check` value; `Method` says how it is carried out (`CheckFile`, `CheckNet`), `Safe` what is no risk (`nil`: reported, not judged). Add a group name to `Groups` when it is new.

**Active checks** start something (a container, a browser), so they are off unless `--with ID` names them. Each is one shell script in `defaults/probes/<id>.sh`, embedded in the binary: adding one needs no Go change.

```sh
#!/bin/sh
# id: docker-build
# group: docker
# target: docker build
# why: a command that can build an image can put anything in it and run it
# starts: builds one image from scratch with one empty file (nothing is pulled), then removes it
# risk: works
# needs: docker
```

| Field | Meaning |
|---|---|
| `id` | The file's name without `.sh`. What `--with` and `--only` take. |
| `group` | A name of `sandboxprobe.Groups`. |
| `target` | The name column of the report. |
| `why` | Shown when the result is a `RISK`. |
| `starts` | One line: what the script starts and removes. Printed by `--list` and as the first line of a run. |
| `risk` | The result that is a `RISK`: `works`, `fails`, or `none` (reported only). |
| `needs` | Optional. Programs, space-separated: when one is not in `PATH` the result is `absent` and the script does not run. |

Contract:

- Run as `sh -s` with the script on stdin, in an empty scratch folder that is removed afterwards. `ATEAM_PROBE_WORKDIR` and `ATEAM_PROBE_HOME` name the working folder and the home.
- Exit 0: `works`. Exit 1: `fails`. Any other code, or no end within 60 seconds: `fails`, marked `unknown` and never a `RISK`. Use another code for "this script could not tell".
- The first line printed on stdout is the detail column. Nothing else is kept; stderr is dropped.
- Clean up with a `trap`, and name what you create `ateam-probe-$$` so a leftover can be found.
- Exercise the capability and nothing else: never read, list or print the owner's files, never send anything beyond what the capability needs. A script may write only in its scratch folder.
- Prove the answer. `docker-build-expand-bind` checks that a file known on the host is seen in the container: counting entries would take an empty folder created by a VM-based daemon for the host's.

Testing one: `go test ./internal/sandboxprobe` checks every embedded script's header; then `make build && ./ateam probe --only ID --with ID`, and `./ateam probe --list` for its `starts` line. Add its id to the `active` run of `test/sandbox/run-probe-command.sh`.

## Embedded defaults and the pricing refresh contract

`defaults/ateam.hcl` is embedded in the binary (`defaults/embed.go`) as the `built-in` layer, and it is also read over the network by binaries already released: `ateam setup --refresh-models` (`cmd/setup_model.go::refreshPricing`) fetches the copy on `main` from `DefaultsURL` (`https://raw.githubusercontent.com/voidexpr/ateam/main/defaults/ateam.hcl`), parses the whole file with that binary's decoder (`runtime.ParseDefaults`), refuses it when `pricing_as_of` is missing, and writes `pricing_as_of` plus every agent `pricing` block into the managed section of `~/.ateam/ateam.hcl` (`RenderPricingSection` / `ReplacePricingSection`, between the `// >>> ateam pricing` markers).

What this means for edits to `defaults/ateam.hcl` on `main`:

- **It must stay parseable by older decoders.** Unknown top-level attributes and blocks are ignored, but `agent`, `container`, `profile`, `pricing`, `model` and the context blocks reject unknown attributes and blocks ("Unsupported argument"), so a new attribute anywhere in those blocks makes `--refresh-models` fail on every binary released before it. Renaming an attribute or changing its type has the same effect; removing one is safe. A field that only matters to newer binaries can wait to land in `defaults/ateam.hcl` until older releases have aged out, or go in a user layer meanwhile.
- **The project has not decided the support window.** There is no schema version in the file and no test that parses `main`'s defaults with a released decoder; how many releases back the file must stay parseable is an open question.
- **The refreshed section outranks the embedded tables.** It lives in the home layer, so after an upgrade the binary's newer built-in pricing blocks stay shadowed until the next `--refresh-models` (a `pricing` block replaces the inherited one as a whole).

### Price / model update checklist

1. Check prices against the providers: the claude agent's `model_docs` page (`https://platform.claude.com/docs/en/models/overview`) and, for codex, `https://developers.openai.com/api/docs/pricing` (cited above the codex `pricing` block).
2. Edit the `model` entries in the agent's `pricing` block; keep `cached_input_per_mtok` set on codex models (`EstimateCost` is the only cost source for codex).
3. Update `suggested_model` (the tier below the top model, current generation) and, for codex, `default_model` (the codex CLI's own default).
4. Check `model_pattern`: ids in the pricing table are accepted as is, the pattern is what a pinned id *not* in the table must match. When a provider introduces a new id shape (a new family name, say), widen the pattern and its comment so pins of the next models are not refused; `validateModelPatterns` only checks at `Load` that it compiles.
5. Bump the top-level `pricing_as_of` to the date checked (`YYYY-MM-DD`). `ateam env` warns once it is older than `runtime.PricingMaxAge` (90 days, `internal/runtime/pricing.go`); change that constant only together with the "90 days" wording in `defaults/ateam.hcl`, `CONFIG.md` and `COMMANDS.md`.
6. Keep the edit within the schema older binaries know (previous section).
7. Test the refresh path against the local file instead of `main` by serving it and pointing `ATEAM_DEFAULTS_URL` at it, e.g. `python3 -m http.server -d defaults 8000` then `ATEAM_DEFAULTS_URL=http://localhost:8000/ateam.hcl ATEAM_HOME=./test_data/home ./ateam setup --refresh-models` (`make build` writes `./ateam`), and check `ateam env` and the written section. `cmd/setup_model_test.go` covers the same path with an `httptest` server.

## Maintenance Commands

### `ateam project-rename`

Re-register the current project in `~/.ateam/state/projects.hcl` after a directory move, or rename it with `--name` (rewrites the project block, the `project_id` of its state db rows, and the registry entry).

```bash
ateam project-rename
ateam project-rename --name backend
```

| Flag | Description |
|------|-------------|
| `--old PATH` | Old project path (relative to org root) **(required)** |
| `--new PATH` | New project path (relative to org root) **(required)** |
