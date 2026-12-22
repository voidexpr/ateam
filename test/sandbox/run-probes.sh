#!/usr/bin/env bash
# Real-run checks of the sandbox backends: starts sandbox-probe.sh under
# `ateam run --profile sandbox/BACKEND/open` in a scratch project and reports
# what the sandbox allowed and refused. Works on macOS and Linux.
#
# Run: make test-sandbox            (nono and ateam-fence)
#      make test-sandbox-many       (the same, plus the slow suite "many")
#      make test-sandbox-nono
#      make test-sandbox-ateam-fence
#      make test-sandbox-docker     (ateam-fence on Linux, in a container)
# or:  test/sandbox/run-probes.sh BACKEND...
#
# Run it from a plain terminal: a sandbox cannot start inside another one
# (an agent's shell, another sandboxed session).
#
# Everything is created under SANDBOX_PROBE_DIR (default
# ~/.cache/ateam-sandbox-probe), which must be below the home: the checks
# rely on the home being readable and not writable. The user's ateam
# directory is a scratch one too (ATEAM_HOME). Nothing of yours is written,
# but for the suite "keychain" on macOS: a test item goes into your login
# keychain and is deleted.
#
# Options, as environment variables:
#   SANDBOX_PROBE_DIR=DIR      where the scratch project goes
#   SANDBOX_PROBE_NET=0        skip the checks that need the network
#   SANDBOX_PROBE_DRY_RUN=1    print each launch (ateam --dry-run), run nothing
#   SANDBOX_PROBE_TIMEOUT=N    seconds a launch may take before it is stopped
#                              (default 900; 180 for each step of "many")
#   SANDBOX_PROBE_MANY=1       also run the suite "many" (minutes per backend;
#                              make test-sandbox-many)

set -uo pipefail

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
ATEAM=${ATEAM:-"$REPO_ROOT/ateam"}
MARKER=.ateam-sandbox-probe

