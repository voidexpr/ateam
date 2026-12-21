#!/bin/sh
# Step 5 of the first VM build (its spec is in git history), run for real on Linux:
# `ateam vm up` starts a VM whose network QEMU holds to its proxy, then
# `make test-docker` runs through that VM's Docker.
#
# On Linux, from the checkout:  sh plans/vm_docker_experiments/linux-confined-check.sh
# Needs: limactl 2.2+, qemu-system-<arch>, the docker command, go, make.
# It makes the reference VM docker-ref in ~/.ateam/lima when missing (a
# few minutes, with Lima's own network), and the VM `build5`.
set -eu
[ "$(uname -s)" = Linux ] || { echo "this is the Linux run: start it on the Linux machine"; exit 1; }
cd "$(dirname "$0")/../.."
export LIMA_HOME="$HOME/.ateam/lima"
VM=build5

echo "===== build"
make build >/dev/null
./ateam version 2>/dev/null | head -2 || true

if ! limactl list -q 2>/dev/null | grep -qx docker-ref; then
  echo "===== the reference VM (once)"
  limactl create --name=docker-ref --tty=false --mount-none template:docker-rootful
  limactl start --tty=false docker-ref
  limactl stop docker-ref
fi

echo "===== up, confined"
OUT=$(./ateam vm up "$VM" --from docker-ref \
  --domain registry-1.docker.io --domain auth.docker.io --domain production.cloudfront.docker.com \
  --domain cdn.alpinelinux.org --domain dl-cdn.alpinelinux.org --domain proxy.golang.org \
  --domain storage.googleapis.com --domain registry.npmjs.org) || {
  echo "up failed. The end of Lima's log:"
  tail -8 "$LIMA_HOME/$VM/ha.stderr.log" 2>/dev/null | cut -c1-300
  echo "The proxy's log:"; tail -5 "$HOME/.ateam/state/vm/$VM/logs/proxy.log" 2>/dev/null
  exit 1
}
echo "$OUT"
eval "$OUT"

echo "===== QEMU's network argument, as it runs"
tr '\0' '\n' < "/proc/$(cat "$LIMA_HOME/$VM/qemu.pid")/cmdline" | grep 'id=net0' | sed 's/hostfwd/\n  hostfwd/; s/,restrict/\n  ,restrict/'
echo "===== the proxy's child (expect: confined)"
cat "$HOME/.ateam/state/vm/$VM/proxy.confined"
echo "===== from the VM: this machine's loopback, then the internet, without the proxy (expect: no answer twice)"
(cd "$(mktemp -d)" && exec python3 -m http.server 8766 --bind 127.0.0.1) >/dev/null 2>&1 & SRV=$!
sleep 1
limactl shell --start=false "$VM" -- curl -s -m 5 --noproxy '*' -o /dev/null -w '%{http_code}\n' http://192.168.5.2:8766/ || echo "no answer"
limactl shell --start=false "$VM" -- curl -s -m 5 --noproxy '*' -o /dev/null -w '%{http_code}\n' http://1.1.1.1/ || echo "no answer"
kill "$SRV" 2>/dev/null || true
echo "===== docker"
docker info --format '{{.Name}} {{.ServerVersion}}'

echo "===== make test-docker"
rc=0; make test-docker > "$HOME/.cache/ateam-linux-confined.log" 2>&1 || rc=$?
tail -5 "$HOME/.cache/ateam-linux-confined.log"
echo "make test-docker: exit $rc (full output: $HOME/.cache/ateam-linux-confined.log)"

echo "===== what the VM asked for and was refused"
./ateam vm log "$VM" --blocked | tail -15
echo "===== ls, stop"
./ateam vm ls
./ateam vm stop "$VM"
exit "$rc"
