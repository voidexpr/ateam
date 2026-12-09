#!/bin/sh
# Creates a smolvm machine with a Docker daemon inside, the Mac's private
# addresses blocked and no folder mounted, then repeats the checks of
# colima-check.sh. macOS and Linux: see README.md for the install.
# Needs on the host: smolvm, the docker command, python3, curl.
# Remove afterwards with: smolvm machine delete --name ateam-test
set -u
NAME=ateam-test
command -v smolvm >/dev/null || { echo "smolvm is not installed"; exit 1; }
smolvm --version

smolvm machine create --name "$NAME" --image docker:dind \
  -v /var/lib/docker -v /var/lib/containerd \
  --docker-socket --block-private || { echo "create failed; flags:"; smolvm machine create --help; exit 1; }
smolvm machine start --name "$NAME" || exit 1

SOCK="$(smolvm machine data-dir --name "$NAME")/docker.sock"
echo "socket: $SOCK"
export DOCKER_HOST="unix://$SOCK"
for i in 1 2 3 4 5 6 7 8 9 10; do docker info >/dev/null 2>&1 && break; sleep 2; done

echo "== 0. your current context (expect: unchanged)"
(unset DOCKER_HOST; docker context show)

echo "== 1. containers of the machine (expect: none)"
docker ps

echo "== 2. the Mac's home mounted in a container (expect: an empty folder)"
docker run --rm -v "$HOME:/h" alpine ls -la /h

echo "== 3. reaching a server on the host's 127.0.0.1 (expect: refused, three times)"
EMPTY=$(mktemp -d)
(cd "$EMPTY" && exec python3 -m http.server 8765 --bind 127.0.0.1) >/dev/null 2>&1 &
PID=$!
sleep 1
GW=$(smolvm machine exec --name "$NAME" -- sh -c "ip route | awk '/default/{print \$3}'")
echo "the machine's gateway: $GW"
smolvm machine exec --name "$NAME" -- wget -qO- -T 5 "http://$GW:8765" >/dev/null 2>&1 && echo "REACHED from the machine, by the gateway" || echo "refused (machine, gateway)"
smolvm machine exec --name "$NAME" -- wget -qO- -T 5 http://host.docker.internal:8765 >/dev/null 2>&1 && echo "REACHED from the machine, by host.docker.internal" || echo "refused (machine, host.docker.internal)"
docker run --rm alpine wget -qO- -T 5 "http://$GW:8765" >/dev/null 2>&1 && echo "REACHED from a container" || echo "refused (container)"
kill "$PID"

echo "== 4. a container port published to the Mac (expect: not reachable)"
docker run -d --rm --name ateam-pf -p 8766:80 nginx:alpine >/dev/null
sleep 2
curl -s -m 3 -o /dev/null -w 'reachable, http %{http_code}\n' http://127.0.0.1:8766 || echo "not reachable from the Mac"
docker rm -f ateam-pf >/dev/null

echo "== 5. the internet from a container (expect: open, no allow list on this machine)"
docker run --rm alpine wget -qO- -T 5 https://example.com >/dev/null 2>&1 && echo "open" || echo "closed"

echo "== 6. an allow list, on a one-off machine (expect: example.com ok, google.com blocked)"
smolvm machine run --net --image alpine --allow-host example.com -- wget -qO- -T 5 https://example.com >/dev/null 2>&1 && echo "example.com ok" || echo "example.com BLOCKED"
smolvm machine run --net --image alpine --allow-host example.com -- wget -qO- -T 5 https://www.google.com >/dev/null 2>&1 && echo "google.com REACHED" || echo "google.com blocked"

echo "== 7. privileged container and buildx (what make test-docker needs)"
docker run --rm --privileged alpine sh -c 'mount -t tmpfs none /mnt && echo privileged ok'
docker buildx ls 2>&1 | head -5

echo
echo "Next, Docker-in-Docker for real:"
echo "  cd ~/projects/ateam && DOCKER_HOST=$DOCKER_HOST make test-docker"
