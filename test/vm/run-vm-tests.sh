#!/bin/sh
# Real runs of a profile's VM (ateam vm): `make test-vm`.
#
# Starts real Lima VMs, so it runs from a plain terminal, not from inside
# an agent's sandbox. Needs limactl 2.2+, the docker command, and on Linux
# qemu-system-<arch>. ateam's folder is the test's own
# (ATEAM_HOME=~/.cache/ateam-vm-test/home): your configuration is not
# read (a profile of yours that no longer loads does not stop the test),
# and your VMs (~/.ateam/lima) are not listed or touched. The first run
# builds the image of vm "docker" there (several minutes, a few GiB); it
# is kept. The test's own VMs are removed at the end.
#
# What it shows, with a launch under sandbox/ateam-fence/project and the
# built-in profile capability/docker-project:
#   1. the launch reaches the Docker of a VM of its own
#   2. the VM reaches nothing without its proxy
#  2c. a tool's proxy variables name the relay, with no password: curl
#      with them as they are, and a client that sends no credentials (as
#      a browser), reach a listed host and get the proxy's 403 for
#      another, never a 407; the proxy's own port still asks the password
#   3. a container, told no proxy, reaches a host of the VM's domains,
#      and no other (transparent mode)
#      (and `docker build` pulls its base image: the token of the pull is
#      asked for from inside the sandbox)
#   4. a container sees the launch's folder, mounted; a file it writes
#      there is on this machine, owned by the user
#   5. the VM is stopped once unused (idle_stop, 10 s here)
#   6. a place's command starts it again by itself
#   7. ateam-vm-up starts it again from inside a session
#   8. ateam-vm-exec runs a command in it from inside a session, and the
#      skill that tells an agent of its VM is installed
#  8b. ateam-vm-ls says the session's VM, its mounts and its ports;
#      ateam-vm-stop then ateam-vm-up is a restart; neither takes a name
#   9. a working folder reached through a link, first with
#      capability/docker-no-mounts (the launch says the folder is not
#      seen), then with capability/docker-project: the mounts of a VM that
#      exists are changed, the folder is seen under the path typed and
#      the resolved one, and what Docker left on the VM's disk under the
#      mount is reported
#  10. ports: a listed port of the VM answers on this machine's
#      127.0.0.1, for a server on 127.0.0.1 and for one on 0.0.0.0, under
#      another number too; a port that is not listed does not; a session
#      reaches the ports of its own VM, another one does not; a changed
#      list is applied; a port of this machine that is taken stops the
#      start; a clone publishes none; `ateam vm up --port`
#  11. a clone of a VM that had a folder read-only writes in it when its
#      own mount is writable
#  12. `ateam vm up BLOCK --from VM`: a second folder's VM of a block is
#      made from the first folder's VM, with the mounts and the ports of
#      its own configuration; refused while the source runs. Its port
#      is one left to ateam ("0:8000"): it answers, and the launch is
#      told its number
#
# The scratch folder is outside any project (~/.cache/ateam-vm-test): in
# this repository the launch's folder would be the repository itself, and
# the VM the developer's own.
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
ATEAM="$ROOT/ateam"
[ -x "$ATEAM" ] || { echo "no $ATEAM: make build first"; exit 2; }
command -v limactl >/dev/null || { echo "limactl is not installed (https://lima-vm.io)"; exit 2; }
command -v docker >/dev/null || { echo "the docker command is not installed"; exit 2; }

