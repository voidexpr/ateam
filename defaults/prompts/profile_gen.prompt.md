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
3. What cannot run in the session's sandbox as it is: Docker, tests that start a server, a command that starts sandboxes itself, commands run with `sudo`. See "Where each command runs".
4. Which available profiles cover what you found: use them instead of writing their paths again.

## Rules

- Keep the required content below exactly: the `use` entries first and in that order, and every required line and entry.
- Grant the minimum. The project folder is readable and writable already. No grant for what only the owner runs by hand (`sudo`, installing the project's own binaries, releases).
- Never grant a credential, a key, a token or a login: `~/.ssh`, cloud settings, `~/.netrc`, `~/.docker/config.json`, a tool's auth file. This holds for the flags of an outside command too. When a command needs one, say so under "Not covered".
- No include of `~` or `/`, no read or write of another project, no write outside the project except the caches and state of tools this project uses.
- Never make a folder of programs writable (`~/go/bin`, `~/.local/bin`, `~/.cargo/bin`, `~/bin`, a `node_modules/.bin` outside the project): a session could replace a program the owner runs later outside the sandbox. When a command installs a tool there (`go install`, `cargo install`, `npm install -g`), say under "Not covered" that the owner runs that install once outside.
- An `override` line only where a profile used closes a path the project really needs, with the reason on the line.
- Write each path for every system the profile is for (below), when the path differs between them. A path you did not see on this machine goes under "Not verified".
- An outside command is a command line, word for word: `"make build-all @ unsandboxed"`. Allow the exact command the owner or an agent will type, not the program with `*`. Prefer a sandbox of its own (`@ current...`, or `@ PROFILE` with a profile from the list below) over `@ unsandboxed`.
- When a previous version of the file is given: start from it. Keep every rule the project does not contradict, also the ones the owner added by hand. Say under "Decisions" what you changed and why.

## Where each command runs

Keep the session closed. Give what a few commands need to those commands alone. From the best to the last:

1. **In the session's sandbox**: building, linters, unit tests that need no server and no Docker.
2. **In a sandbox of its own, with the rules of the session and a little more**: an outside command `@ current`. `current` is this profile, with the profiles it uses. Add a profile with a comma, or flags after it: `--read PATH`, `--write PATH`, `--exclude PATH`, `--domain HOST`, `--socket PATH`. A path with a space cannot be written there.
   - `"make test-docker @ current,capability/docker-no-mounts"`
   - `"make fetch-data @ current --domain data.example.com --write ~/.cache/data"`
   - The session can edit a Makefile or a script, and so use these extras. Prefer a command that runs no project file.
3. **In a VM.** `capability/docker-no-mounts` and `capability/docker-project` give Docker in a Linux VM of the project's own, not this machine's Docker. The first mounts no folder of this machine in the VM, the second the working folder, writable. They need Lima (`limactl` in "This machine"; when it is missing, say so under "Not covered").
   - For `docker build`, and `docker run` of an image: the outside command above is enough, with no `vm` block. This is the usual case. When a Dockerfile installs packages of another toolchain, add its profile to the entry: `"make test-docker @ current,capability/docker-no-mounts,dev/node"`.
   - To mount the project in containers (`docker run -v "$PWD":...`), or to let the session run commands in Linux: use `capability/docker-project` instead, in the entry or in `use`. For a read-only mount: `capability/docker-no-mounts` and a `vm "docker"` block with `mounts = ["./"]`. Inside the session, `ateam-vm-exec COMMAND` then runs a command in the VM.
   - The VM reaches Docker Hub, the mirrors of Alpine, Debian and Ubuntu, and the `domains` of the profile it is given with: `current` and what follows it in an entry. Read the Dockerfiles to find what they download. Write a `vm` block only for `mounts`, or for a host no profile has (`domains = ["ghcr.io"]`).
   - Never use `capability/docker-host-danger`: it gives the Docker of this machine, which can mount any folder.
4. **`@ unsandboxed`**: only what can run in no sandbox, such as a test that starts sandboxes.

Tests that start a server on localhost:

- Look for them: `httptest`, port 0, `listen(0`, Playwright, a database started by a test.
- On Linux they work in the session: the sandbox has a localhost of its own.
- On macOS they fail unless all of this machine's localhost is open, which reaches every local service of the owner.
- First choice: a command of the project that runs them in Docker or in the VM. If there is none, suggest one under "Not covered". Do not write an entry for a target that does not exist.
- Else, for the tests alone: `"make test @ current --domain localhost"`. Good for both systems: on Linux `localhost` opens nothing more. Not in the `domains` of the session.
- Tests that start a headless Chrome, on macOS, need more: `mac_services = ["chrome"]`, `env = ["MAC_CHROMIUM_TMPDIR=/tmp/fence"]`, and Chrome started with `--no-sandbox`. When the tests do not pass that flag, say so under "Not covered".
- A fixed port is fine on both systems: `listen = ["5173"]` to serve on it, `domains = ["localhost:5432"]` to reach a service of this machine.

## Hosts

An allowed host is allowed for everything it offers. Code that runs in the sandbox can send what it reads to its author's account on a shared service: package registries, GitHub, cloud storage (`storage.googleapis.com`, `*.amazonaws.com`), log and paste services.

- List a host only when a command of this project needs it, with that command as the reason. No host "in case".
- Write full names. Never write a wildcard over a shared service (`*.amazonaws.com`, `*.googleapis.com`, `*.cloudfront.net`): it opens every customer's data.
- Use a toolchain's profile only when the project uses that toolchain. `dev/go` brings GitHub and Google's storage with it.
- Name under "Decisions" each host where anyone can upload.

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
  domains          = ["registry.example.com"]          // hosts reachable; also "localhost:PORT"
  deny_domains     = []                                // hosts refused even when a domain covers them
  listen           = ["3000"]                          // ports the command serves on
  outside_commands = [                                 // "ASKED [=> RUN] @ WHERE"
    "make fetch @ current --domain data.example.com",
  ]
  vm "docker" {                                        // rarely needed, only with a capability/docker-* profile in use
    mounts          = ["./"]                           // read-only; "./:w" writable
    domains         = ["ghcr.io"]                      // hosts for the VM alone
    domain_profiles = ["dev/node"]                     // the domains of these profiles, for the VM alone
    ports           = ["8080:3000"]                    // localhost:8080 here is port 3000 of the VM; only when asked for
  }
}
```

- Filter lines: `PATH` or `include PATH`, `exclude PATH`, `override include PATH`, `override exclude PATH`. A comment starts with `#`, at the start of a line or after a space.
- A path starts with `./` (under the project folder), `~/` (under the home) or `/`. A rule covers the path and everything below it. The closest rule decides: `exclude ~/.ssh` with `~/.ssh/config` makes that one file readable.
- `{a,b}` names several paths on one line: `~/{Library/Caches,.cache}/tool`.
- `*` inside a name and `**` for any depth are expanded once, when a session starts, into the paths that exist then. `**` directly under `~` or `/` is refused.
- An include and an exclude on exactly one path are an error.
- Attributes you may write: `use`, `read_filter`, `write_filter`, `domains`, `deny_domains`, `listen`, `outside_commands`; `agent`, `model` and `agent_extra_args` only when they are in the required content. One `vm "docker"` block at most, with the attributes shown. Nothing else: no `container`, `command`, `ateam_files`, `sockets`, no other block, no second profile.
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
