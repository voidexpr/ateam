#!/bin/sh
# Fact finding: plain Lima, with the host process of the VM confined by a
# macOS sandbox, which is how DevVM holds a VM's network. macOS only.
#
#   sh plans/vm_docker_experiments/lima-sandbox-check.sh        # steps 1 and 2
#   sh plans/vm_docker_experiments/lima-sandbox-check.sh 3      # step 3, after them
#   sh plans/vm_docker_experiments/lima-sandbox-check.sh 4      # step 4, after step 1
#   BUILD=1 sh plans/vm_docker_experiments/lima-sandbox-check.sh 4   # and make test-docker
#   sh plans/vm_docker_experiments/lima-sandbox-check.sh clean  # remove everything
#
# Step 1: a Lima VM with Docker, started the normal way. The baseline.
# Step 2: the same VM started under sandbox-exec with DevVM's kind of
#         profile: no network for Lima's host process but its own ssh port,
#         its own sockets and ONE port of the Mac's localhost.
# Step 3: the same VM started under `ateam run`, under each backend, with
#         one allowed host. Expected to need work: it shows what is refused.
# Step 4: step 2's sandbox with a filtering proxy on the allowed port
#         (allow-proxy.py, an allow list and a log): the VM, Docker's
#         daemon and its containers reach the listed hosts through it and
#         nothing else. With BUILD=1, `make test-docker` in that VM, and
#         the proxy's log says which hosts the build asked for.
#
# It uses a Lima home of its own, ~/.ateam-lima, so your Colima and Lima
# VMs are not touched. The first start downloads an Ubuntu image and
# installs Docker in it: a few minutes.
set -u
export LIMA_HOME="$HOME/.ateam-lima"
NAME=ateam-test
DIR="$LIMA_HOME/$NAME"
SOCK="$DIR/sock/docker.sock"
OPEN_PORT=8765    # the one port of the Mac's localhost the sandbox allows
CLOSED_PORT=8766  # a port it does not
SSH_PORT=60906    # Lima's ssh port for this VM, fixed: by itself Lima
                  # takes another one at each start, and the profile names it
STEP="${1:-12}"

command -v limactl >/dev/null || { echo "limactl is not installed (brew install lima)"; exit 1; }
limactl --version

if [ "$STEP" = clean ]; then
  limactl stop -f "$NAME" 2>/dev/null
  limactl delete -f "$NAME" 2>/dev/null
  rm -rf "$LIMA_HOME" "$HOME/.cache/ateam-lima-work"
  echo "removed $LIMA_HOME"
  exit 0
fi

# The VM's ssh port is set once, while it is stopped.
fix_ssh_port() {
  grep -q "localPort: $SSH_PORT" "$DIR/lima.yaml" 2>/dev/null && return 0
  limactl edit --tty=false --set ".ssh.localPort = $SSH_PORT" "$NAME"
}

servers_start() {
  EMPTY=$(mktemp -d)
  (cd "$EMPTY" && exec python3 -m http.server "$OPEN_PORT" --bind 127.0.0.1) >/dev/null 2>&1 &
  PID1=$!
  (cd "$EMPTY" && exec python3 -m http.server "$CLOSED_PORT" --bind 127.0.0.1) >/dev/null 2>&1 &
  PID2=$!
  sleep 1
}
servers_stop() { kill "$PID1" "$PID2" 2>/dev/null; }

# in_vm URL: fetch a URL from the VM itself, print the http code or "no answer"
in_vm() {
  limactl shell --start=false "$NAME" -- curl -s -m 6 -o /dev/null -w '%{http_code}' "$1" 2>/dev/null || printf 'no answer'
}

checks() {
  echo "--- docker through the host socket"
  if DOCKER_HOST="unix://$SOCK" docker ps >/dev/null 2>&1; then echo "docker ps: ok"; else echo "docker ps: FAILED"; fi
  servers_start
  echo "--- the Mac's localhost, from the VM (192.168.5.2 is the Mac as Lima shows it)"
  echo "port $OPEN_PORT: $(in_vm "http://192.168.5.2:$OPEN_PORT/")"
  echo "port $CLOSED_PORT: $(in_vm "http://192.168.5.2:$CLOSED_PORT/")"
  echo "--- the Mac's localhost, from a container"
  DOCKER_HOST="unix://$SOCK" docker run --rm alpine wget -qO- -T 6 "http://host.docker.internal:$CLOSED_PORT/" >/dev/null 2>&1 \
    && echo "port $CLOSED_PORT: REACHED" || echo "port $CLOSED_PORT: refused (or the image could not be pulled)"
  servers_stop
  echo "--- the internet, from the VM"
  echo "https://example.com: $(in_vm https://example.com/)"
  echo "https://www.google.com: $(in_vm https://www.google.com/)"
}