WORK="$HOME/.cache/ateam-vm-test/vmtest"
mkdir -p "$WORK" && cd "$WORK" || exit 2
echo "seen from the VM" > marker.txt
rm -f by-root.txt by-user.txt
# A profile file. It changes the built-in vm "docker" for this folder's
# launches: how long the VM idles (never, by default) and what it sees,
# so that every launch of the folder gives the VM the same mounts,
# whatever its profiles (vmtest-npm below gives a session the VM too).
# Its first profile adds nothing: a file that is named is loaded for the
# session and for its places alike.
cat > vmtest.hcl <<'HCL'
vm "docker" {
  idle_stop = "10s"
  mounts    = ["./:w"]
}
profile "vmtest-idle" {
}
# npm, for a build. Go's hosts come from dev/go, used by the session
# (domain_profiles = ["current"]).
profile "vmtest-npm" {
  vm "docker" { domain_profiles = ["dev/node"] }
}
HCL
export ATEAM_HOME="$HOME/.cache/ateam-vm-test/home"
export LIMA_HOME="$ATEAM_HOME/lima"
SESSION="--profile sandbox/ateam-fence/project --profile dev/go --profile capability/docker-project --profile ./vmtest.hcl"
PLACE="sandbox/ateam-fence/project,capability/docker-project"
fails=0
pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1"; [ $# -gt 1 ] && echo "$2" | sed 's/^/      /' | tail -12; fails=$((fails + 1)); }
vm_name() { "$ATEAM" vm ls 2>/dev/null | awk -v re="^${1:-vmtest}-[0-9a-f]+-docker\$" '$1 ~ re {print $1}'; }
owner() { ls -ln "$1" 2>/dev/null | awk '{print $3}'; }
vm_status() { "$ATEAM" vm ls 2>/dev/null | awk -v n="$1" '$1 == n {print $3}'; }
wait_status() { # NAME STATUS SECONDS
  i=0
  while [ "$i" -lt "$3" ]; do
    [ "$(vm_status "$1")" = "$2" ] && return 0
    sleep 2; i=$((i + 2))
  done
  return 1
}

echo "===== 1. a launch reaches the Docker of its own VM (the first run builds the image: minutes)"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- docker info --format '{{.Name}}' 2>&1)
VM=$(vm_name)
case "$out" in
  *lima-vmtest-*) pass "docker info answers from $VM" ;;
  *) fail "docker info under the launch" "$out"; echo "nothing else can be shown"; exit 1 ;;
esac

echo "===== 2. the VM without its proxy"
if limactl shell --start=false "$VM" -- sh -c "curl -s -m 5 --noproxy '*' -o /dev/null https://example.com/ || curl -s -m 5 --noproxy '*' -o /dev/null http://1.1.1.1/" 2>/dev/null; then
  fail "the VM reached the internet without its proxy"
else
  pass "no answer without the proxy"
fi

echo "===== 2b. SOCKS, through the same proxy (ALL_PROXY, as /etc/environment has it)"
out=$(limactl shell --start=false "$VM" -- sh -c 'set -a; . /etc/environment; set +a
  curl -s -m 15 -o /dev/null -w "listed %{http_code}\n" --noproxy "" -x "$ALL_PROXY" https://registry-1.docker.io/v2/
  curl -s -m 15 -o /dev/null -w "other %{http_code}\n" --noproxy "" -x "$ALL_PROXY" https://example.com/ || echo "other refused"' 2>&1)
case "$out" in *"listed 401"*) pass "a listed host answers by SOCKS (401 from the registry)" ;; *) fail "a listed host by SOCKS" "$out" ;; esac
case "$out" in *"other 200"*) fail "a host on no list was reached by SOCKS" "$out" ;; *) pass "a host on no list is refused by SOCKS" ;; esac

