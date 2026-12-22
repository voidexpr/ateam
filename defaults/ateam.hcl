// An agent says how to run a CLI (command, args, env, sandbox, settings,
// pricing, required_env, model_pattern, the inside_container /
// outside_container blocks, the attended / unattended blocks, which hold
// config_dir). A profile says what to run it with: agent,
// container, model, effort, max_budget_usd. An agent may still pin model /
// effort / max_budget_usd; the profile's values win, the --model flag wins
// over both, and `ateam env` shows the chain.
//
// Released binaries fetch and parse this file from main (`ateam setup
// --refresh-models`), so it must stay parseable by older versions. Read
// DEV.md "Embedded defaults and the pricing refresh contract" before
// changing its schema, prices or models.

// Sandbox template for Claude agents.
// At runtime, the runner also grants access to (see writeSettings in runner.go):
//   - working directory (project source dir)
//   - .ateam/ project directory
//   - .ateamorg/ organization directory (if present)
//   - agent rw_paths / ro_paths / denied_paths from agent config blocks
locals {
  // Process env shared by every claude agent (agents with `base = "claude"`
  // inherit it; the other claude blocks below reference it explicitly).
  //
  // CLAUDECODE is unset so claude does not think it is nested in itself.
  //
  // CLAUDE_CODE_DISABLE_BACKGROUND_TASKS removes the Bash tool's
  // run_in_background parameter: a headless (`claude -p`) session kills
  // every background task the moment the model ends its turn, and the way
  // to wait on one changes between releases, so long commands must block
  // in one foreground call instead. Bash timeouts stay at the harness
  // defaults here; `ateam code` raises BASH_DEFAULT_TIMEOUT_MS /
  // BASH_MAX_TIMEOUT_MS for the supervisor only, above the sub-run
  // timeout, so a whole sub-run fits in one call — see cmd/code.go.
  claude_env = {
    CLAUDECODE = ""
    # EXPERIMENTAL: experiencing fork bombs with claude code (inside or outside of ateam)
    #               so trying to force usage of zsh to confirm/rule out bash config
    CLAUDE_CODE_SHELL = "/bin/zsh"
    CLAUDE_CODE_DISABLE_BACKGROUND_TASKS = "1"
  }

  claude_sandbox = <<-EOF
  {
    "permissions": {
      "defaultMode": "acceptEdits",
      "additionalDirectories": [
        "~/Library/Caches"
      ],
      "allow": [
        "Read",
        "Edit",
        "Write",
        "Glob",
        "Grep",
        "Bash(*)",
        "Agent",
        "NotebookEdit",
        "AskUserQuestion",
        "Skill",
        "EnterPlanMode",
        "ExitPlanMode",
        "EnterWorktree",
        "LSP",
        "SendMessage",
        "TaskCreate",
        "TaskGet",
        "TaskList",
        "TaskOutput",
        "TaskStop",
        "TaskUpdate",
        "TeamCreate",
        "TeamDelete",
        "WebSearch",
        "WebFetch"
      ],
      "deny": [
        "Bash(ateam:init)",
        "Bash(ateam:install)"
      ]
    },
    "sandbox": {
      "enabled": true,
      "autoAllowBashIfSandboxed": true,
      "allowUnsandboxedCommands": false,
      "allowAllUnixSockets": true,
      "excludedCommands": [
        "ateam:*"
      ],
      "filesystem": {
        "additionalDirectories": [
          "/tmp",
          "/var/folders",
          "/private/tmp",
          "~/.docker/run/"
        ],
        "allowWrite": [
          "~/.docker/run/",
          "~/.bun",
          "~/.cache",
          "~/.cache/bun",
          "~/.cache/cargo",
          "~/.cache/gradle",
          "~/.cache/git",
          "~/.cache/npm",
          "~/.cache/pip",
          "~/.cache/pnpm",
          "~/.cache/pypoetry",
          "~/.cache/uv",
          "~/.cache/yarn",
          "~/.cargo",
          "~/.cargo/git",
          "~/.cargo/registry",
          "~/.config/git",
          "~/.docker/cli-plugins",
          "~/.gradle",
          "~/.local/bin",
          "~/.local/share/pnpm",
          "~/.local/share/pypoetry",
          "~/.local/share/uv",
          "~/.m2",
          "~/.npm",
          "~/.npm/_npx",
          "~/.pnpm-store",
          "~/.yarn",
          "~/go",
          "~/go/pkg/mod",
          "~/Library/Caches",
          "~/Library/Caches/bun",
          "~/Library/Caches/cargo",
          "~/Library/Caches/go",
          "~/Library/Caches/go-build",
          "~/Library/Caches/gradle",
          "~/Library/Caches/npm",
          "~/Library/Caches/pip",
          "~/Library/Caches/pnpm",
          "~/Library/Caches/pypoetry",
          "~/Library/Caches/yarn",
          "~/Library/Containers/com.docker.docker",
          "~/Library/Group Containers/group.com.docker",
          "~/Library/pnpm"
        ],
        "allowRead": [
          "/Applications/Docker.app",
          "/var/lib/docker",
          "/var/run/docker.sock",
          "~/.docker/run/",
          "/tmp",
          "/bin",
          "/lib",
          "/opt",
          "/opt/homebrew/bin/bun",
          "/opt/homebrew/bin/docker",
          "/opt/homebrew/bin/git",
          "/opt/homebrew/bin/uv",
          "/opt/homebrew/Cellar/gradle",
          "/opt/homebrew/Cellar/go",
          "/opt/homebrew/Cellar/maven",
          "/opt/homebrew/bin/python3",
          "/opt/homebrew/lib/node_modules",
          "/usr",
          "/usr/bin/bun",
          "/usr/bin/docker",
          "/usr/bin/git",
          "/usr/bin/python3",
          "/usr/bin/uv",
          "/usr/lib/docker",
          "/usr/lib/git-core",
          "/usr/lib/go",
          "/usr/lib/node_modules",
          "/usr/lib/python3",
          "/usr/local/bin/bun",
          "/usr/local/bin/docker",
          "/usr/local/bin/git",
          "/usr/local/bin/uv",
          "/usr/local/Cellar/maven",
          "/usr/local/go",
          "/usr/local/lib/node_modules",
          "/usr/share/gradle",
          "/usr/share/maven",
          "/var/folders/",
          "/var/run/docker.sock",
          "~/.cargo/bin",
          "~/.cargo/config",
          "~/.cargo/config.toml",
          "~/.config/git",
          "~/.config/pip",
          "~/.gitconfig",
          "~/.git-credentials",
          "~/.local/bin",
          "~/.local/share/pnpm",
          "~/.local/share/pypoetry",
          "~/.local/share/uv",
          "~/.m2/settings.xml",
          "~/.npmrc",
          "~/.pip",
          "~/.poetry",
          "~/.config/pypoetry",
          "~/.yarnrc",
          "~/.yarnrc.yml"
        ]
      },
      "network": {
        "allowedDomains": [
          "*.github.com",
          "*.githubusercontent.com",
          "registry.npmjs.org",
          "api.anthropic.com",
          "pypi.org",
          "crates.io",
          "proxy.golang.org",
          "vuln.go.dev"
        ],
        "allowLocalBinding": true
      }
    }
  }
  EOF
}

// Detection of an outer Docker/Podman container, via /.dockerenv and
// /run/.containerenv. When detected, agents take the in-container code
// path: their inside_container block applies and outside_container does
// not, so claude/codex skip their own inner sandbox (nested sandboxes
// generally fail).
//
// Default true — these markers are dead-reliable. The toggle exists
// for symmetry with sandbox_detection and for edge cases (e.g. testing
// the host-execution code path from inside a container). Override
// per-invocation with --docker-detection.
//
// Always-on (cannot be disabled here): ATEAM_IN_CONTAINER=1.
docker_detection = true

// Detection of an outer NON-container sandbox — any process-level
// isolation layer that wraps ateam itself. The implementation is
// signal-driven, not tool-name-driven, so it picks up anything that
//   - exports a known env var: FENCE_SANDBOX, FIREJAIL_NAME, container=…
//   - applies macOS Seatbelt (caught by an ~46ms sandbox-exec probe —
//     fires for fence, sandbox-exec wrappers, App Sandbox apps,
//     Claude Code's own session, etc.)
//   - puts the process in a divergent Linux user namespace, or sets a
//     Seccomp filter / NoNewPrivs flag (caught by /proc reads — fires
//     for bubblewrap, firejail, Docker, Podman, systemd hardening, …)
//
// When detected with this toggle on, ateam treats the outer sandbox
// as a container, so the agent skips its inner sandbox (same logic as
// docker_detection — nested sandboxes generally fail).
//
// Default false: the underlying signals can have false positives that
// silently drop defense in depth. For example, systemd-hardened user
// services trip the Linux NoNewPrivs / Seccomp probe without actually
// being inside an outer sandbox; a false positive there would tell
// the agent to run with --dangerously-skip-permissions on a bare host.
//
// Opt in (true) when you knowingly run ateam under an outer sandbox
// (e.g. fence on macOS or Linux, firejail, sandbox-exec wrapper,
// bubblewrap, …) — set it in .ateamorg/runtime.hcl so the choice is
// versioned. When this is false and ateam detects probable outer
// isolation anyway, it prints a one-line warning before each agent run
// pointing at this setting.
//
// Always-on (cannot be disabled here): ATEAM_IN_SANDBOX=1.
//
// Detection layers gated by this setting:
//   - Cooperative env vars: FENCE_SANDBOX, FIREJAIL_NAME, container=...
//   - macOS sandbox-exec probe (~46ms once per startup, cached).
//   - Linux /proc heuristics: user-namespace divergence, Seccomp
//     filter active, NoNewPrivs flag.
//
// Run `ateam env` to see the detected source and current toggle state.
sandbox_detection = false