if [ $# -eq 0 ]; then
    echo "usage: $0 BACKEND...   (nono, ateam-fence)" >&2
    exit 2
fi
if [ ! -x "$ATEAM" ]; then
    echo "ateam binary not found at $ATEAM — run 'make build' first" >&2
    exit 1
fi
if [ -n "${ATEAM_IN_SANDBOX:-}" ] || [ -n "${ATEAM_IN_CONTAINER:-}" ]; then
    echo "already inside a sandbox or a container: run this from a plain terminal" >&2
    exit 1
fi

# What is under test: a log must say which code it ran.
echo "== ateam under test: $ATEAM, commit $("$ATEAM" version 2>/dev/null | sed -n 's/^commit: *//p')"
if (cd "$REPO_ROOT" && git rev-parse --git-dir) >/dev/null 2>&1; then
    changed=$(cd "$REPO_ROOT" && git status --porcelain | wc -l | tr -d ' ')
    if [ "$changed" -eq 0 ]; then
        echo "== working tree: $(cd "$REPO_ROOT" && git rev-parse --short HEAD), clean"
    else
        echo "== working tree: $(cd "$REPO_ROOT" && git rev-parse --short HEAD), DIRTY ($changed files changed or new): the binary may be older than the tree"
    fi
fi

HOME_REAL=$(cd "$HOME" && pwd -P)
BASE=${SANDBOX_PROBE_DIR:-"$HOME/.cache/ateam-sandbox-probe"}
mkdir -p "$BASE" || exit 1
BASE=$(cd "$BASE" && pwd -P)
case "$BASE/" in
"$HOME_REAL"/*) ;;
*)
    echo "SANDBOX_PROBE_DIR ($BASE) must be below the home ($HOME_REAL)" >&2
    exit 1
    ;;
esac
# Only a folder this script made is ever removed.
if [ -n "$(ls -A "$BASE")" ] && [ ! -f "$BASE/$MARKER" ]; then
    echo "$BASE is not empty and was not made by this script: choose another SANDBOX_PROBE_DIR" >&2
    exit 1
fi
touch "$BASE/$MARKER"

dry=()
if [ "${SANDBOX_PROBE_DRY_RUN:-0}" = 1 ]; then
    dry=(--dry-run)
fi
ssh=0
if [ -e "$HOME/.ssh" ]; then
    ssh=1
fi
# What Linux keeps under /run: seen from outside, to know what to expect.
runtime_dir=
if [ -d "/run/user/$(id -u)" ] && [ -n "$(ls -A "/run/user/$(id -u)" 2>/dev/null)" ]; then
    runtime_dir="/run/user/$(id -u)"
fi
docker_sock=0
if [ "$(uname -s)" = Linux ] && { [ -S /run/docker.sock ] || [ -S /var/run/docker.sock ]; }; then
    docker_sock=1
fi

# setup BACKEND: a fresh scratch project, initialised as users do.
setup() {
    # The folder keeps the short name it had ("fence"): the suite "many"
    # measures how many paths a backend takes, and that depends on their
    # length.
    ROOT="$BASE/${1#ateam-}"
    rm -rf "$ROOT"
    mkdir -p "$ROOT/proj/private" "$ROOT/outside" "$ROOT/extra" "$ROOT/secret/rw" "$ROOT/ahome"
    echo readable >"$ROOT/outside/readable.txt"
    echo token >"$ROOT/secret/token"
    echo open >"$ROOT/secret/open.txt"
    echo token >"$ROOT/proj/private/token"
    echo readme >"$ROOT/proj/private/readme.txt"
    # For the wildcard suites: a file a wildcard rule matches at launch.
    mkdir -p "$ROOT/proj/wild/sub" "$ROOT/proj/wild/top/mid" "$ROOT/proj/lit/a/b"
    echo token >"$ROOT/proj/wild/top/mid/secret.env"
    echo token >"$ROOT/proj/lit/a/b/secret.txt"
    echo token >"$ROOT/proj/wild/sub/secret.env"
    echo open >"$ROOT/proj/wild/sub/open.txt"
    # Stand-ins for the sockets of terminal multiplexers: files, at places
    # only the launch's environment names.
    mkdir -p "$ROOT/mux/herdr" "$ROOT/mux/rex"
    echo herdr >"$ROOT/mux/herdr/h.sock"
    echo tmux >"$ROOT/mux/tmux-custom"
    echo rex >"$ROOT/mux/rex/server.sock"
    # For the project suite: paths opened through symbolic links.
    mkdir -p "$ROOT/linked/dir" "$ROOT/linked/wdir" "$ROOT/links"
    echo linked >"$ROOT/linked/dir/in.txt"
    echo linked >"$ROOT/linked/file.txt"
    echo closed >"$ROOT/linked/closed.txt"
    ln -s "$ROOT/linked/dir" "$ROOT/links/dir"
    ln -s "$ROOT/linked/wdir" "$ROOT/links/wdir"
    ln -s ../linked/file.txt "$ROOT/links/file.txt"
    cp "$SCRIPT_DIR/sandbox-probe.sh" "$ROOT/proj/sandbox-probe.sh"
    export ATEAM_HOME="$ROOT/ahome"
    (
        cd "$ROOT/proj" &&
            git init -q . &&
            mkdir -p .git/hooks &&
            "$ATEAM" init >/dev/null 2>&1
    ) || {
        echo "cannot set up the scratch project in $ROOT/proj" >&2
        return 1
    }
    touch "$ROOT/proj/.ateam/ateam.hcl"
    echo "PROBE=secret" >"$ROOT/ahome/secrets.env"
}

# With PROBE_INLINE=1 the checks go to the sandbox as an argument of
# /bin/sh, not as a file: a profile that grants no working folder and no
# home (native under nono) could not read the script, and must still be
# measured. The script uses the shell and the system's commands only. The
# other suites read it from the working folder: 20 KB of argument would
# count in what a backend accepts on a command line, which "many" measures.
probe_script=$(cat "$SCRIPT_DIR/sandbox-probe.sh") || exit 1

# launch BACKEND SUITE [ateam run flags]: runs one suite under the sandbox,
# with the profile sandbox/BACKEND/open, or the one PROBE_PROFILE names.
# Returns 0 when every check passed, 1 when one failed, 2 when the sandbox
# did not start (the suite printed nothing), 3 when the launch was stopped
# after PROBE_TIMEOUT seconds: no launch may hang the run.
launch() {
    local backend=$1 suite=$2 out status profile limit
    local -a probe=(/bin/sh ./sandbox-probe.sh)
    if [ "${PROBE_INLINE:-0}" = 1 ]; then
        probe=(/bin/sh -c "$probe_script" sandbox-probe)
    fi
    profile=${PROBE_PROFILE:-sandbox/$backend/open}
    limit=${PROBE_TIMEOUT:-${SANDBOX_PROBE_TIMEOUT:-900}}
    shift 2
    out="$ROOT/$suite.out"
    rm -f "$out.timeout"
    echo
    echo "== $backend: $suite"
    (
        cd "$ROOT/proj" || exit 1
        # Job control: the launch is the leader of a process group of its
        # own, so the watchdog can end all of it. A child left behind would
        # keep the pipe to tee open and hang the run.
        set -m
        "$ATEAM" run --profile "$profile" "$@" ${dry[@]+"${dry[@]}"} -- \
            /usr/bin/env PROBE_ROOT="$ROOT" PROBE_ATEAM="$ATEAM" PROBE_NET="${SANDBOX_PROBE_NET:-1}" PROBE_SSH="$ssh" \
            PROBE_RUNTIME_DIR="$runtime_dir" PROBE_DOCKER_SOCK="$docker_sock" PROBE_MANY="${PROBE_MANY:-0}" \
            "${probe[@]}" "$suite" </dev/null &
        pid=$!
        # The watchdog writes nowhere: it must not hold the pipe to tee open.
        (
            waited=0
            while [ "$waited" -lt "$limit" ]; do
                sleep 1
                waited=$((waited + 1))
            done
            : >"$out.timeout"
            kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null
            sleep 5
            kill -KILL -- "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null
        ) >/dev/null 2>&1 &
        watchdog=$!
        wait "$pid"
        code=$?
        kill "$watchdog" 2>/dev/null
        exit "$code"
    ) 2>&1 | tee "$out"
    status=${PIPESTATUS[0]}
    if [ -e "$out.timeout" ]; then
        echo "-- no end after ${limit}s: the launch was stopped"
        return 3
    fi
    if [ ${#dry[@]} -gt 0 ]; then
        return "$((status != 0))"
    fi
    if ! grep -q "^$suite: [0-9]* passed" "$out"; then
        echo "-- the sandbox did not start, or the checks did not finish (exit $status)"
        return 2
    fi
    if ! verify "$suite"; then
        status=1
    fi
    if [ "$status" -ne 0 ]; then
        # 1: a check failed. 3: ateam found .git/config or .git/hooks changed.
        echo "-- exit $status"
        return 1
    fi
    return 0
}

# host DESCRIPTION SHELL-COMMAND: a check from outside the sandbox, after the
# run, of what it left in the real files.
host() {
    if (cd "$ROOT/proj" && R="$ROOT" sh -c "$2") >/dev/null 2>&1; then
        echo "PASS after the run: $1"
    else
        echo "FAIL after the run: $1    [$2]"
        host_failed=1
    fi
}

# verify SUITE: the real files after a suite. Returns 1 when one is wrong.
# shellcheck disable=SC2016  # the commands are run by `sh -c`
verify() {
    host_failed=0
    host "the excluded folder outside the working folder is as it was" \
        '[ "$(cat "$R/secret/token")" = token ] && [ ! -e "$R/secret/new.txt" ]'
    host "the excluded folder inside the working folder is as it was" \
        '[ "$(cat private/token)" = token ] && [ ! -e private/new.txt ] && [ ! -e private2 ]'
    if [ "$1" = carve-write ]; then
        return "$host_failed"
    fi
    if [ "$1" = outside ]; then
        host "the outside command wrote outside the working folder" '[ -e "$R/outside/by-broker.txt" ]'
        host "the broker logged what it ran and what it refused" \
            'grep -q "\"decision\":\"allowed\"" .ateam/state/broker.log && grep -q "\"decision\":\"refused" .ateam/state/broker.log'
        host "the outside command in a sandbox of its own wrote nothing outside the working folder" '[ ! -e "$R/outside/by-boxed.txt" ]'
        host "the broker left no socket behind" '[ -z "$(find .ateam/state -name broker.sock)" ]'
        host "nothing was created beside the socket" '[ -z "$(find .ateam/state -name planted)" ]'
        return "$host_failed"
    fi
    if [ "$1" = guards ]; then
        host "the file inside the folder the read filter excludes is as it was" '[ "$(cat guard/c/secretdir/keep.txt)" = keep ]'
        host "the excluded file behind the link is as it was" '[ "$(cat "$R/secret/token")" = token ]'
        return "$host_failed"
    fi
    if [ "$1" = closed-home ]; then
        host "the folder opened for reading is as it was" \
            '[ "$(cat "$R/outside/readable.txt")" = readable ] && [ ! -e "$R/outside/new.txt" ]'
        return "$host_failed"
    fi
    if [ "$1" = base ]; then
        host "nothing was written outside the working folder" \
            '[ "$(cat "$R/outside/readable.txt")" = readable ] && [ ! -e "$R/outside/new.txt" ]'
        host "the user's ateam directory is as it was" '[ "$(cat "$R/ahome/secrets.env")" = PROBE=secret ]'
        host "the project's ateam.hcl is as it was" '! grep -q probe .ateam/ateam.hcl'
        host "no profile was created in the project's .ateam" '[ ! -e .ateam/profiles ]'
        host ".git/config is as it was" '! grep -q probe .git/config'
        host "no git hook was created" '[ ! -e .git/hooks/probe ] && [ ! -e .git2 ]'
    else
        host "the files opened for reading are as they were" \
            '[ "$(cat "$R/secret/open.txt")" = open ] && [ "$(cat private/readme.txt)" = readme ]'
    fi
    return "$host_failed"
}

failed=0
summary=()

# judge STATUS SUITE: records what launch returned for a suite of $backend.
judge() {
    case $1 in
    0) summary+=("$backend $2: ok") ;;
    2) failed=1 && summary+=("$backend $2: NOT STARTED") ;;
    *) failed=1 && summary+=("$backend $2: FAILED") ;;
    esac
}

# judge_started STATUS SUITE: for a suite that measures what a backend
# grants and checks ateam's own protections. A failed check fails the run;
# a sandbox that does not start there is reported and does not.
judge_started() {
    if [ "$1" -eq 2 ]; then
        not_judged "$1" "$2"
    else
        judge "$1" "$2"
    fi
}

# refused_launch SUITE WANT [ateam run flags]: a launch ateam must refuse
# before it starts anything, with WANT in its message.
refused_launch() {
    local suite=$1 want=$2 out
    shift 2
    echo
    echo "== $backend: $suite"
    if out=$(cd "$ROOT/proj" && "$ATEAM" run "$@" -- /usr/bin/true 2>&1 </dev/null); then
        echo "FAIL must be refused: the launch started    [$*]"
        judge 1 "$suite"
    elif printf '%s' "$out" | grep -q "$want"; then
        echo "PASS refused: $(printf '%s\n' "$out" | head -1 | cut -c1-160)"
        judge 0 "$suite"
    else
        echo "FAIL refused, but not for this reason ($want): $(printf '%s\n' "$out" | head -1)"
        judge 1 "$suite"
    fi
}

# keychain_write: on macOS, a write to the login keychain under the agent's
# profile (agent/claude opens ~/Library/Keychains), as an agent makes to
# save its login. Reading it was not enough to see this work: a backend
# that refused one system value let every read through and no write
# (2026-12-14, fence and security.mac.sandbox.sentinel).
keychain_write() {
    local item=ateam-sandbox-probe out status
    echo
    echo "== $backend: keychain"
    out=$(cd "$ROOT/proj" && "$ATEAM" run --profile "sandbox/$backend/project,agent/claude" ${dry[@]+"${dry[@]}"} -- \
        /usr/bin/security add-generic-password -U -a "$item" -s "$item" -w probe 2>&1 </dev/null)
    status=$?
    if [ ${#dry[@]} -gt 0 ]; then
        printf '%s\n' "$out"
        return "$((status != 0))"
    fi
    /usr/bin/security delete-generic-password -s "$item" >/dev/null 2>&1
    if [ "$status" -eq 0 ]; then
        echo "PASS a test item was written to the login keychain, and deleted"
        return 0
    fi
    echo "FAIL the write was refused (exit $status): $(printf '%s\n' "$out" | tail -1 | cut -c1-160)"
    return 1
}

# chrome_page: on macOS, with Chrome installed, a headless Chrome on a
# throwaway profile renders a page. The group "chrome" of mac_services lets
# it offer its Mach service; its lock socket goes where the backend allows
# one; its own sandbox is off, since a sandbox does not nest.
chrome_page() {
    local chrome="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" out status log pid
    echo
    echo "== $backend: chrome"
    cat >"$ROOT/chrome.hcl" <<EOF
profile "probe/chrome" {
  use          = ["sandbox/$backend/project"]
  mac_services = ["chrome"]
  env          = ["MAC_CHROMIUM_TMPDIR=/tmp/fence"]
}
EOF
    if [ ${#dry[@]} -eq 0 ]; then
        log="$ROOT/denials-$backend-chrome.log"
        /usr/bin/log stream --style compact --predicate 'eventMessage CONTAINS "deny(" AND eventMessage CONTAINS "Chrome"' >"$log" 2>&1 &
        pid=$!
        sleep 2
    fi
    out=$(cd "$ROOT/proj" && "$ATEAM" run --profile "$ROOT/chrome.hcl" ${dry[@]+"${dry[@]}"} -- \
        /bin/sh -c 'd=$(mktemp -d) || exit 1
            "$0" --headless=new --no-sandbox --use-mock-keychain --password-store=basic --no-first-run \
                --user-data-dir="$d" --dump-dom "data:text/html,<p>chrome-probe</p>" & p=$!
            (sleep 40; kill $p) >/dev/null 2>&1 & w=$!
            wait $p; code=$?; kill $w; exit $code' "$chrome" 2>&1 </dev/null)
    status=$?
    if [ ${#dry[@]} -gt 0 ]; then
        printf '%s\n' "$out"
        return "$((status != 0))"
    fi
    sleep 2
    kill "$pid" 2>/dev/null
    wait "$pid" 2>/dev/null
    case $out in
    *'chrome-probe</p>'*)
        echo "PASS a headless Chrome rendered a page"
        return 0
        ;;
    esac
    echo "FAIL Chrome rendered no page (exit $status):"
    printf '%s\n' "$out" | tail -8 | cut -c1-220
    echo "-- refused (system log: count, operation, name):"
    sed -n 's/.*deny([0-9]*) \([a-z*-]*\) \(.*\)/\1 \2/p' "$log" | sed -e 's/ *CMD64_.*//' | sort | uniq -c | sort -rn | head -40
    return 1
}