echo "===== 2c. the proxy a tool is told: the relay, with no user and no password"
out=$(limactl shell --start=false "$VM" -- sh -c 'echo "shell $HTTP_PROXY $HTTPS_PROXY $http_proxy $https_proxy $ALL_PROXY $all_proxy"
  echo "file $(grep -ci "_proxy=.*@" /etc/environment)"
  echo "sudo $(sudo env | grep -ci "_proxy=.*@")"
  curl -s -m 15 -o /dev/null -w "vars-listed %{http_code}\n" https://registry-1.docker.io/v2/
  curl -s -m 15 -o /dev/null -w "vars-other %{http_code} %{http_connect}\n" https://example.com/
  # As a browser reads the variable: the host and the port, nothing else.
  P=$(printf %s "$HTTPS_PROXY" | sed -E "s#^([a-z0-9]+://)[^@/]*@#\1#")
  curl -s -m 15 -o /dev/null -w "bare-https-listed %{http_code}\n" --noproxy "" --proxy "$P" https://registry-1.docker.io/v2/
  curl -s -m 15 -o /dev/null -w "bare-https-other %{http_code} %{http_connect}\n" --noproxy "" --proxy "$P" https://example.com/
  curl -s -m 15 -o /dev/null -w "bare-http-listed %{http_code}\n" --noproxy "" --proxy "$P" http://deb.debian.org/
  curl -s -m 15 -o /dev/null -w "bare-http-other %{http_code}\n" --noproxy "" --proxy "$P" http://example.com/' 2>&1)
R=http://127.0.0.1:61078 S=socks5h://127.0.0.1:61078
case "$out" in *"shell $R $R $R $R $S $S"*) pass "a command's proxy variables name the relay" ;; *) fail "a command's proxy variables" "$out" ;; esac
case "$out" in *"file 0"*) pass "/etc/environment holds no password" ;; *) fail "/etc/environment still holds a proxy with a password" "$out" ;; esac
case "$out" in *"sudo 0"*) pass "sudo is told no password" ;; *) fail "sudo is told a proxy with a password" "$out" ;; esac
case "$out" in *"vars-listed 401"*) pass "curl, with the variables as they are, reaches a listed host" ;; *) fail "curl with the variables: a listed host" "$out" ;; esac
case "$out" in *"vars-other 000 403"*) pass "curl, with the variables as they are, is refused another host (403)" ;; *) fail "curl with the variables: a host on no list" "$out" ;; esac
case "$out" in *"bare-https-listed 401"*) pass "no credentials, https: a listed host answers" ;; *) fail "no credentials, https: a listed host" "$out" ;; esac
case "$out" in *"bare-https-other 000 403"*) pass "no credentials, https: the proxy's 403 for another host, not a 407" ;; *) fail "no credentials, https: a host on no list" "$out" ;; esac
case "$out" in *"bare-http-listed 2"*|*"bare-http-listed 3"*) pass "no credentials, http: a listed host answers" ;; *) fail "no credentials, http: a listed host" "$out" ;; esac
case "$out" in *"bare-http-other 403"*) pass "no credentials, http: the proxy's 403 for another host, not a 407" ;; *) fail "no credentials, http: a host on no list" "$out" ;; esac
# The password stays on the proxy's own port: the same request there, with none, is a 407.
out=$(limactl shell --start=false "$VM" -- sudo sh -c '. /etc/devvm/transparent/env
  curl -s -m 15 -o /dev/null -w "direct %{http_code}\n" --noproxy "" --proxy "http://$proxy_host:$proxy_port" http://deb.debian.org/' 2>&1)
case "$out" in *"direct 407"*) pass "the proxy's own port still asks the password (407)" ;; *) fail "the proxy's own port, with no password" "$out" ;; esac

echo "===== 3. a container: a host of the VM's domains, then another"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c '
  docker run --rm curlimages/curl -s -m 15 -o /dev/null -w "listed %{http_code}\n" https://registry-1.docker.io/v2/
  docker run --rm curlimages/curl -s -m 15 -o /dev/null -w "other %{http_code}\n" https://example.com/ || echo "other refused"' 2>&1)
case "$out" in *"listed 401"*) pass "a listed host answers (401 from the registry)" ;; *) fail "a listed host" "$out" ;; esac
case "$out" in *"other 200"*) fail "a host on no list was reached" "$out" ;; *) pass "a host on no list is refused" ;; esac
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c 'docker run --rm curlimages/curl sh -c "env | grep -i _proxy= || echo told-no-proxy"' 2>&1)
case "$out" in *told-no-proxy*) pass "the container was told no proxy: transparent mode carried it" ;; *) fail "the container was told a proxy (an image from before transparent mode?)" "$out" ;; esac

echo "===== 3b. docker build: Docker Hub, apk, and npm by domain_profiles"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c 'printf "FROM alpine:3.20\nRUN apk add --no-cache npm && npm view semver version\n" | docker build --no-cache --pull --progress plain -t ateam-vmtest-build - && echo "build ok"' 2>&1)
case "$out" in *"build ok"*) pass "an image is built" ;; *) fail "docker build" "$out" ;; esac

echo "===== 3c. a real build: test/Dockerfile.dind (apk, Go modules), with the hosts of dev/go"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION --read "$ROOT" -- sh -c "docker build --target tests --progress plain -t ateam-vmtest-dind -f '$ROOT/test/Dockerfile.dind' '$ROOT' && echo 'build ok'" 2>&1)
case "$out" in *"build ok"*) pass "the image is built" ;; *) fail "the build of Dockerfile.dind" "$out" ;; esac

echo "===== 4. a container sees the launch's folder"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c 'docker run --rm -v "$PWD:/w" curlimages/curl sh -c "cat /w/marker.txt"' 2>&1)
case "$out" in *"seen from the VM"*) pass "the folder is mounted" ;; *) fail "the mount" "$out" ;; esac
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c '
  docker run --rm --user 0 -v "$PWD:/w" curlimages/curl sh -c "echo root > /w/by-root.txt"
  docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/w" curlimages/curl sh -c "echo user > /w/by-user.txt"' 2>&1)
