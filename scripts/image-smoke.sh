#!/usr/bin/env bash
# Smoke test of the built server image (IMAGE, default rollhook:local). The image has no shell, so everything is
# read with docker inspect, docker exec of the rollhook binary and a throw-away alpine container on the volume.
set -euo pipefail

IMAGE="${IMAGE:-rollhook:local}"
NAME="rollhook-smoke-$$"
VOL="rollhook-smoke-$$"
# ROLLHOOK_SECRET must be at least 32 bytes; this one signs nothing.
SECRET="smoke-secret-smoke-secret-smoke-secret-0123456789"
LIMIT_BYTES="${LIMIT_BYTES:-36000000}"

cleanup() {
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  docker volume rm -f "$VOL" >/dev/null 2>&1 || true
}
trap cleanup EXIT
fail() { echo "image-smoke: $*" >&2; exit 1; }

# 1. No shell, the user the image starts as (root, which the server drops), DATA_DIR.
if docker run --rm --entrypoint sh "$IMAGE" -c true >/dev/null 2>&1; then
  fail "the image runs a shell"
fi
[ "$(docker image inspect -f '{{.Config.User}}' "$IMAGE")" = "0:0" ] || fail "USER is not 0:0"
docker image inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$IMAGE" | grep -qx 'DATA_DIR=/data' || fail "DATA_DIR is not /data"

# 2. The server starts as root, drops to 999:999 (with no Docker socket mounted: no extra group) on a fresh named volume and answers its own health verb.
start() {
  docker run -d --name "$NAME" -v "$VOL:/data" -e ROLLHOOK_SECRET="$SECRET" -e ROLLHOOK_URL=https://rollhook.example.com "$IMAGE" >/dev/null
  for _ in $(seq 1 30); do
    if docker exec "$NAME" rollhook health >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  docker logs "$NAME" >&2 || true
  fail "the server did not answer rollhook health"
}
stop() {
  docker stop -t 30 "$NAME" >/dev/null
  docker rm "$NAME" >/dev/null
}
owner() { docker run --rm -v "$VOL:/data" alpine:3.24 stat -c '%u:%g' "$@"; }

start
# The image has no shell or cat: read /proc of the server from a container in its PID namespace.
status="$(docker run --rm --pid="container:$NAME" alpine:3.24 cat /proc/1/status)"
echo "$status" | grep -Eq '^Uid:[[:space:]]+999[[:space:]]+999[[:space:]]+999[[:space:]]+999$' || fail "the server does not run as uid 999: $(echo "$status" | grep '^Uid:')"
echo "$status" | grep -Eq '^Gid:[[:space:]]+999[[:space:]]+999[[:space:]]+999[[:space:]]+999$' || fail "the server does not run as gid 999: $(echo "$status" | grep '^Gid:')"
echo "$status" | grep -Eq '^Groups:[[:space:]]*$' || fail "the server keeps supplementary groups: $(echo "$status" | grep '^Groups:')"
stop
[ "$(owner /data)" = "999:999" ] || fail "/data is not owned by 999:999"
[ "$(owner /data/rollhook.db)" = "999:999" ] || fail "the server did not write /data/rollhook.db as 999:999"

# 3. The data survives a recreate of the container.
docker run --rm -v "$VOL:/data" alpine:3.24 sh -c 'echo kept > /data/probe'
start
stop
[ "$(docker run --rm -v "$VOL:/data" alpine:3.24 cat /data/probe)" = "kept" ] || fail "data did not survive a recreate"

# 4. The compressed size (the layers as a registry stores them, estimated by gzip of the saved tar).
bytes="$(docker save "$IMAGE" | gzip -c | wc -c | tr -d ' ')"
echo "image-smoke: compressed size $((bytes / 1000)) kB (limit $((LIMIT_BYTES / 1000)) kB)"
[ "$bytes" -le "$LIMIT_BYTES" ] || fail "the compressed image is over the limit"
echo "image-smoke: ok"