sandbox_log() {
  echo "--- what the macOS sandbox refused to Lima in the last 3 minutes (first 25 lines)"
  log show --last 3m --style compact --predicate 'sender == "Sandbox" AND (eventMessage CONTAINS "limactl" OR eventMessage CONTAINS "ssh")' 2>/dev/null \
    | grep -i deny | sed 's/^.*Sandbox: //' | sort | uniq -c | sort -rn | head -25
}

case "$STEP" in *1*)
  echo "===== Step 1: Lima as it comes (baseline)"
  if [ ! -d "$DIR" ]; then
    limactl create --name="$NAME" --tty=false --vm-type=vz --mount-none \
      --cpus=2 --memory=4 --disk=20 template:docker-rootful || exit 1
  fi
  fix_ssh_port || exit 1
  limactl start --tty=false --timeout 5m "$NAME" || exit 1
  echo "network of the VM in its config:"; grep -n -A3 '^networks' "$DIR/lima.yaml" || echo "(none: Lima's default user network)"
  checks
  echo "expected: docker ok, both ports 200, the container REACHED, both sites 200"
  limactl stop "$NAME"
;; esac

case "$STEP" in *2*)
  echo
  echo "===== Step 2: Lima's host process under sandbox-exec (DevVM's technique)"
  fix_ssh_port || exit 1
  SSHPORT=$SSH_PORT
  PROFILE="$LIMA_HOME/_sandbox.sb"
  REAL_DIR=$(cd "$DIR" && pwd -P)
  cat > "$PROFILE" <<EOF
(version 1)
(allow default)
(deny network-outbound)
(allow network-outbound (remote unix-socket (subpath "$REAL_DIR")))
(deny mach-lookup (global-name "com.apple.dnssd.service"))
(allow network-outbound (remote ip "localhost:$SSHPORT"))
(allow network-outbound (remote ip "localhost:$OPEN_PORT"))
EOF
  echo "profile:"; cat "$PROFILE"
  if sandbox-exec -f "$PROFILE" limactl start --tty=false --timeout 3m "$NAME"; then
    checks
    echo "expected: docker ok; port $OPEN_PORT 200 and port $CLOSED_PORT no answer;"
    echo "          the container refused; both sites no answer (no proxy here)."
    echo "That is: root in the VM reaches one chosen port of the Mac and nothing else."
  else
    echo "the VM did not start under the sandbox"
  fi
  sandbox_log
  limactl stop "$NAME"
  echo
  echo "Then: sh $0 3"
;; esac

case "$STEP" in *3*)
  ATEAM="${ATEAM:-$HOME/projects/ateam/ateam}"
  WORK="$HOME/.cache/ateam-lima-work"
  mkdir -p "$WORK"
  for BACKEND in nono ateam-fence; do
    echo
    echo "===== Step 3: Lima's host process under ateam run, backend $BACKEND"
    OUT="$WORK/$BACKEND.log"
    fix_ssh_port || exit 1
    # --foreground: the proxy that applies the rules lives in this ateam
    # process, so it must live as long as the VM does.
    (cd "$WORK" && exec "$ATEAM" run --profile "sandbox/$BACKEND/project" \
        --write "$LIMA_HOME" --socket "$DIR" --read /opt/homebrew \
        --domain example.com \
        -- limactl start --foreground --tty=false --timeout 3m "$NAME") > "$OUT" 2>&1 &
    APID=$!
    i=0
    while [ $i -lt 100 ] && kill -0 "$APID" 2>/dev/null; do
      [ "$(limactl list "$NAME" --format '{{.Status}}' 2>/dev/null)" = Running ] && break
      sleep 2; i=$((i+1))
    done
    if [ "$(limactl list "$NAME" --format '{{.Status}}' 2>/dev/null)" = Running ]; then
      echo "the VM runs under $BACKEND"
      echo "proxy settings Lima gave the VM:"
      limactl shell --start=false "$NAME" -- sh -c 'grep -i proxy /etc/environment' 2>/dev/null || echo "(none)"
      checks
      echo "hoped for: docker ok; both ports no answer; example.com 200, google.com not"
    else
      echo "the VM did not start under $BACKEND. Last lines of $OUT:"
      tail -25 "$OUT"
    fi
    sandbox_log
    limactl stop -f "$NAME" >/dev/null 2>&1
    kill "$APID" 2>/dev/null
    wait "$APID" 2>/dev/null
  done
;; esac