for f in by-root.txt by-user.txt; do
  if [ -f "$f" ] && [ "$(owner "$f")" = "$(id -u)" ]; then pass "a file the container wrote is here, owned by the user ($f)"
  else fail "$f, written in the container: owner '$(owner "$f")', want $(id -u)" "$out"; fi
done

echo "===== 5. idle stop (10 s with no launch and no request)"
if wait_status "$VM" Stopped 90; then pass "the VM was stopped"; else fail "the VM still runs after 90 s" "$(cat "$ATEAM_HOME/state/vm/$VM/logs/keeper.log" 2>/dev/null)"; fi

echo "===== 6. a place's command starts it again"
out=$("$ATEAM" run --profile sandbox/ateam-fence/project --profile ./vmtest.hcl \
  --outside-command "docker info * @ $PLACE" -- docker info --format '{{.Name}}' 2>&1)
case "$out" in *lima-vmtest-*) pass "the place's docker answers, the VM started by itself" ;; *) fail "the place" "$out" ;; esac

echo "===== 7. ateam-vm-up, from inside a session whose VM was stopped under it"
# shellcheck disable=SC2086
"$ATEAM" run $SESSION -- sh -c 'sleep 20; ateam-vm-up > up.out 2>&1; echo "ateam-vm-up: exit $?" >> up.out; docker info --format "{{.Name}}"' > session.out 2>&1 &
session=$!
sleep 8
"$ATEAM" vm stop "$VM" >/dev/null 2>&1
wait "$session"
case "$(cat session.out)" in *lima-vmtest-*) pass "docker answers again after ateam-vm-up" ;; *) fail "ateam-vm-up" "$(cat up.out session.out 2>/dev/null)" ;; esac

echo "===== 8. ateam-vm-exec, from inside a session: a command in the VM, as root too"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c 'ateam-vm-exec sh -c "uname -s; cat marker.txt"; ateam-vm-exec sudo id -u; ateam-vm-exec sh -c "exit 7"; echo "exit $?"' 2>&1)
case "$out" in *Linux*"seen from the VM"*) pass "a command runs in the VM, in the launch's folder" ;; *) fail "ateam-vm-exec" "$out" ;; esac
case "$out" in *"
0
"*) pass "sudo is root in the VM" ;; *) fail "ateam-vm-exec sudo" "$out" ;; esac
case "$out" in *"exit 7"*) pass "the command's exit code comes back" ;; *) fail "the exit code of ateam-vm-exec" "$out" ;; esac
# After the restarts above: the boot wrote the proxy with its password again, and the start the relay.
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c 'ateam-vm-exec sh -c "echo proxy \$HTTPS_PROXY; curl -s -m 15 -o /dev/null -w \"relay %{http_code}\\n\" --noproxy \"\" --proxy \$HTTPS_PROXY https://registry-1.docker.io/v2/"' 2>&1)
case "$out" in *"proxy http://127.0.0.1:61078"*"relay 401"*) pass "after a restart, a command is told the relay, and it carries" ;; *) fail "the relay after a restart, by ateam-vm-exec" "$out" ;; esac
if [ -f .claude/skills/ateam-vm/SKILL.md ] && [ -f .agents/skills/ateam-vm/SKILL.md ]; then pass "the skill that tells an agent of its VM is installed, for Claude Code and for Codex"; else fail "no ateam-vm/SKILL.md under .claude/skills or .agents/skills"; fi