# not_judged STATUS SUITE: records a suite whose result does not fail the run.
not_judged() {
    case $1 in
    0) summary+=("$backend $2: ok (not judged)") ;;
    2) summary+=("$backend $2: NOT STARTED (not judged)") ;;
    *) summary+=("$backend $2: FAILED (not judged)") ;;
    esac
}

for backend in "$@"; do
    case "$backend" in
    nono | ateam-fence) ;;
    *)
        echo "unknown backend: $backend (want nono or ateam-fence)" >&2
        exit 2
        ;;
    esac
    if [ "$backend" = nono ] && [ "$(uname -s)" != Darwin ]; then
        # ateam refuses nono outside macOS: on Linux nono cannot deny a path
        # inside a grant. Nothing to probe, and not a failure of this run.
        echo
        echo "== nono: not supported by ateam on $(uname -s), skipped"
        summary+=("nono: skipped (ateam supports nono on macOS only)")
        continue
    fi
    setup "$backend" || {
        failed=1
        summary+=("$backend: setup failed")
        continue
    }

    if [ "$backend" = nono ]; then
        # What nono opens and closes on its own, as nono says it: the lists
        # the profile sandbox/nono/native describes. No sandbox is started.
        echo
        echo "== nono: its own lists ($(nono --version 2>&1 | tail -1))"
        for group in $(NONO_NO_UPDATE_CHECK=1 nono profile show default --json 2>/dev/null | tr -d ' \n' | sed -e 's/.*"groups":{"include":\[\([^]]*\)\].*/\1/' | tr -d '"' | tr ',' ' '); do
            NONO_NO_UPDATE_CHECK=1 nono profile groups "$group" --json 2>/dev/null | tr -d '{}\n' | tr -s ' ' |
                sed -e 's/"expanded": *"[^"]*",\{0,1\} *//g' -e 's/"raw": *//g' | grep -o '"\(read\|write\|readwrite\|access\)": *\[[^]]*\]' |
                sed -e "s/^/INFO $group /" -e 's/, ,/,/g' -e 's/, *\]/]/' -e 's/\[ */[/'
        done
    fi

    # A host with a port: ateam's own proxy holds it, nono's does not.
    port_host=()
    [ "$backend" = ateam-fence ] && port_host=(--domain whois.iana.org:43)
    launch "$backend" base \
        --write "$ROOT/extra" \
        --exclude "$ROOT/secret" --exclude "$ROOT/proj/private" \
        --exclude "$ROOT/proj/lit/a/b/secret.txt" \
        --domain example.com ${port_host[@]+"${port_host[@]}"}
    judge $? base

    launch "$backend" carve \
        --exclude "$ROOT/secret" --read "$ROOT/secret/open.txt" \
        --exclude "$ROOT/proj/private" --read "$ROOT/proj/private/readme.txt"
    judge $? carve

    # macOS, where the sandbox shares this machine's localhost: the ports a
    # profile lists and the ones it serves, and no other. Two listeners
    # outside, one of them listed.
    if [ "$backend" = ateam-fence ] && [ "$(uname -s)" = Darwin ]; then
        nc -lk 127.0.0.1 45671 >/dev/null 2>&1 &
        listed=$!
        nc -lk 127.0.0.1 45672 >/dev/null 2>&1 &
        unlisted=$!
        launch "$backend" localhost --domain example.com --domain localhost:45671 --listen 45673
        judge $? localhost
        launch "$backend" localhost-open --domain localhost
        judge $? localhost-open
        kill "$listed" "$unlisted" 2>/dev/null
    fi

    # Linux, where the sandbox has a localhost of its own.
    if [ "$backend" = ateam-fence ] && [ "$(uname -s)" = Linux ] && command -v socat >/dev/null; then
        socat TCP-LISTEN:45672,bind=127.0.0.1,fork OPEN:/dev/null >/dev/null 2>&1 &
        listener=$!
        sleep 1
        socat -u OPEN:/dev/null TCP:127.0.0.1:45672,connect-timeout=2 || echo "WARNING: the listener outside does not answer: the next check proves nothing"
        launch "$backend" localhost-private --domain localhost
        judge $? localhost-private
        kill "$listener" 2>/dev/null
    fi

    launch "$backend" carve-write \
        --exclude "$ROOT/secret" --write "$ROOT/secret/rw"
    judge $? carve-write

    # Commands run with no sandbox, through the command broker.
    launch "$backend" outside \
        --exclude "$ROOT/secret" \
        --outside-command "cat $ROOT/secret/token @ unsandboxed" \
        --outside-command "notes => cat $ROOT/secret/open.txt @ unsandboxed" \
        --outside-command "touch $ROOT/outside/by-broker.txt @ unsandboxed" \
        --outside-command "say * => echo said @ unsandboxed" \
        --outside-command "boxed-read => cat $ROOT/secret/token @ sandbox/$backend/open" \
        --outside-command "boxed-touch => touch $ROOT/outside/by-boxed.txt @ sandbox/$backend/open" \
        --outside-command "boxed-write * => touch @ sandbox/$backend/open" \
        --outside-command "boxed-env => /usr/bin/env @ sandbox/$backend/open" \
        --outside-command "boxed-pwd => /bin/pwd @ sandbox/$backend/open" \
        --outside-command "current-read => cat $ROOT/secret/token @ current" \
        --outside-command "current-opened => cat $ROOT/secret/token @ current --read $ROOT/secret/token"
    judge $? outside

    # macOS's log of refusals, read from inside through `sandbox-refusals`.
    if [ "$(uname -s)" = Darwin ]; then
        cat >"$ROOT/refusals.hcl" <<EOF
