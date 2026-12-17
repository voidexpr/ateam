FROM node:20-bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    git curl sudo ca-certificates \
    ripgrep fd-find jq tree make \
    python3 python3-pip \
    && rm -rf /var/lib/apt/lists/*

# The coding agents, as the programs their makers publish: no npm. Pinned,
# and each checked against its published SHA-256. They are in /usr/local/bin
# and not in a home, as the user is made below. Another version: change the
# numbers (for Codex the sums too, on its release page).
# https://downloads.claude.ai/claude-code-releases/latest
# https://github.com/openai/codex/releases
ARG CLAUDE_VERSION=2.1.345
ARG CODEX_VERSION=0.178.0
ARG CODEX_SHA256_aarch64=bb12c2b70cfbdddf9a3026799980a02657e91bf295a94a1490b54f760b869dea
ARG CODEX_SHA256_x86_64=0509630fd2a65c6dd96b3bb6fdd7e3922c78899b324be86748f6fc3535b8705f
RUN set -eu; \
    case "$(uname -m)" in \
      aarch64) claude=linux-arm64; codex=aarch64; codex_sum=$CODEX_SHA256_aarch64 ;; \
      x86_64)  claude=linux-x64;   codex=x86_64;  codex_sum=$CODEX_SHA256_x86_64 ;; \
      *) echo "no coding agent for $(uname -m)" >&2; exit 1 ;; \
    esac; \
    base="https://downloads.claude.ai/claude-code-releases/$CLAUDE_VERSION"; \
    sum="$(curl -fsSL "$base/manifest.json" | jq -er ".platforms[\"$claude\"].checksum")"; \
    curl -fsSL -o /usr/local/bin/claude "$base/$claude/claude"; \
    echo "$sum  /usr/local/bin/claude" | sha256sum -c -; \
    chmod 755 /usr/local/bin/claude; \
    curl -fsSL -o /tmp/codex.tar.gz "https://github.com/openai/codex/releases/download/rust-v$CODEX_VERSION/codex-$codex-unknown-linux-musl.tar.gz"; \
    echo "$codex_sum  /tmp/codex.tar.gz" | sha256sum -c -; \
    tar -xzf /tmp/codex.tar.gz -C /tmp; \
    install -m 755 "/tmp/codex-$codex-unknown-linux-musl" /usr/local/bin/codex; \
    rm -f /tmp/codex.tar.gz "/tmp/codex-$codex-unknown-linux-musl"
# The image decides the version, and the user cannot write there.
ENV DISABLE_AUTOUPDATER=1

# node:20 already has user "node" at UID 1000. Create "agent" at a different UID,
# or reuse node's UID if the host UID happens to match.
ARG USER_UID=1000
RUN if getent passwd $USER_UID >/dev/null 2>&1; then \
      EXISTING=$(getent passwd $USER_UID | cut -d: -f1); \
      usermod -l agent -d /home/agent -m "$EXISTING" 2>/dev/null || true; \
    else \
      useradd -m -u $USER_UID agent; \
    fi

RUN mkdir -p /data /artifacts /output /agent-data \
    && chown -R agent:agent /data /artifacts /output /agent-data 2>/dev/null \
    || chown -R $USER_UID /data /artifacts /output /agent-data

USER agent
WORKDIR /workspace
