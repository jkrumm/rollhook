# syntax=docker/dockerfile:1
FROM oven/bun:1.5.0-alpine AS dashboard-builder
WORKDIR /app
COPY package.json bun.lock tsconfig.json ./
COPY apps/dashboard/package.json apps/dashboard/
COPY apps/marketing/package.json apps/marketing/
COPY e2e/package.json e2e/
RUN --mount=type=cache,target=/root/.bun/install/cache \
    bun install --frozen-lockfile --ignore-scripts
COPY apps/dashboard/ apps/dashboard/
RUN bun run --filter @rollhook/dashboard build

# The packages the server binary imports from outside its own module, one import path per line. A stage of its own so
# that a change of cmd/ or internal/ reaches go-builder only through this file: BuildKit keys a COPY --from on the
# content it copies, so the dependency layers below are rebuilt only when this list changes.
FROM golang:1.27.5-alpine AS go-deps
WORKDIR /app
ENV CGO_ENABLED=0 GOOS=linux
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN go list -deps -f '{{if not (and .Module .Module.Main)}}{{.ImportPath}}{{end}}' ./cmd/rollhook > /deps.txt

FROM golang:1.27.5-alpine AS go-builder
WORKDIR /app
ENV CGO_ENABLED=0 GOOS=linux
COPY go.mod go.sum ./
# The modules and the compiled dependencies stay in layers, not in cache mounts: a layer is what the CI cache
# (BuildKit's GitHub backend) carries from one run to the next, a mount is not. A change of cmd/ or internal/ then
# recompiles the module's own packages and nothing else.
RUN go mod download
COPY --from=go-deps /deps.txt /deps.txt
RUN go build -o /dev/null $(cat /deps.txt)
COPY cmd/ ./cmd/
COPY internal/ ./internal/
# The version the client side of the binary reports (rollhook version, the rollhook-cli/<version> user agent). Declared
# here, after the dependency layers: a new value reaches every later RUN as an environment variable and would rebuild them.
ARG VERSION=dev
RUN go build -ldflags="-w -s -X main.version=${VERSION#v}" -o /rollhook ./cmd/rollhook

# Download the Docker CLI and Compose static binaries in a throw-away stage.
# Static binaries work on any Linux regardless of libc version.
FROM alpine:3.24 AS tool-downloader
ARG TARGETARCH
ARG DOCKER_VERSION=29.9.3
ARG DOCKER_AMD64_SHA256=3fb5d1f13014c18cc54945bc177c58a9056a482dada031e17d12cf2e6922c973
ARG DOCKER_ARM64_SHA256=1b27fd739378ef938401e81ce5afb73b7ad7432d4f598814a9ff5f826bb464d2
ARG COMPOSE_VERSION=2.40.3
ARG COMPOSE_AMD64_SHA256=dba9d98e1ba5bfe11d88c99b9bd32fc4a0624a30fafe68eea34d61a3e42fd372
ARG COMPOSE_ARM64_SHA256=d26373b19e89160546d15407516cc59f453030d9bc5b43ba7faf16f7b4980137
RUN apk add --no-cache curl \
  && if [ "$TARGETARCH" = "arm64" ]; then \
       DOCKER_ARCH=aarch64; DOCKER_SHA="${DOCKER_ARM64_SHA256}"; COMPOSE_SHA="${COMPOSE_ARM64_SHA256}"; \
     else \
       DOCKER_ARCH=x86_64; DOCKER_SHA="${DOCKER_AMD64_SHA256}"; COMPOSE_SHA="${COMPOSE_AMD64_SHA256}"; \
     fi \
  && curl -fsSL "https://download.docker.com/linux/static/stable/${DOCKER_ARCH}/docker-${DOCKER_VERSION}.tgz" -o /tmp/docker.tgz \
  && echo "${DOCKER_SHA}  /tmp/docker.tgz" | sha256sum -c - \
  && tar xz --strip-components=1 -C /usr/local/bin -f /tmp/docker.tgz docker/docker \
  && curl -fsSL "https://github.com/docker/compose/releases/download/v${COMPOSE_VERSION}/docker-compose-linux-${DOCKER_ARCH}" \
     -o /usr/local/bin/docker-compose-plugin \
  && echo "${COMPOSE_SHA}  /usr/local/bin/docker-compose-plugin" | sha256sum -c - \
  && chmod +x /usr/local/bin/docker-compose-plugin

FROM alpine:3.24 AS runner
WORKDIR /app

# curl (healthcheck) and ca-certificates (OIDC TLS verification). The Docker CLI,
# Compose and RollHook are static binaries, so musl is enough.
RUN apk add --no-cache curl ca-certificates

COPY --from=tool-downloader /usr/local/bin/docker /usr/local/bin/docker
RUN mkdir -p /usr/local/lib/docker/cli-plugins
COPY --from=tool-downloader /usr/local/bin/docker-compose-plugin /usr/local/lib/docker/cli-plugins/docker-compose
COPY --from=go-builder /rollhook /usr/local/bin/rollhook
COPY --from=dashboard-builder /app/apps/dashboard/dist/ /app/public/

ARG VERSION=dev
ENV VERSION=$VERSION
# Short git SHA of the build; reported as the OTLP service.version (omitted when empty).
ARG GIT_SHA=
ENV GIT_SHA=$GIT_SHA

# /data holds the SQLite DB, job logs and the receiver's blob cache. It is created
# owned by rollhook so a named volume mounted here inherits that ownership on
# first use; the compose stack mounts its volume at /data.
ENV DATA_DIR=/data
# uid and gid are 999: hosts give that gid read access to their .env files. Alpine's own system group
# (ping) holds 999, so a line using it is dropped first.
RUN sed -i -E '/^[^:]*:[^:]*:999:/d' /etc/group /etc/passwd \
  && addgroup -S -g 999 rollhook \
  && adduser -S -u 999 -G rollhook -h /app -s /sbin/nologin rollhook \
  && mkdir -p /data \
  && chown rollhook:rollhook /data \
  && chown -R rollhook:rollhook /app

# Liveness only — deliberately /health, NOT /ready. Do not "fix" this.
# Traefik's Docker provider drops unhealthy containers from its config entirely,
# so probing a dependency here 404s every route on the host, pushes included.
# See docs/GO_GOTCHAS.md → "Traefik (reference stack)".
# Point monitoring (Uptime Kuma, Prometheus, …) at /ready instead.
HEALTHCHECK --interval=10s --timeout=5s --start-period=15s --retries=5 \
  CMD curl -sf http://localhost:7700/health || exit 1

EXPOSE 7700
USER rollhook
CMD ["/usr/local/bin/rollhook", "serve"]
