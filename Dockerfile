# syntax=docker/dockerfile:1

# The dashboard is the same on every platform, so it is built on this one.
FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-build
WORKDIR /app
COPY frontend/package.json frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml ./
# Corepack gets the pnpm that package.json names, and a cache keeps it between builds. The store of packages is in the
# image's own file system: pnpm then links the files, where a cache would make it write each one twice.
RUN --mount=type=cache,id=corepack,target=/corepack \
    COREPACK_HOME=/corepack corepack pnpm install --frozen-lockfile --store-dir /tmp/pnpm-store && rm -rf /tmp/pnpm-store
COPY frontend/ ./
RUN FACTORY_ASSET_OUT_DIR=/out node --run build

FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
# Only e2e/compose.yaml sets GO_TAGS (e2efake), which points GitHub calls at the end-to-end fake.
ARG GO_TAGS=
WORKDIR /src
COPY go.mod go.sum ./
COPY compose.go docker-compose.yaml docker-compose.sandbox.yaml docker-compose.public.yaml ./
COPY cmd ./cmd
COPY internal ./internal
COPY workers ./workers
COPY --from=frontend-build /out/ ./internal/web/assets/
# The dashboard tag stops the build when the dashboard is missing. The caches keep compiled packages between builds.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -tags "dashboard,${GO_TAGS}" -ldflags="-s -w -X main.version=${VERSION}" -o /out/factory ./cmd/factory

FROM gcr.io/distroless/static-debian13:nonroot AS controller
COPY --from=build /out/factory /factory
ENV FACTORY_IMAGE_ROLE=controller
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/factory", "server", "--config", "/etc/factory/server.json"]

# The CLI alone, for make backup and make restore on a host without Go and Node.js.
FROM scratch AS cli
COPY --from=build /out/factory /factory

FROM alpine:3.25 AS worker
RUN apk add --no-cache git && addgroup -S -g 65532 factory && adduser -S -D -H -u 65532 -G factory factory
COPY --from=build /out/factory /factory
ENV FACTORY_IMAGE_ROLE=worker
USER 65532:65532
ENTRYPOINT ["/factory", "worker", "--config", "/etc/factory/worker.json"]

# Coding agent CLIs, installed once from agent-tools/pnpm-lock.yaml and shared
# by the agent-worker and sandbox-agent images so the two cannot drift apart.
# pnpm-workspace.yaml there names the two packages whose install scripts run.
# The Alpine version is in the name, so a new Alpine release changes nothing here by itself. Dependabot does not
# move that part: change it by hand, together with the worker.json files in workers/ (CI names each difference).
FROM node:24-alpine3.25 AS agent-tools
COPY agent-tools/package.json agent-tools/pnpm-lock.yaml agent-tools/pnpm-workspace.yaml /opt/factory/agent-tools/
RUN --mount=type=cache,id=corepack,target=/corepack \
    cd /opt/factory/agent-tools \
    && COREPACK_HOME=/corepack corepack pnpm install --frozen-lockfile --prod --store-dir /tmp/pnpm-store \
    && rm -rf /tmp/pnpm-* /root/.cache /root/.local \
    && for bin in pi claude codex opencode gemini; do \
        test -x "/opt/factory/agent-tools/node_modules/.bin/$bin" \
        && ln -s "/opt/factory/agent-tools/node_modules/.bin/$bin" "/usr/local/bin/$bin" || exit 1; \
    done

# The Compose Worker image carries the native harnesses (Pi, Claude Code, Codex,
# OpenCode and Gemini CLI); remote-worker.json selects one. The Gemini CLI system
# settings are root-owned here, outside /etc/factory (which Compose mounts over), so the CLI loads
# them and a repository cannot override them. The Docker CLI starts per-job sandboxes
# when the sandbox overlay mounts the host's Docker socket.
# Claude Code runs commands only with bash; Alpine has none.
FROM agent-tools AS agent-worker
RUN apk add --no-cache bash git docker-cli && addgroup -S -g 65532 factory && adduser -S -D -H -u 65532 -G factory factory
COPY internal/harness/gemini/system-settings.json /opt/factory/gemini-system-settings.json
COPY --from=build /out/factory /factory
ENV FACTORY_IMAGE_ROLE=remote-worker
USER 65532:65532

# The per-job sandbox images carry the sandbox helper. A remote worker uses
# them when its sandbox is enabled; see docs/development/sandbox.md.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS sandbox-helper-build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/factory-sandbox-helper ./cmd/factory-sandbox-helper
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -ldflags="-s -w" -o /out/factory-sandbox-helper ./cmd/factory-sandbox-helper

# The helper alone, in probe mode: it calls no model. The Docker backend's
# lockdown tests use it.
FROM gcr.io/distroless/static-debian13:nonroot AS sandbox-helper
COPY --from=sandbox-helper-build /out/factory-sandbox-helper /factory-sandbox-helper
USER 65532:65532
ENTRYPOINT ["/factory-sandbox-helper"]

# The agent sandbox: the helper in agent mode with the coding agents at the
# agent-worker versions, and Gemini CLI's root-owned system settings.
# At run time the root filesystem is read-only and only the /work tmpfs is
# writable, so HOME is under /work and /tmp points there. tini is the first
# process; the helper itself stops what agents and checks leave running.
FROM agent-tools AS sandbox-agent
LABEL factory.working-notes="1" factory.ticket-steps="1"
# The versions in agent-tools/package.json. A Worker tells them to the server with each run.
LABEL factory.agents="claude=2.1.358 codex=0.180.0 gemini=0.74.1 opencode=1.19.6 pi=1.12.0"
RUN apk add --no-cache bash git ripgrep fd tini && addgroup -S -g 65532 factory && adduser -S -D -H -h /work/home -u 65532 -G factory factory \
    && mv /tmp /var/tmp/build && ln -s /work/tmp /tmp
COPY internal/harness/gemini/system-settings.json /opt/factory/gemini-system-settings.json
COPY --from=sandbox-helper-build /out/factory-sandbox-helper /usr/local/bin/factory-sandbox-helper
ENV HOME=/work/home
USER 65532:65532
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/factory-sandbox-helper", "--harness=agent"]

FROM caddy:2.11-alpine AS web
COPY scripts/web-service.Caddyfile /etc/caddy/Caddyfile
COPY scripts/web-service.public.Caddyfile /etc/caddy/public.Caddyfile
COPY scripts/web-service.ingress.Caddyfile /etc/caddy/ingress.Caddyfile
COPY --from=frontend-build /out/ /srv/factory/

FROM frontend-build AS ui-dev
RUN apk add --no-cache caddy
COPY scripts/web-service.dev.Caddyfile /etc/caddy/Caddyfile
ENV FACTORY_UI_CONTAINER=1
EXPOSE 443
CMD ["sh", "-ec", "node --run dev -- --host 127.0.0.1 & exec caddy run --config /etc/caddy/Caddyfile"]

FROM controller AS default