// A pinned model whose output price (USD per million output tokens, from
// the agent's pricing block) is above this value triggers a one-line
// warning at launch and in `ateam env`. The run still happens. Set to 0
// to disable the warning. An unpinned model always warns, since the
// agent CLI then picks its own default.
expensive_output_per_mtok = 20

// When the pricing tables below were last checked against the providers.
// `ateam env` warns once this is older than 90 days; `ateam setup
// --refresh-models` fetches the current tables from the ateam repository.
pricing_as_of = "2026-11-09"

// share default local claude config and adds a sandbox
agent "claude" {
  type    = "claude"
  command = "claude"
  args    = ["-p", "--output-format", "stream-json", "--verbose"]
  sandbox = local.claude_sandbox
  env     = local.claude_env
  required_env = ["CLAUDE_CODE_OAUTH_TOKEN|ANTHROPIC_API_KEY"]

  // A model that is not in the pricing table below must still look like
  // a claude id (claude-<family>-<version>, any version), else the run is
  // refused with the list of known ids and this page.
  model_pattern = "^claude-(fable|opus|sonnet|haiku)-[0-9][0-9.-]*$"
  model_docs    = "https://platform.claude.com/docs/en/models/overview"

  // Inside a container the container is the isolation: skip the
  // permission prompts and drop the sandbox settings file (ateam then
  // passes --settings with the sandbox turned off). Outside, the sandbox
  // above applies. Derived agents inherit the block.
  inside_container {
    args_append = ["--dangerously-skip-permissions"]
    sandbox     = ""
  }

  // ateam chat runs Claude with your own settings: no sandbox settings of
  // ateam's. A sandbox profile (sandbox/ateam-fence/project...) is the
  // boundary there. Unattended runs keep the sandbox above.
  attended {
    sandbox = ""
  }

  // Claude reports its own cost in the stream; this table serves the
  // expensive-model warning and cost estimates for runs that crashed
  // before a result event. No default_model on purpose: with no model
  // pinned, ateam must not pretend to know what the CLI will pick.
  // The bare aliases (opus, sonnet, haiku) are what the claude CLI
  // accepts in --model and resolve to the current generation.
  pricing {
    // What `ateam setup --model` proposes: the tier below the top model, in
    // the current generation. Opus is the default of the CLI itself.
    suggested_model = "claude-sonnet-5-5"

    model "claude-fable-5-2" {
      input_per_mtok        = 8.00
      cached_input_per_mtok = 0.20
      output_per_mtok       = 40.00
    }
    model "claude-fable-5-1" {
      input_per_mtok        = 10.00
      cached_input_per_mtok = 0.25
      output_per_mtok       = 50.00
    }
    model "claude-opus-5-5" {
      input_per_mtok        = 4.00
      cached_input_per_mtok = 0.20
      output_per_mtok       = 20.00
    }
    model "opus" {
      input_per_mtok        = 4.00
      cached_input_per_mtok = 0.20
      output_per_mtok       = 20.00
    }
    model "claude-opus-5" {
      input_per_mtok        = 5.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 25.00
    }
    model "claude-opus-4-8" {
      input_per_mtok        = 5.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 25.00
    }
    model "claude-opus-4-7" {
      input_per_mtok        = 5.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 25.00
    }
    model "claude-opus-4-6" {
      input_per_mtok        = 5.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 25.00
    }
    model "claude-sonnet-5-5" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.10
      output_per_mtok       = 10.00
    }
    model "sonnet" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.10
      output_per_mtok       = 10.00
    }
    model "claude-sonnet-5" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.20
      output_per_mtok       = 10.00
    }
    model "claude-sonnet-4-6" {
      input_per_mtok        = 3.00
      cached_input_per_mtok = 0.30
      output_per_mtok       = 15.00
    }
    model "claude-haiku-5-5" {
      input_per_mtok        = 0.10
      cached_input_per_mtok = 0.01
      output_per_mtok       = 0.50
    }
    model "haiku" {
      input_per_mtok        = 0.10
      cached_input_per_mtok = 0.01
      output_per_mtok       = 0.50
    }
    model "claude-haiku-4-5" {
      input_per_mtok        = 1.00
      cached_input_per_mtok = 0.10
      output_per_mtok       = 5.00
    }
  }
}

agent "claude-auto" {
  type    = "claude"
  command = "claude"
  args    = ["-p", "--output-format", "stream-json", "--verbose", "--permission-mode" , "auto"]
  sandbox = local.claude_sandbox
  env     = local.claude_env
  required_env = ["CLAUDE_CODE_OAUTH_TOKEN|ANTHROPIC_API_KEY"]

  attended {
    sandbox = ""
  }
}

// danger: no sandbox, could be useful for debugging
agent "claude-no-sandbox" {
  type    = "claude"
  command = "claude"
  args    = ["-p", "--output-format", "stream-json", "--verbose"]
  env     = local.claude_env
  required_env = ["CLAUDE_CODE_OAUTH_TOKEN|ANTHROPIC_API_KEY"]
}

// Model, effort and budget variants are profiles (cheap, cheapest, high,
// xhigh below), not agents. An agent may still pin them, never with
// `--model` inside args: attributes can be overridden one at a time and
// `ateam env` can say which file set them.

// claude-isolated: unattended runs use a project-local config dir
// (.ateam/.claude) instead of ~/.claude, for ateam-specific settings and
// auth tokens. config_dir: relative paths resolve from .ateam/, absolute
// paths are used as-is.
agent "claude-isolated" {
  base = "claude"
  unattended {
    config_dir = ".claude"
  }
}

agent "codex" {
  type    = "codex"
  command = "codex"
  // All codex args are passed to `codex exec --json` as subcommand flags
  // (see internal/agent/codex.go). --ask-for-approval is a top-level-only
  // flag with no effect on non-interactive exec, so it's not configured.
  // The runner now substitutes {{exec.prompt_file}} to the archived
  // prompt path; finishing the migration to a fully declarative args
  // list requires updating internal/agent/codex.go to pass the file
  // path instead of the resolved prompt text. Until then this stays
  // empty and the agent appends `req.Prompt` itself.
  //   args = ["--json", "--ask-for-approval", "never", "exec", "--sandbox", "workspace-write", "--skip-git-repo-check", "{{exec.prompt_file}}"]
  args    = []
  required_env = ["OPENAI_API_KEY"]

  // gpt-<version>[-variant] or o<n>[-variant]; see model_pattern on the
  // claude agent for what the check does.
  model_pattern = "^(gpt-[0-9][0-9a-z.-]*|o[0-9]+(-[a-z]+)*)$"
  model_docs    = "https://platform.openai.com/docs/models"

  // On the host codex sandboxes itself; inside a container it must not.
  outside_container {
    args_append = ["--sandbox", "workspace-write", "--skip-git-repo-check"]
  }
  // Without --sandbox, `codex exec` still starts its default read-only
  // sandbox, which cannot start inside an ateam sandbox (Seatbelt does not
  // nest: every command fails with "sandbox_apply: Operation not
  // permitted"). The container or the sandbox is the isolation, as for
  // claude's --dangerously-skip-permissions.
  inside_container {
    args_append = ["--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check"]
  }

  pricing {
    // The codex CLI's own default (first entry of its model list).
    default_model = "gpt-6.1-sol"
    // The tier below gpt-6-astra in the current generation.
    suggested_model = "gpt-6.1-sol"

    // Prices from https://developers.openai.com/api/docs/pricing, standard
    // tier, prompts up to 272K tokens. cached_input_per_mtok is set on every
    // model so cost estimates aren't inflated when the cache is warm — codex
    // sessions hit cache aggressively and EstimateCost is the only cost
    // source for codex (no result-event cost).
    //
    // GPT-6 generation: astra (top), sol, terra, luna (cheapest). The 5.6
    // sol/terra/luna line stays selectable in the CLI during the rollout.
    model "gpt-6-astra" {
      input_per_mtok        = 10.00
      cached_input_per_mtok = 1.00
      output_per_mtok       = 50.00
    }

    model "gpt-6.1-sol" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.10
      output_per_mtok       = 10.00
    }

    model "gpt-6-sol" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.20
      output_per_mtok       = 10.00
    }

    model "gpt-6.1-terra" {
      input_per_mtok        = 1.00
      cached_input_per_mtok = 0.05
      output_per_mtok       = 5.00
    }

    model "gpt-6-luna" {
      input_per_mtok        = 0.10
      cached_input_per_mtok = 0.01
      output_per_mtok       = 0.50
    }

    model "gpt-5.6-sol" {
      input_per_mtok        = 4.00
      cached_input_per_mtok = 0.40
      output_per_mtok       = 20.00
    }

    model "gpt-5.6-terra" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.20
      output_per_mtok       = 12.00
    }

    model "gpt-5.6-luna" {
      input_per_mtok        = 0.20
      cached_input_per_mtok = 0.02
      output_per_mtok       = 1.20
    }

    // Earlier generations still served by the API.
    model "gpt-5.5" {
      input_per_mtok        = 5.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 30.00
    }

    model "gpt-5.4" {
      input_per_mtok        = 2.50
      cached_input_per_mtok = 0.25
      output_per_mtok       = 15.00
    }

    model "gpt-5.4-mini" {
      input_per_mtok        = 0.75
      cached_input_per_mtok = 0.075
      output_per_mtok       = 4.50
    }

    model "gpt-5.4-nano" {
      input_per_mtok        = 0.20
      cached_input_per_mtok = 0.02
      output_per_mtok       = 1.25
    }

    model "gpt-5.3-codex" {
      input_per_mtok        = 1.75
      cached_input_per_mtok = 0.175
      output_per_mtok       = 14.00
    }

    model "gpt-5.2" {
      input_per_mtok        = 1.75
      cached_input_per_mtok = 0.175
      output_per_mtok       = 14.00
    }

    model "gpt-5.1" {
      input_per_mtok        = 1.25
      cached_input_per_mtok = 0.125
      output_per_mtok       = 10.00
    }

    model "gpt-5" {
      input_per_mtok        = 1.25
      cached_input_per_mtok = 0.125
      output_per_mtok       = 10.00
    }

    model "gpt-5-mini" {
      input_per_mtok        = 0.25
      cached_input_per_mtok = 0.025
      output_per_mtok       = 2.00
    }

    model "gpt-5-nano" {
      input_per_mtok        = 0.05
      cached_input_per_mtok = 0.005
      output_per_mtok       = 0.40
    }

    model "gpt-4.1" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 8.00
    }

    model "gpt-4.1-mini" {
      input_per_mtok        = 0.40
      cached_input_per_mtok = 0.10
      output_per_mtok       = 1.60
    }

    model "gpt-4o" {
      input_per_mtok        = 2.50
      cached_input_per_mtok = 1.25
      output_per_mtok       = 10.00
    }

    model "gpt-4o-mini" {
      input_per_mtok        = 0.15
      cached_input_per_mtok = 0.075
      output_per_mtok       = 0.60
    }

    model "o3" {
      input_per_mtok        = 2.00
      cached_input_per_mtok = 0.50
      output_per_mtok       = 8.00
    }
  }
}

