#!/usr/bin/env bash
# Real-run checks of the sandbox backends: starts sandbox-probe.sh under
# `ateam run --profile sandbox/BACKEND/open` in a scratch project and reports
# what the sandbox allowed and refused. Works on macOS and Linux.
#
# Run: make test-sandbox            (nono and fence)
#      make test-sandbox-nono
#      make test-sandbox-fence
#      make test-sandbox-docker     (fence on Linux, in a container)
# or:  test/sandbox/run-probes.sh BACKEND...
#
# Run it from a plain terminal: a sandbox cannot start inside another one
# (an agent's shell, another sandboxed session).
#
# Everything is created under SANDBOX_PROBE_DIR (default
# ~/.cache/ateam-sandbox-probe), which must be below the home: the checks
# rely on the home being readable and not writable. The user's ateam
# directory is a scratch one too (ATEAM_HOME). Nothing of yours is written.
#
# Options, as environment variables:
#   SANDBOX_PROBE_DIR=DIR      where the scratch project goes
#   SANDBOX_PROBE_NET=0        skip the checks that need the network
#   SANDBOX_PROBE_DRY_RUN=1    print each launch (ateam --dry-run), run nothing

set -uo pipefail

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
ATEAM=${ATEAM:-"$REPO_ROOT/ateam"}
MARKER=.ateam-sandbox-probe

if [ $# -eq 0 ]; then
    echo "usage: $0 BACKEND...   (nono, fence)" >&2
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
    ROOT="$BASE/$1"
    rm -rf "$ROOT"
    mkdir -p "$ROOT/proj/private" "$ROOT/outside" "$ROOT/extra" "$ROOT/secret/rw" "$ROOT/ahome"
    echo readable >"$ROOT/outside/readable.txt"
    echo token >"$ROOT/secret/token"
    echo open >"$ROOT/secret/open.txt"
    echo token >"$ROOT/proj/private/token"
    echo readme >"$ROOT/proj/private/readme.txt"
    # Stand-ins for the sockets of terminal multiplexers: files, at places
    # only the launch's environment names.
    mkdir -p "$ROOT/mux/herdr" "$ROOT/mux/rex"
    echo herdr >"$ROOT/mux/herdr/h.sock"
    echo tmux >"$ROOT/mux/tmux-custom"
    echo rex >"$ROOT/mux/rex/server.sock"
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

# launch BACKEND SUITE [ateam run flags]: runs one suite under the sandbox.
# Returns 0 when every check passed, 1 when one failed, 2 when the sandbox
# did not start (the suite printed nothing).
launch() {
    local backend=$1 suite=$2 out status
    shift 2
    out="$ROOT/$suite.out"
    echo
    echo "== $backend: $suite"
    (
        cd "$ROOT/proj" &&
            "$ATEAM" run --profile "sandbox/$backend/open" "$@" ${dry[@]+"${dry[@]}"} -- \
                /usr/bin/env PROBE_ROOT="$ROOT" PROBE_ATEAM="$ATEAM" PROBE_NET="${SANDBOX_PROBE_NET:-1}" PROBE_SSH="$ssh" \
                PROBE_RUNTIME_DIR="$runtime_dir" PROBE_DOCKER_SOCK="$docker_sock" \
                /bin/sh ./sandbox-probe.sh "$suite" </dev/null
    ) 2>&1 | tee "$out"
    status=${PIPESTATUS[0]}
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

for backend in "$@"; do
    case "$backend" in
    nono | fence) ;;
    *)
        echo "unknown backend: $backend (want nono or fence)" >&2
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

    launch "$backend" base \
        --write "$ROOT/extra" \
        --exclude "$ROOT/secret" --exclude "$ROOT/proj/private" \
        --domain example.com
    judge $? base

    launch "$backend" carve \
        --exclude "$ROOT/secret" --read "$ROOT/secret/open.txt" \
        --exclude "$ROOT/proj/private" --read "$ROOT/proj/private/readme.txt"
    judge $? carve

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
        --outside-command "boxed-pwd => /bin/pwd @ sandbox/$backend/open"
    judge $? outside

    # Terminal multiplexers named by the launch's environment: closed, their
    # variables removed. Rex is reopened by the profile.
    (
        export TMUX="$ROOT/mux/tmux-custom,1,0" TMUX_PANE=%1 HC_TERMINAL_SOCKET="$ROOT/mux/herdr/h.sock" HC_SCOPE=probe
        export REX_RUNTIME_DIR="$ROOT/mux/rex" OSC7577_TOKEN=tok
        launch "$backend" multiplexers --read "$ROOT/mux/rex"
    )
    judge $? multiplexers

    # The home excluded as a whole: not a supported profile yet (a profile
    # reads the home and subtracts from it). Reported so the answer is
    # known per backend; it does not fail the run.
    launch "$backend" closed-home \
        --exclude "$HOME" --read "$ROOT/outside" --write "$ROOT/extra"
    case $? in
    0) summary+=("$backend closed-home: ok (not judged)") ;;
    2) summary+=("$backend closed-home: NOT STARTED (not judged)") ;;
    *) summary+=("$backend closed-home: FAILED (not judged)") ;;
    esac
done

echo
echo "== summary ($(uname -s))"
for line in "${summary[@]}"; do
    echo "  $line"
done
echo "scratch files: $BASE"
exit "$failed"
