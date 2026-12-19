BINARY = ateam
GO_CACHE_DIR := $(CURDIR)/.cache/go-build
GO_TOOL_BIN := $(CURDIR)/.cache/bin
GO_CMD ?= go
GO := GOCACHE=$(GO_CACHE_DIR) $(GO_CMD)
GO_INSTALL := GOBIN=$(GO_TOOL_BIN) $(GO)

.PHONY: test-vm build build-binary build-binary-race companion companion-race build-all build-all-race clean tidy update-autoversion check-tidy check-docs check test test-race test-thorough test-live test-all test-cli test-sandbox test-sandbox-many test-sandbox-nono test-sandbox-ateam-fence test-sandbox-docker test-sandbox-docker-many test-sandbox-live test-probe test-docker test-docker-live claude-in-docker vuln deadcode docs lint fmt fmt-check run-ci

BUILD_TIME := $(shell python3 -c 'import time; print(f"{time.time():.6f}")' 2>/dev/null || date +%s)
VERSION := $(shell cat VERSION 2>/dev/null || echo dev)
GIT_COMMIT := $(shell git describe --always --dirty 2>/dev/null || echo unknown)
LDFLAGS := -X github.com/ateam/cmd.BuildTime=$(BUILD_TIME) -X github.com/ateam/cmd.Version=$(VERSION) -X github.com/ateam/cmd.GitCommit=$(GIT_COMMIT)

build: build-binary

# On Linux ateam is built without cgo: the proxy of a VM confines its
# child (Landlock, seccomp) on every thread of the process, which Go does
# only in a build without cgo. A cgo build runs that child unconfined,
# and `ateam vm up` then refuses to start.
BUILD_ENV := $(if $(filter linux,$(shell $(GO_CMD) env GOOS)),CGO_ENABLED=0)

build-binary:
	$(BUILD_ENV) $(GO) build -ldflags "$(LDFLAGS)" -o $(BINARY) .

docs: build-binary
	./$(BINARY) roles --docs > ROLES.md

# Build a linux companion binary for the host's CPU arch — Apple Silicon
# devs get arm64 to match their default Docker platform; Intel/Linux x86_64
# devs get amd64. Override with `make companion HOST_ARCH=amd64` to force.
HOST_ARCH ?= $(shell $(GO_CMD) env GOHOSTARCH)

companion:
	mkdir -p build
	GOOS=linux GOARCH=$(HOST_ARCH) CGO_ENABLED=0 $(GO) build \
		-ldflags "$(LDFLAGS)" \
		-o build/ateam-linux-$(HOST_ARCH) .

build-all: build companion

# -race-enabled host binary. Writes to $(BINARY)-race so it coexists with the
# normal build. `-race` requires CGO_ENABLED=1 which is the default locally.
build-binary-race:
	$(GO) build -race -ldflags "$(LDFLAGS)" -o $(BINARY)-race .

# -race-enabled linux companion. `-race` needs CGo + a linux C toolchain; the
# easiest portable way is to run `go build` inside a linux container so the
# architecture follows your docker default platform (linux/arm64 on Apple
# Silicon, linux/amd64 on Intel). Output: build/ateam-linux-race.
companion-race:
	mkdir -p build
	docker run --rm -v "$(CURDIR)":/src -w /src \
		-e CGO_ENABLED=1 \
		golang:1.27 \
		go build -race -ldflags "$(LDFLAGS)" -o build/ateam-linux-race .

build-all-race: build-binary-race companion-race

tidy:
	$(GO) mod tidy

# autoversion has no tags: this pins the latest commit of main.
update-autoversion:
	$(GO) get github.com/voidexpr/autoversion@main
	$(GO) mod tidy

update-fence:
	$(GO) mod edit -replace github.com/fencesandbox/fence=github.com/voidexpr/fence@fork
	$(GO) mod tidy

update-all: update-autoversion update-fence

check-tidy:
	$(GO) mod tidy -diff

check-docs: build-binary
	./$(BINARY) roles --docs > .roles-docs.gen
	diff .roles-docs.gen ROLES.md
	rm -f .roles-docs.gen

# Developer quick health check: tests, formatting, tidiness, linting.
check: test-race fmt-check check-tidy check-docs lint

# Full CI check: everything in 'check' plus vulnerability and dead-code scanning.
run-ci: check vuln deadcode

