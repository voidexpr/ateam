#!/bin/sh
# Prints the path of a Go analysis tool built with a Go no older than the
# one go.mod names. The first found in PATH, $GO_TOOL_BIN or $GOPATH/bin
# that is new enough is used; otherwise one is installed into
# $GO_TOOL_BIN. A tool built with an older Go refuses the module
# ("package requires newer Go version"), and the Makefile would keep it
# until someone rebuilds it. Messages go to stderr; exit 1 when no tool
# can be had.
#
# Usage: GO_TOOL_BIN=DIR [GO_CMD=go] scripts/go-tool.sh NAME MODULE@VERSION
set -u
name=$1
module=$2
go=${GO_CMD:-go}
bin=${GO_TOOL_BIN:?GO_TOOL_BIN names the folder to install into}

# major.minor of a "go 1.27.5" line, or of what `go version FILE` prints
# ("FILE: go1.27.5", "FILE: devel go1.28-abc").
want=$(sed -n 's/^go \([0-9][0-9]*\.[0-9][0-9]*\).*/\1/p' go.mod | head -1)
built_with() {
    "$go" version "$1" 2>/dev/null | sed -n 's/^[^:]*: .*go\([0-9][0-9]*\.[0-9][0-9]*\).*/\1/p'
}
new_enough() {
    [ -n "$1" ] || return 1
    [ "${1%%.*}" -gt "${want%%.*}" ] && return 0
    [ "${1%%.*}" -eq "${want%%.*}" ] && [ "${1#*.}" -ge "${want#*.}" ]
}

stale=""
for candidate in "$(command -v "$name" 2>/dev/null)" "$bin/$name" "$("$go" env GOPATH)/bin/$name"; do
    [ -n "$candidate" ] && [ -x "$candidate" ] || continue
    version=$(built_with "$candidate")
    if new_enough "$version"; then
        echo "$candidate"
        exit 0
    fi
    stale="$stale $candidate (go$version)"
done
if [ -n "$stale" ]; then
    echo "$name: built with a Go older than go$want (go.mod):$stale; installing one in $bin" >&2
fi
mkdir -p "$bin"
if ! out=$(GOBIN="$bin" "$go" install "$module" 2>&1); then
    printf '%s\n' "$out" >&2
    echo "$name: cannot install $module (no network, or a sandbox in the way)" >&2
    exit 1
fi
echo "$bin/$name"