echo "===== 8b. ateam-vm-ls and ateam-vm-stop, from inside a session: its VM's state, a restart"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SESSION -- sh -c 'echo "--- before"; ateam-vm-ls; ateam-vm-stop; echo "stop: exit $?"; echo "--- stopped"; ateam-vm-ls; ateam-vm-ls another-vm; echo "with a name: exit $?"; ateam-vm-up >/dev/null 2>&1; echo "--- up again"; ateam-vm-ls; docker info --format "{{.Name}}"' 2>&1)
before=${out%%--- stopped*}
stopped=${out#*--- stopped}; stopped=${stopped%%--- up again*}
again=${out#*--- up again}
case "$before" in *"$VM "*Running*"mounted: "*"$WORK:w"*"no port of the VM"*) pass "ateam-vm-ls: the session's VM, running, with its mounts and its ports" ;; *) fail "ateam-vm-ls" "$out" ;; esac
case "$before" in *"stop: exit 0"*) pass "ateam-vm-stop ends with 0" ;; *) fail "ateam-vm-stop" "$out" ;; esac
case "$stopped" in *"$VM "*Stopped*) pass "the VM is stopped, as ateam-vm-ls says" ;; *) fail "the VM after ateam-vm-stop" "$out" ;; esac
case "$stopped" in *"with a name: exit 0"*) fail "ateam-vm-ls took the name of another VM" "$out" ;; *) pass "ateam-vm-ls takes no name: the session's VM alone" ;; esac
case "$again" in *"$VM "*Running*lima-vmtest-*) pass "ateam-vm-up after it: a restart, and docker answers" ;; *) fail "the restart" "$out" ;; esac
case "$out" in *img-docker-*) fail "ateam-vm-ls listed another VM (the image)" "$out" ;; *) pass "no other VM is listed" ;; esac

echo "===== 9. a folder reached through a link: no mount, then the folder mounted on the VM that exists"
BASE=$(dirname "$WORK")
mkdir -p "$BASE/real/linked" && ln -sfn "$BASE/real" "$BASE/link" && cd "$BASE/link/linked" || exit 2
echo "seen through the link" > marker.txt
SANDBOX="--profile sandbox/ateam-fence/project"
# shellcheck disable=SC2086
out=$("$ATEAM" run $SANDBOX --profile capability/docker-no-mounts -- sh -c 'docker run --rm --user 0 -v "$PWD:/w" curlimages/curl sh -c "cat /w/marker.txt; echo left > /w/left-on-the-vm-disk.txt"' 2>&1)
VM2=$(vm_name linked)
case "$out" in *"does not see the working folder"*) pass "the launch says its VM does not see the working folder" ;; *) fail "no line about the working folder" "$out" ;; esac
case "$out" in *"seen through the link"*) fail "capability/docker-no-mounts showed the folder" "$out" ;; *) pass "no folder with capability/docker-no-mounts" ;; esac
# shellcheck disable=SC2086
out=$("$ATEAM" run $SANDBOX --profile capability/docker-project -- sh -c '
  echo "PWD=$PWD physical=$(pwd -P)"
  docker run --rm -v "$PWD:/w" curlimages/curl sh -c "echo typed: \$(cat /w/marker.txt)"
  docker run --rm -v "$(pwd -P):/w" curlimages/curl sh -c "echo resolved: \$(cat /w/marker.txt)"
  echo "vm-exec in $(ateam-vm-exec pwd): $(ateam-vm-exec cat marker.txt)"' 2>&1)
echo "$out" | grep -e '^PWD=' -e '^vm-exec in' | sed 's/^/      /'
case "$out" in *"its mounts change"*) pass "the mounts of the VM that exists were changed" ;; *) fail "the mounts were not changed" "$out" ;; esac
case "$out" in *"typed: seen through the link"*) pass "a container sees the folder by the path typed (\$PWD)" ;; *) fail "the folder by the path typed" "$out" ;; esac
case "$out" in *"resolved: seen through the link"*) pass "a container sees the folder by the resolved path" ;; *) fail "the folder by the resolved path" "$out" ;; esac
case "$out" in *"vm-exec in $BASE/"*"linked: seen through the link"*) pass "ateam-vm-exec starts in the folder" ;; *) fail "ateam-vm-exec in the linked folder" "$out" ;; esac
case "$out" in *"its own disk held a folder at $BASE/link/linked"*"It is kept, as"*) pass "what Docker left on the VM's disk at the typed path is moved aside and named" ;; *) fail "the folder left on the VM's disk was not reported" "$out" ;; esac
out=$("$ATEAM" env 2>&1)
case "$out" in *"VM $VM2: mounted: "*"$BASE/link/linked"*) fail "the folder is mounted twice" "$(echo "$out" | grep -i vm)" ;; *"VM $VM2: mounted: "*"$BASE/real/linked:w"*) pass "ateam env lists the VM's mounts" ;; *) fail "ateam env and the VM's mounts" "$(echo "$out" | grep -i vm)" ;; esac
cd "$WORK" || exit 2

