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
| `lima-sandbox-check.sh` | Plain Lima with the VM's host process under a macOS sandbox (DevVM's technique). Step 1: the baseline. Step 2: `sandbox-exec` with one allowed port of the Mac's localhost. Step 3: under `ateam run`. Step 4: step 2 with a filtering proxy (`allow-proxy.py`), and `make test-docker` with `BUILD=1` | macOS, 2026-12-09: steps 1, 2 and 4 pass, `make test-docker` included; step 3 does not start (see the plan) |
| `allow-proxy.py` | The small HTTP proxy step 4 uses: an allow list of hosts and one log line per decision. For experiments only | with step 4 |
| `lima-clone-mount-check.sh` | macOS and Linux. A reference VM cloned into a project VM (time, disk), one folder shared read-only and one writable: what root in the clone and a container can do. On Linux also the clone's network held to one proxy port by QEMU (`restrict=on`, one `guestfwd`), then the checks of step 4, and `make test-docker` with `BUILD=1` | macOS and Linux, 2026-12-09: all pass, `make test-docker` included on Linux |
| `mount-mask-check.sh` | macOS. Can the sandbox profile ateam puts around Lima's host process keep parts of a mounted folder from the VM (no write under `.git`, nothing of `.ateam`)? It holds only if the process that serves the shared folder is under that profile, which is not known. Lima under ateam-fence or nono is another thing, and does not start (2026-12-09) | macOS, 2026-12-11, Lima 2.2.1, `vz`, virtiofs: **the profile masks nothing.** Under `(allow default)` plus three file denies, root in the VM wrote `.git/hooks/pre-commit` and `.git/config`, read and listed `.ateam`, wrote in it and replaced it by a folder of its own; all of it was on the Mac after. So the shared folder is served by a process the profile does not reach (Apple's Virtualization service, not a child of Lima). `MOUNT_TYPE=reverse-sshfs`, same day: **shows nothing yet**: the folder was not mounted in the VM at all (the control read and write failed with "No such file or directory"), so the refusals are not the profile's. Why the mount did not come up is not known; the script now stops and prints Lima's lines about it, and `NO_PROFILE=1` tells whether the profile is the cause. Run again with and without the profile: the same both times, `fusermount3: mount failed: Permission denied` in the guest. reverse-sshfs does not mount with ateam's `base` image as it is. `FUSE_FIX=1` (the guest's AppArmor profile of fusermount3 turned off), same day: **the mount comes up and the profile masks it.** The control passes; every write under `.git` and every read or write under `.ateam` is refused, and nothing of it is on the Mac after. So: with reverse-sshfs the folder is served by a child of Lima's process, which the profile reaches. Run again with more ways (a rename asked for directly, a removal, a read through a link, a hard link out): all refused, nothing on the Mac after |
| `linux-confined-check.sh` | Linux. Not an experiment: the real run of step 5 of the build spec. `ateam vm up` starts a VM confined by QEMU, QEMU's command line is shown, the VM is tried without its proxy, then `make test-docker` runs through it | Linux, 2026-12-10: all pass; the proxy's child was not confined (a cgo build), fixed after |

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

## Lima on Linux

```bash
# Debian or Ubuntu; /dev/kvm must exist and be yours (group kvm)
sudo apt-get install -y qemu-system qemu-utils netcat-openbsd python3 curl
# Lima: https://lima-vm.io/docs/installation/ (a release archive unpacked under /usr/local)
# the docker command: the package docker-ce-cli of Docker's repository, or docker.io
limactl --version && sh plans/vm_docker_experiments/lima-clone-mount-check.sh
```

## smolvm on Linux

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
