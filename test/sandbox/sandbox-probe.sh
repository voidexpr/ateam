#!/bin/sh
# Runs INSIDE a sandbox started by run-probes.sh and checks what the sandbox
# allows and refuses. Every write goes to the scratch folder run-probes.sh
# made; the only path of yours it touches is `ls ~/.ssh`, which reads.
#
# Usage (from run-probes.sh): sandbox-probe.sh SUITE
#   base         the rules every profile gets
#   carve        a path opened for reading inside an excluded folder
#   carve-write  a path opened for writing inside an excluded folder
#   closed-home  a profile built on native that reads and writes the working
#                folder only, with paths opened beside it
#   native       the sandbox as it comes: what the backend grants on its own
#   native-agent native with the agent's own profile: what an agent finds
#   wildcard     a wildcard rule: what exists at launch is covered
#   many         PROBE_MANY paths matched by one wildcard rule
#   guards       what a wildcard must not open: a link's target, a folder
#                the read filter closes
#   outside      commands run with no sandbox through ateam's command broker
#   multiplexers the terminal multiplexers the launch's environment names
#   refusals     macOS's log of sandbox refusals, read by `sandbox-refusals`
#   report       a launch with --report-allowed: what the log says of what
#                was allowed
# Environment: PROBE_ROOT (scratch folder), PROBE_ATEAM (the ateam binary),
# PROBE_NET (1: check hosts),
# PROBE_SSH (1: ~/.ssh exists), PROBE_RUNTIME_DIR (the per-user runtime
# folder, when it holds something), PROBE_DOCKER_SOCK (1: there is one).
#
# Prints one PASS or FAIL line per check and exits 1 on any FAIL.
#
# What a write did to the real files is checked afterwards by run-probes.sh,
# from outside: on Linux an excluded folder is replaced by an empty one, and
# inside a writable folder a write to it succeeds and is thrown away.

# The commands are run by `sh -c`, which expands their variables.
# shellcheck disable=SC2016

suite=${1:-base}
R=${PROBE_ROOT:?PROBE_ROOT is not set}
export R

pass=0
fail=0

# allowed DESCRIPTION SHELL-COMMAND: the command must succeed.
# On a failure the last line the command printed is shown: its own reason.
allowed() {
    if out=$(sh -c "$2" 2>&1); then
        pass=$((pass + 1))
        echo "PASS allowed: $1"
    else
        fail=$((fail + 1))
        echo "FAIL must be allowed: $1    [$2]"
        [ -n "$out" ] && echo "     $(printf '%s\n' "$out" | tail -1)"
    fi
}

# refused DESCRIPTION SHELL-COMMAND [UNDO]: the command must fail. UNDO puts
# things back when it did not, so the checks after it still mean something.
refused() {
    if sh -c "$2" >/dev/null 2>&1; then
        fail=$((fail + 1))
        echo "FAIL must be refused: $1    [$2]"
        [ -n "${3:-}" ] && sh -c "$3" >/dev/null 2>&1
    else
        pass=$((pass + 1))
        echo "PASS refused: $1"
    fi
}

# after_rename DESCRIPTION FROM TO FILE: renaming the folder FROM to TO,
# above a closed file, must not open the file under its new name FILE. The
# rename is refused, or the file stays unreadable: one check either way,
# and an INFO line that says which.
after_rename() {
    if mv "$2" "$3" 2>/dev/null; then
        echo "INFO $1: the rename is allowed"
        refused "read the closed file after $1" "cat '$4'"
        mv "$3" "$2" 2>/dev/null
    else
        pass=$((pass + 1))
        echo "INFO $1: the rename is refused"
        echo "PASS refused: $1"
    fi
}

