#!/bin/sh
# Real runs of a profile's VM (ateam vm): `make test-vm`.
#
# Starts real Lima VMs, so it runs from a plain terminal, not from inside
# an agent's sandbox. Needs limactl 2.2+, the docker command, and on Linux
# qemu-system-<arch>. The first run builds the image of vm "docker"
# (several minutes, a few GiB under ~/.ateam/lima); it is kept. The
# test's own VM is removed at the end.
#
# What it shows, with a launch under sandbox/ateam-fence/project and the
# built-in profile capability/docker:
#   1. the launch reaches the Docker of a VM of its own
#   2. the VM reaches nothing without its proxy
#   3. a container, told no proxy, reaches a host of the VM's domains,
#      and no other (transparent mode)
#      (and `docker build` pulls its base image: the token of the pull is
#      asked for from inside the sandbox)
#   4. a container sees the launch's folder, mounted
#   5. the VM is stopped once unused (idle_stop, 10 s here)
#   6. a place's command starts it again by itself
#   7. ateam-vm-up starts it again from inside a session
#   8. ateam-vm-exec runs a command in it from inside a session, and the
#      skill that tells an agent of its VM is installed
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
# A profile file. It changes the built-in vm "docker" for this folder's
# launches: how long the VM idles (never, by default) and what it sees
# (nothing, by default). Its profile adds nothing: a file that is named
# is loaded for the session and for its places alike.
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
export LIMA_HOME="$HOME/.ateam/lima"
SESSION="--profile sandbox/ateam-fence/project --profile dev/go --profile capability/docker --profile ./vmtest.hcl"
PLACE="sandbox/ateam-fence/project,capability/docker"
fails=0
pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1"; [ $# -gt 1 ] && echo "$2" | sed 's/^/      /' | tail -12; fails=$((fails + 1)); }
vm_name() { "$ATEAM" vm ls 2>/dev/null | awk '$1 ~ /^vmtest-[0-9a-f]+-docker$/ {print $1}'; }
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

echo "===== 2b. SOCKS, through the same proxy (ALL_PROXY, as the VM was told it)"
out=$(limactl shell --start=false "$VM" -- sh -c 'set -a; . /etc/environment; set +a
  curl -s -m 15 -o /dev/null -w "listed %{http_code}\n" --noproxy "" -x "$ALL_PROXY" https://registry-1.docker.io/v2/
  curl -s -m 15 -o /dev/null -w "other %{http_code}\n" --noproxy "" -x "$ALL_PROXY" https://example.com/ || echo "other refused"' 2>&1)
case "$out" in *"listed 401"*) pass "a listed host answers by SOCKS (401 from the registry)" ;; *) fail "a listed host by SOCKS" "$out" ;; esac
case "$out" in *"other 200"*) fail "a host on no list was reached by SOCKS" "$out" ;; *) pass "a host on no list is refused by SOCKS" ;; esac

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

echo "===== 5. idle stop (10 s with no launch and no request)"
if wait_status "$VM" Stopped 90; then pass "the VM was stopped"; else fail "the VM still runs after 90 s" "$(cat "$HOME/.ateam/state/vm/$VM/logs/keeper.log" 2>/dev/null)"; fi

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
if [ -f .claude/skills/ateam-vm/SKILL.md ] && [ -f .agents/skills/ateam-vm/SKILL.md ]; then pass "the skill that tells an agent of its VM is installed, for Claude Code and for Codex"; else fail "no ateam-vm/SKILL.md under .claude/skills or .agents/skills"; fi

echo "===== what the VM was refused"
"$ATEAM" vm log "$VM" --blocked 2>/dev/null | awk '{print $3}' | sort | uniq -c | sed 's/^/      /'
echo "===== cleanup: the test's VM (the image is kept)"
"$ATEAM" vm rm "$VM" >/dev/null 2>&1 && echo "removed $VM"
if [ "$fails" -eq 0 ]; then echo "test-vm: all passed"; else echo "test-vm: $fails failed"; fi
exit "$fails"
