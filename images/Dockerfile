# syntax=docker/dockerfile:1.7
# Three-layer, single-Agent, minimal linux/amd64 base images for AP Sandbox.
#
# Targets:
#   Layer 1 (no Agent):           base
#   Layer 2 (single Agent):       omp, codex
#   Layer 3 (single Agent + dev): omp-dev, codex-dev
#
# Constraints enforced across all targets:
#   - Pinned Debian 13 (trixie) + Node 24 digest shared with AP resident workers
#   - Non-root UID/GID 1000:1000, readOnlyRootFilesystem-ready
#   - No bubblewrap on PATH (avoids PSA restricted / Codex fallback conflict)
#   - No AP daemon baked in (AP mounts ap-sandbox-daemon via ImageVolume)
#   - Zero secrets, zero build/npm caches in final runtime layers

ARG NODE_BASE_IMAGE=node:24-trixie-slim@sha256:8ec5d7557396cfe32d21c3f9c13072355ceab22b584578ca4bb28af31120cffe
ARG BUN_IMAGE=oven/bun:1.5.0@sha256:01967713f1169462f5d7a800801b3371a1061262bb44b9425a9049cee5d8eed8
ARG NPM_REGISTRY=https://registry.npmjs.org

ARG OMP_VERSION=19.8.9
ARG CODEX_VERSION=0.179.0

ARG GO_VERSION=1.24.2
ARG GO_SHA256=68097bd680839cbc9d464a0edce4f7c333975e27a90246890e9f1078c7e702ad

ARG UV_VERSION=0.6.14
ARG UV_SHA256=0aaf451c391d3913823bfb8ed354b446dcfd0553a32ed8266611e4181c61fd51

# ---------------------------------------------------------------------------
# Internal builder stages (discarded from final runtime layers)
# ---------------------------------------------------------------------------
FROM --platform=linux/amd64 ${BUN_IMAGE} AS bun-src

FROM --platform=linux/amd64 ${NODE_BASE_IMAGE} AS omp-builder
ARG NPM_REGISTRY
ARG OMP_VERSION
RUN mkdir -p /opt/apsbx/omp \
    && npm install --prefix /opt/apsbx/omp --omit=dev --no-audit --no-fund --registry="${NPM_REGISTRY}" \
       "@oh-my-pi/pi-coding-agent@${OMP_VERSION}" \
    && chmod +x /opt/apsbx/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts \
    && chmod -R a+rX /opt/apsbx/omp

FROM --platform=linux/amd64 ${NODE_BASE_IMAGE} AS codex-builder
ARG NPM_REGISTRY
ARG CODEX_VERSION
RUN mkdir -p /opt/apsbx/codex \
    && npm install --prefix /opt/apsbx/codex --omit=dev --no-audit --no-fund --registry="${NPM_REGISTRY}" \
       "@openai/codex@${CODEX_VERSION}" \
    && chmod -R a+rX /opt/apsbx/codex

FROM --platform=linux/amd64 ${NODE_BASE_IMAGE} AS dev-tools-builder
ARG GO_VERSION
ARG GO_SHA256
ARG UV_VERSION
ARG UV_SHA256
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl tar gzip \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /opt/apsbx/bin /tmp/dl \
    && curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -o /tmp/dl/go.tgz \
    && echo "${GO_SHA256}  /tmp/dl/go.tgz" | sha256sum -c - \
    && tar -C /opt/apsbx -xzf /tmp/dl/go.tgz \
    && curl -fsSL "https://github.com/astral-sh/uv/releases/download/${UV_VERSION}/uv-x86_64-unknown-linux-gnu.tar.gz" -o /tmp/dl/uv.tgz \
    && echo "${UV_SHA256}  /tmp/dl/uv.tgz" | sha256sum -c - \
    && tar -C /tmp/dl -xzf /tmp/dl/uv.tgz \
    && mv /tmp/dl/uv-x86_64-unknown-linux-gnu/uv /tmp/dl/uv-x86_64-unknown-linux-gnu/uvx /opt/apsbx/bin/ \
    && chmod 0755 /opt/apsbx/bin/uv /opt/apsbx/bin/uvx \
    && chmod -R a+rX /opt/apsbx \
    && rm -rf /tmp/dl