// Codex model variants: see the codex-high / codex-xhigh profiles.

// codex-tmux: drives the interactive Codex TUI through tmux so slash commands
// unavailable to `codex exec` can run unattended. Example:
//   ateam exec "/review" --agent codex-tmux
agent "codex-tmux" {
  base    = "codex"
  type    = "codex-tmux"
  command = "codex"
  args    = ["--no-alt-screen", "-s", "workspace-write", "-a", "never", "-c", "check_for_update_on_startup=false", "--disable", "apps", "--disable", "plugins"]
  // model and effort: see the codex-tmux profile.

  start_timeout     = "15s"
  busy_timeout      = "20m"
  quiescence_window = "2s"
  // 300x100 follows oauth-cli-coder's tested choice: long `/review` output
  // wraps at narrower widths and breaks the prompt regex.
  tmux_width        = 300
  tmux_height       = 100

  // Interactive Codex normally reuses ~/.codex auth; don't require
  // OPENAI_API_KEY inherited from the headless codex agent.
  required_env = []

  // The base's outside_container { args_append } adds to the base's args;
  // this agent has its own args, so it does not apply here (same rule as
  // a plain args_append on a base), and nothing needs resetting.
}

agent "mock" {
  type = "builtin"
  required_env = []

  pricing {
    default_model = "mock-default"

    model "mock-default" {
      input_per_mtok  = 1.00
      output_per_mtok = 2.00
    }
  }
}

container "none" {
  type = "none"
}

// docker-oauth: CLAUDE_CODE_OAUTH_TOKEN (claude setup-token, stored with
// ateam secret) or ANTHROPIC_API_KEY, forwarded into the container.
container "docker-oauth" {
  type       = "docker"
  dockerfile = "Dockerfile"
  forward_env = [
    "CLAUDE_CODE_OAUTH_TOKEN",
    "ANTHROPIC_API_KEY",
  ]
}

// docker-api: uses ANTHROPIC_API_KEY only (stateless, no ~/.claude/ needed).
// Pay-per-use but simpler — no session context required.
container "docker-api" {
  type        = "docker"
  dockerfile  = "Dockerfile"
  forward_env = [
    "ANTHROPIC_API_KEY",
  ]
}

// docker: default Docker container, same as docker-oauth.
container "docker" {
  type       = "docker"
  dockerfile = "Dockerfile"
  forward_env = [
    "CLAUDE_CODE_OAUTH_TOKEN",
    "ANTHROPIC_API_KEY",
  ]
}

// Codex has no `latest`-style alias, so its profiles pin the version
// (gpt-6.1-sol is the CLI's own default; `codex` lists the models it
// knows in ~/.codex/models_cache.json). Claude profiles use the bare
// aliases the CLI resolves to the current generation.
profile "default" {
  agent     = "claude"
  container = "none"
}

profile "cheap" {
  agent          = "claude"
  container      = "none"
  model          = "sonnet"
  max_budget_usd = "0.50"
}

profile "cheapest" {
  agent          = "claude"
  container      = "none"
  model          = "haiku"
  max_budget_usd = "0.10"
}

// high: opus with high reasoning effort, for the hardest tasks.
profile "high" {
  agent     = "claude"
  container = "none"
  model     = "opus"
  effort    = "high"
}

// xhigh: opus with xhigh effort. Slow + expensive; reserve for the few
// prompts that need deeper reasoning than high.
profile "xhigh" {
  agent     = "claude"
  container = "none"
  model     = "opus"
  effort    = "xhigh"
}

profile "isolated" {
  agent     = "claude-isolated"
  container = "none"
}

profile "codex" {
  agent     = "codex"
  container = "none"
}

profile "codex-high" {
  agent     = "codex"
  container = "none"
  model     = "gpt-6.1-sol"
  effort    = "high"
}

profile "codex-xhigh" {
  agent     = "codex"
  container = "none"
  model     = "gpt-6.1-sol"
  effort    = "xhigh"
}

profile "codex-tmux" {
  agent     = "codex-tmux"
  container = "none"
  model     = "gpt-6.1-sol"
  effort    = "xhigh"
}

profile "docker" {
  agent     = "claude"
  container = "docker"
}

profile "docker-oauth" {
  agent     = "claude"
  container = "docker-oauth"
}

profile "docker-api" {
  agent     = "claude"
  container = "docker-api"
}

profile "test" {
  agent     = "mock"
  container = "none"
}

// docker-exec: exec into a user-managed container.
// Ateam does NOT build or start the container — use precheck for lifecycle.
// Container name is resolved from: --container-name flag > ateam secret > CONTAINER_NAME env.
// Set per-project: ateam secret CONTAINER_NAME=my-container --scope project
container "docker-exec" {
  type             = "docker-exec"
  docker_container = "{{container.name}}"
  forward_env = [
    "CLAUDE_CODE_OAUTH_TOKEN",
    "ANTHROPIC_API_KEY",
  ]
}

profile "docker-exec" {
  agent     = "claude"
  container = "docker-exec"
}

// Example custom docker-exec with explicit container name and precheck.
// docker_container also accepts `{{container.name}}` (or the legacy
// `{{CONTAINER_NAME}}` alias, deprecated) to defer the resolution to the
// runner-side substitution layer — handy when one container block is
// shared across profiles that bind different container names via
// `ateam secret CONTAINER_NAME=...`.
//   container "my-app" {
//     type             = "docker-exec"
//     docker_container = "my-app-dev"
//     precheck         = ["sh", "docker-precheck.sh"]
//     forward_env      = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"]
//     # Custom exec template (default: "docker exec {{container.name}} {{cmd}}").
//     # {{container.name}} expands to the resolved container; {{cmd}} expands
//     # to the agent command + args at exec time. Legacy ALL_CAPS spellings
//     # {{CONTAINER}} / {{CMD}} are still accepted but deprecated.
//     # exec = "podman exec {{container.name}} {{cmd}}"
//   }
//   profile "my-app" {
//     agent     = "claude"
//     container = "my-app"
//   }

// ---------------------------------------------------------------------
// Project settings. The same file holds them, so one layer can set a
// default (e.g. timeouts or a default_profile in ~/.ateam/ateam.hcl) and
// the project overrides single attributes. `ateam init` writes the
// project block with the name, which is what makes a .ateam/ directory a
// project (~/.ateam never is).
// ---------------------------------------------------------------------

project {
  // name = "myproject"       // set by ateam init; the project's identity
  // default_profile = ""     // profile for every run unless overridden below
  report_max_parallel    = 3
  report_timeout_minutes = 20
  review_timeout_minutes = 20
  code_timeout_minutes   = 120
  verify_timeout_minutes = 30
  exec_timeout_minutes   = 60
  // serve_port = 8080        // fixed port for `ateam serve` (default: random)
}

// Which roles `ateam report` runs by default. A role block can also pin
// a profile for that role: role "project.security" { profile = "docker" }.
role "code.bugs" { status = "on" }
role "code.recent" { status = "on" }
role "code.structure" { status = "on" }
role "critic.engineering" { status = "off" }
role "critic.features" { status = "off" }
role "critic.project" { status = "off" }
role "database.schema" { status = "off" }
role "design.architecture" { status = "on" }
role "docs.external" { status = "on" }
role "docs.followable" { status = "off" }
role "docs.internal" { status = "on" }
role "perf.benchmarks" { status = "off" }
role "perf.optimization" { status = "off" }
role "project.automation" { status = "on" }
role "project.dependencies" { status = "on" }
role "project.discover_cmd" { status = "off" }
role "project.maintenance" { status = "off" }
role "project.production_ready" { status = "off" }
role "project.security" { status = "on" }
role "test.blackbox" { status = "off" }
role "test.gaps" { status = "on" }
role "test.quality" { status = "off" }
role "test.recent" { status = "on" }