echo "===== 10. ports of the VM on this machine's 127.0.0.1 (47811 to 47816 here)"
for f in ports:'"47811", "47812:8000"' ports2:'"47814:8000"' taken:'"47815"'; do
  printf 'profile "vmtest-%s" {\n  vm "docker" { ports = [%s] }\n}\n' "${f%%:*}" "${f#*:}" > "vm${f%%:*}.hcl"
done
# Without vmtest.hcl: its idle stop would end the VM under the checks
# made from this machine, which are no launch and no request of the VM.
WITH="--profile sandbox/ateam-fence/project --profile capability/docker-project --profile"
vm_serve() { # VM ADDRESS PORT: an HTTP server in the VM, which says its port
  limactl shell --start=false "$1" -- sh -c "mkdir -p /tmp/ateam-ports/$3 && cd /tmp/ateam-ports/$3 && echo 'guest port $3' > id && nohup python3 -m http.server $3 --bind $2 </dev/null >/dev/null 2>&1 &" 2>/dev/null
}
from_here() { curl -s -m 3 "http://127.0.0.1:$1/id" 2>/dev/null; }
wait_port() { # PORT TEXT: until the port of this machine answers TEXT, 30 s at most
  i=0
  while [ "$i" -lt 30 ]; do
    case "$(from_here "$1")" in *"$2"*) return 0 ;; esac
    sleep 1; i=$((i + 1))
  done
  return 1
}
vm_ports() { "$ATEAM" vm ls 2>/dev/null | awk -v n="$1" '$1 == n {print $11}'; }
"$ATEAM" vm stop "$VM" >/dev/null 2>&1
# shellcheck disable=SC2086
out=$("$ATEAM" run $WITH ./vmports.hcl -- true 2>&1)
if [ "$(vm_status "$VM")" = Running ] && [ "$(vm_ports "$VM")" = "47811,47812:8000" ]; then pass "the VM started with its ports, and the start check passed ($(vm_ports "$VM"))"
else fail "the start of a VM with ports ($(vm_status "$VM"), ports '$(vm_ports "$VM")')" "$out"; fi
vm_serve "$VM" 127.0.0.1 47811; vm_serve "$VM" 0.0.0.0 8000; vm_serve "$VM" 0.0.0.0 47813
if wait_port 47811 "guest port 47811"; then pass "a listed port answers: a server on 127.0.0.1 in the VM"; else fail "47811, a server on 127.0.0.1 in the VM" "$(tail -5 "$LIMA_HOME/$VM/ha.stderr.log")"; fi
if wait_port 47812 "guest port 8000"; then pass "a listed port answers under another number: a server on 0.0.0.0 in the VM"; else fail "47812 to 8000, a server on 0.0.0.0 in the VM" "$(tail -5 "$LIMA_HOME/$VM/ha.stderr.log")"; fi
if [ -z "$(from_here 47813)" ]; then pass "a port that is not listed does not answer"; else fail "47813, on no list, answers on this machine"; fi
if [ -z "$(from_here 8000)" ]; then pass "a port listed under another number does not answer under its own"; else fail "8000 answers on this machine"; fi
grep -e 'orwarding TCP' "$LIMA_HOME/$VM/ha.stderr.log" | tail -6 | sed 's/.*"msg":"\([^"]*\)".*/      Lima: \1/'
# shellcheck disable=SC2086
out=$("$ATEAM" run $WITH ./vmports.hcl -- curl -s -m 5 http://localhost:47811/id 2>&1)
case "$out" in *"guest port 47811"*) pass "a session reaches the ports of its own VM, with no line in its domains" ;; *) fail "a session and the port of its own VM" "$out" ;; esac
case "$out" in *"the ports its VM"*) pass "and the launch says so" ;; *) fail "no line about the VM's ports at the launch" "$out" ;; esac
out=$("$ATEAM" run --profile sandbox/ateam-fence/project --domain example.com -- curl -s -m 5 http://localhost:47811/id 2>&1)
case "$out" in *"guest port 47811"*) fail "a session without the VM reached its port" "$out" ;; *) pass "a session of the folder without the VM does not" ;; esac

# shellcheck disable=SC2086
out=$("$ATEAM" run $WITH ./vmports2.hcl -- true 2>&1)
case "$out" in *"its ports change"*) pass "a changed list: the VM is stopped and started again" ;; *) fail "the ports were not changed" "$out" ;; esac
vm_serve "$VM" 0.0.0.0 8000
if wait_port 47814 "guest port 8000"; then pass "the new port answers"; else fail "47814 to 8000 after the change" "$(tail -5 "$LIMA_HOME/$VM/ha.stderr.log")"; fi
if [ -z "$(from_here 47812)" ]; then pass "the port of before no longer answers"; else fail "47812 still answers after the change"; fi

