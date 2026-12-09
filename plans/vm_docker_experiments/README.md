# Experiments for `plans/feature_vm_docker_capability.md`

Scripts the owner runs in a plain terminal. Each creates a throwaway VM,
prints what it checks with the expected result, and says how to remove
what it made. None is a test of ateam: they find out what a VM tool does.

| Script | What | Ran |
|---|---|---|
| `colima-check.sh` | A second Colima instance with no mount and no port forwarding: what a holder of its Docker socket reaches | macOS, 2026-12-08 |
| `smolvm-check.sh` | The same checks on a smolvm machine, plus an allow list, a privileged container and buildx | macOS, 2026-12-08. Linux: not yet |
| `smolvm-allowlist.sh` | A machine whose network is an allow list, then `make test-docker` in it; the CDN weakness of the list | not yet |
| `smolvm-mount.sh` | A host folder mounted in a machine: read, write, read-only, what is beside it, links | not yet |

## Installing smolvm

smolvm is young and its macOS binaries are not signed (see the plan).

macOS (Apple Silicon):

```bash
brew install smol-machines/tap/smolvm
```

Linux (x86_64 or arm64). It needs KVM:

```bash
ls -l /dev/kvm                      # must exist
sudo usermod -aG kvm "$USER"        # then log out and back in
curl -sSL -o /tmp/smolvm-install.sh https://smolmachines.com/install.sh
less /tmp/smolvm-install.sh         # read it before running it
bash /tmp/smolvm-install.sh
smolvm --version
smolvm machine run --net --image alpine -- echo hello
```

A Linux machine that is itself a VM needs nested virtualization for
`/dev/kvm` to exist.

The scripts also need, on the host: the `docker` command (the client is
enough: the daemon they talk to is the machine's), `python3` and `curl`.
On Debian or Ubuntu the client alone is the package `docker-ce-cli` of
Docker's repository, or `docker.io`, which brings a daemon too.

## On Linux

```bash
sh plans/vm_docker_experiments/smolvm-check.sh
```

The same script as on macOS. What to look at there:

- check 0: a host with its own Docker shows `default`, and must show it
  again after the run;
- check 3: the host's `127.0.0.1` refused from the machine and from a
  container;
- check 6: the allow list;
- then the line it prints at the end, `make test-docker` against the
  machine, from an ateam checkout.

Paste the whole output back: the plan records each result with its
system.