// ---------------------------------------------------------------------
// Sandbox backends and composable profiles, for `ateam chat`, `ateam run`
// and `ateam shell`. A profile is a set of saved properties: every
// attribute is optional, `use` merges other profiles in (lists add up, a
// scalar set nearer wins). The filters and domains are enforced by a
// sandbox backend; a launch that cannot enforce them is refused.
//   read_filter  = rules: an include is readable, an exclude is neither
//                  readable nor writable
//   write_filter = rules: an include is writable, an exclude is not
//                  writable (reading is left as it is)
//   backend_defaults = "SOFTWARE VERSION SYSTEM": the filters of the
//                  profile describe what a sandbox does on its own (see
//                  sandbox/nono/native/darwin below)
//   domains = hosts reachable; none closes the network
//   command = saved command for `ateam run`
//   ateam_files = "open" lets the command reach ateam's own files
// A filter is a text in version 2 of the shared filter syntax, one rule
// per line: `include PATH` (or PATH alone), `exclude PATH`, and
// `override include PATH` / `override exclude PATH` to replace the
// opposite rule another profile wrote on exactly that path. A path starts
// with ./ (the folder granted to the launch), ~/ (the home) or / (the
// filesystem). A profile that uses another uses its filters: the closest
// rule decides for a path, and an include and an exclude on one path are
// an error. A path that does not exist is harmless. A rule with a wildcard
// (./**/.env, ./secrets/*.pem) is expanded once at launch: a literal path
// always holds, a wildcard covers what exists at launch.
//
// Four sandbox profiles per backend (nono, ateam-fence):
//   sandbox/BACKEND/native  the sandbox as it comes: ateam adds no file
//                           rule of its own. Not the same under the two:
//                           nono opens its system folders and nothing of
//                           the home; ateam-fence reads everything and
//                           writes nothing. Its rules describe that, and
//                           are not sent to the backend.
//   sandbox/BACKEND         the closed starting point, the same under
//                           both: reading closed by default, nothing
//                           writable, and what a program needs to run.
//                           Start a tuned profile from it.
//   sandbox/BACKEND/project built on it: the granted folder readable and
//                           writable, git's configuration readable,
//                           nothing else of the home. To work in one
//                           project. The agent's own files come from
//                           agent/claude or agent/codex, a toolchain's
//                           from dev/*: --profile
//                           sandbox/nono/project,dev/go. A folder of your
//                           own: --read PATH, --write PATH, or a profile
//                           that uses project and adds the rules.
//   sandbox/BACKEND/open    built on the closed starting point too: the
//                           home readable except secrets and private
//                           files, the granted folder writable.
// A grant written through a symbolic link (~/.claude a link) is held
// where the path really is; where the link's own folder is closed, the
// launch lets a command read the link entry, and only it.
// "Closed by default" is a rule: `exclude /` in the read filter. With it,
// only what a rule includes is readable, and ateam tells the backend so
// (nothing to tell nono, which is closed already; ateam-fence is told to
// deny reading by default). Without it, reading is as the backend leaves
// it. `override include /` above it reopens reading, and is listed like
// any override. Nothing else is added on the way to a backend: the home is
// readable because a read filter includes ~, the granted folder writable
// because a write filter includes ".". An include that changes nothing,
// because nothing above it is excluded, draws a warning at launch.
// ateam's own protections stay in every case: its own files, the places
// of terminal multiplexers, .git/config and .git/hooks where the folder is
// writable.
// When the installed backend is not the version the native rules were
// taken from, a launch, `ateam profile show` and `ateam probe` print a
// warning with both versions. It is never an error.
// ---------------------------------------------------------------------

// nono (https://nono.sh): an OS-level sandbox on the host, no container,
// for attended and unattended runs. macOS only for now.
container "nono" {
  type = "nono"
}

// nono as it comes: ateam adds no file rule. The rules of the two profiles
// it uses describe what nono does with no rule of ateam's.
profile "sandbox/nono/native" {
  container = "nono"
  use       = ["sandbox/nono/native/darwin", "sandbox/nono/native/linux"]
}

// What nono opens and closes on its own, as rules. backend_defaults says
// where they were taken from; such rules are never sent to the backend,
// which does all of it already, and they apply on their system only. They
// are in the combined filters: an override above replaces one, and
// `ateam profile show` lists them.
// Source: nono 0.82.0 on macOS, `nono profile show default --json` for the
// groups and `nono profile groups NAME --json` for each (no sandbox
// started). 49 paths are granted; nono keeps those that exist ("+ 38
// system/group paths" at launch on the machine they were read on). The
// number of "sensitive paths kept blocked" in nono's launch line is not
// a list of its own: it is these 58 blocks plus the excludes of the
// launch, and changes with the profile.
profile "sandbox/nono/native/darwin" {
  backend_defaults = "nono 0.82.0 darwin"
  read_filter      = <<-EOF
    # closed by default: only what follows is readable
    exclude /

    # group system_read_macos
    /bin
    /sbin
    /usr/bin
    /usr/sbin
    /usr/libexec
    /usr/local/bin
    /usr/lib
    /usr/local/lib
    /usr/share
    /System/Library
    /Library
    /Library/Frameworks
    /dev
    /private/var/db/dyld
    /var/db/dyld
    /var/db
    /private/etc/ssl
    /etc/ssl
    /etc
    /private/etc
    /usr/share/zoneinfo
    /usr/share/locale
    /var/db/timezone
    /usr/share/terminfo
    /var
    /private/var
    /private
    /tmp
    /System/Volumes
    /System/Cryptexes
    /Applications
    /cores
    /opt
    /run
    /nix

    # group user_tools
    ~/.local/bin
    ~/.local/share/applications
    ~/.local/share/man
    ~/.local/share/bash-completion
    ~/.local/share/zsh

    # group homebrew_macos
    /opt/homebrew
    /usr/local/Cellar
    /usr/local/opt

    # required groups: blocked whatever a nono profile grants. ateam lifts
    # a block for a path its own rules make readable.
    # group deny_credentials
    exclude ~/.ssh
    exclude ~/.gnupg
    exclude ~/.aws
    exclude ~/.azure
    exclude ~/.config/gcloud
    exclude ~/.gcloud
    exclude ~/.kube
    exclude ~/.docker
    exclude ~/.git-credentials
    exclude ~/.netrc
    exclude ~/.npmrc
    exclude ~/.bunfig.toml
    exclude ~/.config/bun/bunfig.toml
    exclude ~/.vault-token
    exclude ~/.credentials
    exclude ~/.secrets
    exclude ~/.keys
    exclude ~/.pki
    exclude ~/.terraform.d
    exclude ~/.config/op
    # group deny_keychains_macos
    exclude ~/Library/Keychains
    exclude /Library/Keychains
    exclude ~/.password-store
    exclude ~/.1password
    exclude ~/Library/Group Containers/2BUA8C4S2C.com.1password
    exclude ~/Library/Application Support/1Password
    exclude ~/Library/Containers/com.1password.1password
    # group deny_browser_data_macos
    exclude ~/Library/Application Support/Google/Chrome
    exclude ~/Library/Application Support/Chromium
    exclude ~/Library/Application Support/Firefox
    exclude ~/Library/Application Support/Microsoft Edge
    exclude ~/Library/Application Support/Arc
    exclude ~/Library/Application Support/BraveSoftware
    exclude ~/Library/Application Support/Vivaldi
    exclude ~/Library/Application Support/com.operasoftware.Opera
    exclude ~/Library/Safari
    # group deny_macos_private
    exclude ~/Library/Messages
    exclude ~/Library/Mail
    exclude ~/Library/Cookies
    exclude ~/Library/Containers/com.apple.Safari
    exclude ~/Library/Application Support/MobileSync
    # group deny_shell_configs
    exclude ~/.zshrc
    exclude ~/.zprofile
    exclude ~/.zshenv
    exclude ~/.zlogin
    exclude ~/.zlogout
    exclude ~/.bashrc
    exclude ~/.bash_profile
    exclude ~/.bash_login
    exclude ~/.bash_logout
    exclude ~/.profile
    exclude ~/.config/fish
    exclude ~/.env
    exclude ~/.envrc
    # group deny_shell_history
    exclude ~/.bash_history
    exclude ~/.zsh_history
    exclude ~/.history
    exclude ~/.python_history
  EOF
  write_filter     = <<-EOF
    # closed by default: only what follows is writable
    exclude /

    # group system_write_macos
    /private/tmp
    /tmp
    /private/var/folders
    /var/folders
    /dev
    #   $TMPDIR (set per launch: not a rule here)
  EOF
}

