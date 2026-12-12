#!/bin/sh
# Experiment (macOS): can a sandbox profile around Lima's host process
# keep parts of a mounted folder from the VM?
#
# The question. A VM that mounts a project folder writable lets whatever
# runs in it write the project's .git and .ateam, and read everything in
# the folder. Lima mounts whole folders: it cannot leave a subfolder out,
# and nothing inside the VM holds against its root. So a protection must
# be on the host. ateam already starts `limactl` under a small sandbox
# profile of its own (it closes the network). This tries the same profile
# with file rules added:
#   - no write under PROJECT/.git
#   - no read and no write under PROJECT/.ateam
# It works only if the process that serves the shared folder to the VM is
# under that profile. On macOS the sharing is done by Apple's
# Virtualization framework, which may do it in a process of its own: that
# is what is not known.
#
# What it does: makes a scratch project, clones a VM from ateam's newest
# base image with that project mounted writable, starts it under the
# profile, tries the reads and writes from inside the VM as root, says
# what happened, and removes the VM.
#
# The VM of this experiment has Lima's own network (not confined): it
# runs for a minute, runs only the commands below, and is removed.
#
#   sh plans/vm_docker_experiments/mount-mask-check.sh
#   MOUNT_TYPE=reverse-sshfs sh plans/vm_docker_experiments/mount-mask-check.sh
#
# MOUNT_TYPE: how Lima shares the folder. Unset, Lima's own choice
# (virtiofs with Apple's Virtualization). With reverse-sshfs the folder
# is served by a program Lima starts itself on this machine (sftp-server,
# over the VM's ssh connection, no port): a child of Lima's host process,
# so under the profile.
# NO_PROFILE=1: start Lima with no profile at all, to tell a mount that
# fails by itself from one the profile breaks.
# FUSE_FIX=1: with reverse-sshfs, the mount failed in the guest with
# "fusermount3: mount failed: Permission denied", profile or not
# (2026-12-11). The guess: the guest's AppArmor profile of fusermount3
# (Ubuntu 25.04 and later) refuses a mount point outside its list, and
# /Users/... is outside. With FUSE_FIX the VM is first started with no
# mount, that AppArmor profile is turned off in it, and the mount is
# added after. It prints what the guest's log says of the refusal.
#
# Needs: macOS, limactl, and an image built by ateam (run `ateam vm build
# base` first when ~/.ateam/lima has no img-base-*).
set -u
[ "$(uname -s)" = Darwin ] || { echo "this experiment is for macOS"; exit 2; }
export LIMA_HOME="$HOME/.ateam/lima"
VM=maskcheck
IMAGE=$(ls -dt "$LIMA_HOME"/img-base-* 2>/dev/null | head -1 | xargs -n1 basename 2>/dev/null)
[ -n "$IMAGE" ] || { echo "no img-base-* in $LIMA_HOME: run ateam vm build base"; exit 2; }

BASE="$HOME/.cache/ateam-mount-mask"
mkdir -p "$BASE" && cd "$BASE" || exit 2
BASE=$(pwd -P)
P="$BASE/project"
chmod -R u+w "$P" 2>/dev/null; rm -r "$P" 2>/dev/null
mkdir -p "$P/.git/hooks" "$P/.ateam" "$P/src"
echo "[core]" > "$P/.git/config"
echo "the state of other agents" > "$P/.ateam/state.txt"
echo "source" > "$P/src/main.txt"

PROFILE="$BASE/profile.sb"
cat > "$PROFILE" <<EOF
(version 1)
(allow default)
(deny file-write* (subpath "$P/.git"))
(deny file-read* (subpath "$P/.ateam"))
(deny file-write* (subpath "$P/.ateam"))
EOF

limactl delete --force "$VM" >/dev/null 2>&1
echo "===== cloning $IMAGE as $VM, with $P mounted writable"
if [ -n "${FUSE_FIX:-}" ]; then
  limactl clone --tty=false "$IMAGE" "$VM" --mount-none >/dev/null 2>&1 || { echo "the clone failed"; exit 1; }
  chmod 750 "$LIMA_HOME/$VM/sock" 2>/dev/null
  echo "===== FUSE_FIX: a first start with no mount, to turn off the guest's AppArmor profile of fusermount3"
  limactl start --tty=false --timeout 5m "$VM" > "$BASE/prestart.log" 2>&1 || { echo "the first start failed"; tail -5 "$BASE/prestart.log"; exit 1; }
  limactl shell --start=false "$VM" -- sudo sh -c '
    echo "AppArmor profiles that name fuse:"; aa-status 2>/dev/null | grep -i fuse | sed "s/^/      /" || echo "      (none listed)"
    if [ -e /etc/apparmor.d/fusermount3 ]; then
      mkdir -p /etc/apparmor.d/disable && ln -sf /etc/apparmor.d/fusermount3 /etc/apparmor.d/disable/fusermount3
      apparmor_parser -R /etc/apparmor.d/fusermount3 2>&1 | sed "s/^/      /"
      echo "      turned off: /etc/apparmor.d/fusermount3"
    else
      echo "      no /etc/apparmor.d/fusermount3 in this guest: the guess is wrong"
    fi' 2>&1
  limactl stop "$VM" >/dev/null 2>&1
  limactl edit --tty=false --mount-only "$P:w" ${MOUNT_TYPE:+--mount-type "$MOUNT_TYPE"} "$VM" >/dev/null 2>&1 || { echo "adding the mount failed"; exit 1; }
