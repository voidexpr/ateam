#!/bin/sh
# Runs a command on a copy of this repository, inside the Linux VM of
# ateam's own development (vm "ateam-dev-linux", which mounts the
# repository read-only). From the Mac, in the repository:
#
#   ateam vm exec ateam-dev-linux -- sh scripts/in-linux-vm.sh make test
#
# The copy is on the VM's own disk (~/ateam): a Linux build never
# replaces the Mac's ./ateam, and nothing is written through the shared
# folder. What a build leaves there (the binary, the caches) is kept from
# one run to the next.
set -eu
src=$(cd "$(dirname "$0")/.." && pwd -P)
dst="$HOME/ateam"
mkdir -p "$dst"
# 24: a file went away while it was copied (a session's own files).
rsync -a --delete \
  --exclude /ateam --exclude /build --exclude /.cache --exclude /test_data \
  --exclude /.claude/worktrees --exclude /.ateam/state \
  "$src/" "$dst/" || [ $? -eq 24 ]
cd "$dst"
[ $# -gt 0 ] || { echo "copied to $dst; give a command to run there"; exit 0; }
exec "$@"