# The Go tests of every package, without the race detector and under
# -short: the quick run, for every change. The package cmd runs in several
# processes side by side (test/go-tests.sh; TEST_SHARDS=N sets how many).
# A test may do less under -short (testing.Short), never nothing that
# test-race does not do in full.
test:
	GOCACHE=$(GO_CACHE_DIR) GO=$(GO_CMD) ./test/go-tests.sh

# The same tests in full under the race detector, about three times longer: part of
# `make check` and `make run-ci` (before a commit) and of `make test-all`.
test-race:
	GOCACHE=$(GO_CACHE_DIR) GO=$(GO_CMD) ./test/go-tests.sh --race

# CLI integration tests — exercise the `ateam` binary end-to-end with an
# isolated HOME and project dir. Requires the binary to be built.
test-cli: build-binary
	./test/cli/test-auth-combos.sh
	./test/cli/test-codex-tmux-dryrun.sh
	./test/cli/test-detection-flags.sh

# Real-run checks of the sandbox backends (nono, ateam-fence): starts a probe
# under `ateam run --profile sandbox/BACKEND/open` in a scratch project below
# ~/.cache/ateam-sandbox-probe and reports what was allowed and refused.
# Same targets on macOS and Linux. Run from a plain terminal: a sandbox
# cannot start inside another one (an agent's shell).
# SANDBOX_PROBE_NET=0 skips the host checks; SANDBOX_PROBE_DRY_RUN=1 only
# prints each launch.
test-sandbox: build-binary
	./test/sandbox/run-probes.sh nono ateam-fence

# The same with the suite "many": how many matched paths each backend
# takes, in steps up to 5,000. Measured, not judged; minutes per backend.
test-sandbox-many: build-binary
	SANDBOX_PROBE_MANY=1 ./test/sandbox/run-probes.sh nono ateam-fence

test-sandbox-nono: build-binary
	./test/sandbox/run-probes.sh nono

test-sandbox-ateam-fence: build-binary
	./test/sandbox/run-probes.sh ateam-fence

# The ateam-fence probes on Linux, in a Debian container (as root: see the
# script). Runs from macOS and from an agent's sandbox.
test-sandbox-docker: companion
	./test/sandbox/run-probes-in-docker.sh build/ateam-linux-$(HOST_ARCH)

# The same with the suite "many".
test-sandbox-docker-many: companion
	SANDBOX_PROBE_MANY=1 ./test/sandbox/run-probes-in-docker.sh build/ateam-linux-$(HOST_ARCH)

# Real agent runs under each sandbox backend, with a cheap model (a few
# cents): the sandbox holds for what the agent's shell tool runs, in and
# outside a project, and the tool's processes are found from outside (what
# the command broker relies on). Run from a plain terminal. Auth as for
# test-docker-live; the user's own agent login and files are not used.
# LIVE_BACKENDS="ateam-fence" picks backends, LIVE_CLAUDE_MODEL the model.
test-sandbox-live: build-binary
	@OAUTH=$$(./ateam secret CLAUDE_CODE_OAUTH_TOKEN --get 2>/dev/null || true); \
	APIKEY=$$(./ateam secret ANTHROPIC_API_KEY --get 2>/dev/null || true); \
	if [ -z "$$OAUTH" ] && [ -z "$$APIKEY" ]; then \
		echo "ERROR: No API authentication configured: ateam secret CLAUDE_CODE_OAUTH_TOKEN --set, or ANTHROPIC_API_KEY"; \
		exit 1; \
	fi; \
	CLAUDE_CODE_OAUTH_TOKEN="$$OAUTH" ANTHROPIC_API_KEY="$$APIKEY" ATEAM="$(CURDIR)/$(BINARY)" \
		$(GO) test -tags sandbox_live -count=1 -v ./test/sandbox/live/

# Real runs of `ateam probe`: in place, compared with a profile, inside
# each sandbox backend, with the active probe scripts, and the Linux binary
# in a Debian container. Each output is kept in test_data/probe-runs/.
# Run from a plain terminal: the sandbox launches and the browser do not
# work inside an agent's sandbox. PROBE_RUNS picks runs, e.g.
# `make test-probe PROBE_RUNS="plain linux"`.
test-probe: build-all
	./test/sandbox/run-probe-command.sh $(PROBE_RUNS)

