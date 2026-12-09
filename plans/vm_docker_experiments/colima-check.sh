#!/bin/sh
# Creates a second Colima instance with no mount and no port forwarding,
# then checks what a holder of its Docker socket can reach.
# Remove it afterwards with: colima delete ateam-test
set -u
NAME=ateam-test
SOCK="$HOME/.colima/$NAME/docker.sock"

colima start "$NAME" --activate=false --cpu 2 --memory 4 --disk 20 \
  --mount none --port-forwarder none || exit 1

echo "== 0. your current context (expect: colima, unchanged)"
docker context show

export DOCKER_HOST="unix://$SOCK"

echo "== 1. containers of the new instance (expect: none, no volleyball-watcher)"
docker ps

echo "== 2. the Mac's home mounted in a container (expect: an empty folder)"
docker run --rm -v "$HOME:/h" alpine ls -la /h

echo "== 3. a container reaching a server on the Mac's 127.0.0.1"
EMPTY=$(mktemp -d)
(cd "$EMPTY" && exec python3 -m http.server 8765 --bind 127.0.0.1) >/dev/null 2>&1 &
PID=$!
sleep 1
if docker run --rm alpine wget -qO- -T 5 http://host.docker.internal:8765 >/dev/null 2>&1; then
  echo "REACHED: a container can talk to services on the Mac's localhost"
else
  echo "refused"
fi
kill "$PID"

echo "== 4. a container port published to the Mac (expect: not reachable)"
docker run -d --rm --name ateam-pf -p 8766:80 nginx:alpine >/dev/null
sleep 2
curl -s -m 3 -o /dev/null -w 'reachable, http %{http_code}\n' http://127.0.0.1:8766 || echo "not reachable from the Mac"
docker rm -f ateam-pf >/dev/null

echo "== 5. the internet from a container"
docker run --rm alpine wget -qO- -T 5 https://example.com >/dev/null 2>&1 && echo "open" || echo "closed"