// The same for Linux, from the same commands run on macOS: nono lists the
// groups of both systems. Not run on Linux, where ateam does not start
// nono yet.
profile "sandbox/nono/native/linux" {
  backend_defaults = "nono 0.82.0 linux"
  read_filter      = <<-EOF
    # closed by default: only what follows is readable
    exclude /

    # group system_read_linux_core
    /bin
    /sbin
    /usr/bin
    /usr/sbin
    /usr/local/bin
    /lib
    /lib64
    /lib/x86_64-linux-gnu
    /lib/aarch64-linux-gnu
    /usr/lib
    /usr/lib64
    /usr/lib/x86_64-linux-gnu
    /usr/lib/aarch64-linux-gnu
    /usr/local/lib
    /usr/local/lib64
    /etc/resolv.conf
    /run/systemd/resolve
    /etc/hosts
    /etc/nsswitch.conf
    /etc/gai.conf
    /etc/group
    /etc/ssl
    /etc/pki
    /etc/ca-certificates
    /var/lib/ca-certificates
    /etc/crypto-policies
    /etc/fonts
    /etc/ld.so.cache
    /etc/ld.so.conf
    /etc/ld.so.conf.d
    /etc/localtime
    /etc/timezone
    /etc/locale.conf
    /etc/locale.gen
    /etc/alternatives
    /etc/os-release
    /etc/passwd
    /etc/services
    /etc/mime.types
    /etc/manpath.config
    /etc/man_db.conf
    /var/cache/man
    /run/systemd/userdb
    /usr/share
    /usr/share/locale
    /usr/share/locale-langpack
    /usr/share/zoneinfo
    /usr/share/terminfo
    /usr/share/ca-certificates
    /lib/terminfo
    /etc/terminfo
    /dev/null
    /dev/zero
    /dev/random
    /dev/urandom
    /dev/full
    /dev/tty
    /dev/console
    /dev/stdin
    /dev/stdout
    /dev/stderr
    /dev/fd
    /dev/pts
    /proc/self
    /proc/cpuinfo
    /proc/meminfo
    /proc/stat
    /proc/loadavg
    /proc/version
    /proc/filesystems

    # group user_tools
    ~/.local/bin
    ~/.local/share/applications
    ~/.local/share/man
    ~/.local/share/bash-completion
    ~/.local/share/zsh

    # group homebrew_linux
    /home/linuxbrew/.linuxbrew

    # required groups: blocked whatever a nono profile grants. ateam lifts
    # a block for a path its own rules make readable.
    # group deny_credentials
    exclude ~/.ssh
    exclude ~/.gnupg
    exclude ~/.aws
    exclude ~/.azure
    exclude ~/.config/gcloud
    exclude ~/.gcloud
    exclude ~/.kube
    exclude ~/.docker
    exclude ~/.git-credentials
    exclude ~/.netrc
    exclude ~/.npmrc
    exclude ~/.bunfig.toml
    exclude ~/.config/bun/bunfig.toml
    exclude ~/.vault-token
    exclude ~/.credentials
    exclude ~/.secrets
    exclude ~/.keys
    exclude ~/.pki
    exclude ~/.terraform.d
    exclude ~/.config/op
    # group deny_keychains_linux
    exclude ~/.password-store
    exclude ~/.1password
    exclude ~/.op
    exclude ~/.local/share/keyrings
    # group deny_browser_data_linux
    exclude ~/.config/google-chrome
    exclude ~/.config/chromium
    exclude ~/.mozilla/firefox
    exclude ~/.config/microsoft-edge
    exclude ~/.config/BraveSoftware
    exclude ~/.config/vivaldi
    exclude ~/.config/opera
    # group deny_shell_configs
    exclude ~/.zshrc
    exclude ~/.zprofile
    exclude ~/.zshenv
    exclude ~/.zlogin
    exclude ~/.zlogout
    exclude ~/.bashrc
    exclude ~/.bash_profile
    exclude ~/.bash_login
    exclude ~/.bash_logout
    exclude ~/.profile
    exclude ~/.config/fish
    exclude ~/.env
    exclude ~/.envrc
    # group deny_shell_history
    exclude ~/.bash_history
    exclude ~/.zsh_history
    exclude ~/.history
    exclude ~/.python_history
  EOF
  write_filter     = <<-EOF
    # closed by default: only what follows is writable
    exclude /

    # group system_write_linux
    /tmp
    /dev/null
    /dev/zero
    /dev/full
    /dev/tty
    /dev/stdout
    /dev/stderr
    /dev/fd
    /dev/pts
    /proc/self/fd
    #   $TMPDIR (set per launch: not a rule here)
  EOF
}

// The closed starting point: reading closed by default (the rule
// `exclude /`), nothing writable by a rule of ateam's, and what a program
// needs to run, which nono opens on its own (sandbox/nono/native: its
// system paths, and its temporary folders stay writable). nono is closed
// by default already: the rule says so, and is the same line as in
// sandbox/ateam-fence.
profile "sandbox/nono" {
  use         = ["sandbox/nono/native"]
  read_filter = "exclude /"
}

// The minimum a project needs, on the closed starting point: the folder
// granted to the launch readable and writable, and git's configuration
// readable (git stops on a ~/.gitconfig it cannot read). Nothing else of
// the home is readable. The agent's own files come from its profile
// (agent/claude, agent/codex), a toolchain's from dev/*: add them to the
// launch, as with open.
// sandbox/secrets and sandbox/private-files close nothing more here, since
// reading is closed by default. They are used so that a rule added on top
// (--read ~, a wider profile) does not open what they close.
profile "sandbox/nono/project" {
  use         = ["sandbox/nono", "sandbox/secrets", "sandbox/private-files", "tools/ps"]
  read_filter = <<-EOF
    .
    ~/.gitconfig
    ~/.config/git
  EOF
  write_filter = "."
}

// The home readable except secrets and private files, the granted folder
// writable.
profile "sandbox/nono/open" {
  use          = ["sandbox/nono", "sandbox/secrets", "sandbox/private-files", "tools/ps"]
  read_filter  = "~"
  write_filter = "."
}

// ateam-fence: the same kind of sandbox, built into ateam as a library
// from fence (https://github.com/fencesandbox/fence). macOS: no other
// program to install. Linux (experimental): needs bwrap and socat, and the
// sandbox has a localhost of its own. The same profiles apply. ateam
// builds with its fork of fence, which opens a read or a write inside an
// excluded folder; fence keeps a few write refusals of its own (see
// ISOLATION.md).
// strict = true: what ateam-fence does not enforce is an error, not a
// warning.
container "ateam-fence" {
  type = "ateam-fence"
}

// ateam-fence as it comes: ateam adds no file rule.
profile "sandbox/ateam-fence/native" {
  container = "ateam-fence"
  use       = ["sandbox/ateam-fence/native/darwin", "sandbox/ateam-fence/native/linux"]
}

// What the fork of fence opens and closes on its own, as rules (see
// sandbox/nono/native/darwin for what backend_defaults means). Source: the
// code of the fork at the version ateam builds with
// (internal/sandbox/dangerous.go, macos.go). Upstream fence v0.1.67 has
// the same lists: dangerous.go is the same file, and macos.go opens
// reading and the temporary folder with the same lines.
profile "sandbox/ateam-fence/native/darwin" {
  backend_defaults = "fence v0.0.0-20261222132517-c162059933e3 darwin"
  read_filter      = <<-EOF
    # open by default: every file is readable
    /

    # What stays readable once reading is closed by default (an
    # `override exclude /` above this profile, as sandbox/ateam-fence writes):
    # GetDefaultReadablePaths of fence, one list for both systems.
    /bin
    /sbin
    /usr
    /lib
    /lib64
    /etc
    /proc
    /sys
    /dev
    /System
    /Library
    /Applications
    /private/etc
    /private/var/db
    /private/var/run
    /opt
    /run
    /tmp
    /private/tmp
    /usr/local
    /opt/homebrew
    /nix
    /snap
    # and the per-user folder /var/folders/XX/YYY (temporary files and
    # caches; found per launch: not a rule here)
    # tools installed in the home
    ~/{.nvm,.fnm,.volta,.n}
    ~/{.pyenv,.local/pipx}
    ~/{.rbenv,.rvm}
    ~/{.cargo/bin,.rustup}
    ~/{go/bin,.go}
    ~/{.local/bin,bin}
    ~/{.bun/bin,.deno/bin}
  EOF
  write_filter     = <<-EOF
    # closed by default: only what follows is writable
    exclude /

    # GetDefaultWritePaths
    /dev/{stdout,stderr,null,tty,dtracehelper,autofs_nowait}
    /{tmp,private/tmp}/fence
    ~/.npm/_logs
    ~/.fence/debug
    # and the per-user folder /var/folders/XX/YYY, whatever TMPDIR says
    # (found per launch: not a rule here), less its fence-profiles folder,
    # where fence keeps the Seatbelt profiles of running launches

    # refused whatever a profile grants, in the home and at any depth of the
    # folder of the launch (DangerousFiles, DangerousDirectories)
    exclude ~/{.gitconfig,.gitmodules,.bashrc,.bash_profile,.zshrc,.zprofile,.profile,.ripgreprc,.mcp.json}
    exclude ./**/{.gitconfig,.gitmodules,.bashrc,.bash_profile,.zshrc,.zprofile,.profile,.ripgreprc,.mcp.json}
    exclude ./**/{.vscode,.idea}
    exclude ./**/.git/hooks
  EOF
}

// The same on Linux (internal/sandbox/linux.go): the whole filesystem is
// mounted read-only, with a /tmp and a /dev of the sandbox's own. The
// write refusals reach three levels below the folder of the launch there,
// not any depth.
profile "sandbox/ateam-fence/native/linux" {
  backend_defaults = "fence v0.0.0-20261222132517-c162059933e3 linux"
  read_filter      = <<-EOF
    # open by default: every file is readable
    /

    # What stays readable once reading is closed by default (an
    # `override exclude /` above this profile, as sandbox/ateam-fence writes):
    # GetDefaultReadablePaths of fence, one list for both systems.
    /bin
    /sbin
    /usr
    /lib
    /lib64
    /etc
    /proc
    /sys
    /dev
    /System
    /Library
    /Applications
    /private/etc
    /private/var/db
    /private/var/run
    /opt
    /run
    /tmp
    /private/tmp
    /usr/local
    /opt/homebrew
    /nix
    /snap
    # tools installed in the home
    ~/{.nvm,.fnm,.volta,.n}
    ~/{.pyenv,.local/pipx}
    ~/{.rbenv,.rvm}
    ~/{.cargo/bin,.rustup}
    ~/{go/bin,.go}
    ~/{.local/bin,bin}
    ~/{.bun/bin,.deno/bin}
  EOF
  write_filter     = <<-EOF
    # closed by default: only what follows is writable
    exclude /

    # a /tmp and a /dev of the sandbox's own: empty at start, gone at the end
    /tmp
    /dev
    # GetDefaultWritePaths, less what /tmp and /dev hold
    ~/.npm/_logs
    ~/.fence/debug

    # refused whatever a profile grants, in the home and at any depth of the
    # folder of the launch (DangerousFiles, DangerousDirectories)
    exclude ~/{.gitconfig,.gitmodules,.bashrc,.bash_profile,.zshrc,.zprofile,.profile,.ripgreprc,.mcp.json}
    exclude ./**/{.gitconfig,.gitmodules,.bashrc,.bash_profile,.zshrc,.zprofile,.profile,.ripgreprc,.mcp.json}
    exclude ./**/{.vscode,.idea}
    exclude ./**/.git/hooks
  EOF
}

