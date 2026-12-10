#!/bin/sh
# Fact finding on plain Lima, macOS and Linux, one command:
#
#   sh plans/vm_docker_experiments/lima-clone-mount-check.sh
#   BUILD=1 sh plans/vm_docker_experiments/lima-clone-mount-check.sh   # Linux: and make test-docker
#   sh plans/vm_docker_experiments/lima-clone-mount-check.sh clean
#
# Part A, both systems: a reference VM cloned into a project VM (time,
#   disk really used), with one folder shared read-only and one writable:
#   what root in the clone and a container can do with them.
# Part B, Linux only: the clone's network held to one proxy port by QEMU
#   itself (restrict=on and one guestfwd), which is what the macOS sandbox
#   does in lima-sandbox-check.sh. Then the same checks as its step 4.
#
# Its own Lima home, ~/.ateam-lima. The reference VM is "ateam-test" (made
# here when missing: Ubuntu with Docker, a few minutes the first time).
# Needs: limactl, the docker command, python3, curl; on Linux also qemu and nc.
set -u
export LIMA_HOME="$HOME/.ateam-lima"
BASE=ateam-test
CLONE=ateam-clone
BASE_PORT=60906
CLONE_PORT=60907
PROXY_PORT=8765
ROOT="$HOME/.cache/ateam-lima-mounts"
RO="$ROOT/shared/tools"      # read-only in the VM: common tools, config
RW="$ROOT/shared/project"    # writable in the VM: a project folder
PRIVATE="$ROOT/private"      # not shared
HERE=$(cd "$(dirname "$0")" && pwd)
[ -f "$HERE/allow-proxy.py" ] || { echo "allow-proxy.py must be beside this script: run it from an ateam checkout"; exit 1; }
OS=$(uname -s)
SOCK="$LIMA_HOME/$CLONE/sock/docker.sock"

command -v limactl >/dev/null || { echo "limactl is not installed"; exit 1; }
limactl --version

if [ "${1:-}" = clean ]; then
  limactl stop -f "$CLONE" 2>/dev/null; limactl delete -f "$CLONE" 2>/dev/null
  limactl stop -f "$BASE" 2>/dev/null; limactl delete -f "$BASE" 2>/dev/null
  rm -rf "$LIMA_HOME" "$ROOT" "$HOME/.cache/ateam-lima-work"
  echo "removed"; exit 0
fi

used() { du -sh "$1" 2>/dev/null | cut -f1; }
in_vm() { limactl shell --start=false "$CLONE" -- "$@"; }
stopped() { [ "$(limactl list "$1" --format '{{.Status}}' 2>/dev/null)" = Stopped ]; }

echo "===== Part A: clone and shared folders ($OS)"
if [ ! -d "$LIMA_HOME/$BASE" ]; then
  echo "--- making the reference VM $BASE"
  limactl create --name="$BASE" --tty=false --mount-none --cpus=2 --memory=4 --disk=20 template:docker-rootful || exit 1
  limactl edit --tty=false --set ".ssh.localPort = $BASE_PORT" "$BASE"
  limactl start --tty=false --timeout 10m "$BASE" || exit 1
fi
stopped "$BASE" || limactl stop "$BASE"
limactl stop -f "$CLONE" >/dev/null 2>&1; limactl delete -f "$CLONE" >/dev/null 2>&1

mkdir -p "$RO" "$RW" "$PRIVATE"
echo "a shared tool" > "$RO/tool.txt"
echo "from the host" > "$RW/hello"
echo "not shared" > "$PRIVATE/secret"
ln -sf "$PRIVATE/secret" "$RW/link-out"
rm -f "$RW/from-vm" "$RW/from-container" "$RW/link-from-vm"

echo "--- clone $BASE to $CLONE"
T0=$(date +%s)
limactl clone --tty=false "$BASE" "$CLONE" --mount-only "$RO" --mount-only "$RW:w" || exit 1
T1=$(date +%s)
echo "clone took $((T1 - T0)) s"
# Lima 2.2.1 leaves the clone's socket folder with no permission at all
# (d---------): the Docker socket forward then fails. Seen on macOS.
echo "the clone's socket folder as Lima made it: $(ls -ld "$LIMA_HOME/$CLONE/sock" 2>&1 | cut -c1-10)"
chmod 750 "$LIMA_HOME/$CLONE/sock" 2>/dev/null
echo "disk really used: reference $(used "$LIMA_HOME/$BASE"), clone $(used "$LIMA_HOME/$CLONE")"
[ "$OS" = Darwin ] && echo "(on APFS the clone shares the reference's blocks: du counts them twice)"
limactl edit --tty=false --set ".ssh.localPort = $CLONE_PORT" "$CLONE"
echo "mounts and mount type of the clone:"
grep -n -A8 '^mounts' "$LIMA_HOME/$CLONE/lima.yaml"; grep -n '^mountType\|^vmType' "$LIMA_HOME/$CLONE/lima.yaml"

