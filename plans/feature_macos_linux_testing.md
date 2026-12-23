# Testing ateam on Linux from a Mac

Started 2026-12-22. The goal: the agent that works on ateam on the owner's
Mac runs the Linux tests itself, in a Linux VM that ateam gives it, and
fixes what they find. Until now Linux was checked by the owner on another
machine (`meerdog`), after the fact.

This file tracks what works there, what does not yet, and what to do next.
The VM itself is ateam's own feature: its state is in
`plans/feature_vm_remaining_work.md` (1.7 has the first record of this).

## The set-up

- **The VM**: `vm "ateam-dev-linux"`, and the profile `ateam-dev-macos`
  that gives it to a launch. Both are in the owner's
  `~/.ateam/profiles/ateam-dev.hcl`, not in the repository.
  - Ubuntu LTS (Linux 7.0, arm64), 4 CPUs, 8 GiB, a disk of 40 GiB at most.
  - Installed by its template: Go 1.27.5, gcc (the race detector),
    bubblewrap, tmux, rsync, git, make, and `dnsmasq-base`, `socat`,
    `nftables` for transparent mode.
  - Ubuntu's AppArmor restriction of unprivileged user namespaces is
    turned off in it, so that bubblewrap runs as a plain user.
  - Hosts: Ubuntu's mirrors, `vuln.go.dev`, the hosts of `dev/go`,
    `example.com` and `whois.iana.org:43` (the probes' own). While its
    image is built: `go.dev` and `dl.google.com` too.
  - The repository is mounted **read-only**.
- **Making it**: `ateam run --profile ateam-dev-macos -- true`, once
  (minutes). The same command applies a changed list of hosts to the
  running VM, with no restart.
- **Running a command in it**:
  `ateam vm exec ateam-dev-linux -- sh scripts/in-linux-vm.sh make test`
  - `scripts/in-linux-vm.sh` copies the repository to the VM's own disk
    (`~/ateam`) and runs the command there. A Linux build never replaces
    the Mac's `./ateam`, and nothing is written through the shared folder.
  - What a build leaves in the copy (the binary, the caches) is kept from
    one run to the next.

### What the agent must know to use it

- From a Claude Code session, a command leaves the session's sandbox only
  when it **starts with `ateam`** and holds **no `|`, `;`, `&&` or `>`
  anywhere, even inside quotes**. Otherwise it runs inside the sandbox,
  where Lima does not see its own processes, and the answer is "the VM is
  Broken". It is not: write the shell line in a script the VM can read
  (under the repository, for instance `.cache/`), and run that.
- The copy is of the main checkout as it is on disk, uncommitted changes
  included. A worktree is not what the VM mounts.
- The installed `ateam` is a link to the repository's `./ateam`: `make
  build` on the Mac changes what the next `ateam vm exec` runs.

## What works (2026-12-23; the last column says at which commit)

| Target | In the VM | Note | At |
|---|---|---|---|
| `make test` | passes | | e36f5f5 |
| `make run-ci` | passes | the race detector, lint, vuln, deadcode | 190cdf9 |
| `make test-sandbox-ateam-fence` | passes, every suite | as a plain user: the first such run. `make test-sandbox-docker` runs these as root in a container | e36f5f5 |

Since e36f5f5 a review and a simplify pass changed the proxy's upstream
code and the VM start (0684dcd, 508bbf2). Nothing was run in the VM with
them: that is the first of the next steps.

## What it found

Each was found by the first run of its kind in the VM.

1. **Tests that counted on the machine** (fixed, 190cdf9).
   - Five proxy tests took `.test` names as never resolving. In a VM of
     ateam's every name resolves, to the address of transparent mode.
   - A launch test needed a real `claude` on the PATH.
2. **A sandbox had no network when ateam itself was behind a proxy**
   (fixed, e36f5f5). ateam's sandbox proxy connected directly. Inside a VM
   of ateam's, or behind a company's proxy, nothing was reached. ateam's
   proxies now take `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` of their own
   environment as upstream (`VM_DOCKER_PROXY_DESIGN.md`, section 15).
3. **A test opened ssh on a code host** (changed, bb4ca87): the probe of a
   port that is not HTTP used `github.com:22`. It uses `whois.iana.org:43`
   now.

## What does not work yet

| What | Why | To do |
|---|---|---|
| An agent in the VM (`make test-sandbox-live`, the agent probes that are "not judged", `ateam chat` or `exec` on Linux) | No agent CLI in the VM, and none logged in | Install `claude` (and `codex`) in the image, and give the VM a login: see below |
| `make test-docker` | No Docker in the VM | Add Docker to the template, as the built-in `vm "docker"` does, and Docker Hub's hosts |
| `make test-vm` on Linux | Needs Lima and QEMU with KVM inside the VM, so a VM in a VM | The Mac's chip (M3) has nested virtualization, and Lima has a setting for it. Not tried |
| `make test-sandbox-nono` on Linux | nono is not installed in the VM | To check first: whether nono has a Linux build that is wanted here |
| `make test-cli`, `make test-probe` | Not run yet | Run them |
| x86-64 | The VM is arm64, as the Mac | Not planned: `meerdog` is x86-64 |

### An agent logged in, in the VM (the owner's point, 2026-12-23)

The largest gap. Without it nothing that starts a real agent is tested on
Linux. To decide with the owner before building:

- **Which login.** A token stored for unattended use
  (`ateam secret CLAUDE_CODE_OAUTH_TOKEN`), or an interactive login done
  once in the VM (`ateam login`), or the Mac's login shared into the VM.
  The VM is a place an agent runs commands in: whatever is put there, the
  agent can read.
- **Where it lives.** In the VM's own disk (lost with `ateam vm rm`, kept
  across restarts), not in the image (an image is cloned).
- **The hosts** the agent's CLI and its API need, for the VM's list.
- **How the CLI is installed**, and kept up to date: it changes weekly.
- **Cost**: these runs call the API (a cheap model, a few cents a run).

## Open questions

- `make test-vm` uses an ateam home of its own; the Linux VM uses the
  owner's. Should the dev VM be made by a target of the Makefile, from a
  definition kept in the repository, so that any developer has it?
- Should `scripts/in-linux-vm.sh` take a worktree, so that a branch is
  tested before it is merged?
- Whether a second, x86-64 VM by emulation is worth its slowness.

## Next steps (proposed, not started)

1. In the VM, at the current commit: `make run-ci` and
   `make test-sandbox-ateam-fence` again (the upstream code changed since
   they passed), then `make test-cli` and `make test-probe` for the first
   time. No change of the VM needed.
2. Docker in the VM, then `make test-docker` there.
3. The agent's login in the VM: decide the questions above, then
   `make test-sandbox-live` on Linux.
4. Nested Lima, for `make test-vm` on Linux. The one that replaces
   `meerdog` for arm64, and the least sure to work.
5. Move the VM's definition into the repository, with a Makefile target.
