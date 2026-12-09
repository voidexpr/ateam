#!/bin/sh
# Experiment 2: a smolvm machine whose network is an allow list, then a
# real build in it. Finds which hosts `make test-docker` needs and looks at
# the known weakness of the allow list (smolvm issue #2282: the list is
# enforced by address, so another site on the same CDN addresses passes).
#
# Run from the ateam checkout, in a plain terminal:
#   sh plans/vm_docker_experiments/smolvm-allowlist.sh
# A build that fails on a missing host names it. Add it and go on:
#   EXTRA_HOSTS="a.example.com b.example.com" sh plans/vm_docker_experiments/smolvm-allowlist.sh
# Remove afterwards with: smolvm machine delete --name ateam-allow
set -u
NAME=ateam-allow
# Docker Hub (registry, token, the two places its layers are served from),
# Alpine's packages, Go's modules and toolchain, npm.
HOSTS="registry-1.docker.io auth.docker.io production.cloudflare.docker.com
r2.cloudflarestorage.com
dl-cdn.alpinelinux.org
proxy.golang.org sum.golang.org go.dev dl.google.com storage.googleapis.com
registry.npmjs.org"

command -v smolvm >/dev/null || { echo "smolvm is not installed"; exit 1; }

if ! smolvm machine status --name "$NAME" >/dev/null 2>&1; then
  FLAGS=""
  for h in $HOSTS; do FLAGS="$FLAGS --allow-host $h"; done
  # shellcheck disable=SC2086
  smolvm machine create --name "$NAME" --image docker:dind \
    -v /var/lib/docker -v /var/lib/containerd \
    --docker-socket --block-private $FLAGS \
    || { echo "create failed; flags:"; smolvm machine create --help; exit 1; }
  smolvm machine start --name "$NAME" || exit 1
fi
for h in ${EXTRA_HOSTS:-}; do
  echo "adding $h"
  smolvm machine update --name "$NAME" --allow-host "$h" || exit 1
done

SOCK="$(smolvm machine data-dir --name "$NAME")/docker.sock"
export DOCKER_HOST="unix://$SOCK"
for i in 1 2 3 4 5 6 7 8 9 10; do docker info >/dev/null 2>&1 && break; sleep 2; done

echo "== 1. a host that is not on the list (expect: blocked)"
docker run --rm alpine wget -qO- -T 5 https://example.com >/dev/null 2>&1 && echo "example.com REACHED" || echo "example.com blocked"

echo "== 2. a host on the list (expect: reached)"
docker run --rm alpine wget -qO- -T 5 https://proxy.golang.org/ >/dev/null 2>&1 && echo "proxy.golang.org reached" || echo "proxy.golang.org BLOCKED"

echo "== 3. an address by number, no name asked (expect: blocked)"
docker run --rm alpine wget -qO- -T 5 http://1.1.1.1/ >/dev/null 2>&1 && echo "1.1.1.1 REACHED" || echo "1.1.1.1 blocked"

echo "== 4. issue #2282: another site at the address of an allowed host"
# production.cloudflare.docker.com is on Cloudflare. www.cloudflare.com is
# not on the list, and is asked for at that host's address.
IP=$(docker run --rm alpine nslookup production.cloudflare.docker.com 2>/dev/null | awk '/^Address/ && $2 !~ /:53$/ && $2 !~ /:/ {ip=$2} END{print ip}')
echo "address of production.cloudflare.docker.com: ${IP:-not found}"
if [ -n "${IP:-}" ]; then
  docker run --rm curlimages/curl -s -m 8 -o /dev/null -w 'www.cloudflare.com at that address: http %{http_code}\n' \
    --resolve "www.cloudflare.com:443:$IP" https://www.cloudflare.com/ \
    || echo "www.cloudflare.com at that address: no answer"
  echo "(a 2xx or 3xx code: the unlisted site answered, the weakness is real here)"
fi

echo "== 5. the build, with the allow list"
echo "running: make test-docker"
make test-docker
echo "make test-docker: exit $?"
echo "On a host error above: EXTRA_HOSTS=\"the.host\" sh $0"
