#!/usr/bin/env bash
set -euo pipefail

# Installs the programs ateam uses beside Go and an agent's CLI.
#
#   scripts/install-deps.sh          the "usage" list
#   scripts/install-deps.sh dev      the "usage" list, then the "dev" list
#
# usage: what a profile with a VM needs (capability/docker-*, vm blocks).
# dev:   what only ateam's own tests need (the second sandbox backend).
#
# A program that is already on the PATH is left as it is, whoever
# installed it. macOS with Homebrew; on Linux the list is printed.

# NAME:COMMAND, the Homebrew formula and the command that shows it is there.
USAGE_DEPS=(
    "lima:limactl"
    "docker:docker"
    "docker-buildx:docker-buildx"
)
DEV_DEPS=(
    "nono:nono"
)

info() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
ok()   { printf '\033[1;32m✓\033[0m %s\n' "$*"; }
err()  { printf '\033[1;31mError:\033[0m %s\n' "$*" >&2; }

# docker finds buildx as a plugin of its own, in ~/.docker/cli-plugins:
# Homebrew installs the program and does not link it there.
buildx_plugin() {
    docker buildx version >/dev/null 2>&1 && return 0
    local src
    src="$(brew --prefix)/opt/docker-buildx/bin/docker-buildx"
    [ -x "$src" ] || return 0
    mkdir -p "$HOME/.docker/cli-plugins"
    ln -sfn "$src" "$HOME/.docker/cli-plugins/docker-buildx"
    ok "docker buildx linked in ~/.docker/cli-plugins"
}

has() {
    case "$1" in
        docker-buildx) docker buildx version >/dev/null 2>&1 || [ -x "$(brew --prefix 2>/dev/null)/opt/docker-buildx/bin/docker-buildx" ] ;;
        *) command -v "$1" >/dev/null 2>&1 ;;
    esac
}

install_list() {
    local title="$1" dep formula cmd
    shift
    info "$title"
    for dep in "$@"; do
        formula="${dep%%:*}"
        cmd="${dep##*:}"
        if has "$cmd"; then
            ok "$formula"
            continue
        fi
        brew install "$formula"
        ok "$formula installed"
    done
}

main() {
    local lists="${1:-usage}"
    case "$lists" in
        usage | dev) ;;
        *) err "usage: $0 [usage|dev]"; exit 2 ;;
    esac
    if [ "$(uname -s)" != "Darwin" ]; then
        info "Not macOS: install these with your system's package manager"
        printf '  usage: %s\n' "${USAGE_DEPS[*]%%:*}" "and QEMU (qemu-system) for Lima"
        [ "$lists" = dev ] && printf '  dev:   %s\n' "${DEV_DEPS[*]%%:*}"
        exit 0
    fi
    command -v brew >/dev/null 2>&1 || { err "Homebrew not found: https://brew.sh"; exit 1; }
    install_list "usage: VMs and Docker in a VM" "${USAGE_DEPS[@]}"
    buildx_plugin
    if [ "$lists" = dev ]; then
        install_list "dev: ateam's own tests" "${DEV_DEPS[@]}"
    fi
}

main "$@"
