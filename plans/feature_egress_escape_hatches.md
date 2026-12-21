# Ways out of the sandbox that an allowed host leaves

Written 2026-12-16 with the owner. **A list of known holes and a plan:
nothing here is built.**

## The problem

A profile's `domains` is a list of host names. The proxy sees which host a
connection goes to. The rest is encrypted, so it does not see the path, the
account or the content. An allowed host is therefore allowed for
everything it offers, to everyone who has an account there.

Most hosts a project needs are shared services. Whoever controls the code
that runs (a package taken over, a prompt injection) can have an account
on them, and send there what the sandbox can read.

Two things follow:

- A list of hosts stops accidents, and code that calls a server of its
  own. It does not stop a determined attacker who uses a listed host.
- Sandboxing is patching holes one at a time, and one opening made for
  convenience can undo the rest. An attacker used to need patience to
  find it. A model does not tire. So a hole counts as found.

Packages are the main way in today, and the registries are also a way
out. That is why they come first below.

## Known ways out, by host

From the built-in profiles and the VM `docker`, 2026-12-16. "Way out" is
reasoned from what each service does. None was tried.

| Host | Opened by | Needed for | Way out |
|---|---|---|---|
| `storage.googleapis.com` | `dev/go`. The vm `docker` gets the hosts of the profile that uses it (`domain_profiles`), so this one for a Go project | Files of large Go modules (the Go proxy redirects to `/proxy-golang-org-prod/`) | Upload to any bucket of any Google Cloud customer |
| `registry.npmjs.org` | `dev/node` | Download packages | Publish a package with the attacker's token |
| `crates.io` | `dev/rust` | API, downloads | Publish a crate with the attacker's token |
| `jsr.io` | `dev/deno` | Download packages | Publish with the attacker's token |
| `registry-1.docker.io`, `auth.docker.io` | vm `docker`; `auth` also for the command | Pull images | Push an image to the attacker's account |
| `github.com`, `*.github.com`, `*.githubusercontent.com` | `dev/github`, and `dev/go` through it | Clone, releases, API | Push to a repository, a gist, an issue, with the attacker's token |
| `api.anthropic.com`, `api.openai.com` | `agent/claude`, `agent/codex` | The agent | Calls with the attacker's key: the content shows in their account |
| `claude.ai`, `chatgpt.com` | the same | Login, connectors | The same, with the attacker's session |
| `mcp-proxy.anthropic.com` | `agent/claude` | The connectors of claude.ai | What the user's own connectors can do: send mail, write documents |
| `http-intake.logs.us5.datadoghq.com` | `agent/claude` | Claude's telemetry; its refusals only filled the log | Logs sent to any Datadog customer of that region, with their key |
| `proxy.golang.org`, `sum.golang.org`, `pypi.org`, `index.crates.io`, package mirrors of Linux | `dev/*`; the mirrors in the vm `docker` | Download | No upload known. A request's path can still carry a little data: the Go proxy fetches a module of any name, so the attacker's server sees the name |

Not a host, but the same kind of hole:

- **The agent's own answer.** What the agent reads goes to its provider.
  That is accepted: it is how it works.
- **Names.** A lookup of `SECRET.attacker.example` carries data. Our proxy
  resolves allowed names only. Not checked: what a sandboxed command can
  ask the system's resolver on macOS, without the proxy.
- **Files written for later**: a script, a test or a Makefile that the user
  runs outside the sandbox (ISOLATION.md).
- **An outside command** with more rights, whose files the session can edit
  (OUTSIDE_COMMANDS.md).
- **Other services on this machine's localhost**, when all of it is open
  (`feature_sandbox_tests_random_port.md`).

## Ways in, through the same hosts

A package that is installed runs code: an npm `postinstall` script, a
Python `setup.py`, a Rust `build.rs`, and any package once it is imported.
The sandbox limits what that code reaches, not whether it runs.

## What to build

### 1. Rules on requests, not only on hosts