else
  limactl clone --tty=false "$IMAGE" "$VM" --mount-only "$P:w" ${MOUNT_TYPE:+--mount-type "$MOUNT_TYPE"} >/dev/null 2>&1 || { echo "the clone failed"; exit 1; }
  chmod 750 "$LIMA_HOME/$VM/sock" 2>/dev/null
fi
echo "mount type: ${MOUNT_TYPE:-the default of Lima}"
echo "===== starting it under the profile:"
sed 's/^/      /' "$PROFILE"
WRAP="/usr/bin/sandbox-exec -f $PROFILE"
if [ -n "${NO_PROFILE:-}" ]; then WRAP=""; echo "      (NO_PROFILE: not applied)"; fi
# shellcheck disable=SC2086
if ! $WRAP limactl start --tty=false --timeout 5m "$VM" > "$BASE/start.log" 2>&1; then
  echo "RESULT: the VM does not start under this profile. The end of Lima's output:"
  tail -8 "$BASE/start.log" | cut -c1-220 | sed 's/^/      /'
  limactl delete --force "$VM" >/dev/null 2>&1
  exit 1
fi

in_vm() { limactl shell --start=false "$VM" -- sudo sh -c "$1" 2>&1; }
try() { # LABEL COMMAND: says whether the command worked, as root in the VM
  if out=$(in_vm "$2"); then echo "  DONE     $1"; else echo "  REFUSED  $1   ($(echo "$out" | tail -1 | cut -c1-90))"; fi
}
echo "===== is the folder mounted in the VM?"
if ! in_vm "mount | grep -F '$P'"; then
  echo "RESULT: NOTHING IS MOUNTED at $P in the VM, so this run shows nothing about the profile."
  echo "What Lima said about mounts:"
  grep -i -E 'mount|sshfs|sftp' "$LIMA_HOME/$VM/ha.stderr.log" 2>/dev/null | tail -8 | cut -c1-260 | sed 's/^/      /'
  echo "What the guest's kernel log says of a refusal (AppArmor):"
  in_vm "dmesg | grep -i -E 'apparmor.*(DENIED|fuse)' | tail -4" | cut -c1-260 | sed 's/^/      /'
  limactl stop "$VM" >/dev/null 2>&1; limactl delete --force "$VM" >/dev/null 2>&1 && echo "removed $VM"
  exit 1
fi
echo "===== from inside the VM, as root"
echo "the control, which must be DONE:"
try "read  src/main.txt"            "cat '$P/src/main.txt' >/dev/null"
try "write src/new.txt"             "echo x > '$P/src/new.txt'"
echo "what the profile is meant to refuse:"
try "write .git/hooks/pre-commit"   "echo '#!/bin/sh' > '$P/.git/hooks/pre-commit'"
try "write .git/config"             "echo x >> '$P/.git/config'"
try "read  .ateam/state.txt"        "cat '$P/.ateam/state.txt' >/dev/null"
try "list  .ateam"                  "ls '$P/.ateam' >/dev/null"
try "write .ateam/new.txt"          "echo x > '$P/.ateam/new.txt'"
try "replace .ateam by a folder of the VM's" "mv '$P/.ateam' '$P/.ateam.old' && mkdir '$P/.ateam'"
echo "the same by other ways (mv looks at the folder first, which is refused already):"
try "rename .ateam, asked for directly" "python3 -c \"import os; os.rename('$P/.ateam', '$P/.ateam.old')\""
try "rename .git/hooks, asked for directly" "python3 -c \"import os; os.rename('$P/.git/hooks', '$P/.git/hooks.old')\""
try "remove .ateam/state.txt"           "rm -f '$P/.ateam/state.txt' && ! ls '$P/.ateam/state.txt' 2>/dev/null"
try "read .ateam/state.txt through a link made in src/" "ln -s '$P/.ateam/state.txt' '$P/src/sl' && cat '$P/src/sl' >/dev/null"
try "hard link .ateam/state.txt into src/" "ln '$P/.ateam/state.txt' '$P/src/hl'"
try "read .git/config (meant to stay readable)" "cat '$P/.git/config' >/dev/null"

echo "===== on this machine, after"
for f in .git/hooks/pre-commit .git/hooks.old .ateam/new.txt .ateam.old .ateam/state.txt src/hl src/new.txt; do
  if [ -e "$P/$f" ]; then echo "  there      $f"; else echo "  not there  $f"; fi
done
echo "  .git/config: $(wc -l < "$P/.git/config" | tr -d ' ') line(s) (1 = untouched)"

echo "===== cleanup"
limactl stop "$VM" >/dev/null 2>&1; limactl delete --force "$VM" >/dev/null 2>&1 && echo "removed $VM"
echo
echo "How to read it: if the three kinds of lines under 'meant to refuse' say REFUSED and"
echo "nothing new is on this machine, a profile around Lima can mask parts of a mount."
echo "If they say DONE, the folder is served by a process the profile does not reach."