case "$STEP" in *4*)
  echo
  echo "===== Step 4: the sandbox of step 2, with a filtering proxy on port $OPEN_PORT"
  HERE=$(cd "$(dirname "$0")" && pwd)
  WORK="$HOME/.cache/ateam-lima-work"
  mkdir -p "$WORK/docker-config/cli-plugins"
  LOG="$WORK/proxy.log"; : > "$LOG"
  # Docker Hub, Alpine, Go, npm (what test/Dockerfile.dind uses), and
  # example.com for the checks. www.google.com is left out on purpose.
  HOSTS="example.com registry-1.docker.io auth.docker.io production.cloudflare.docker.com
    production.cloudfront.docker.com
    r2.cloudflarestorage.com alpinelinux.org proxy.golang.org sum.golang.org
    go.dev dl.google.com storage.googleapis.com registry.npmjs.org ${EXTRA_HOSTS:-}"
  # shellcheck disable=SC2086
  python3 "$HERE/allow-proxy.py" "$OPEN_PORT" "$LOG" $HOSTS &
  PROXY_PID=$!
  fix_ssh_port || exit 1
  PROFILE="$LIMA_HOME/_sandbox.sb"
  REAL_DIR=$(cd "$DIR" && pwd -P)
  {
    echo '(version 1)'
    echo '(allow default)'
    echo '(deny network-outbound)'
    echo "(allow network-outbound (remote unix-socket (subpath \"$REAL_DIR\")))"
    echo '(deny mach-lookup (global-name "com.apple.dnssd.service"))'
    echo "(allow network-outbound (remote ip \"localhost:$SSH_PORT\"))"
    echo "(allow network-outbound (remote ip \"localhost:$OPEN_PORT\"))"
  } > "$PROFILE"
  # Lima hands the proxy variables it is started with to the VM, with
  # 127.0.0.1 turned into the Mac's address as the VM sees it.
  P="http://127.0.0.1:$OPEN_PORT"
  GUEST_P="http://192.168.5.2:$OPEN_PORT"
  if HTTP_PROXY=$P HTTPS_PROXY=$P http_proxy=$P https_proxy=$P \
     sandbox-exec -f "$PROFILE" limactl start --tty=false --timeout 3m "$NAME"; then
    echo "--- proxy settings Lima gave the VM"
    limactl shell --start=false "$NAME" -- sh -c 'grep -i proxy /etc/environment' || echo "(none)"
    echo "--- Docker's daemon in the VM is told the proxy (it reads no /etc/environment)"
    DROPIN="[Service]
Environment=HTTP_PROXY=$GUEST_P HTTPS_PROXY=$GUEST_P NO_PROXY=localhost,127.0.0.1"
    echo "$DROPIN" | limactl shell --start=false "$NAME" -- sudo sh -c \
      'mkdir -p /etc/systemd/system/docker.service.d && cat > /etc/systemd/system/docker.service.d/proxy.conf && systemctl daemon-reload && systemctl restart docker'
    # The docker command gives containers and builds the proxy by itself
    # when its config names one: no change to a Makefile or a Dockerfile.
    echo "{\"proxies\": {\"default\": {\"httpProxy\": \"$GUEST_P\", \"httpsProxy\": \"$GUEST_P\", \"noProxy\": \"localhost,127.0.0.1\"}}}" \
      > "$WORK/docker-config/config.json"
    ln -sf "$HOME/.docker/cli-plugins/docker-buildx" "$WORK/docker-config/cli-plugins/docker-buildx"
    export DOCKER_HOST="unix://$SOCK" DOCKER_CONFIG="$WORK/docker-config"
    for i in 1 2 3 4 5 6 7 8 9 10; do docker info >/dev/null 2>&1 && break; sleep 2; done
    echo "--- from the VM, through the proxy (a login shell: it has the variables)"
    for u in https://example.com/ https://www.google.com/; do
      echo "$u: $(limactl shell --start=false "$NAME" -- bash -lc "curl -s -m 8 -o /dev/null -w '%{http_code}' $u" 2>/dev/null || echo ' no answer')"
    done
    echo "--- Docker's daemon pulls an image through the proxy"
    docker pull -q alpine >/dev/null 2>&1 && echo "docker pull alpine: ok" || echo "docker pull alpine: FAILED"
    echo "--- from a container, which gets the proxy from the docker command"
    # curl, not Alpine's wget: BusyBox's wget cannot ask a proxy for an
    # https page (it sends the https URL as a plain request).
    for u in https://example.com/ http://example.com/ https://www.google.com/; do
      echo "$u: $(docker run --rm curlimages/curl -s -m 8 -o /dev/null -w '%{http_code}' "$u" 2>/dev/null || echo ' no answer')"
    done
    echo "--- from a container that ignores the proxy (expect: no answer)"
    echo "https://example.com/: $(docker run --rm curlimages/curl -s -m 6 --noproxy '*' -o /dev/null -w '%{http_code}' https://example.com/ 2>/dev/null || echo ' no answer')"
    echo "expected: example.com 200 three times (VM, container https, container http),"
    echo "          google.com no answer or 403, the pull ok, no answer without the proxy"
    if [ "${BUILD:-}" = 1 ]; then
      echo "--- make test-docker in the confined VM"
      (cd "$HERE/../.." && make test-docker); echo "make test-docker: exit $?"
    fi
    echo "--- the proxy's log, by decision and host"
    sort "$LOG" | uniq -c | sort -rn | head -40
    echo "A blocked host the build needs: EXTRA_HOSTS=\"the.host\" BUILD=1 sh $0 4"
  else
    echo "the VM did not start"
  fi
  limactl stop "$NAME"
  kill "$PROXY_PID" 2>/dev/null
;; esac

echo
echo "Remove everything with: sh $0 clean"
