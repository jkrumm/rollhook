# RollHook

**Simple, lightweight, rolling Docker Compose deployments.**

[![Docker](https://img.shields.io/badge/ghcr.io-jkrumm%2Frollhook-blue)](https://github.com/jkrumm/rollhook/pkgs/container/rollhook)
[![License: GPL-3.0](https://img.shields.io/badge/License-GPL--3.0-yellow.svg)](LICENSE)

RollHook runs next to your Docker Compose apps and rolls a new image out one container at a time, each gated on its healthcheck, while the log streams to your CI. A `docker push` puts the image straight into the host's Docker, GitHub Actions or the `rollhook` CLI deploys it, and one secret signs every token: there is no config file, login or account.

## Quickstart

You need a Linux host with Docker and a DNS name that points at it. Four steps end in a live first deploy.

**1. Start RollHook** on the host. [`compose.yml`](compose.yml) holds Traefik (automatic TLS) and RollHook:

```bash
curl -fsSLO https://raw.githubusercontent.com/jkrumm/rollhook/master/compose.yml
sudo mkdir -p /srv/rollhook/apps/my-api && sudo chown -R "$USER" /srv/rollhook/apps
cat > .env <<EOF
ROLLHOOK_HOST=rollhook.example.com
ROLLHOOK_SECRET=$(openssl rand -hex 32)
ACME_EMAIL=you@example.com
EOF
docker compose up -d
```

**2. Describe your app** in `/srv/rollhook/apps/my-api/compose.yml` (the directory `compose.yml` mounts, created above). RollHook reads it for the first deploy, so no container needs to be started by hand:

```yaml
services:
  api:
    image: rollhook.example.com/my-api:latest # the host you push to, the name you deploy; RollHook swaps the tag at each deploy
    healthcheck: # required: a new container must turn healthy before the old one stops
      test: [CMD, curl, -f, http://localhost:3000/health]
      interval: 5s
      start_period: 10s
    labels:
      - rollhook.allowed_repos=myorg/my-api # the GitHub repository that may deploy it
      - traefik.enable=true
      - traefik.http.routers.api.rule=Host(`my-api.example.com`)
      - traefik.http.routers.api.tls.certresolver=letsencrypt
      - traefik.http.services.api.loadbalancer.server.port=3000
    networks: [proxy]

networks:
  proxy:
    external: true
```

A file written the old way, `image: ${IMAGE_TAG:-rollhook.example.com/my-api:latest}`, still works the same. No `ports:` (the proxy reaches the container over the network, and a published port blocks scaling) and no `container_name:` (a fixed name stops a second replica from starting).

**3. Get the CLI and a token.** Releases attach static binaries for `darwin_arm64`, `linux_amd64` and `linux_arm64` (and a `checksums.txt`):

```bash
# on your machine (~/.local/bin on PATH)
mkdir -p ~/.local/bin
os=$(uname -s | tr A-Z a-z) arch=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
curl -fsSL https://github.com/jkrumm/rollhook/releases/latest/download/rollhook_${os}_${arch}.tar.gz | tar -xz -C ~/.local/bin rollhook
# on the host, in the directory of compose.yml: prints rha_..., a token that pushes and deploys
docker compose exec rollhook rollhook token create --scope push --name me
# on your machine
export ROLLHOOK_URL=https://rollhook.example.com ROLLHOOK_TOKEN=rha_...
```

**4. Push the first image and deploy it.** The push token is also the Docker password:

```bash
docker login rollhook.example.com -u rollhook --password-stdin <<< "$ROLLHOOK_TOKEN"
docker build -t rollhook.example.com/my-api:v1 . && docker push rollhook.example.com/my-api:v1
rollhook deploy rollhook.example.com/my-api:v1 --wait   # streams the log, exit 0 when it is live
rollhook status                                         # my-api: v1, healthy
```

## GitHub Actions

```yaml
on:
  push:
    branches: [main]
permissions:
  id-token: write # the OIDC token that replaces a deploy secret
  contents: read
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: jkrumm/rollhook-action@v1
        with:
          url: ${{ vars.ROLLHOOK_URL }}
          image_name: my-api
```

Set the repository variable `ROLLHOOK_URL`; there are no secrets. The action exchanges GitHub's OIDC token for a push credential and a 30-minute deploy token, both bound to that one repository and service, builds the image, pushes it, deploys, streams the log and fails the step when the deploy fails. The service's `rollhook.allowed_repos` label (and optionally `rollhook.allowed_refs`, default `main` and `master`) decides who may. Inputs and Cloudflare cache purge: [rollhook-action](https://github.com/jkrumm/rollhook-action).

## Command line

The `rollhook` binary of the server image is the server (`rollhook serve`) and its client; the release archive holds the client alone. `ROLLHOOK_URL` and `ROLLHOOK_TOKEN` are all the configuration it has.

```bash
rollhook doctor                                  # is production fine? exit 0 yes, 1 no
rollhook status                                  # what runs: version, state, replicas, last deploy
rollhook deploy ghcr.io/acme/web:9f2c1ab --wait
rollhook deploy ghcr.io/acme/web:9f2c1ab --dry-run ; echo $?   # what would stop it, without a job
rollhook rollback web --wait                     # the newest earlier version still on the host
rollhook validate compose.yml                    # the deploy's checks on a local file, no server
rollhook jobs --status failed --limit 5
rollhook logs 7c1e --follow                      # a job ID prefix of 4 characters or more works
rollhook why web                                 # why the last deploy of web failed: kind, hint, job log, app output
rollhook verify web --sha 9f2c1ab ; echo $?      # 0 when that commit runs healthy
```

**For agents.** The surface is built to be driven without a human:

- **Tokens.** `rollhook token create --scope read|operate|push` mints one inside the server container. `read` may use `doctor`, `status`, `jobs`, `logs`, `why`, `verify` and `deploy --dry-run`; `operate` may also `deploy` an image that is already on the host and `rollback`; `push` may also `docker push` (`docker login` with the token as the password). None can call `/auth/token`. A token is signed with `ROLLHOOK_SECRET` and is not stored: rotating the secret revokes every one. It never expires unless it was minted with `--ttl` (a Go duration such as `720h`).
- **JSON.** Every verb takes `--format json|plain` (JSON when the output is not a terminal). Data goes to stdout; an error is one line on stderr that names the next command to run (in JSON `{error, code, next}`).
- **Exit codes.**

| Exit | Meaning                                                                   |
| ---- | ------------------------------------------------------------------------- |
| 0    | ok                                                                        |
| 1    | failed: a deploy that failed, a sha that does not run, a 5xx              |
| 2    | usage: a bad flag, no `ROLLHOOK_URL`                                      |
| 3    | not authorised: no token, `401`, `403`                                    |
| 4    | not found                                                                 |
| 5    | conflict: `409`, for example a deploy of an image that is not on the host |
| 7    | the server cannot be reached                                              |
| 8    | rate limited                                                              |
| 9    | server too old or too new for this client                                 |
| 10   | pending: the job still runs or the log stream broke                       |

Every verb, flag and route: [docs/REFERENCE.md](docs/REFERENCE.md). The server also serves a dashboard at its URL and OpenAPI docs at `/openapi`.

## How a push works

RollHook answers the upload half of Docker's push protocol on `/v2/*` and nothing else (a pull gets `404`). The layers wait in `DATA_DIR`, and the tagged manifest loads the image into the host's Docker. A deploy then scales the service up, waits for each new container's healthcheck, waits `ROLLHOOK_DRAIN_DELAY_MS` so the proxy has switched, and removes the old containers. It rolls only the service it was asked for; the rest of the Compose project is left alone. Your app needs to handle `SIGTERM` (return `503` from `/health`, drain, exit): [docs/REFERENCE.md](docs/REFERENCE.md#graceful-shutdown).

## Settings

Everything has a default except `ROLLHOOK_SECRET` and, for `rollhook serve`, `ROLLHOOK_URL`.

| Variable                      | Default                 | Effect                                                                                                                                                                                                                                    |
| ----------------------------- | ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ROLLHOOK_SECRET`             | required                | Signs every token; at least 7 characters, 32 or more recommended (a shorter one logs a warning). It is still accepted as the admin bearer and the push password, with one warning a day in the server log; use a token instead.           |
| `ROLLHOOK_URL`                | server: required        | Server: the public address, e.g. `https://rollhook.example.com` (without it `serve` exits): the host every pushed image is named under, the audience of GitHub OIDC tokens and the base of dashboard links. Client: the server's address. |
| `ROLLHOOK_TOKEN`              | unset                   | Client: an access token (`ROLLHOOK_SECRET` also works).                                                                                                                                                                                   |
| `ROLLHOOK_STRICT_TOKEN`       | unset                   | Client: `1` refuses a `ROLLHOOK_TOKEN` that is not a token (`rha_` or `rhd_`), such as the secret.                                                                                                                                        |
| `ROLLHOOK_APPS_DIR`           | unset                   | Absolute directory of app compose files (one level deep, mounted at the same path). An app with no usable container is found there.                                                                                                       |
| `DATA_DIR`                    | `data` (image: `/data`) | SQLite database, job logs and the blobs of a push in progress. Mount a volume.                                                                                                                                                            |
| `PORT`                        | `7700`                  | HTTP listen port.                                                                                                                                                                                                                         |
| `DOCKER_HOST`                 | local socket            | Docker daemon endpoint, for example a socket proxy.                                                                                                                                                                                       |
| `ROLLHOOK_HEALTH_TIMEOUT_MS`  | `60000`                 | How long a new container may take to turn healthy.                                                                                                                                                                                        |
| `ROLLHOOK_DRAIN_DELAY_MS`     | `5000`                  | Wait after the new containers are healthy before the old ones stop; `0` stops them at once.                                                                                                                                               |
| `ROLLHOOK_IMAGE_KEEP_COUNT`   | `5`                     | Images kept per app on the host; `0` keeps every tagged image.                                                                                                                                                                            |
| `ROLLHOOK_LOG_RETENTION_DAYS` | `30`                    | Days a finished job and its log are kept (rollback targets stay); `0` keeps both.                                                                                                                                                         |
| `NOTIFICATION_WEBHOOK_URL`    | unset                   | POSTs each finished job as JSON.                                                                                                                                                                                                          |
| `NTFY_URL`, `NTFY_TOKEN`      | unset                   | ntfy topic URL and a Bearer token.                                                                                                                                                                                                        |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset                   | OTLP/HTTP collector for traces, metrics and logs; telemetry is off without it. `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_PROTOCOL` and `OTEL_SDK_DISABLED` work as in the OpenTelemetry spec.                                     |
| `OTEL_RESOURCE_ATTRIBUTES`    | unset                   | Extra resource attributes as `key=value,...`.                                                                                                                                                                                             |

Point uptime monitoring at `/ready` (it checks the Docker daemon) and keep container and proxy healthchecks on `/health`: [docs/GO_GOTCHAS.md](docs/GO_GOTCHAS.md). Traces, metrics, notifications and retention in detail: [docs/REFERENCE.md](docs/REFERENCE.md).

## Upgrading from 1.24 or earlier

Images can no longer be pulled from RollHook: a push loads the image into the host's Docker, so compose files must not point other services at RollHook as a registry. `DATA_DIR/registry` can be deleted. `PUSHOVER_*` and `SLACK_WEBHOOK_URL` are ignored: send to `NOTIFICATION_WEBHOOK_URL` instead.
