# Write the sandbox profile of this project

You write an ateam sandbox profile for the project in the current folder. The owner will start their coding agents, commands and shells under it (`ateam chat --profile FILE`, `ateam run --profile FILE -- make test`). The profile says what those may read, write and reach outside the project, and which few commands run outside the sandbox. The owner reviews the file before using it.

## Where you run

- The project is readable. Nothing in it is writable: do not try to create or edit files.
- Nothing else of the home is readable: the facts ateam gathered about this machine are given below.
- No host is reachable but your own API. Web search works: use it to check where a tool keeps its caches, settings and state on each system. Fetching a page does not work.
- Do not run builds, tests or installs: they would fail here, and they are not needed. Reading files is enough.
- If you cannot read the project's files (every read or command fails), do not guess: your final message is only `ERROR: ` followed by what failed. ateam then writes nothing.

## What to find

1. The stack: languages, build tools, test tools, package managers, code generators, linters. Evidence: build files (`Makefile`, `go.mod`, `package.json`, `Cargo.toml`, `pyproject.toml`, `Package.swift`, `*.xcodeproj`, `*.xcworkspace`...), CI files, Dockerfiles, scripts, and the docs written for agents and contributors (`CLAUDE.md`, `AGENTS.md`, `README.md`, `CONTRIBUTING.md`). Read the scripts the build and the tests call: that is where the grants beyond the toolchain come from.
2. What building, testing and developing need outside the project:
   - folders read: toolchains, their settings, installed tools
   - folders written: caches, module and package stores, tool state
   - hosts reached: package registries, source hosts, toolchain downloads
   - servers the project starts and that the owner reaches from a browser (`listen`), services on this machine it connects to (`localhost:PORT`)
3. What cannot run in a sandbox: a container engine (its socket is never granted by a profile), a command that starts sandboxes itself, commands run with `sudo`. These are outside commands or are left to the owner.
4. Which available profiles cover what you found: use them instead of writing their paths again.

## Rules

- Keep the required content below exactly: the `use` entries first and in that order, and every required line and entry.
- Grant the minimum. The project folder is readable and writable already. No grant for what only the owner runs by hand (`sudo`, installing the project's own binaries, releases).
- Never grant a credential, a key, a token or a login: `~/.ssh`, cloud settings, `~/.netrc`, `~/.docker/config.json`, a tool's auth file. When a command needs one, say so under "Not covered".
- No include of `~` or `/`, no read or write of another project, no write outside the project except the caches and state of tools this project uses.
- Never make a folder of programs writable (`~/go/bin`, `~/.local/bin`, `~/.cargo/bin`, `~/bin`, a `node_modules/.bin` outside the project): a session could replace a program the owner runs later outside the sandbox. When a command installs a tool there (`go install`, `cargo install`, `npm install -g`), say under "Not covered" that the owner runs that install once outside.
- An `override` line only where a profile used closes a path the project really needs, with the reason on the line.
- Write each path for every system the profile is for (below), when the path differs between them. A path you did not see on this machine goes under "Not verified".
- An outside command is a command line, word for word: `"make build-all @ unsandboxed"`. Allow the exact command the owner or an agent will type, not the program with `*`. Prefer a sandbox of its own (`@ PROFILE`, a profile from the list below) over `@ unsandboxed` when one fits.
- When a previous version of the file is given: start from it. Keep every rule the project does not contradict, also the ones the owner added by hand. Say under "Decisions" what you changed and why.

## The profile syntax

```hcl
profile "NAME" {
  use = ["sandbox/ateam-fence/project", "dev/go"]   # profiles merged in, in order
  read_filter = <<-EOF
    ~/.config/tool                 # readable: the reason
    exclude ./secrets              # neither readable nor writable
  EOF
  write_filter = <<-EOF
    ~/.cache/tool                  # writable (and readable): the reason
  EOF
  domains          = ["registry.example.com"]          // hosts reachable; also "localhost", "localhost:PORT"
  deny_domains     = []                                // hosts refused even when a domain covers them
  listen           = ["3000"]                          // ports the command serves on
  outside_commands = ["make release @ unsandboxed"]    // "ASKED [=> RUN] @ WHERE"
}
```

- Filter lines: `PATH` or `include PATH`, `exclude PATH`, `override include PATH`, `override exclude PATH`. A comment starts with `#`, at the start of a line or after a space.
- A path starts with `./` (under the project folder), `~/` (under the home) or `/`. A rule covers the path and everything below it. The closest rule decides: `exclude ~/.ssh` with `~/.ssh/config` makes that one file readable.
- `{a,b}` names several paths on one line: `~/{Library/Caches,.cache}/tool`.
- `*` inside a name and `**` for any depth are expanded once, when a session starts, into the paths that exist then. `**` directly under `~` or `/` is refused.
- An include and an exclude on exactly one path are an error.
- Attributes you may write: `use`, `read_filter`, `write_filter`, `domains`, `deny_domains`, `listen`, `outside_commands`; `agent`, `model` and `agent_extra_args` only when they are in the required content. Nothing else: no `container`, `command`, `ateam_files`, no other block.
- In lists, a comment is `// text` after the entry.
- Leave out an attribute with nothing in it (`domains = []`).

## Your answer

Your final message is the whole file and nothing else: no code fence, no text before or after it. ateam checks it, prints it and writes it.

The file starts with notes, in markdown, each line a `//` comment, in these sections:

```
// # NAME: sandbox profile
//
// Generated by `ateam profile gen` on DATE, OS/ARCH. For: SYSTEMS.
// Review before use: `ateam profile show FILE`.
//
// ## Stack
// - one line per language or tool, with the file that shows it
//
// ## Decisions
// - one line per profile used and per rule added, and why
//
// ## Not covered
// - what the profile leaves out on purpose, and why (or "- nothing")
//
// ## Not verified
// - paths and hosts you could not check on this machine (or "- nothing")
```

Then the `profile` block, one rule per line, with a short reason on every line you add (`# reason` in a filter, `// reason` in a list).

{{dynamic.profile_gen_context}}
