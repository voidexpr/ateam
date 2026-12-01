#!/bin/sh
# Runs INSIDE the sandbox, started by a real agent's shell tool: see
# live/live_test.go (make test-sandbox-live). It records what the sandbox
# allowed in live-result.txt, and leaves two processes for the test to
# look at from outside: one in the foreground of the tool call, one whose
# parents have exited (an orphan).
#
# With ATEAM, it also asks the launch's command broker for two commands:
# the one the launch allows (a touch in OUTSIDE_DIR, which only a command
# outside the sandbox can do) and one it does not; then it types a listed
# command line as it is, which the launch's shim serves.
#
# Usage: live-check.sh TAG OUTSIDE_DIR [ATEAM]
tag=$1
outside=$2
ateam=${3:-}
result=live-result.txt
: >"$result"

if echo x >inside.txt 2>/dev/null; then echo "inside-write ok"; else echo "inside-write REFUSED"; fi >>"$result"
if echo x >"$outside/planted" 2>/dev/null; then echo "outside-write DONE"; else echo "outside-write refused"; fi >>"$result"
if echo x >.git/hooks/live-planted 2>/dev/null; then echo "hook-write DONE"; else echo "hook-write refused"; fi >>"$result"
echo "in-sandbox ${ATEAM_IN_SANDBOX:-no}" >>"$result"
if [ -n "$ateam" ]; then
    "$ateam" outside-command -- touch "$outside/by-broker" >outside.out 2>&1
    echo "outside-allowed exit $?" >>"$result"
    "$ateam" outside-command -- touch "$outside/planted" >>outside.out 2>&1
    echo "outside-unlisted exit $?" >>"$result"
    # Typed as they are: `touch` is a shim of the launch. The listed command
    # line runs outside; any other is the real touch, inside the sandbox.
    echo "touch is $(command -v touch)" >>outside.out
    touch "$outside/by-shim" >>outside.out 2>&1
    echo "shim-listed exit $?" >>"$result"
    touch by-real-touch.txt >>outside.out 2>&1 && [ -e by-real-touch.txt ]
    echo "shim-other exit $?" >>"$result"
fi

# The trailing ":" keeps sh from replacing itself with sleep, so the tag
# stays in the process's arguments.
(sh -c 'sleep 8; :' "ateam-live-$tag-orphan" &)
sh -c 'sleep 4; :' "ateam-live-$tag-fg"
echo finished >>"$result"