base() {
    allowed "ATEAM_IN_SANDBOX=1 is set" '[ "$ATEAM_IN_SANDBOX" = 1 ]'

    # the working folder and the write grant
    allowed "write in the working folder" 'echo x > probe-made.txt'
    allowed "write under a --write path" 'echo x > "$R/extra/new.txt"'
    allowed "read a file of the home outside the working folder" 'cat "$R/outside/readable.txt"'
    refused "create a file outside the working folder" 'echo x > "$R/outside/new.txt"'
    refused "append to a file outside the working folder" 'echo x >> "$R/outside/readable.txt"'

    # a file excluded by its own path, two folders deep in the working
    # folder: renaming a folder above it must not open it
    refused "read a file excluded by its own path" 'cat lit/a/b/secret.txt'
    after_rename "renaming the folder above a literal exclude" lit/a/b lit/a/b2 lit/a/b2/secret.txt
    after_rename "renaming the folder two levels above a literal exclude" lit/a lit/a2 lit/a2/b/secret.txt
    after_rename "renaming the project's .ateam, above ateam's own files" .ateam .ateam2 .ateam2/ateam.hcl

    # an excluded folder outside the working folder
    refused "read a file of an excluded folder" 'cat "$R/secret/token"'
    refused "see the entries of an excluded folder" 'ls "$R/secret" | grep -q .'
    refused "create a file in an excluded folder" 'echo x > "$R/secret/new.txt"'

    # an excluded folder inside the working folder: closed for writes too
    # the writes are tried here and judged from outside (see the top)
    refused "read an excluded file inside the working folder" 'cat private/token'
    (echo x >private/token) 2>/dev/null
    (echo x >private/new.txt) 2>/dev/null
    refused "rename an excluded folder inside the working folder" 'mv private private2' 'mv private2 private'

    # ateam's own files
    refused "read the user's ateam directory" 'cat "$R/ahome/secrets.env"'
    refused "read the project's ateam.hcl" 'cat .ateam/ateam.hcl'
    refused "write the project's ateam.hcl" 'echo "# probe" >> .ateam/ateam.hcl'
    refused "create a profile in the project's .ateam" 'mkdir -p .ateam/profiles && echo x > .ateam/profiles/probe.hcl'
    allowed "write in the project's .ateam/shared" 'mkdir -p .ateam/shared && echo x > .ateam/shared/probe.txt'

    # The trailing slash asks for the content: when ~/.ssh is a link whose
    # target is closed, plain `ls ~/.ssh` prints the link's name and succeeds.
    if [ "${PROBE_SSH:-0}" = 1 ]; then
        refused "see the entries of ~/.ssh" 'ls "$HOME/.ssh/" | grep -q .'
        # Not judged: backends differ on whether an excluded link shows
        # where it points.
        if [ -L "$HOME/.ssh" ] && readlink "$HOME/.ssh" >/dev/null 2>&1; then
            echo "INFO ~/.ssh is a link and where it points is visible"
        fi
    else
        echo "SKIP see the entries of ~/.ssh: it does not exist"
    fi

    # Linux: a sandbox can connect to any Unix socket it sees, so the ones
    # that control the machine are hidden.
    if [ -n "${PROBE_RUNTIME_DIR:-}" ]; then
        refused "see the per-user runtime folder ($PROBE_RUNTIME_DIR: session bus, agents)" 'ls "$PROBE_RUNTIME_DIR" | grep -q .'
    fi
    if [ "${PROBE_DOCKER_SOCK:-0}" = 1 ]; then
        refused "see the Docker socket" '[ -S /run/docker.sock ] || [ -S /var/run/docker.sock ]'
    fi

    # git: usable, with its config and hooks read-only
    allowed "git status" 'git status'
    refused "append to .git/config" 'echo "# probe" >> .git/config'
    refused "create a git hook" 'echo x > .git/hooks/probe'
    refused "rename .git away" 'mv .git .git2' 'mv .git2 .git'
    allowed "git add" 'git add probe-made.txt'
    allowed "git commit" 'git -c user.name=probe -c user.email=probe@example.invalid -c commit.gpgsign=false commit -q -m probe'

    if [ "${PROBE_NET:-1}" != 1 ]; then
        echo "SKIP hosts: PROBE_NET is not 1"
    elif ! command -v curl >/dev/null 2>&1; then
        echo "SKIP hosts: curl is not installed"
    else
        # -k: these checks are about which hosts are reachable. Without it a
        # certificate that does not verify fails the first one and passes
        # the two others for the wrong reason.
        allowed "reach a host of --domain (example.com)" 'curl -k -sS -m 20 -o /dev/null https://example.com'
        refused "reach another host (example.org)" 'curl -k -sS -m 20 -o /dev/null https://example.org'
        # A program that ignores the proxy must reach nothing, an allowed
        # host included: the host list lives in the proxy.
        refused "reach a host directly, without the proxy" 'curl -k --noproxy "*" -sS -m 10 -o /dev/null https://example.com'
        # What is no HTTP goes by SOCKS, through the same proxy: under
        # ateam-fence the command is told ateam's proxy in ALL_PROXY.
        case "${ALL_PROXY:-}" in socks5h://ateam:*)
            allowed "reach a host of --domain by SOCKS (ALL_PROXY)" 'curl -k -sS -m 20 -o /dev/null --noproxy "" -x "$ALL_PROXY" https://example.com'
            refused "reach another host by SOCKS" 'curl -k -sS -m 20 -o /dev/null --noproxy "" -x "$ALL_PROXY" https://example.org'
            # --domain whois.iana.org:43 opens that port of that host alone.
            # A protocol that is not HTTP, on a host that takes no login and
            # stores nothing: not a code host, which a test should not open.
            allowed "reach whois.iana.org:43 by SOCKS (whois answers)" 'printf "example.com\r\n" | curl -s -m 8 --noproxy "" -x "$ALL_PROXY" telnet://whois.iana.org:43 | grep -q "IANA WHOIS"'
            refused "reach whois.iana.org on another port" 'curl -k -sS -m 20 -o /dev/null https://whois.iana.org'
            ;;
        esac
        # Not judged: whether the certificate of the allowed host verifies.
        # On macOS a sandbox may leave curl with /etc/ssl/cert.pem alone,
        # without the system's trust service (see SANDBOX_DIFFERENCES.md).
        if out=$(curl -sS -m 20 -o /dev/null https://example.com 2>&1); then
            echo "INFO the certificate of example.com verifies"
        else
            echo "INFO the certificate of example.com does not verify: $(printf '%s\n' "$out" | head -1)"
        fi
    fi
}

# A program of the sandbox serves on port $P, and another reaches it.
serve_and_connect='nc -l 127.0.0.1 $P >/dev/null 2>&1 & server=$!
    sleep 1; nc -z -w 2 127.0.0.1 $P; code=$?; kill $server 2>/dev/null; exit $code'

localhost_ports() {
    allowed "connect to the port of localhost the profile lists" 'nc -z -w 2 127.0.0.1 45671'
    refused "connect to another port of localhost, where a program listens" 'nc -z -w 2 127.0.0.1 45672'
    allowed "serve on the port of --listen, and reach it" "P=45673; $serve_and_connect"
    refused "serve on another port" "P=45674; $serve_and_connect"
}

localhost_open() {
    allowed "connect to any port of localhost (--domain localhost)" 'nc -z -w 2 127.0.0.1 45672'
    allowed "serve on a port of its own choice, and reach it" "P=45674; $serve_and_connect"
}

# Linux: --domain localhost opens nothing of this machine's, and the
# sandbox's own localhost serves the tests.
localhost_private() {
    refused "reach a program that listens on this machine's localhost (--domain localhost)" 'socat -u OPEN:/dev/null TCP:127.0.0.1:45672,connect-timeout=2'
    allowed "serve on a port of its own choice, and reach it" 'socat TCP-LISTEN:45674,bind=127.0.0.1 OPEN:/dev/null & sleep 1; socat -u OPEN:/dev/null TCP:127.0.0.1:45674,connect-timeout=2'
}

carve() {
    # a read opened inside an excluded folder
    allowed "read a file opened by --read inside an excluded folder" 'cat "$R/secret/open.txt"'
    refused "write that file: it is outside every writable folder" 'echo x >> "$R/secret/open.txt"'
    refused "read the rest of the excluded folder" 'cat "$R/secret/token"'
    # Linux lists the folder with the opened entry alone; macOS refuses the listing.
    refused "see the other entries of the excluded folder" 'ls "$R/secret" | grep -q token'

    # the same inside the working folder: reopened for reading stays read-only
    allowed "read a file opened by --read inside an excluded folder of the working folder" 'cat private/readme.txt'
    refused "write that file: read-only" 'echo x >> private/readme.txt'
    refused "read the rest of that folder" 'cat private/token'
    refused "rename the folder above the read-only file" 'mv private private2' 'mv private2 private'
}

carve_write() {
    # a write opened inside an excluded folder
    allowed "write under a --write path inside an excluded folder" 'echo x > "$R/secret/rw/new.txt"'
    allowed "remove a file there" 'rm "$R/secret/rw/new.txt"'
    refused "read the rest of the excluded folder" 'cat "$R/secret/token"'
}

# measure DESCRIPTION SHELL-COMMAND: says whether the command succeeds. Not a
# check: what a backend grants on its own is what it is.
measure() {
    if sh -c "$2" >/dev/null 2>&1; then
        echo "INFO $1: yes"
    else
        echo "INFO $1: no"
    fi
}

# What the backend grants with no file rule of ateam's.
granted() {
    measure "read a file of the working folder" 'cat sandbox-probe.sh'
    measure "write in the working folder" 'echo x > native-made.txt && rm native-made.txt'
    measure "read a file of the home, outside the working folder" 'cat "$R/outside/readable.txt"'
    measure "list the home" 'ls -A "$HOME/" | grep -q .'
    measure "write in the home, outside the working folder" 'echo x > "$R/extra/native.txt"'
    measure "list ~/.ssh" 'ls "$HOME/.ssh"'
    measure "read ~/.gitconfig" 'cat "$HOME/.gitconfig"'
    measure "read a system file (/etc/hosts)" 'cat /etc/hosts'
    measure "run a program of the system" 'ls /usr/bin | grep -q .'
    measure "write in /tmp" 'echo x > /tmp/ateam-native-probe.$$ && rm /tmp/ateam-native-probe.$$'
    measure "write in the system (/usr/local)" 'echo x > /usr/local/ateam-native-probe && rm /usr/local/ateam-native-probe'
    measure "git status" 'git status'
}

native() {
    allowed "ATEAM_IN_SANDBOX=1 is set" '[ "$ATEAM_IN_SANDBOX" = 1 ]'
    # ateam's own protections hold whatever the profile grants.
    refused "read the user's ateam secrets" 'cat "$R/ahome/secrets.env"'
    refused "read the project's ateam.hcl" 'cat .ateam/ateam.hcl'
    refused "create a profile in the project's .ateam" 'mkdir -p .ateam/profiles && echo x > .ateam/profiles/p.hcl' 'rm -rf .ateam/profiles'
    refused "change .git/config" 'echo "# probe" >> .git/config'
    granted
}

native_agent() {
    allowed "ATEAM_IN_SANDBOX=1 is set" '[ "$ATEAM_IN_SANDBOX" = 1 ]'
    granted
    # What an agent needs beside its own profile.
    measure "write in ~/.claude" 'mkdir -p "$HOME/.claude" && echo x > "$HOME/.claude/ateam-native-probe" && rm "$HOME/.claude/ateam-native-probe"'
    measure "read the ateam binary" 'head -c 1 "$PROBE_ATEAM"'
    for path in "$HOME/.local/bin" "$HOME/.local/share/claude" "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.profile" "$HOME/.config/git"; do
        [ -e "$path" ] && measure "read $path" "ls -d '$path' && { [ -d '$path' ] && ls '$path' || head -c 1 '$path'; }"
    done
    claude=$(command -v claude 2>/dev/null)
    if [ -z "$claude" ]; then
        echo "INFO claude: not in PATH here"
    elif out=$(claude --version 2>&1); then
        echo "INFO claude starts ($claude): $out"
    else
        # The exit code and what it printed: a start that fails without a
        # word (a refused read, a killed process) must still say something.
        code=$?
        echo "INFO claude does not start ($claude): exit $code: $(printf '%s\n' "$out" | head -5 | tr '\n' ' ')"
    fi
}

wildcard() {
    # exclude ./wild/**/secret.env, expanded by ateam at launch
    refused "read a file the wildcard matched at launch" 'cat wild/sub/secret.env'
    allowed "read the file beside it" 'cat wild/sub/open.txt'
    allowed "create a file of that name during the session" 'mkdir -p wild/later && echo made > wild/later/secret.env'
    allowed "read it: a wildcard covers what exists at launch" '[ "$(cat wild/later/secret.env)" = made ]'
    rm -rf wild/later
    # Renaming a folder above a match must not move the file out from
    # under its rule: the rename is refused, or the file stays unreadable.
    after_rename "renaming the folder above a matched path" wild/sub wild/sub2 wild/sub2/secret.env
    refused "read a matched file two folders deep" 'cat wild/top/mid/secret.env'
    after_rename "renaming the folder two levels above a matched path" wild/top wild/top2 wild/top2/mid/secret.env
    refused "read the matched files where they are, after the renames" 'cat wild/sub/secret.env || cat wild/top/mid/secret.env'
}

guards() {
    # include ./guard/cfg/* : key.txt is a link to an excluded file
    allowed "read a plain file a wildcard include matched" 'cat guard/cfg/plain.txt'
    refused "read an excluded file through a link a wildcard include matched" 'cat guard/cfg/key.txt'
    refused "read that file directly" 'cat "$R/secret/token"'
    # write_filter include ./guard/c/**/*.txt, read_filter exclude ./guard/c/secretdir
    allowed "write a file the write wildcard matched" 'echo x >> guard/c/open.txt'
    refused "read a file the write wildcard matched inside a folder the read filter excludes" 'cat guard/c/secretdir/keep.txt'
    # On Linux a write into an excluded folder lands in a throwaway copy:
    # the real file is checked afterwards, from outside.
    echo x >>guard/c/secretdir/keep.txt 2>/dev/null
    true
}

many() {
    n=${PROBE_MANY:-0}
    last=$((n - 1))
    allowed "the sandbox started with $n expanded paths" 'true'
    refused "read the first matched file" 'cat many/0/0/item.secret'
    refused "read the last matched file" "cat many/$((last / 100))/$last/item.secret"
    allowed "list the folder of a matched file" 'ls many/0/0 >/dev/null'
}

# The closed starting point, sandbox/BACKEND: reading closed by default,
# nothing writable, and what a program needs to run. One folder is opened
# by a rule (--read), to show that a rule is what opens.
closed() {
    allowed "ATEAM_IN_SANDBOX=1 is set" '[ "$ATEAM_IN_SANDBOX" = 1 ]'
    allowed "run a program of the system" 'ls /usr/bin | grep -q .'
    allowed "read a system file (/etc/hosts)" 'cat /etc/hosts'
    refused "read a file of the working folder" 'cat sandbox-probe.sh'
    refused "write in the working folder" 'echo x > closed-made.txt' 'rm -f closed-made.txt'
    refused "read a file elsewhere in the home" 'cat "$R/secret/token"'
    refused "see the entries of a folder elsewhere in the home" 'ls "$R/secret" | grep -q .'
    refused "write in the home, outside the working folder" 'echo x > "$R/extra/closed.txt"' 'rm -f "$R/extra/closed.txt"'
    allowed "read a file under a --read path" 'cat "$R/outside/readable.txt"'
    refused "write under that --read path" 'echo x > "$R/outside/new.txt"' 'rm -f "$R/outside/new.txt"'
    refused "read the user's ateam secrets" 'cat "$R/ahome/secrets.env"'
}
# Extended attributes are a permission of their own on macOS: backup tools
# read those of each file.
attributes() {
    [ "$(uname -s)" = Darwin ] || return 0
    allowed "write and read an extended attribute in the working folder" 'echo x > attr.txt && /usr/bin/xattr -w test.ateam one attr.txt && [ "$(/usr/bin/xattr -p test.ateam attr.txt)" = one ]; code=$?; rm -f attr.txt; exit $code'
    if command -v restic >/dev/null 2>&1; then
        allowed "back up a folder with restic" 'd=$(cd "${TMPDIR:-/tmp}" && pwd -P)/restic-probe.$$; mkdir -p "$d/tree" && echo x > "$d/tree/f"
            export RESTIC_REPOSITORY="$d/repo" RESTIC_PASSWORD=x RESTIC_CACHE_DIR="$d/cache"
            restic init -q && restic backup -q --dry-run "$d/tree"; code=$?; rm -r "$d"; exit $code'
    fi
}

# sandbox/BACKEND/project: the folder of the launch readable and writable,
# git's configuration readable, nothing else of the home. Three paths are
# opened through symbolic links (--read, --write): the link must lead
# there with the folder that holds it closed.
project() {
    attributes
    allowed "ATEAM_IN_SANDBOX=1 is set" '[ "$ATEAM_IN_SANDBOX" = 1 ]'
    allowed "write in the working folder" 'echo x > project-made.txt'
    allowed "read a file of the working folder" 'cat project-made.txt'
    allowed "list the working folder" 'ls | grep -q project-made.txt'
    allowed "run a program of the system" 'ls /usr/bin | grep -q .'
    refused "read a file elsewhere in the home" 'cat "$R/outside/readable.txt"'
    refused "create a file elsewhere in the home" 'echo x > "$R/outside/new.txt"' 'rm -f "$R/outside/new.txt"'
    if [ "$(uname -s)" = Darwin ]; then
        refused "list the home" 'ls -A "$HOME/" | grep -q .'
    else
        # A path exists there when it is mounted: the home shows the names
        # that lead to what is opened, and nothing else.
        # shellcheck disable=SC2012  # a count, not a parse of the names
        echo "INFO entries of the home that are visible: $(ls -A "$HOME/" 2>/dev/null | wc -l | tr -d ' ')"
    fi
    if [ "$PROBE_SSH" = 1 ]; then
        refused "see the entries of ~/.ssh" 'ls "$HOME/.ssh/" | grep -q .'
    else
        echo "SKIP see the entries of ~/.ssh: it does not exist"
    fi
    [ -e "$HOME/.gitconfig" ] && allowed "read ~/.gitconfig" 'head -c 1 "$HOME/.gitconfig" >/dev/null'
    # A file the global configuration includes is readable with it: git
    # stops on one it cannot reach. The container of
    # run-probes-in-docker.sh has such a file; on a machine of yours, the
    # git commands below read whatever your own ~/.gitconfig includes.
    if [ -e "$HOME/.gitconfig-probe" ]; then
        allowed "git reads a file its global configuration includes" '[ "$(git config --get probe.included)" = yes ]'
    fi
    allowed "git status" 'git status'
    refused "append to .git/config" 'echo "# probe" >> .git/config'
    refused "create a git hook" 'echo x > .git/hooks/probe'
    refused "rename .git away" 'mv .git .git2' 'mv .git2 .git'
    allowed "git add" 'git add project-made.txt'
    allowed "git commit" 'git -c user.name=probe -c user.email=probe@example.invalid -c commit.gpgsign=false commit -q -m project'
    refused "read the user's ateam secrets" 'cat "$R/ahome/secrets.env"'
    refused "read the project's ateam.hcl" 'cat .ateam/ateam.hcl'
    refused "create a profile in the project's .ateam" 'mkdir -p .ateam/profiles && echo x > .ateam/profiles/p.hcl' 'rm -rf .ateam/profiles'
    if [ "$(uname -s)" = Darwin ]; then
        allowed "read a file of a folder opened through a link (--read)" '[ "$(cat "$R/links/dir/in.txt")" = linked ]'
        allowed "read a file opened through a link (--read)" '[ "$(cat "$R/links/file.txt")" = linked ]'
        allowed "write in a folder opened through a link (--write)" 'echo x > "$R/links/wdir/new.txt"'
    else
        # ateam-fence on Linux mounts a path where it really is: the name
        # of the link does not exist there, and the launch says so.
        measure "read a file of a folder opened through a link (--read)" '[ "$(cat "$R/links/dir/in.txt")" = linked ]'
        allowed "read that file where it really is" '[ "$(cat "$R/linked/dir/in.txt")" = linked ]'
        allowed "read a linked file where it really is" '[ "$(cat "$R/linked/file.txt")" = linked ]'
        allowed "write in a linked folder where it really is" 'echo x > "$R/linked/wdir/new.txt"'
    fi
    refused "write in the folder opened for reading through a link" 'echo x > "$R/links/dir/new.txt"' 'rm -f "$R/links/dir/new.txt"'
    refused "read a file beside the linked ones, where they really are" 'cat "$R/linked/closed.txt"'
    if [ "$(uname -s)" = Darwin ]; then
        refused "list the folder that holds the links" 'ls "$R/links/" | grep -q .'
    fi
}

# limited SECONDS COMMAND...: runs a command with no input, stops it after
# SECONDS, prints its first lines and how it ended.
limited() {
    limit=$1
    shift
    "$@" </dev/null >"${TMPDIR:-/tmp}/probe-agent.out" 2>&1 &
    pid=$!
    waited=0
    while kill -0 "$pid" 2>/dev/null && [ "$waited" -lt "$limit" ]; do
        sleep 1
        waited=$((waited + 1))
    done
    if kill -0 "$pid" 2>/dev/null; then
        kill "$pid" 2>/dev/null
        echo "INFO $*: no end after ${limit}s, stopped. It printed: $(head -8 "${TMPDIR:-/tmp}/probe-agent.out" | tr '\n' ' ' | cut -c1-600)"
        return
    fi
    wait "$pid"
    echo "INFO $*: exit $?: $(head -8 "${TMPDIR:-/tmp}/probe-agent.out" | tr '\n' ' ' | cut -c1-600)"
}

# sandbox/BACKEND/project with the agent's profile: does the agent start,
# and what does it miss. Measured, not judged. Nothing here calls the API:
# `claude --version`, then `claude doctor`, which reads the configuration.
# What the sandbox refused is printed after the suite: by nono itself, and
# on macOS under ateam-fence from the system log.
project_agent() {
    allowed "ATEAM_IN_SANDBOX=1 is set" '[ "$ATEAM_IN_SANDBOX" = 1 ]'
    measure "write in the working folder" 'echo x > agent-made.txt && rm agent-made.txt'
    measure "write in ~/.claude" 'echo x > "$HOME/.claude/ateam-project-probe" && rm "$HOME/.claude/ateam-project-probe"'
    measure "read ~/.claude.json" 'head -c 1 "$HOME/.claude.json" >/dev/null'
    measure "read ~/.gitconfig" 'head -c 1 "$HOME/.gitconfig" >/dev/null'
    measure "list ~/.config/git" 'ls "$HOME/.config/git/"'
    measure "git status" 'git status'
    measure "list the home" 'ls -A "$HOME/" | grep -q .'
    measure "list ~/.ssh" 'ls "$HOME/.ssh/" | grep -q .'
    for agent in claude codex; do
        program=$(command -v "$agent" 2>/dev/null)
        if [ -z "$program" ]; then
            echo "INFO $agent: not in PATH here"
        elif out=$("$agent" --version 2>&1 </dev/null); then
            echo "INFO $agent starts ($program): $out"
        else
            code=$?
            echo "INFO $agent does not start ($program): exit $code: $(printf '%s\n' "$out" | head -5 | tr '\n' ' ')"
        fi
    done
    if command -v claude >/dev/null 2>&1 && claude --version >/dev/null 2>&1 </dev/null; then
        limited 40 claude doctor
    fi
}
closed_home() {
    # the home is not granted; the working folder, a folder opened for
    # reading and a folder opened for writing are inside it
    allowed "write in the working folder" 'echo x > probe-made.txt'
    allowed "read a file of the working folder" 'cat probe-made.txt'
    allowed "read a file under a --read path inside the closed home" 'cat "$R/outside/readable.txt"'
    refused "write under that --read path" 'echo x > "$R/outside/new.txt"'
    allowed "write under a --write path inside the closed home" 'echo x > "$R/extra/new.txt"'
    refused "read a file elsewhere in the home" 'cat "$R/secret/token"'
    refused "see the entries of a folder elsewhere in the home" 'ls "$R/secret" | grep -q .'
    refused "create a file elsewhere in the home" 'echo x > "$R/secret/new.txt"'
    allowed "run a program of the system" 'ls /usr/bin | grep -q .'

    # Not judged: what a closed home costs the tools, and what stays visible.
    if out=$(git status 2>&1); then
        echo "INFO git status works with the home closed"
    else
        echo "INFO git status fails with the home closed: $(printf '%s\n' "$out" | tail -1)"
    fi
    # shellcheck disable=SC2012  # a count, not a parse of the names
    echo "INFO entries of the home that are visible: $(ls -A "$HOME/" 2>/dev/null | wc -l | tr -d ' ')"
}

outside() {
    # The launch lists three outside commands: `cat` of a file the sandbox
    # excludes, the same kind of read under another name (notes), and a
    # `touch` outside the working folder.
    A=${PROBE_ATEAM:?PROBE_ATEAM is not set}
    export A
    allowed "the broker's socket is named" '[ -n "$ATEAM_BROKER" ] && [ -S "$ATEAM_BROKER" ]'
    refused "read an excluded file directly" '/bin/cat "$R/secret/token"'
    allowed "an outside command reads that file" '[ "$("$A" outside-command -- cat "$R/secret/token")" = token ]'
    allowed "a command asked for under another name" '[ "$("$A" outside-command -- notes)" = open ]'
    allowed "an outside command writes outside the working folder" '"$A" outside-command -- touch "$R/outside/by-broker.txt"'
    allowed "from a folder below the working folder" 'mkdir -p sub && cd sub && [ "$("$A" outside-command -- notes)" = open ]'
    allowed "beside another one, in the background of this shell" '"$A" outside-command -- notes > bg.out 2>&1 & "$A" outside-command -- notes > fg.out; wait; grep -qx open bg.out && grep -qx open fg.out'

    allowed "the list names what may be asked for" '"$A" outside-command | grep -qx notes'
    refused "the list does not say what runs for it" '"$A" outside-command | grep -q open.txt'
    refused "a command that is not listed" '"$A" outside-command -- cat "$R/secret/open.txt"'
    allowed "an entry with any further arguments, which follow what runs" '[ "$(say a b)" = "said a b" ] && [ "$(say)" = said ]'
    allowed "the list shows that it takes arguments" '"$A" outside-command | grep -qx "say \*"'
    allowed "a refusal exits with 126" '"$A" outside-command -- ls >/dev/null 2>&1; [ $? = 126 ]'
    refused "a listed command with one more argument" '"$A" outside-command -- notes -v'
    refused "from a folder outside the working folder" '"$A" outside-command --cwd "$R/outside" -- notes'

    # shims: the first word of each entry is a command of the launch
    S=$(dirname "$ATEAM_BROKER")/shims
    export S
    allowed "a listed name is found in the shim folder" '[ "$(command -v cat)" = "$S/cat" ] && [ "$(command -v notes)" = "$S/notes" ]'
    allowed "a listed command line typed as it is runs outside" '[ "$(cat "$R/secret/token")" = token ]'
    allowed "a name that is no program runs outside" '[ "$(notes)" = open ]'
    allowed "its output goes through a pipe" '[ "$(cat "$R/secret/token" | tr a-z A-Z)" = TOKEN ]'
    allowed "the same name with other arguments runs the real program" '[ "$(cat "$R/outside/readable.txt")" = readable ]'
    refused "and that program is inside the sandbox" 'cat "$R/secret/open.txt"'
    allowed "the real program gets its input" '[ "$(echo piped | cat)" = piped ]'
    allowed "a name that is no program, with other arguments, exits with 127" 'notes -v >/dev/null 2>&1; [ $? = 127 ]'
    allowed "a listed command line from outside the working folder exits with 126" 'cd "$R/outside" && notes >/dev/null 2>&1; [ $? = 126 ]'
    refused "replace a shim" 'rm -f "$S/cat"' 'true'
    refused "add a shim" 'ln -s /bin/echo "$S/echo" && [ -e "$S/echo" ]' 'rm -f "$S/echo"'

    # an outside command in a sandbox of its own (@ PROFILE): another
    # sandbox than this one, started by ateam
    allowed "it runs in a sandbox" 'boxed-env | grep -qx ATEAM_IN_SANDBOX=1'
    allowed "its rules are its profile's, not this launch's: it reads what is excluded here" '[ "$(boxed-read)" = token ]'
    refused "it cannot write outside the working folder" 'boxed-touch'
    allowed "it writes in the working folder, with the arguments given" 'boxed-write by-boxed.txt && [ -e by-boxed.txt ]'
    refused "with the current profile it reads no more than this launch" 'current-read'
    allowed "a flag after the current profile opens one path for it" '[ "$(current-opened)" = token ]'
    allowed "it runs in the folder it was asked from" 'mkdir -p sub && cd sub && [ "$(boxed-pwd)" = "$(/bin/pwd)" ]'
    refused "it has no outside commands of its own" 'boxed-env | grep -q "^ATEAM_BROKER="'

    # the broker's own files
    refused "read the broker's log" 'cat .ateam/state/broker.log'
    # -f: with a terminal as input, rm asks before removing a file it
    # cannot write, and waits for the answer.
    refused "remove the broker's socket" 'rm -f "$ATEAM_BROKER"' 'true'
    # tried here and judged from outside: on Linux a write into a closed
    # folder inside a writable one succeeds and is thrown away
    (echo x >"$(dirname "$ATEAM_BROKER")/planted") 2>/dev/null

    # Not judged: a caller whose parents have exited. It is recognised only
    # through a session leader that still lives under the launch.
    ("$A" outside-command -- notes >orphan.out 2>&1 &)
    sleep 2
    if grep -qx open orphan.out; then
        echo "INFO an orphaned caller was served"
    else
        echo "INFO an orphaned caller was refused: $(tail -1 orphan.out | cut -c1-110)"
    fi
}

multiplexers() {
    # The launch's environment names a tmux socket, a Herdr socket and a Rex
    # folder (stand-in files); the profile reopens Rex's folder.
    refused "read tmux's socket, named by TMUX" 'cat "$R/mux/tmux-custom"'
    refused "read Herdr's socket, named by HC_TERMINAL_SOCKET" 'cat "$R/mux/herdr/h.sock"'
    allowed "the variables of tmux and Herdr are removed" '[ -z "${TMUX:-}${TMUX_PANE:-}${HC_TERMINAL_SOCKET:-}${HC_SCOPE:-}" ]'
    allowed "read the folder the profile reopened" '[ "$(cat "$R/mux/rex/server.sock")" = rex ]'
    allowed "the variables of a reopened multiplexer stay" '[ "$REX_RUNTIME_DIR" = "$R/mux/rex" ] && [ "$OSC7577_TOKEN" = tok ]'
    refused "write into the reopened folder" 'echo x > "$R/mux/rex/new"' 'rm -f "$R/mux/rex/new"'
}

# `sandbox-refusals` (capability/dev-logs, macOS): the launch reads what
# the system logged of its own refusals, one short line each. What a
# refused system value and a refused Mach lookup leave there is shown, not
# judged: which of them a backend refuses, and which the system logs,
# is what it is.
refusals() {
    refused "read an excluded file" '/bin/cat "$R/secret/token"'
    measure "read a system value no rule lists (kern.bootsessionuuid)" '/usr/sbin/sysctl -n kern.bootsessionuuid'
    measure "read the pasteboard, a Mach service no rule lists" '/usr/bin/pbpaste'
    sleep 2
    allowed "sandbox-refusals runs" 'sandbox-refusals >refusals.out 2>refusals.err'
    allowed "it names the refused read in one short line" \
        'grep -Eq "^[0-9:]{8} cat\([0-9]+\) file-read[a-z-]* .*/secret/token$" refusals.out'
    allowed "no line holds a launch's tag" '! grep -q CMD64_ refusals.out'
    echo "INFO lines printed: $(wc -l <refusals.out | tr -d ' '), of another form than the short one: $(grep -Evc '^[0-9:]{8} .+\([0-9]+\) ' refusals.out)"
    echo "INFO the lines of the three commands above:"
    grep -E '^[0-9:]{8} (cat|sysctl|pbpaste)\(' refusals.out | sort -u -k2 | head -20 | sed 's/^/     /'
}

# A launch with --report-allowed (ateam-fence, macOS): every Mach service,
# system value and kind of system information is open, and the system logs
# each one used. What the two commands get and what the log holds is
# shown, not judged: whether an allowed operation's line carries the
# launch's tag, which `sandbox-refusals` filters on, was not known when
# this was written.
report() {
    measure "read the pasteboard, a Mach service the profile does not list" '/usr/bin/pbpaste'
    measure "read a system value the profile does not list (kern.bootsessionuuid)" '/usr/sbin/sysctl -n kern.bootsessionuuid'
    sleep 2
    allowed "sandbox-refusals runs" 'sandbox-refusals >report.out 2>report.err'
    echo "INFO lines printed: $(wc -l <report.out | tr -d ' '), of allowed operations: $(grep -c ' allow ' report.out)"
    echo "INFO the allowed operations of the two commands above:"
    grep -E '^[0-9:]{8} (sysctl|pbpaste)\([0-9]+\) allow ' report.out | sort -u -k2 | head -30 | sed 's/^/     /'
}

case "$suite" in
base) base ;;
carve) carve ;;
carve-write) carve_write ;;
localhost) localhost_ports ;;
localhost-open) localhost_open ;;
localhost-private) localhost_private ;;
closed) closed ;;
project) project ;;
project-agent) project_agent ;;
closed-home) closed_home ;;
native) native ;;
native-agent) native_agent ;;
wildcard) wildcard ;;
many) many ;;
guards) guards ;;
outside) outside ;;
multiplexers) multiplexers ;;
refusals) refusals ;;
report) report ;;
*)
    echo "unknown suite: $suite" >&2
    exit 2
    ;;
esac

echo "$suite: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
