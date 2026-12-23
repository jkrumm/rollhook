# syntax=docker/dockerfile:1
# Every stage but the last runs on the build platform and cross-compiles, so a multi-platform build needs no emulation.

FROM --platform=$BUILDPLATFORM oven/bun:1.5.0-alpine AS dashboard-builder
WORKDIR /app
# Only the root (its tsconfig extends basalt-config) and the dashboard are installed: the website and infra/ deploy
# through .github/workflows/deploy-marketing.yml and never enter this image.
COPY package.json bun.lock tsconfig.json ./
COPY apps/dashboard/package.json apps/dashboard/
RUN --mount=type=cache,target=/root/.bun/install/cache \
    bun install --frozen-lockfile --ignore-scripts --filter './' --filter @rollhook/dashboard
COPY apps/dashboard/ apps/dashboard/
# The server answers a client that accepts gzip from the .gz sibling of a .js or .css file (internal/server).
RUN bun run --filter @rollhook/dashboard build \
  && find apps/dashboard/dist -type f \( -name '*.js' -o -name '*.css' \) -exec sh -c 'gzip -9 -n -c "$1" > "$1.gz.tmp" && mv "$1.gz.tmp" "$1.gz"' _ {} \;

# The packages the server binary imports from outside its own module, one import path per line. A stage of its own so
# that a change of cmd/ or internal/ reaches go-builder only through this file: BuildKit keys a COPY --from on the
# content it copies, so the dependency layers below are rebuilt only when this list changes.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS go-deps
WORKDIR /app
ARG TARGETOS=linux
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH}
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN go list -deps -f '{{if not (and .Module .Module.Main)}}{{.ImportPath}}{{end}}' ./cmd/rollhook > /deps.txt

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS go-builder
WORKDIR /app
ARG TARGETOS=linux
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH}
COPY go.mod go.sum ./
# The modules and the compiled dependencies stay in layers, not in cache mounts: a layer is what the CI cache
# (BuildKit's GitHub backend) carries from one run to the next, a mount is not. A change of cmd/ or internal/ then
# recompiles the module's own packages and nothing else.
RUN go mod download
COPY --from=go-deps /deps.txt /deps.txt
# -trimpath as in the final build: it is part of the compiler's cache key, so without it every dependency compiles twice.
RUN go build -trimpath -o /dev/null $(cat /deps.txt)
COPY cmd/ ./cmd/
COPY internal/ ./internal/
# The version the client side of the binary reports (rollhook version, the rollhook-cli/<version> user agent). Declared
# here, after the dependency layers: a new value reaches every later RUN as an environment variable and would rebuild them.
ARG VERSION=dev
RUN go build -trimpath -ldflags="-w -s -X main.version=${VERSION#v}" -o /rollhook ./cmd/rollhook

# What the final image takes from a distribution: the CA bundle (OIDC TLS verification), the standalone Compose
# release binary (the Docker CLI only dispatches to it) and the directories the server writes to.
FROM --platform=$BUILDPLATFORM alpine:3.25 AS rootfs
ARG TARGETARCH
ARG COMPOSE_VERSION=5.8.1
ARG COMPOSE_AMD64_SHA256=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359
ARG COMPOSE_ARM64_SHA256=e169103deb35aa6633a78eca0a2a0658275d573dd689a33c839c71badfa00cce
RUN apk add --no-cache curl ca-certificates \
  && if [ "$TARGETARCH" = "arm64" ]; then \
       COMPOSE_ARCH=aarch64; COMPOSE_SHA="${COMPOSE_ARM64_SHA256}"; \
     else \
       COMPOSE_ARCH=x86_64; COMPOSE_SHA="${COMPOSE_AMD64_SHA256}"; \
     fi \
  && mkdir -p /rootfs/app /rootfs/bin /rootfs/certs /rootfs/data /rootfs/tmp \
  && curl -fsSL "https://github.com/docker/compose/releases/download/v${COMPOSE_VERSION}/docker-compose-linux-${COMPOSE_ARCH}" \
     -o /rootfs/bin/docker-compose \
  && echo "${COMPOSE_SHA}  /rootfs/bin/docker-compose" | sha256sum -c - \
  && chmod 0755 /rootfs/bin/docker-compose \
  && cp /etc/ssl/certs/ca-certificates.crt /rootfs/certs/ca-certificates.crt \
  && chmod 1777 /rootfs/tmp

# Nothing but the binaries, the CA bundle and the dashboard: no shell, no package manager, no Docker CLI, no curl.
FROM scratch AS runner
COPY --from=rootfs /rootfs/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=rootfs /rootfs/bin/docker-compose /usr/local/bin/docker-compose
COPY --from=go-builder /rollhook /usr/local/bin/rollhook
# uid and gid 999 are the user the server drops to (internal/server/privdrop.go): hosts give that gid read access to their
# .env files. A directory is created owned by it, so a named volume mounted at /data inherits that ownership on first use;
# the compose stack mounts its volume there.
# /data holds the SQLite DB, job logs and the receiver's blob cache; /tmp is for Compose and the rollout's env file.
COPY --from=rootfs --chown=999:999 /rootfs/data /data
COPY --from=rootfs --chown=999:999 /rootfs/tmp /tmp
# HOME and the working directory: the user can write there.
COPY --from=rootfs --chown=999:999 /rootfs/app /app
COPY --from=dashboard-builder --chown=999:999 /app/apps/dashboard/dist/ /app/public/

ARG VERSION=dev
ENV VERSION=$VERSION
# Short git SHA of the build; reported as the OTLP service.version (omitted when empty).
ARG GIT_SHA=
ENV GIT_SHA=$GIT_SHA
ENV DATA_DIR=/data \
    HOME=/app \
    PATH=/usr/local/bin

# Liveness only — deliberately /health, NOT /ready. Do not "fix" this.
# Traefik's Docker provider drops unhealthy containers from its config entirely,
# so probing a dependency here 404s every route on the host, pushes included.
# See docs/GO_GOTCHAS.md → "Traefik (reference stack)".
# Point monitoring (Uptime Kuma, Prometheus, …) at /ready instead.
HEALTHCHECK --interval=10s --timeout=5s --start-period=15s --retries=5 \
  CMD ["/usr/local/bin/rollhook", "health"]

WORKDIR /app
EXPOSE 7700
# The image starts as root for one thing: "rollhook serve" reads the group of the Docker socket, sets it as its only
# supplementary group, switches to 999:999 and only then opens anything. A compose file that sets user: runs as that user
# and the server changes nothing.
USER 0:0
CMD ["/usr/local/bin/rollhook", "serve"]