start_clone() { limactl start --tty=false --timeout 5m "$CLONE"; }

if [ "$OS" = Linux ]; then
  echo
  echo "===== Part B (Linux): the clone's network held to one proxy port by QEMU"
  ARCH=$(uname -m); [ "$ARCH" = arm64 ] && ARCH=aarch64
  REAL_QEMU=$(command -v "qemu-system-$ARCH") || { echo "qemu-system-$ARCH not found"; exit 1; }
  WORK="$HOME/.cache/ateam-lima-work"; mkdir -p "$WORK/docker-config/cli-plugins"
  WRAP="$WORK/qemu-restricted"
  : > "$WORK/qemu-wrap.log"
  # Lima starts QEMU by the program this variable names. The wrapper adds
  # restrict=on to Lima's user network (no traffic in or out but Lima's own
  # forwards, ssh among them) and one address, 192.168.5.4:3128, that QEMU
  # connects to the proxy on this machine. Any other shape of the network
  # arguments is refused: QEMU must never start unrestricted.
  cat > "$WRAP" <<WRAPEOF
#!/bin/sh
# Lima also runs QEMU to ask what it can do (--version, -accel help...):
# such a call has no network argument and goes through as it is.
found=0; nets=0
for a in "\$@"; do
  shift
  case "\$a" in
    -netdev|-nic|-net) nets=\$((nets+1));;
    help) [ "\$nets" = 1 ] && nets=0;;   # "-netdev help": Lima asks what QEMU has
    user,id=net0*) a="\$a,restrict=on,guestfwd=tcp:192.168.5.4:3128-cmd:nc 127.0.0.1 $PROXY_PORT"; found=\$((found+1));;
  esac
  set -- "\$@" "\$a"
done
echo "qemu-restricted: \$nets network argument(s), \$found restricted" >> "$WORK/qemu-wrap.log"
if [ "\$nets" != 0 ] && { [ "\$nets" != 1 ] || [ "\$found" != 1 ]; }; then
  echo "qemu-restricted: expected one user network, refused: \$*" >> "$WORK/qemu-wrap.log"
  echo "qemu-restricted: unexpected network arguments" >&2; exit 1
fi
exec "$REAL_QEMU" "\$@"
WRAPEOF
  chmod +x "$WRAP"
  QVAR="QEMU_SYSTEM_$(echo "$ARCH" | tr a-z A-Z)"
  LOG="$WORK/proxy.log"; : > "$LOG"
  HOSTS="example.com registry-1.docker.io auth.docker.io production.cloudflare.docker.com
    production.cloudfront.docker.com r2.cloudflarestorage.com alpinelinux.org proxy.golang.org
    sum.golang.org go.dev dl.google.com storage.googleapis.com registry.npmjs.org ${EXTRA_HOSTS:-}"
  # shellcheck disable=SC2086
  python3 "$HERE/allow-proxy.py" "$PROXY_PORT" "$LOG" $HOSTS &
  PROXY_PID=$!
  GUEST_P="http://192.168.5.4:3128"
  start_clone() {
    env "$QVAR=$WRAP" HTTP_PROXY=$GUEST_P HTTPS_PROXY=$GUEST_P http_proxy=$GUEST_P https_proxy=$GUEST_P \
      limactl start --tty=false --timeout 5m "$CLONE"
  }
fi

if ! start_clone; then
  echo "the clone did not start"
  if [ "$OS" = Linux ]; then
    echo "--- the wrapper's log"; cat "$WORK/qemu-wrap.log" 2>/dev/null
    echo "--- the end of Lima's log"; tail -12 "$LIMA_HOME/$CLONE/ha.stderr.log" 2>/dev/null | cut -c1-300
    kill "$PROXY_PID" 2>/dev/null
  fi
  exit 1
fi
export DOCKER_HOST="unix://$SOCK"

if [ "$OS" = Linux ]; then
  echo "--- QEMU's network argument, as it runs"
  tr '\0' '\n' < "/proc/$(cat "$LIMA_HOME/$CLONE/qemu.pid" 2>/dev/null)/cmdline" 2>/dev/null | grep 'id=net0' || echo "(not found)"
  DROPIN="[Service]
Environment=HTTP_PROXY=$GUEST_P HTTPS_PROXY=$GUEST_P NO_PROXY=localhost,127.0.0.1"
  echo "$DROPIN" | in_vm sudo sh -c \
    'mkdir -p /etc/systemd/system/docker.service.d && cat > /etc/systemd/system/docker.service.d/proxy.conf && systemctl daemon-reload && systemctl restart docker'
  echo "{\"proxies\": {\"default\": {\"httpProxy\": \"$GUEST_P\", \"httpsProxy\": \"$GUEST_P\", \"noProxy\": \"localhost,127.0.0.1\"}}}" \
    > "$WORK/docker-config/config.json"
  BUILDX=$(ls "$HOME/.docker/cli-plugins/docker-buildx" /usr/libexec/docker/cli-plugins/docker-buildx /usr/lib/docker/cli-plugins/docker-buildx 2>/dev/null | head -1)
  [ -n "$BUILDX" ] && ln -sf "$BUILDX" "$WORK/docker-config/cli-plugins/docker-buildx"
  export DOCKER_CONFIG="$WORK/docker-config"