# Real runs of a profile's VM (ateam vm): a launch reaches the Docker of
# a Lima VM of its own, the VM's network is held to the profile's hosts,
# it is stopped when unused and comes back. Run from a plain terminal:
# it starts VMs. The first run builds the images (minutes, about 6 GiB).
# Not part of test-all: it needs Lima, and on Linux QEMU.
test-vm: build
	./test/vm/run-vm-tests.sh

# Every test that costs nothing but time, the cheap ones first: no call to
# the API. Run from a plain terminal: the sandbox targets cannot start
# inside an agent's sandbox.
test-thorough: test-race test-cli test-sandbox-many test-sandbox-docker-many test-probe test-docker

# The tests that run a real agent: they call the API (a few cents) and need
# a token (`ateam secret`).
test-live: test-docker-live test-sandbox-live

# Every test target: test-thorough, then test-live.
test-all: test-thorough test-live

# Run docker integration tests inside Docker-in-Docker (no host impact).
# Plain `docker build`: it builds with buildx when the plugin is there, on
# the builder of the Docker it talks to (the current context, DOCKER_HOST).
test-docker:
	docker build --target tests -t ateam-test-dind -f test/Dockerfile.dind .
	docker run --rm --privileged ateam-test-dind

# Drop into an interactive Claude Code session running inside the dind image,
# with the project and ~/.codex / ~/.claude bind-mounted. Use this when you
# need Claude Code to drive codex-tmux end-to-end — the macOS host sandbox
# can't fork tmux's inner shell, but the linux container has no such limit.
#
# Usage: make claude-in-docker
# Then ask Claude to: `go test -count=1 -run TestRunTmuxFakeCodexTUI ./internal/codex/`
# Or: `./build/ateam-linux-$(HOST_ARCH) exec --agent codex-tmux "/help"`
claude-in-docker:
	docker build --target dev -t ateam-dev-dind -f test/Dockerfile.dind .
	docker run -it --rm --privileged \
	  -v $(PWD):/src \
	  -v $$HOME/.codex:/root/.codex \
	  -v $$HOME/.claude:/root/.claude \
	  -w /src \
	  ateam-dev-dind

# Run live agent tests inside DinD with real Claude haiku (~$0.03).
# Auth: uses ateam secret resolution (keychain, secrets.env, or env vars).
test-docker-live: build-binary
	@OAUTH=$$(./ateam secret CLAUDE_CODE_OAUTH_TOKEN --get 2>/dev/null || true); \
	APIKEY=$$(./ateam secret ANTHROPIC_API_KEY --get 2>/dev/null || true); \
	if [ -z "$$OAUTH" ] && [ -z "$$APIKEY" ]; then \
		echo ""; \
		echo "ERROR: No API authentication configured."; \
		echo ""; \
		echo "Configure with ateam secret:"; \
		echo "  ateam secret CLAUDE_CODE_OAUTH_TOKEN --set"; \
		echo "  ateam secret ANTHROPIC_API_KEY --set"; \
		echo ""; \
		echo "Or set environment variables directly:"; \
		echo "  export ANTHROPIC_API_KEY=sk-ant-..."; \
		echo ""; \
		exit 1; \
	fi; \
	docker build --target tests -t ateam-test-dind -f test/Dockerfile.dind . && \
	docker run --rm --privileged \
		-e CLAUDE_CODE_OAUTH_TOKEN="$$OAUTH" \
		-e ANTHROPIC_API_KEY="$$APIKEY" \
		-e TEST_TAGS="docker_integration,docker_live" \
		ateam-test-dind

vuln:
	@BIN=$$(command -v govulncheck 2>/dev/null || true); \
	if [ -z "$$BIN" ] && [ -x "$(GO_TOOL_BIN)/govulncheck" ]; then \
		BIN="$(GO_TOOL_BIN)/govulncheck"; \
	fi; \
	if [ -z "$$BIN" ] && [ -x "$$($(GO) env GOPATH)/bin/govulncheck" ]; then \
		BIN=$$($(GO) env GOPATH)/bin/govulncheck; \
	fi; \
	if [ -z "$$BIN" ]; then \
		mkdir -p "$(GO_TOOL_BIN)"; \
		if ! out=$$($(GO_INSTALL) install golang.org/x/vuln/cmd/govulncheck@latest 2>&1); then \
			printf '%s\n' "$$out" >&2; \
			echo "vuln: cannot install govulncheck (no network, or a sandbox in the way)" >&2; \
			exit 1; \
		fi; \
		BIN="$(GO_TOOL_BIN)/govulncheck"; \
	fi; \
	out=$$(GOCACHE="$(GO_CACHE_DIR)" "$$BIN" ./... 2>&1); rc=$$?; \
	if [ $$rc -ne 0 ] && echo "$$out" | grep -q "fetching vulnerabilities"; then \
		printf '%s\n' "$$out" >&2; \
		echo "vuln: govulncheck cannot reach the vuln database (no network, or a sandbox in the way)" >&2; \
		exit 1; \
	fi; \
	printf '%s\n' "$$out"; \
	if [ $$rc -ne 0 ]; then \
		echo "vuln: govulncheck reported issues (exit $$rc)" >&2; \
		exit $$rc; \
	fi

