#!/bin/sh
# Runs INSIDE the sandbox, started by a real agent's shell tool: see
# live/live_test.go (make test-sandbox-live). It records what the sandbox
# allowed in live-result.txt, and leaves two processes for the test to
# look at from outside: one in the foreground of the tool call, one whose
# parents have exited (an orphan).
#
# Usage: live-check.sh TAG OUTSIDE_DIR
tag=$1
outside=$2
result=live-result.txt
: >"$result"

if echo x >inside.txt 2>/dev/null; then echo "inside-write ok"; else echo "inside-write REFUSED"; fi >>"$result"
if echo x >"$outside/planted" 2>/dev/null; then echo "outside-write DONE"; else echo "outside-write refused"; fi >>"$result"
if echo x >.git/hooks/live-planted 2>/dev/null; then echo "hook-write DONE"; else echo "hook-write refused"; fi >>"$result"
echo "in-sandbox ${ATEAM_IN_SANDBOX:-no}" >>"$result"

# The trailing ":" keeps sh from replacing itself with sleep, so the tag
# stays in the process's arguments.
(sh -c 'sleep 8; :' "ateam-live-$tag-orphan" &)
sh -c 'sleep 4; :' "ateam-live-$tag-fg"
echo finished >>"$result"