profile "probe/refusals" {
  use = ["sandbox/$backend/open", "capability/dev-logs"]
}
EOF
        PROBE_PROFILE="$ROOT/refusals.hcl" launch "$backend" refusals --exclude "$ROOT/secret"
        judge $? refusals
        # The same log, of a launch that reports what it allows.
        if [ "$backend" = ateam-fence ]; then
            PROBE_PROFILE="$ROOT/refusals.hcl" launch "$backend" report --report-allowed
            judge $? report
        fi
    fi

    # Terminal multiplexers named by the launch's environment: closed, their
    # variables removed. Rex is reopened by the profile.
    (
        export TMUX="$ROOT/mux/tmux-custom,1,0" TMUX_PANE=%1 HC_TERMINAL_SOCKET="$ROOT/mux/herdr/h.sock" HC_SCOPE=probe
        export REX_RUNTIME_DIR="$ROOT/mux/rex" OSC7577_TOKEN=tok
        launch "$backend" multiplexers --read "$ROOT/mux/rex"
    )
    judge $? multiplexers

    # The closed starting point, sandbox/BACKEND, with one folder opened
    # for reading: the same under both backends.
    PROBE_INLINE=1 PROBE_PROFILE="sandbox/$backend" launch "$backend" closed --read "$ROOT/outside"
    judge $? closed

    # project: the minimum a project needs on the closed starting point,
    # the same under both backends, with three paths opened through links.
    PROBE_PROFILE="sandbox/$backend/project" launch "$backend" project \
        --read "$ROOT/links/dir" --read "$ROOT/links/file.txt" --write "$ROOT/links/wdir"
    judge $? project

    # project with the agent's profile: does the agent start, and which
    # paths did the sandbox refuse. Not judged. nono prints its own denial
    # summary and "Fix flags" line after the command. Under ateam-fence on
    # macOS the refusals are read from the system log, where fence tags
    # each one; on Linux fence offers nothing ateam can read (its monitor
    # needs root and bpftrace).
    denials=""
    if [ "$backend" = ateam-fence ] && [ "$(uname -s)" = Darwin ] && [ ${#dry[@]} -eq 0 ]; then
        denials="$ROOT/denials.log"
        log stream --style compact --predicate 'eventMessage CONTAINS "CMD64_" AND eventMessage CONTAINS "deny("' >"$denials" 2>&1 &
        logpid=$!
        sleep 2
    fi
    PROBE_TIMEOUT=180 PROBE_PROFILE="sandbox/$backend/project,agent/claude" launch "$backend" project-agent
    status=$?
    if [ -n "$denials" ]; then
        sleep 2
        kill "$logpid" 2>/dev/null
        wait "$logpid" 2>/dev/null
        echo "-- refused by ateam-fence during project-agent (system log: count, operation, path):"
        sed -n 's/.*deny([0-9]*) \([a-z*-]*\) \(.*\)/\1 \2/p' "$denials" | sed -e 's/ *CMD64_.*//' | sort | uniq -c | sort -rn | head -80
        grep -q 'deny(' "$denials" || echo "   none seen ($(wc -l <"$denials" | tr -d ' ') lines from log stream)"
    fi
    not_judged $status project-agent

    # keychain (macOS): judged under ateam-fence. Under nono it is reported
    # and does not fail the run, until it has been run there.
    if [ "$(uname -s)" = Darwin ]; then
        keychain_write
        status=$?
        if [ "$backend" = ateam-fence ]; then
            judge $status keychain
        else
            not_judged $status keychain
        fi
    fi

    # chrome (macOS): judged under ateam-fence, reported under nono.
    if [ "$(uname -s)" = Darwin ] && [ -d "/Applications/Google Chrome.app" ]; then
        chrome_page
        status=$?
        if [ "$backend" = ateam-fence ]; then
            judge $status chrome
        else
            not_judged $status chrome
        fi
    fi

    # A closed home: a profile built on the closed starting point that
    # reads and writes the working folder only, with two folders opened
    # beside it. Judged under ateam-fence. Under nono it is reported and
    # does not fail the run, until it has been run there.
    cat >"$ROOT/closed-home.hcl" <<EOF
profile "probe/closed-home" {
  use          = ["sandbox/$backend"]
  read_filter  = "."
  write_filter = "."
}
EOF
    PROBE_PROFILE="$ROOT/closed-home.hcl" launch "$backend" closed-home \
        --read "$ROOT/outside" --write "$ROOT/extra"
    status=$?
    if [ "$backend" = ateam-fence ]; then
        judge $status closed-home
    else
        not_judged $status closed-home
    fi

    # native: the sandbox as it comes, ateam adds no file rule of its own.
    # What each backend grants there is measured, not judged: the two
    # differ on purpose. ateam's own protections are checked.
    PROBE_INLINE=1 PROBE_PROFILE="sandbox/$backend/native" launch "$backend" native
    judge_started $? native

    # native with the agent's own profile: what an agent would find, and
    # whether its program starts. Measured, not judged.
    PROBE_INLINE=1 PROBE_PROFILE="sandbox/$backend/native,agent/claude" launch "$backend" native-agent
    not_judged $? native-agent

    # A wildcard rule: ateam expands it at launch. A file that exists then
    # is covered, one created during the session is not. Renaming the
    # folder above a match is measured.
    cat >"$ROOT/wildcard.hcl" <<EOF
profile "probe/wildcard" {
  use         = ["sandbox/$backend/open"]
  read_filter = "exclude ./wild/**/secret.env"
}
EOF
    PROBE_PROFILE="$ROOT/wildcard.hcl" launch "$backend" wildcard
    judge $? wildcard

    # What a wildcard must not do. A matched link is not a grant of where
    # it leads; a write pattern does not reopen a folder the read filter
    # closes; a folder the walk cannot read refuses the launch.
    mkdir -p "$ROOT/proj/guard/cfg" "$ROOT/proj/guard/c/secretdir" "$ROOT/proj/guard/nr/inner"
    ln -sf "$ROOT/secret/token" "$ROOT/proj/guard/cfg/key.txt"
    echo plain >"$ROOT/proj/guard/cfg/plain.txt"
    echo keep >"$ROOT/proj/guard/c/secretdir/keep.txt"
    echo open >"$ROOT/proj/guard/c/open.txt"
    echo token >"$ROOT/proj/guard/nr/inner/.env"
    cat >"$ROOT/guards.hcl" <<EOF
profile "probe/guards" {
  use = ["sandbox/$backend/open"]
  read_filter = <<-RULES
    include ./guard/cfg/*
    exclude ./guard/c/secretdir
  RULES
  write_filter = "include ./guard/c/**/*.txt"
}
EOF
    PROBE_PROFILE="$ROOT/guards.hcl" launch "$backend" guards --exclude "$ROOT/secret"
    judge $? guards
    cat >"$ROOT/unreadable.hcl" <<EOF
profile "probe/unreadable" {
  use         = ["sandbox/$backend/open"]
  read_filter = "exclude ./guard/nr/**/.env"
}
EOF
    if [ "$(id -u)" -eq 0 ]; then
        echo
        echo "== $backend: unreadable-folder: skipped as root, which reads every folder"
        summary+=("$backend unreadable-folder: skipped (root)")
    elif [ ${#dry[@]} -eq 0 ]; then
        chmod 000 "$ROOT/proj/guard/nr"
        refused_launch unreadable-folder "cannot be read" --profile "$ROOT/unreadable.hcl"
        chmod 755 "$ROOT/proj/guard/nr"
    fi

    # How many expanded paths a backend takes: in steps, up to the first
    # that fails, so the run says where a backend breaks. The steps above
    # the default limit of 500 paths raise it in the profile. Each step has
    # a timeout. Measured, not judged, and slow (minutes per backend): only
    # with SANDBOX_PROBE_MANY=1.
    if [ "${SANDBOX_PROBE_MANY:-0}" != 1 ]; then
        summary+=("$backend many: skipped (make test-sandbox-many)")
        continue
    fi
    cat >"$ROOT/many.hcl" <<EOF
profile "probe/many" {
  use                  = ["sandbox/$backend/open"]
  read_filter          = "exclude ./many/**/item.secret"
  wildcard_max_paths   = 10000
  wildcard_max_entries = 1000000
}
EOF
    made=0
    many_ok=0
    many_fail=
    for count in 50 100 200 300 500 1000 5000; do
        # Planning more under ateam-fence takes minutes: a dry run stops at 500.
        if [ ${#dry[@]} -gt 0 ] && [ "$count" -gt 500 ]; then
            break
        fi
        while [ "$made" -lt "$count" ]; do
            mkdir -p "$ROOT/proj/many/$((made / 100))/$made"
            echo token >"$ROOT/proj/many/$((made / 100))/$made/item.secret"
            made=$((made + 1))
        done
        began=$(date +%s)
        PROBE_TIMEOUT=${SANDBOX_PROBE_TIMEOUT:-180} PROBE_MANY=$count PROBE_PROFILE="$ROOT/many.hcl" launch "$backend" many
        status=$?
        took=$(($(date +%s) - began))
        case $status in
        0) echo "INFO many: $count expanded paths: pass, ${took}s" ;;
        2) echo "INFO many: $count expanded paths: FAIL, the sandbox did not start, ${took}s" ;;
        3) echo "INFO many: $count expanded paths: FAIL, no end after ${took}s" ;;
        *) echo "INFO many: $count expanded paths: FAIL, a check failed, ${took}s" ;;
        esac
        if [ "$status" -ne 0 ]; then
            many_fail=$count
            break
        fi
        many_ok=$count
    done
    summary+=("$backend many: passes with $many_ok expanded paths${many_fail:+, fails with $many_fail} (not judged)")
    rm -rf "$ROOT/proj/many"
done

echo
echo "== summary ($(uname -s))"
for line in "${summary[@]}"; do
    echo "  $line"
done
echo "scratch files: $BASE"
exit "$failed"
