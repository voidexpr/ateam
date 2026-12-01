#!/bin/sh
set -e

echo "==> Starting dockerd..."
dockerd-entrypoint.sh dockerd &
DOCKERD_PID=$!

# Wait for Docker daemon to be ready
echo "==> Waiting for Docker daemon..."
for i in $(seq 1 30); do
    if docker info >/dev/null 2>&1; then
        echo "==> Docker daemon ready"
        break
    fi
    if [ "$i" = "30" ]; then
        echo "==> Docker daemon failed to start"
        exit 1
    fi
    sleep 1
done

# Determine which test tags to use
TAGS="${TEST_TAGS:-docker_integration}"

VFLAG=${VERBOSE:+-v}

echo "==> Running tests with tags: $TAGS"
cd /src
TEST_EXIT=0
go test -tags "$TAGS" $VFLAG -count=1 -timeout 10m ./internal/container/ || TEST_EXIT=$?
# An outside command in a Docker container of its own (cmd/outside_docker_test.go).
go test -tags "$TAGS" $VFLAG -count=1 -timeout 10m -run 'ForRealInDocker' ./cmd/ || TEST_EXIT=$?

echo "==> Stopping dockerd..."
kill "$DOCKERD_PID" 2>/dev/null || true
wait "$DOCKERD_PID" 2>/dev/null || true

exit $TEST_EXIT