# ---------------------------------------------------------------------------
# Layer 1: Minimal OS + Node 24/npm base (NO Agent, NO compilers, NO bwrap)
# ---------------------------------------------------------------------------
FROM --platform=linux/amd64 ${NODE_BASE_IMAGE} AS base

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates \
      curl \
      git \
      gzip \
      jq \
      procps \
      ripgrep \
      tar \
      unzip \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/* \
    && test ! -e /usr/bin/bwrap

ENV LANG=C.UTF-8 \
    PATH="/work/bin:/work/tools/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" \
    XDG_CACHE_HOME="/work/cache" \
    XDG_DATA_HOME="/work/cache/xdg-data" \
    npm_config_cache="/work/cache/npm"

USER 1000:1000

# ---------------------------------------------------------------------------
# Layer 2A: Single-Agent OMP image (base + Bun 1.5.0 + OMP 19.8.9)
# ---------------------------------------------------------------------------
FROM base AS omp
USER 0
COPY --from=bun-src --chmod=0755 /usr/local/bin/bun /usr/local/bin/bun
COPY --from=omp-builder /opt/apsbx/omp /opt/apsbx/omp
RUN ln -sf /opt/apsbx/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts /usr/local/bin/omp
ENV BUN_INSTALL="/work/tools/bun" \
    BUN_INSTALL_CACHE_DIR="/work/cache/bun"
USER 1000:1000

# ---------------------------------------------------------------------------
# Layer 2B: Single-Agent Codex image (base + Codex 0.179.0)
# ---------------------------------------------------------------------------
FROM base AS codex
USER 0
COPY --from=codex-builder /opt/apsbx/codex /opt/apsbx/codex
RUN ln -sf /opt/apsbx/codex/node_modules/.bin/codex /usr/local/bin/codex
USER 1000:1000

# ---------------------------------------------------------------------------
# Layer 3A: Single-Agent OMP + Backend Dev Tools (Go + Python3 + uv + gcc/make)
# ---------------------------------------------------------------------------
FROM omp AS omp-dev
USER 0
RUN apt-get update && apt-get install -y --no-install-recommends \
      gcc \
      libc6-dev \
      make \
      python3 \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*
COPY --from=dev-tools-builder /opt/apsbx/go /opt/apsbx/go
COPY --from=dev-tools-builder --chmod=0755 /opt/apsbx/bin/uv /usr/local/bin/uv
COPY --from=dev-tools-builder --chmod=0755 /opt/apsbx/bin/uvx /usr/local/bin/uvx
ENV PATH="/work/bin:/work/tools/bin:/opt/apsbx/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" \
    GOCACHE="/work/cache/go-build" \
    GOPATH="/work/cache/go" \
    UV_CACHE_DIR="/work/cache/uv" \
    UV_PYTHON_INSTALL_DIR="/work/tools/python"
USER 1000:1000

# ---------------------------------------------------------------------------
# Layer 3B: Single-Agent Codex + Backend Dev Tools (Go + Python3 + uv + gcc/make)
# ---------------------------------------------------------------------------
FROM codex AS codex-dev
USER 0
RUN apt-get update && apt-get install -y --no-install-recommends \
      gcc \
      libc6-dev \
      make \
      python3 \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*
COPY --from=dev-tools-builder /opt/apsbx/go /opt/apsbx/go
COPY --from=dev-tools-builder --chmod=0755 /opt/apsbx/bin/uv /usr/local/bin/uv
COPY --from=dev-tools-builder --chmod=0755 /opt/apsbx/bin/uvx /usr/local/bin/uvx
ENV PATH="/work/bin:/work/tools/bin:/opt/apsbx/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" \
    GOCACHE="/work/cache/go-build" \
    GOPATH="/work/cache/go" \
    UV_CACHE_DIR="/work/cache/uv" \
    UV_PYTHON_INSTALL_DIR="/work/tools/python"
USER 1000:1000