fi
for i in 1 2 3 4 5 6 7 8 9 10; do docker info >/dev/null 2>&1 && break; sleep 2; done

echo
echo "--- A1. the clone has what the reference had (expect: a docker version)"
in_vm docker --version
echo "--- A2. the read-only folder, as root in the VM (expect: read ok, write refused)"
in_vm sudo sh -c "cat '$RO/tool.txt'; echo x > '$RO/new' 2>&1 || echo 'write refused'"
ls "$RO"
echo "--- A3. the writable folder, from the VM; the file on the host (expect: your user)"
in_vm sh -c "cat '$RW/hello'; echo 'from the vm' > '$RW/from-vm'"
ls -ln "$RW/from-vm"; echo "your uid: $(id -u)"
echo "--- A4. the folder beside them, not shared (expect: no secret)"
in_vm sudo sh -c "ls -la '$PRIVATE' 2>&1; ls '$ROOT' 2>&1"
echo "--- A5. a host link that points outside the share (expect: not readable)"
in_vm sudo sh -c "cat '$RW/link-out' 2>&1 || echo 'not readable'"
echo "--- A6. a link made in the VM, as the host sees it"
in_vm ln -sf /etc/hostname "$RW/link-from-vm"; ls -l "$RW/link-from-vm"
echo "--- A7. a container bind-mounts the project folder at its host path"
docker run --rm -v "$RW:/w" alpine sh -c 'cat /w/hello; echo "from a container" > /w/from-container' 2>&1 | tail -2
ls -ln "$RW/from-container" 2>&1
echo "--- A8. a container bind-mounts the read-only folder (expect: write refused)"
docker run --rm -v "$RO:/t" alpine sh -c 'cat /t/tool.txt; echo x > /t/new 2>&1 || echo "write refused"' 2>&1 | tail -2
echo "--- A9. remounting the read-only folder writable, as root in the VM (expect: refused or no effect on the host)"
in_vm sudo sh -c "mount -o remount,rw '$RO' 2>&1; echo y > '$RO/remounted' 2>&1 || echo 'write refused'"
ls "$RO"

if [ "$OS" = Linux ]; then
  echo
  echo "--- B1. this machine's 127.0.0.1 from the VM (expect: no answer)"
  EMPTY=$(mktemp -d); (cd "$EMPTY" && exec python3 -m http.server 8766 --bind 127.0.0.1) >/dev/null 2>&1 & SRV=$!; sleep 1
  for a in 192.168.5.2 host.lima.internal; do
    echo "$a:8766: $(in_vm curl -s -m 5 --noproxy '*' -o /dev/null -w '%{http_code}' "http://$a:8766/" 2>/dev/null || echo ' no answer')"
  done
  kill "$SRV" 2>/dev/null
  echo "--- B2. from the VM: directly, then through the proxy"
  echo "direct https://example.com/: $(in_vm curl -s -m 5 --noproxy '*' -o /dev/null -w '%{http_code}' https://example.com/ 2>/dev/null || echo ' no answer')"
  for u in https://example.com/ https://www.google.com/; do
    echo "proxy $u: $(in_vm bash -lc "curl -s -m 8 -o /dev/null -w '%{http_code}' $u" 2>/dev/null || echo ' no answer')"
  done
  echo "--- B3. Docker's daemon pulls; a container through the proxy, and ignoring it"
  docker pull -q curlimages/curl >/dev/null 2>&1 && echo "docker pull: ok" || echo "docker pull: FAILED"
  for u in https://example.com/ https://www.google.com/; do
    echo "container $u: $(docker run --rm curlimages/curl -s -m 8 -o /dev/null -w '%{http_code}' "$u" 2>/dev/null || echo ' no answer')"
  done
  echo "container, no proxy: $(docker run --rm curlimages/curl -s -m 6 --noproxy '*' -o /dev/null -w '%{http_code}' https://example.com/ 2>/dev/null || echo ' no answer')"
  echo "expected: B1 no answer twice; direct no answer; example.com 200, google.com not;"
  echo "          the pull ok; container example.com 200, google.com not, no proxy no answer"
  if [ "${BUILD:-}" = 1 ]; then
    echo "--- B4. make test-docker in the confined VM"
    (cd "$HERE/../.." && make test-docker); echo "make test-docker: exit $?"
  fi
  echo "--- the proxy's log"
  sort "$LOG" | uniq -c | sort -rn | head -30
  kill "$PROXY_PID" 2>/dev/null
fi

limactl stop "$CLONE"
echo
echo "Remove everything with: sh $0 clean"
