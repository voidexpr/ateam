#!/bin/sh
# Experiment 3: a folder of the host mounted in a smolvm machine, and what
# a container of the machine's Docker can do with it and around it.
# The folders are throwaway ones under ~/.cache.
#
#   sh plans/vm_docker_experiments/smolvm-mount.sh
# Remove afterwards with:
#   smolvm machine delete --name ateam-mount && rm -r ~/.cache/ateam-vm-mount-test
set -u
NAME=ateam-mount
ROOT="$HOME/.cache/ateam-vm-mount-test"
RW="$ROOT/shared/rw"
RO="$ROOT/shared/ro"
PRIVATE="$ROOT/private"

command -v smolvm >/dev/null || { echo "smolvm is not installed"; exit 1; }
mkdir -p "$RW" "$RO" "$PRIVATE"
echo "from the host" > "$RW/hello"
echo "read-only" > "$RO/hello"
echo "not shared" > "$PRIVATE/secret"
ln -sf "$PRIVATE/secret" "$RW/link-out"

# Each folder is mounted at its own path: a container's bind mount names a
# path of the machine, and the same line then works on the host and in it.
smolvm machine create --name "$NAME" --image docker:dind \
  -v /var/lib/docker -v /var/lib/containerd \
  -v "$RW:$RW" -v "$RO:$RO:ro" \
  --docker-socket --block-private \
  || { echo "create failed; flags:"; smolvm machine create --help; exit 1; }
smolvm machine start --name "$NAME" || exit 1

SOCK="$(smolvm machine data-dir --name "$NAME")/docker.sock"
export DOCKER_HOST="unix://$SOCK"
for i in 1 2 3 4 5 6 7 8 9 10; do docker info >/dev/null 2>&1 && break; sleep 2; done

echo "== 1. a container reads the shared folder (expect: from the host)"
docker run --rm -v "$RW:/w" alpine cat /w/hello

echo "== 2. a container writes there; the file on the host (expect: your user)"
docker run --rm -v "$RW:/w" alpine sh -c 'echo "from a container" > /w/from-guest'
ls -ln "$RW/from-guest"; cat "$RW/from-guest"; echo "your uid: $(id -u)"

echo "== 3. the read-only folder (expect: read ok, write refused)"
docker run --rm -v "$RO:/w" alpine sh -c 'cat /w/hello; echo x > /w/new 2>&1 || echo "write refused"'
ls "$RO"

echo "== 4. the folder beside it, not shared (expect: no secret)"
docker run --rm -v "$PRIVATE:/w" alpine ls -la /w
docker run --rm -v "$ROOT:/w" alpine sh -c 'ls -la /w /w/private 2>&1'

echo "== 5. a link of the host that points outside the share (expect: not readable)"
docker run --rm -v "$RW:/w" alpine sh -c 'ls -l /w/link-out; cat /w/link-out 2>&1 || echo "not readable"'

echo "== 6. a link made in a container, as the host sees it"
docker run --rm -v "$RW:/w" alpine ln -sf /etc/hosts /w/link-from-guest
ls -l "$RW/link-from-guest"
echo "(on the host this link points at the host's own /etc/hosts: a program"
echo " of yours that follows links in a shared folder reads what a guest chose)"

echo "== 7. the machine's own root, from a privileged container (expect: the machine, not the host)"
docker run --rm --privileged -v /:/m alpine sh -c 'ls /m; ls /m/Users 2>&1 | head -5'