// The closed starting point, the same as sandbox/nono: reading closed by
// default, nothing writable by a rule of ateam's, and what a program needs
// to run, which fence keeps readable on its own once reading is closed
// (the system paths of sandbox/ateam-fence/native). fence reads everything
// as it comes, and its native profile says so with `include /`: the
// override replaces that rule, and ateam then tells fence to deny reading
// by default.
profile "sandbox/ateam-fence" {
  use         = ["sandbox/ateam-fence/native"]
  read_filter = "override exclude /"
}

// The minimum a project needs, on the closed starting point: the folder
// granted to the launch readable and writable, and git's configuration
// readable (git stops on a ~/.gitconfig it cannot read). Nothing else of
// the home is readable. The agent's own files come from its profile
// (agent/claude, agent/codex), a toolchain's from dev/*: add them to the
// launch, as with open.
// sandbox/secrets and sandbox/private-files close nothing more here, since
// reading is closed by default. They are used so that a rule added on top
// (--read ~, a wider profile) does not open what they close.
profile "sandbox/ateam-fence/project" {
  use         = ["sandbox/ateam-fence", "sandbox/secrets", "sandbox/private-files", "tools/ps"]
  read_filter = <<-EOF
    .
    ~/.gitconfig
    ~/.config/git
  EOF
  write_filter = "."
}

// The short name of the default base profile: sandbox/ateam-fence/project
// and nothing more. `--profile sandbox,dev/go`.
profile "sandbox" {
  use = ["sandbox/ateam-fence/project"]
}

profile "sandbox/ateam-fence/open" {
  use          = ["sandbox/ateam-fence", "sandbox/secrets", "sandbox/private-files", "tools/ps"]
  read_filter  = "~"
  write_filter = "."
}

// macOS system services a command may reach, by group: `mac_services`. A
// program asks such a service by name, not through a file or the network
// (the clipboard is read that way), so it has a list of its own. The
// groups: clipboard, disks, authorization, chrome (to start a Chrome, see
// ISOLATION.md). A group no profile of the launch lists is closed under
// both backends.
//
// The clipboard holds what you copied last, a password included: it is
// open for an attended agent only. `ateam chat` adds this profile on its
// own (to paste an image, to copy an answer); run, shell and the
// unattended commands do not. `ateam chat --no-clipboard` keeps it closed
// for one chat; redeclared empty in ~/.ateam/ateam.hcl
// (profile "capability/clipboard" { mac_services = [] }), for every chat.
profile "capability/clipboard" {
  mac_services = ["clipboard"]
}

// Sound: a command that plays or records it (say, afplay, a test that
// beeps). macOS still asks before a terminal records from the microphone.
profile "capability/audio" {
  mac_services = ["audio"]
}

// Speech: say and the speech synthesizers, which are app extensions macOS
// starts outside the sandbox. Sound, the list of voices, what finding and
// starting an extension takes, two system values say reads (whether it
// runs under Rosetta, the boot session's id) and the free space of a
// volume, which ateam-fence refuses.
profile "capability/speech" {
  use             = ["capability/audio"]
  mac_services    = ["speech", "extensions", "preferences"]
  mac_sysctls     = ["sysctl.proc_translated", "kern.bootsessionuuid"]
  mac_system_info = ["vfs.disk-space"]
}

// macOS system values a command may read, by name: `mac_sysctls`. A
// program reads such a value with sysctl, not through a file.
// ateam-fence gives a fixed list (hardware and kernel facts); a tool that
// reads another fails with "Operation not permitted". An entry is a name
// ("kern.hostid"), a prefix ("net.inet.*") or "*". nono gives them all.
// No built-in profile needs one.

// What a tool that reports on the machine asks for: diskutil,
// system_profiler, networksetup. The authorization service is the one a
// command asks to do something as an administrator; macOS then prompts
// you.
profile "desktop/system-info" {
  mac_services = ["disks", "authorization"]
}

// ps on macOS is setuid root, which no sandbox there runs. This entry has
// ateam run it outside the sandbox (OUTSIDE_COMMANDS.md): `ps` typed in a
// sandboxed command then lists every process, as in a plain terminal.
// ateam refuses the options that print the environment of processes (-E,
// -e, e): it holds tokens. macOS only (os): on Linux ps runs in the
// sandbox, and a profile that uses this one gets nothing from it there.
// Used by sandbox/BACKEND/open and
// sandbox/BACKEND/project; a profile built on sandbox/BACKEND adds it
// itself. A launch with it starts a command broker and puts a `ps` first
// in the command's PATH; where the broker's socket path would be too long
// the launch goes on without it and says so.
profile "tools/ps" {
  os               = "macos"
  outside_commands = ["ps * => /bin/ps @ unsandboxed"]
}

// Read-only views of the system's logs, for an agent that debugs its own
// sandbox instead of asking. Opt-in: a profile uses it. One profile per
// system, which a launch on another system leaves out (os).
//
// macOS: `log` refuses to run inside any sandbox, so the view is an
// outside command with no sandbox, and a fixed one: the whole unified log
// holds what other programs write there, tokens included, which ateam's
// masking does not cover. `sandbox-refusals` prints the refusals of the
// last five minutes, one line each: the time, the process, the operation
// and the service, file or socket it was refused. ateam reads the log
// itself for it (a hidden command, which takes no predicate).
// Under ateam-fence, those of this launch's own sandboxes alone (each ends
// with the launch's tag, {{SANDBOX_REFUSAL_TAG}}); under nono, which does
// not tag them, those of every sandbox of the machine, this one's among
// them.
// Linux: not yet (journalctl runs inside a sandbox where the journal is
// readable; its paths are to be checked).
profile "capability/dev-logs" {
  use = ["capability/dev-logs/macos"]
}

profile "capability/dev-logs/macos" {
  os               = "macos"
  outside_commands = ["sandbox-refusals => ateam _sandbox-refusals --tag '{{SANDBOX_REFUSAL_TAG}}' @ unsandboxed"]
}

// Docker's command line, for a command that builds images or runs
// containers (`make test-docker`): the daemon's socket, connectable, and a
// Docker config folder of the sandbox's own. The sockets of the usual
// installs are listed (Colima, Docker Desktop, the system's): one that is
// absent opens nothing, and nono says so with a warning at the launch.
//
// DOCKER_CONFIG points docker at ~/.cache/ateam/docker-config, which ateam
// makes at the launch: the current context of your own config.json and
// nothing else of it, with links to your contexts and plugins (buildx,
// the builder `docker build` uses). Your ~/.docker/config.json stays
// closed: it may hold registry logins, and a credential helper it names
// (Docker Desktop's) cannot run in a sandbox, on which buildx stops. So
// a pull is anonymous here.
// auth.docker.io: with buildx, docker itself asks Docker Hub for the
// token of a pull. Another registry needs its own token host in `domains`.
//
// What it grants is the daemon's access, not one file: a container can
// mount any folder the daemon reaches. Give it to a place of its own, not
// to a whole session (OUTSIDE_COMMANDS.md):
//   outside_commands = ["make test-docker @ current,capability/docker-host-danger"]
// Linux under ateam-fence: any visible socket can be connected to, so this
// profile only makes the sockets visible there.
profile "capability/docker-host-danger" {
  sockets = [
    "~/.colima/default/docker.sock",
    "~/.docker/run/docker.sock",
    "/var/run/docker.sock",
  ]
  env         = ["DOCKER_CONFIG=~/.cache/ateam/docker-config"]
  read_filter = <<-EOF
    ~/.cache/ateam/docker-config
    ~/.docker/contexts
    ~/.docker/cli-plugins
  EOF
  write_filter = "~/.cache/ateam/docker-config/buildx"
  domains      = ["auth.docker.io"]
}

// Docker in a VM of the project's own (ateam vm): a clone of the image
// of vm "docker", made at the first use and kept, whose Docker daemon the
// command reaches (DOCKER_HOST). Unlike capability/docker-host-danger,
// the daemon is not the machine's: a container mounts what the VM sees,
// and the VM, its containers and its builds reach the hosts of the VM's
// domains and of this launch's profile, and no other, by a rule root in the VM cannot change.
//
// Two profiles, so that what the VM sees of this machine is written in
// the name:
//   capability/docker-project   the working folder, writable, at the same
//                               path: `docker run -v "$PWD":...` works,
//                               and ateam-vm-exec starts in the folder.
//                               What is mounted is open to the VM whole,
//                               with what the sandbox closes in it
//                               (.git/hooks, .ateam): ISOLATION.md, "What
//                               a VM sees".
//   capability/docker-no-mounts no folder of this machine: enough for
//                               `docker build` and `docker run` of an
//                               image. `docker run -v "$PWD":...` gets an
//                               empty folder there, with no error.
// More folders and hosts in a profile of your own, whose block adds to
// these and to the definition's (`ateam vm log --blocked` names the hosts
// a build was refused):
//   profile "my-docker" {
//     use = ["capability/docker-no-mounts"]
//     vm "docker" {
//       mounts  = ["./src"]
//       domains = ["ghcr.io"]
//     }
//   }
// For a place:
//   outside_commands = ["make test-docker @ current,capability/docker-project"]
//
// auth.docker.io, for the command itself and not only for the VM: with
// buildx, `docker build` asks Docker Hub for the token of a pull from where
// it is typed. Another registry needs its token host in `domains` of the
// profile, beside its hosts in the vm block.
profile "capability/docker-project" {
  domains = ["auth.docker.io"]
  vm "docker" {
    mounts = ["./:w"]
  }
}

profile "capability/docker-no-mounts" {
  domains = ["auth.docker.io"]
  vm "docker" {}
}