Allow `GET` on some paths of a host, and nothing else. `internal/vmproxy`
has the two pieces: rules that narrow a host to methods and paths
(`request.go`, `hostRules.byRequest`), and the decryption they need, with a
certificate authority (CA) of its own. A host with such a rule that cannot
be decrypted is refused, not let through. ateam uses none of it yet.

To solve:

- **The programs must trust our CA.** In the sandbox: variables (`SSL_CERT_FILE`,
  `NODE_EXTRA_CA_CERTS`, `PIP_CERT`, `CARGO_HTTP_CAINFO`...). Go on macOS
  asks the system's keychain and ignores `SSL_CERT_FILE` (to check). In a
  VM: its certificate store. In a container or a `docker build`: the hard
  part, since its files come from the image.
- **The CA's key** must not be readable by any sandboxed command: whoever
  has it can impersonate any host to a program that trusts it.
- **Programs that pin certificates** cannot be decrypted.
- How a profile says it. A sketch: `domains = ["GET storage.googleapis.com/proxy-golang-org-prod/*"]`.

### 2. A module per package manager

Built on 1. A module knows one registry's protocol, so a profile says
`npm` and not a list of hosts and paths. Each one:

- lets through downloads and metadata, and refuses publishing, login and
  account calls;
- removes credentials from a request, so that an attacker's token is of no use;
- can apply rules a list of hosts cannot: only packages of the lock file,
  none published in the last N days, none on a list of known bad versions;
- logs package names and versions: a record of what came in.

| Order | Module | Allows | Closes |
|---|---|---|---|
| 1 | Go | `proxy.golang.org`, `sum.golang.org`, `GET` in the one Google bucket | `storage.googleapis.com` as a whole |
| 2 | npm | `GET` of packages, the audit call | publish, login |
| 3 | PyPI | `GET` on the index and the files | little to close; the rules on age and lock file |
| 4 | Docker Hub | `GET` and `HEAD` on manifests and blobs | push |
| 5 | crates.io, jsr.io | `GET` | publish |
| 6 | GitHub | `GET`, and the `POST` a clone needs (`git-upload-pack`), by repository | push, gists, the API |

Go is first: the smallest, and it closes the widest hole.

**Another shape: a local mirror.** Point the tool at the module by its own
setting (`GOPROXY`, `npm_config_registry`, `PIP_INDEX_URL`) at an address of
ateam's. Nothing is decrypted and no CA is trusted, which also solves
containers. Costs: an address the sandbox can reach that other sandboxes
cannot use (a password, as for the proxy), a lock file that holds full
addresses (npm's does), a tool that ignores the setting (it is refused, so
it fails safely). **Look at this before 1:** it may be enough for every
package manager and leave decryption for GitHub and the APIs.

### 3. Less to take

Whatever is open, what cannot be read cannot leave.

- Run code and tests in the VM, with the project mounted and nothing else.
  The VM has no keychain, no home, no login of the user's.
- Prefer `sandbox/BACKEND/project` (closed home) to `open`.
- Keep credentials out of both: a secret put in by the proxy, for one host,
  that the command never sees (later work, `feature_vm_remaining_work.md`).

### 4. See it

- Warn in `profile show` about a host on the table above: "anyone can
  upload here". One line, not a warning at each launch.
- Log the bytes sent to each host. A large upload to a registry is a signal.

## Direction (owner, 2026-12-16)

- These holes are documented now and closed in later work, by finer
  filtering in the proxy. The package managers first.
- Until then, more of the coding and the testing moves to VMs. A VM does
  not close these ways out. It leaves less to take.

## Open questions

1. The local mirror or decryption, for the package managers?
2. Should the rules on packages (age, lock file) be on by default?
3. Does macOS let a sandboxed command look up any name without our proxy?
4. Is the Datadog host worth opening? Claude's telemetry can perhaps be
   turned off instead (`DISABLE_TELEMETRY`, not checked).
