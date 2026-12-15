#!/bin/bash
# Runs the Go tests of every package: `make test` (quick: -short, no race
# detector), and with --race `make test-race` (every case, race detector).
#
# The package cmd holds most of the time (its tests plan launches, one
# after the other) and no change leaves it cached. Its test binary is built
# once and started several times side by side, each with a share of the
# test names. Every process has its own temporary home (TestMain), so the
# tests need nothing for this. The other packages run meanwhile, as
# `go test` runs them.
#
#   TEST_SHARDS=N   processes for cmd (default: half the cores, 8 at most;
#                   1 runs cmd in one process)
#   GO=PATH         the go command
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1
GO=${GO:-go}
SPLIT_PKG=github.com/ateam/cmd
SPLIT_DIR=cmd

# Without --race the tests run under -short: the few that try a whole
# matrix of cases keep to the main ones (testing.Short). --race runs
# everything.
race=()
short=(-short)
binshort=(-test.short)
label=" -short"
if [ "${1:-}" = --race ]; then
    race=(-race)
    short=()
    binshort=()
    label=" -race"
fi

shards=${TEST_SHARDS:-}
if [ -z "$shards" ]; then
    cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 2)
    shards=$((cores / 2))
    [ "$shards" -gt 8 ] && shards=8
fi
[ "$shards" -lt 1 ] && shards=1

work=$(mktemp -d "${TMPDIR:-/tmp}/ateam-go-tests.XXXXXX") || exit 1
trap 'rm -rf "$work"' EXIT
start=$SECONDS

# Building the test binary also runs go vet on the package, as go test does.
if ! "$GO" test -c ${race[@]+"${race[@]}"} -o "$work/cmd.test" "./$SPLIT_DIR/"; then
    echo "FAIL	$SPLIT_PKG [build failed]"
    exit 1
fi

others=$("$GO" list ./... | grep -v -x "$SPLIT_PKG")
# shellcheck disable=SC2086  # one argument per package
"$GO" test ${race[@]+"${race[@]}"} ${short[@]+"${short[@]}"} $others >"$work/others.out" 2>&1 &
others_pid=$!

# The tests run from the package folder, as under go test.
(cd "$SPLIT_DIR" && "$work/cmd.test" -test.list '.*') | grep -E '^(Test|Example|Fuzz)' | sort >"$work/names"
total=$(wc -l <"$work/names" | tr -d ' ')
if [ "$total" -eq 0 ]; then
    echo "FAIL	$SPLIT_PKG [no test listed]"
    kill "$others_pid" 2>/dev/null
    exit 1
fi
[ "$shards" -gt "$total" ] && shards=$total

pids=()
i=0
while [ "$i" -lt "$shards" ]; do
    awk -v n="$shards" -v i="$i" 'NR % n == i' "$work/names" >"$work/names.$i"
    pattern="^($(paste -sd'|' "$work/names.$i"))\$"
    (
        cd "$SPLIT_DIR" || exit 1
        began=$SECONDS
        "$work/cmd.test" -test.run "$pattern" -test.timeout 10m ${binshort[@]+"${binshort[@]}"} >"$work/shard.$i.out" 2>&1
        code=$?
        echo "$((SECONDS - began))" >"$work/shard.$i.time"
        exit "$code"
    ) &
    pids+=($!)
    i=$((i + 1))
done

failed=0
i=0
while [ "$i" -lt "$shards" ]; do
    count=$(wc -l <"$work/names.$i" | tr -d ' ')
    if wait "${pids[$i]}"; then
        echo "ok  	$SPLIT_PKG [part $((i + 1))/$shards, $count tests]	$(cat "$work/shard.$i.time" 2>/dev/null)s"
    else
        failed=1
        cat "$work/shard.$i.out"
        echo "FAIL	$SPLIT_PKG [part $((i + 1))/$shards, $count tests]	$(cat "$work/shard.$i.time" 2>/dev/null)s"
    fi
    i=$((i + 1))
done

wait "$others_pid" || failed=1
cat "$work/others.out"

echo "== go test$label: $total tests of $SPLIT_PKG in $shards processes, every other package; $((SECONDS - start))s"
if [ "$failed" -ne 0 ]; then
    echo "FAIL"
    exit 1
fi