// The working folder readable, nothing writable, no host: to look at a
// code base without changing it, one that is not trusted yet included.
// On the closed starting point: nothing else of the home is readable. An
// unattended run still writes its own folders (the agent's config, the
// run's output) and reaches its agent's API: ateam adds them to every run.
// `ateam profile gen` runs under it (profile "profile-gen").
profile "sandbox/ateam-fence/readonly" {
  use         = ["sandbox/ateam-fence", "sandbox/secrets", "sandbox/private-files"]
  read_filter = "."
}

// The run of `ateam profile gen`: the project read-only, no host but the
// agent's API, the agent's default model at medium effort. Declare a
// profile "profile-gen" in ~/.ateam/ateam.hcl to change it for every run,
// or pass --gen-profile. It must give a sandbox container.
profile "profile-gen" {
  use            = ["sandbox/ateam-fence/readonly"]
  agent          = "claude"
  effort         = "medium"
  max_budget_usd = "3.00"
  // WebFetch would need a host, which the sandbox does not open: disabled
  // so the agent does not spend turns on it. Web search runs on the
  // provider's side.
  agent_extra_args = ["--disallowedTools", "WebFetch"]
}

// The same run with Codex: `ateam profile gen --gen-profile profile-gen/codex`.
// No max_budget_usd: Codex has no spend cap.
profile "profile-gen/codex" {
  use    = ["sandbox/ateam-fence/readonly"]
  agent  = "codex"
  effort = "medium"
  // Web search is off in `codex exec` unless asked for. It runs on
  // OpenAI's side: no host to open. Accepted values (codex-cli 0.163):
  // disabled, cached, indexed, live.
  agent_extra_args = ["-c", "web_search=live"]
}

// What nearly everyone closes: unreadable. To reopen one path, a profile
// that uses this one (or the command line, --read) writes
// `override include PATH`.
profile "sandbox/secrets" {
  read_filter = <<-EOF
    # keys and credentials
    exclude ~/.ssh
    exclude ~/.gnupg
    exclude ~/.aws
    exclude ~/.azure
    exclude ~/.kube
    exclude ~/.netrc
    exclude ~/.git-credentials
    exclude ~/.pypirc
    exclude ~/.gem/credentials
    exclude ~/.cargo/credentials.toml
    exclude ~/.appstoreconnect
    exclude ~/.minisign
    exclude ~/.config/{gh,gcloud,op,agebox,anthropic,borg,plakar,configstore}
    exclude ~/.config/rclone/rclone.conf
    exclude ~/.claude/.credentials.json
    exclude ~/.codex/auth.json
    exclude ~/.gemini
    exclude ~/.copilot
    exclude ~/.local/share/keyrings

    # shell histories: they often hold tokens typed on a command line
    exclude ~/{.bash_history,.zsh_history,.psql_history}

    # macOS app data that holds logins, as wholes: browsers, password
    # managers and every other app's tokens
    exclude ~/Library/{Application Support,Containers,Group Containers,Preferences}
    exclude ~/Library/{Keychains,Cookies,Safari,Accounts}

    # the same kinds of data on Linux
    exclude ~/.mozilla
    exclude ~/.config/{google-chrome,chromium,BraveSoftware,1Password}

    # external and network volumes
    exclude /{Volumes,media,mnt}

    # sockets that control this machine or other workloads. On Linux a
    # sandbox can connect to any Unix socket it can see: the per-user
    # runtime folder holds the session bus (which can start programs
    # outside the sandbox) and the agents' sockets, and the container
    # engines' sockets give root on the machine.
    exclude /run/user
    exclude /{run,var/run}/{docker.sock,containerd,podman,dbus,snapd.socket,snapd-snap.socket,libvirt}

    # the folders where terminal multiplexers keep their control sockets:
    # a command that reaches such a socket types into a terminal outside
    # the sandbox. tmux keeps its sockets under /tmp/tmux-UID, and a
    # session can name any place in its environment (TMUX,
    # HC_TERMINAL_SOCKET, REX_SERVER...): ateam closes those for each
    # launch, on its own. Rex on macOS is under ~/Library/Application
    # Support, closed above. To let a command drive a multiplexer:
    # `override include` of its folder.
    exclude ~/.local/state/herdr-core
    exclude ~/.config/herdr
    exclude ~/.local/state/rex
  EOF
}

// Personal content: unreadable. A personal choice: to set your own list,
// declare a profile "sandbox/private-files" in ~/.ateam/ateam.hcl. Its
// read_filter replaces this one as a whole, for every launch through the
// sandbox profiles. A project that lives under one of these folders still
// works: the folder granted to the launch is a longer path.
profile "sandbox/private-files" {
  read_filter = <<-EOF
    exclude ~/{Documents,Desktop,Downloads}
    exclude ~/{Pictures,Movies,Music}

    # cloud folders
    exclude ~/{Dropbox,.dropbox}
    exclude ~/Library/{CloudStorage,Mobile Documents}

    # mail, messages, calendars
    exclude ~/Library/{Mail,Messages,Calendars}
    exclude ~/Library/Thunderbird
    exclude ~/.thunderbird

    # an editor's session: the text of unsaved files, the files last open
    exclude ~/Library/Application Support/Sublime Text/Local
    exclude ~/.config/sublime-text/Local
  EOF
}

// Claude Code: its own files (it edits them) and its login, which it needs
// to sign in: the keychain on macOS, ~/.claude/.credentials.json on Linux.
// A launch adds agent/<type> for the agent it runs.
// {{agent.config_dir}} is the agent's config_dir in this launch, else
// CLAUDE_CONFIG_DIR, else ~/.claude. {{agent.config_file}} is the
// .claude.json in it, ~/.claude.json for ~/.claude.
profile "agent/claude" {
  // Claude's program: the launcher and the versions it leads to. Under an
  // open home these change nothing and are not sent to the backend; under
  // sandbox/BACKEND/project they are what lets Claude start.
  read_filter = <<-EOF
    ~/.local/bin/claude
    ~/.local/share/claude

    # with another config_dir, read-only: its settings may name files here
    # (hooks, a status line). Writable, a command in the sandbox could
    # change what your own Claude runs outside of it.
    ~/.claude
  EOF
  write_filter = <<-EOF
    {{agent.config_dir}}
    {{agent.config_file}}
    {{agent.config_file}}.lock
    ~/{.cache/claude,.local/state/claude}
    ~/Library/Caches/claude-cli-nodejs

    # sandbox/secrets excludes exactly these paths in its read filter. An
    # include here would be an error: the override opens them, for
    # reading too (Claude refreshes its token there). It reaches
    # sandbox/secrets because the profile of the launch's agent is used
    # above the profiles selected. The launch summary lists it; --exclude
    # closes the path again. In a launch without sandbox/secrets it
    # replaces nothing and says so (a warning), as in `ateam profile show
    # agent/claude`.
    override include ~/Library/Keychains
    override include {{agent.config_dir}}/.credentials.json
  EOF
  // mcp-proxy: the claude.ai connectors. platform.claude.com: the login's
  // tokens; without it Claude does not start right after a login (seen
  // under sandbox/ateam-fence/project, 2026-12-09). downloads and Datadog:
  // Claude asks for them in every session and their refusals filled the
  // log (2026-12-16); going by the names, its updates and its telemetry.
  // Each host by its full name: "claude.ai" covers no subdomain, and a
  // Datadog wildcard would open every one of its sites.
  domains = [
    "api.anthropic.com", "claude.ai", "platform.claude.com", "mcp-proxy.anthropic.com",
    "downloads.claude.ai", "http-intake.logs.us5.datadoghq.com",
  ]
}

// For a command that runs ateam itself inside the sandbox (a shell you
// work in, a supervisor that starts sub-runs): ateam's own files are open
// and writable. The inner ateam sees it is sandboxed and starts no second
// sandbox, so its runs share this one.
profile "agent/ateam" {
  ateam_files = "open"
}

// Codex's program is not listed: where it was looked at it is installed
// under /opt/homebrew, which both backends read. Another install (npm)
// needs a read rule of its folder.
profile "agent/codex" {
  // {{agent.config_dir}}: the agent's config_dir, else CODEX_HOME, else
  // ~/.codex. sandbox/secrets excludes exactly ~/.codex/auth.json. The override
  // opens it, read and write (Codex refreshes its token there), as
  // agent/claude reopens the login keychain.
  write_filter = <<-EOF
    {{agent.config_dir}}
    override include {{agent.config_dir}}/auth.json
  EOF
  domains      = ["api.openai.com", "chatgpt.com", "auth.openai.com"]
}

profile "dev/github" {
  domains = ["github.com", "*.github.com", "*.githubusercontent.com"]
}

profile "dev/go" {
  use = ["dev/github"]
  // GOENV lives under a folder sandbox/secrets closes on macOS
  // (~/.config/go elsewhere). GOPATH: ~/go, for the programs and sources a
  // closed home does not show.
  read_filter = <<-EOF
    ~/Library/Application Support/go
    ~/.config/go
    ~/go
  EOF
  // What a Go build writes outside the project.
  write_filter = <<-EOF
    ~/go/pkg
    ~/{Library/Caches,.cache}/go-build
    ~/{Library/Caches,.cache}/staticcheck
    ~/{Library/Caches,.cache}/golangci-lint
    ~/{Library/Caches,.cache}/gopls
  EOF
  domains = ["proxy.golang.org", "sum.golang.org", "vuln.go.dev", "golang.org", "storage.googleapis.com"]
}

// cargo's registry and git checkouts. cargo's programs and settings and
// rustup's toolchains are read (~/.cargo/credentials.toml stays closed by
// sandbox/secrets).
profile "dev/rust" {
  use          = ["dev/github"]
  read_filter  = "~/{.cargo,.rustup}"
  write_filter = "~/.cargo/{registry,git}"
  domains      = ["crates.io", "index.crates.io", "static.crates.io"]
}