"$ATEAM" vm stop "$VM" >/dev/null 2>&1
nc -l 127.0.0.1 47815 >/dev/null 2>&1 &
taker=$!
sleep 1
# shellcheck disable=SC2086
out=$("$ATEAM" run $WITH ./vmtaken.hcl -- true 2>&1)
kill "$taker" 2>/dev/null
case "$out" in *"the port 47815 of this machine"*) pass "a port of this machine that is taken: the launch names it" ;; *) fail "a taken port" "$out" ;; esac
if [ "$(vm_status "$VM")" = Stopped ]; then pass "and the VM is not started"; else fail "the VM is $(vm_status "$VM") after a start that was refused"; fi

CLONE=vmtest-clone
out=$("$ATEAM" vm up "$CLONE" --from "$VM" 2>&1)
if [ "$(vm_status "$CLONE")" = Running ] && [ "$(vm_ports "$CLONE")" = "-" ] && [ "$(vm_ports "$VM")" = "47814:8000" ]; then
  pass "a clone of a VM with ports is given none"
  vm_serve "$CLONE" 0.0.0.0 8000
  sleep 10
  if [ -z "$(from_here 47814)" ]; then pass "and its source's port does not answer"; else fail "47814 answers from the clone"; fi
else fail "the clone ($(vm_status "$CLONE"), ports '$(vm_ports "$CLONE")'; its source '$(vm_ports "$VM")')" "$out"; fi
"$ATEAM" vm rm "$CLONE" >/dev/null 2>&1

out=$("$ATEAM" vm up "$VM" --port 47816:8000 2>&1)
vm_serve "$VM" 127.0.0.1 8000
if [ "$(vm_ports "$VM")" = "47816:8000" ] && wait_port 47816 "guest port 8000"; then pass "ateam vm up --port: the port answers"; else fail "ateam vm up --port (ports '$(vm_ports "$VM")')" "$out"; fi

echo "===== 11. a clone of a VM that had the folder read-only, given it writable"
RO=vmtest-ro
RW=vmtest-rw
HERE=$(pwd -P)
"$ATEAM" vm up "$RO" --image docker --mount "$HERE" >/dev/null 2>&1
"$ATEAM" vm stop "$RO" >/dev/null 2>&1
out=$("$ATEAM" vm up "$RW" --from "$RO" --mount "$HERE:w" 2>&1)
rm -f "$HERE/rw-probe"
wrote=$("$ATEAM" vm exec "$RW" -- sh -c "touch '$HERE/rw-probe' && echo wrote" 2>&1)
if [ "$wrote" = wrote ] && [ -e "$HERE/rw-probe" ]; then pass "the clone writes in the folder"; else fail "the clone's folder is not writable" "$out
$wrote
$("$ATEAM" vm exec "$RW" -- sh -c "findmnt -no OPTIONS '$HERE'" 2>&1)"; fi
"$ATEAM" vm rm "$RW" >/dev/null 2>&1
"$ATEAM" vm rm "$RO" >/dev/null 2>&1