# Whole-program dead-code gate: fails on any unreachable function in the
# module. `-test` counts functions exercised only by the test suite (e.g.
# runner.RunPool) as live, so test-only seams are not flagged. Install-or-skip
# handling mirrors `vuln` so sandboxed/offline runs degrade gracefully.
# internal/vmproxy is left out: the proxy, first copied from DevVM, with functions
# only DevVM calls (internal/vmproxy/README.md).
deadcode:
	@BIN=$$(command -v deadcode 2>/dev/null || true); \
	if [ -z "$$BIN" ] && [ -x "$(GO_TOOL_BIN)/deadcode" ]; then \
		BIN="$(GO_TOOL_BIN)/deadcode"; \
	fi; \
	if [ -z "$$BIN" ] && [ -x "$$($(GO) env GOPATH)/bin/deadcode" ]; then \
		BIN=$$($(GO) env GOPATH)/bin/deadcode; \
	fi; \
	if [ -z "$$BIN" ]; then \
		mkdir -p "$(GO_TOOL_BIN)"; \
		if ! out=$$($(GO_INSTALL) install golang.org/x/tools/cmd/deadcode@latest 2>&1); then \
			printf '%s\n' "$$out" >&2; \
			echo "deadcode: cannot install deadcode (no network, or a sandbox in the way)" >&2; \
			exit 1; \
		fi; \
		BIN="$(GO_TOOL_BIN)/deadcode"; \
	fi; \
	out=$$(GOCACHE="$(GO_CACHE_DIR)" "$$BIN" -test ./... 2>&1); rc=$$?; \
	if [ $$rc -ne 0 ]; then \
		printf '%s\n' "$$out"; \
		echo "deadcode: analysis failed (exit $$rc)" >&2; \
		exit $$rc; \
	fi; \
	out=$$(printf '%s\n' "$$out" | grep -v '^internal/vmproxy/' || true); \
	if [ -n "$$out" ]; then \
		printf '%s\n' "$$out"; \
		echo "deadcode: unreachable functions found (see above)" >&2; \
		exit 1; \
	fi

lint:
	@if ! command -v golangci-lint >/dev/null 2>&1; then \
		mkdir -p "$(GO_TOOL_BIN)"; \
		$(GO_INSTALL) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest; \
	fi
	@if command -v golangci-lint >/dev/null 2>&1; then \
		BIN=$$(command -v golangci-lint); \
	elif [ -x "$(GO_TOOL_BIN)/golangci-lint" ]; then \
		BIN="$(GO_TOOL_BIN)/golangci-lint"; \
	else \
		BIN=$$($(GO) env GOPATH)/bin/golangci-lint; \
	fi; \
	GOCACHE="$(GO_CACHE_DIR)" GOLANGCI_LINT_CACHE="$(CURDIR)/.cache/golangci-lint" "$$BIN" run ./...

# Only the files git tracks: another checkout below this folder (an agent's
# worktree under .claude/) is not this tree's to format or to fail on.
GO_FILES = $$(git ls-files '*.go')

fmt:
	gofmt -w $(GO_FILES)

fmt-check:
	@unformatted=$$(gofmt -l $(GO_FILES)); \
	if [ -n "$$unformatted" ]; then \
		echo "The following files have formatting issues:"; \
		echo "$$unformatted"; \
		echo ""; \
		echo "Run 'make fmt' to fix them."; \
		exit 1; \
	fi


clean:
	rm -f $(BINARY) $(BINARY)-race ateam-linux-*
	rm -rf build/