// pip and uv caches. Read: the Pythons and tools uv installs, uv's
// settings, pyenv.
profile "dev/python" {
  read_filter = <<-EOF
    ~/.local/share/uv
    ~/.config/uv
    ~/.pyenv
  EOF
  write_filter = <<-EOF
    ~/{Library/Caches,.cache}/pip
    ~/.cache/uv
  EOF
  domains = ["pypi.org", "files.pythonhosted.org"]
}

// npm, pnpm and bun caches. Read: the Node versions of nvm, bun's and
// pnpm's own folders. ~/.npmrc is not: it may hold a token.
profile "dev/node" {
  use = ["dev/github"]
  read_filter = <<-EOF
    ~/.nvm
    ~/.bun
    ~/Library/pnpm
  EOF
  write_filter = <<-EOF
    ~/.npm
    ~/{Library/pnpm/store,.local/share/pnpm/store,.pnpm-store}
    ~/.bun/install/cache
  EOF
  domains = ["registry.npmjs.org"]
}

// deno's cache. Read: deno's install folder.
profile "dev/deno" {
  read_filter  = "~/.deno"
  write_filter = "~/{Library/Caches,.cache}/deno"
  domains      = ["deno.land", "jsr.io"]
}

profile "dev/all" {
  use = ["dev/go", "dev/rust", "dev/python", "dev/node", "dev/deno"]
}

// Apps for macOS, with Xcode; dev/ios builds on it. macOS only: on Linux
// the launch is refused, xcodebuild is not found.
// xcodebuild runs outside the sandbox (OUTSIDE_COMMANDS.md): it starts
// sandbox-exec itself (script phases, Swift package manifests and
// plugins), which cannot run inside another sandbox, and reaches system
// services a sandbox refuses (the simulators, signing with the keychain).
// What it runs then runs outside too, with your access: the project's
// script phases, package plugins and the tests of `xcodebuild test`,
// which the sandboxed command can edit. Not in dev/all for that reason.
// SwiftPM (swift build, test, run, package) starts sandbox-exec too, and
// fails in a sandbox without --disable-sandbox: ateam adds the flag and
// runs it in a sandbox of its own, with SwiftPM's folders (tools/swiftpm).
// The other tools of Xcode stay in the session's sandbox: swiftc, `xcrun
// xcresulttool`, `swift` with another subcommand.
profile "dev/macos" {
  // What xcodebuild writes outside the project: the products, logs and
  // test results. The crash reports of the apps, a simulator's included.
  read_filter = <<-EOF
    ~/Library/Developer/Xcode/DerivedData
    ~/Library/Logs/DiagnosticReports
  EOF
  outside_commands = [
    "xcodebuild * @ unsandboxed",
    "swift build * => swift build --disable-sandbox @ sandbox/ateam-fence/project,tools/swiftpm",
    "swift test * => swift test --disable-sandbox @ sandbox/ateam-fence/project,tools/swiftpm",
    "swift run * => swift run --disable-sandbox @ sandbox/ateam-fence/project,tools/swiftpm",
    "swift package * => swift package --disable-sandbox @ sandbox/ateam-fence/project,tools/swiftpm",
  ]
}

// SwiftPM's caches and settings, and the hosts of most packages. dev/macos
// runs SwiftPM under it, in a sandbox of its own.
profile "tools/swiftpm" {
  use          = ["dev/github"]
  write_filter = <<-EOF
    ~/Library/Caches/org.swift.swiftpm
    ~/Library/org.swift.swiftpm
  EOF
}

// Apps for iPhone and iPad: dev/macos, the simulators and the devices.
// simctl and devicectl run outside the sandbox: they reach the
// CoreSimulator and CoreDevice services, which a sandbox refuses. The
// other xcrun tools stay in it (`xcrun swiftc` is the real xcrun, in the
// sandbox). `open -a Simulator` shows the simulators' window, which
// `simctl boot` does not.
profile "dev/ios" {
  use = ["dev/macos"]
  // The simulators' devices: an app's files, at the path
  // `xcrun simctl get_app_container` prints.
  read_filter = "~/Library/Developer/CoreSimulator/Devices"
  outside_commands = [
    "xcrun simctl * @ unsandboxed",
    "xcrun devicectl * @ unsandboxed",
    "open -a Simulator @ unsandboxed",
  ]
}

// VMs (ateam vm). A vm block defines a VM: what its image is made of
// (create_template, in the driver's own format: for Lima, a Lima
// template), the hosts reachable while the image is built
// (build_domains), and what every VM made from it sees and reaches
// (mounts, domains, deny_domains, domain_profiles). A profile gives a launch the VM by a
// block of its own, `vm "NAME" {}`, whose lists add to these.
//
// The image is built once, with build_domains as its only network, and
// built again when create_template or build_domains change. A VM of a
// project is a clone of it.
//
// Lima runs the `provision` scripts at every start of a VM, and a VM of
// a project starts with the project's hosts, not the build's: a script
// leaves at once when its work was done (the marker file below).
//
// Redeclare a block in ~/.ateam/ateam.hcl to change it (an attribute
// written there replaces this one), or write a block of your own.
// clone_image names instead a stopped VM of yours to use as the image.
//   idle_stop = "30m"   stop a VM nothing used for that long
//                       (default: "never")
vm "docker" {
  export_docker_socket = true
  build_domains = [
    "archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com",
    "download.docker.com",
  ]
  // The VM also reaches the domains of these profiles, and takes nothing
  // else of them. "current" is the profile of the command that gets the
  // VM: with dev/go in it, a build downloads Go modules. Not the hosts of
  // its agent, nor localhost. To not inherit them, in ~/.ateam/ateam.hcl
  // or a profile file:
  //   vm "docker" { domain_profiles = [] }
  // What the VM needs and the command does not, in a profile:
  //   vm "docker" { domain_profiles = ["dev/node"] }
  // A vm block of your own inherits nothing unless it says so.
  domain_profiles = ["current"]
  // What any `docker build` reaches. Another registry or host of yours:
  // `domains` in the vm block of a profile, which adds to these.
  domains = [
    // Docker Hub: the registry, the token of an anonymous pull, the layers
    "registry-1.docker.io", "auth.docker.io", "production.cloudfront.docker.com",
    // packages of Alpine, Debian and Ubuntu
    "cdn.alpinelinux.org", "dl-cdn.alpinelinux.org",
    "deb.debian.org", "security.debian.org",
    "archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com",
  ]
  create_template = <<-EOF
    minimumLimaVersion: 2.0.0
    base:
    - template:_images/ubuntu-lts
    cpus: 2
    memory: 4GiB
    # A ceiling: the disk grows as it is used.
    disk: 20GiB
    # Docker's own containerd, not Lima's.
    containerd:
      system: false
      user: false
    provision:
    - mode: system
      script: |
        #!/bin/sh
        set -eu
        [ -e /var/lib/ateam/built ] && exit 0
        # The VM's proxy, which Lima wrote there: the only way out.
        set -a; . /etc/environment; set +a
        export DEBIAN_FRONTEND=noninteractive
        apt-get update -q
        # dnsmasq-base, socat, nftables: transparent mode, which ateam
        # starts in every VM. Tools that are told no proxy (a container,
        # a build step) are then carried to the VM's proxy all the same.
        # dnsmasq-base is the program alone: the dnsmasq package would
        # start a service of its own.
        apt-get install -y -q --no-install-recommends ca-certificates curl git make dnsmasq-base socat nftables
        # snapd asks its store for updates for as long as the VM runs,
        # which the VM's proxy refuses and logs each time.
        apt-get purge -y -q snapd >/dev/null 2>&1 || true
        apt-mark hold snapd >/dev/null 2>&1 || true
        # Docker's engine and buildx, from Docker's own repository.
        . /etc/os-release
        install -m 0755 -d /etc/apt/keyrings
        curl -fsSL "https://download.docker.com/linux/$ID/gpg" -o /etc/apt/keyrings/docker.asc
        chmod a+r /etc/apt/keyrings/docker.asc
        echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$ID $VERSION_CODENAME stable" > /etc/apt/sources.list.d/docker.list
        apt-get update -q
        apt-get install -y -q --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin
        # Images and build steps of another CPU than the VM's (docker
        # build --platform linux/amd64 on an arm64 machine, and the
        # reverse): the kernel runs their programs through QEMU's user
        # emulation. The package changed its name between releases.
        if apt-cache show qemu-user-binfmt >/dev/null 2>&1; then
          apt-get install -y -q --no-install-recommends qemu-user qemu-user-binfmt
        else
          apt-get install -y -q --no-install-recommends qemu-user-static binfmt-support
        fi
        apt-get clean
        # The VM's user reaches the daemon's socket, which Lima forwards
        # to this machine.
        usermod -aG docker "{{.User}}"
        systemctl enable --now docker
        mkdir -p /var/lib/ateam
        touch /var/lib/ateam/built
    portForwards:
    - guestSocket: /var/run/docker.sock
      hostSocket: "{{.Dir}}/sock/docker.sock"
  EOF
}

// Supervisor profiles (review, code, the code supervisor itself). Empty
// means the project default_profile, else the "default" profile.
//   supervisor {
//     review_profile          = "high"
//     code_profile            = "cheap"
//     code_supervisor_profile = "high"
//   }

// Extra sandbox grants and container settings for this project.
//   sandbox_extra {
//     allow_write          = ["/path/to/extra/writable/dir"]
//     allow_read           = ["/path/to/extra/readable/dir"]
//     allow_domains        = ["api.example.com"]
//     unsandboxed_commands = ["make:*"]
//   }
//   container_extra {
//     extra_args  = ["--network", "host"]
//     forward_env = ["MY_TOKEN"]
//     env         = { FOO = "bar" }
//   }