echo "===== 12. this folder's VM made from the VM of another folder (ateam vm up BLOCK --from VM)"
SECOND="$BASE/second"
mkdir -p "$SECOND" && cd "$SECOND" || exit 2
echo "seen in the second folder" > marker.txt
printf 'profile "vmtest-second" {\n  vm "docker" { ports = ["0:8000"] }\n}\n' > second.hcl
FROM_ARGS="--profile capability/docker-project --profile ./second.hcl"
"$ATEAM" vm up "$VM" >/dev/null 2>&1
limactl shell --start=false "$VM" -- sh -c 'echo "made in the first" > "$HOME/from-first.txt"' 2>/dev/null
# shellcheck disable=SC2086
out=$("$ATEAM" vm up docker --from "$VM" $FROM_ARGS 2>&1)
case "$out" in *"is Running"*"ateam vm stop $VM"*) pass "a source that runs is refused, with the command that stops it" ;; *) fail "a running source" "$out" ;; esac
if [ "$(vm_status "$VM")" = Running ] && [ -z "$(vm_name second)" ]; then pass "and it is left running, with no VM made"; else fail "the source is $(vm_status "$VM"), the folder's VM '$(vm_name second)'"; fi
"$ATEAM" vm stop "$VM" >/dev/null 2>&1
out=$("$ATEAM" vm up docker --from "$VM" --mount "$SECOND" 2>&1)
case "$out" in *"do not apply"*) pass "--mount is refused with a vm block and --from" ;; *) fail "--mount with a vm block and --from" "$out" ;; esac
# shellcheck disable=SC2086
out=$("$ATEAM" vm up docker --from "$VM" $FROM_ARGS 2>&1)
VM3=$(vm_name second)
if [ -n "$VM3" ] && [ "$(vm_status "$VM3")" = Running ]; then pass "the folder's VM of the block is made and runs ($VM3)"; else fail "the folder's VM from $VM" "$out"; fi
case "$out" in *"DOCKER_HOST="*"$VM3"*) pass "what reaches its Docker is printed" ;; *) fail "no DOCKER_HOST of $VM3" "$out" ;; esac
AUTO=$(vm_ports "$VM3")
AUTO=${AUTO%:8000}
if [ "${AUTO:-0}" -ge 20000 ] 2>/dev/null && [ "$AUTO" -lt 32768 ]; then pass "its ports are the configuration's, not its source's: a port left to ateam (0:8000) is $AUTO here"; else fail "its ports: '$(vm_ports "$VM3")', want one from 20000 to 32767 to 8000" "$out"; fi
vm_serve "$VM3" 127.0.0.1 8000
if wait_port "$AUTO" "guest port 8000"; then pass "and it answers on this machine"; else fail "$AUTO to 8000" "$(tail -5 "$LIMA_HOME/$VM3/ha.stderr.log")"; fi
out=$("$ATEAM" vm exec docker -- sh -c 'cat "$HOME/from-first.txt"; cat marker.txt; [ -e "$1" ] && echo source-folder-seen' sh "$WORK/marker.txt" 2>&1)
case "$out" in *"made in the first"*) pass "it has the disk of its source" ;; *) fail "the disk of the source" "$out" ;; esac
case "$out" in *"seen in the second folder"*) pass "it mounts this folder" ;; *) fail "this folder in the VM" "$out" ;; esac
case "$out" in *source-folder-seen*) fail "it sees the folder of its source" "$out" ;; *) pass "and not the folder of its source" ;; esac
# shellcheck disable=SC2086
out=$("$ATEAM" run --profile sandbox/ateam-fence/project $FROM_ARGS -- sh -c 'docker run --rm -v "$PWD:/w" curlimages/curl cat /w/marker.txt; echo "port of 8000: $ATEAM_VM_PORT_8000"' 2>&1)
case "$out" in *"seen in the second folder"*) pass "a launch here uses it" ;; *) fail "a launch with the VM made from another" "$out" ;; esac
case "$out" in *"port of 8000: $AUTO"*) pass "the launch is told the port in ATEAM_VM_PORT_8000" ;; *) fail "ATEAM_VM_PORT_8000 in the launch, want $AUTO" "$out" ;; esac
case "$out" in *"was made from the image"*|*"its mounts change"*|*"its ports change"*) fail "the launch changed it, or said it is from another image" "$out" ;; *) pass "the launch does not say it is from another image, and restarts nothing" ;; esac
# shellcheck disable=SC2086
out=$("$ATEAM" vm up docker --from "$VM" $FROM_ARGS 2>&1)
case "$out" in *"already"*) pass "a second --from is refused: the VM exists" ;; *) fail "--from on a VM that exists" "$out" ;; esac
"$ATEAM" vm rm "$VM3" >/dev/null 2>&1
cd "$WORK" || exit 2

echo "===== what the VM was refused"
"$ATEAM" vm log "$VM" --blocked 2>/dev/null | awk '{print $3}' | sort | uniq -c | sed 's/^/      /'
echo "===== cleanup: the test's VM (the image is kept)"
"$ATEAM" vm rm "$VM" >/dev/null 2>&1 && echo "removed $VM"
[ -n "$VM2" ] && "$ATEAM" vm rm "$VM2" >/dev/null 2>&1 && echo "removed $VM2"
if [ "$fails" -eq 0 ]; then echo "test-vm: all passed"; else echo "test-vm: $fails failed"; fi
exit "$fails"
