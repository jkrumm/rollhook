# RollHook

**Webhook-triggered zero-downtime rolling deployments for Docker Compose.**

[![Docker](https://img.shields.io/badge/ghcr.io-jkrumm%2Frollhook-blue)](https://github.com/jkrumm/rollhook/pkgs/container/rollhook)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Receives a deploy webhook from GitHub Actions, pulls the new image, rolls it out one container at a time — each gated on a healthcheck passing — streams logs live to CI. No config files. Stateless auto-discovery from running container labels.

**Push target** — `docker push` your images directly to RollHook, no GHCR or Docker Hub needed. A push loads the image into Docker on the host; RollHook serves no images back.

---

## Quick Start

### 1. Run RollHook on your VPS

Copy [`compose.yml`](compose.yml) from this repo to your server and create a `.env` file next to it:

```env
ACME_EMAIL=you@example.com
ROLLHOOK_SECRET=changeme          # openssl rand -hex 32
COMPOSE_DIR=/home/user/myapp      # directory where your compose.yml lives
DOCKER_GID=999                    # stat -c %g /var/run/docker.sock
```

Secrets managers like [Doppler](https://doppler.com) and [Infisical](https://infisical.com) both support Docker Compose natively as `.env` alternatives.

Then start the stack:

```bash
docker compose up -d
```

The included `compose.yml` contains Traefik (with automatic TLS via Let's Encrypt), RollHook, and a placeholder `app` service — replace it with your own.

### 2. Configure your app's compose.yml

Four requirements for zero-downtime:

```yaml
services:
  api:
    image: ${IMAGE_TAG:-rollhook.example.com/my-api:latest} # 1. IMAGE_TAG var — use RollHook as registry
    healthcheck: # 2. healthcheck required
      test: [CMD, curl, -f, http://localhost:3000/health]
      interval: 5s
      timeout: 5s
      start_period: 10s
      retries: 5
    # 3. No ports: — proxy routes via Docker DNS, ports: blocks scaling
    # 4. No container_name: — fixed names prevent a second instance from starting
    labels:
      - rollhook.allowed_repos=myorg/my-api # authorize your GitHub repo
    networks:
      - proxy

networks:
  proxy:
    external: true
```

Put the file where RollHook reads it: in `ROLLHOOK_APPS_DIR` (the reference `compose.yml` sets it to `COMPOSE_DIR`), directly or one directory below, as `compose.yml`, `compose.yaml`, `docker-compose.yml` or `docker-compose.yaml`. The first deploy needs no container started by hand: RollHook finds the service by the repository in its `image:` default, checks `rollhook.allowed_repos` and `rollhook.allowed_refs` from the file, and starts one replica with the same health check. If it does not turn healthy, the container is removed and nothing runs. `GET /services` lists the service as `not_deployed` until then. Once a container runs, RollHook finds the service by that container and the file is not consulted. The file is as trusted as a container's labels (both come from the host's owner), and a symlink that leaves the directory is not followed.

### 3. Trigger deploys from GitHub Actions

RollHook accepts `docker push` — push your image directly to RollHook, no separate registry needed. The push loads the image into Docker on the host; nobody can `docker pull` from RollHook. Deploys use GitHub Actions OIDC, so no deploy token sits in your CI secrets.

```yaml
name: Deploy
on:
  push:
    branches: [main]

permissions:
  id-token: write # required for OIDC token exchange
  contents: read # required for actions/checkout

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

**What you need in GitHub:**

| Where                | What                                            |
| -------------------- | ----------------------------------------------- |
| Settings → Variables | `ROLLHOOK_URL` = `https://rollhook.example.com` |

No secrets needed. The action exchanges the GitHub Actions OIDC token for a short-lived registry credential automatically.

A deploy rolls only the deployed service. It never pulls, creates, starts or recreates the other services of the Compose project, including those it lists in `depends_on`, so start those yourself.

The action streams SSE logs live to CI and fails the step if the deployment fails. See [jkrumm/rollhook-action](https://github.com/jkrumm/rollhook-action) for full docs.

---

## Graceful Shutdown

Your app needs to handle `SIGTERM` cleanly — otherwise the proxy may route requests to a container that has already stopped accepting connections.

Pattern: on `SIGTERM`, return `503` from `/health` (proxy stops routing), wait 2–3 s for deregister, drain in-flight requests, exit.

```ts
// Bun
let isShuttingDown = false

process.on('SIGTERM', async () => {
  isShuttingDown = true
  await new Promise((resolve) => setTimeout(resolve, 3000))
  await server.stop(true)
  process.exit(0)
})

// health handler:
if (pathname === '/health') return new Response('ok', { status: isShuttingDown ? 503 : 200 })
```

See [`e2e/hello-world/`](e2e/hello-world/) for a complete reference app.

---

## Environment Variables

| Var                           | Required | Description                                                                                                                                                                                        |
| ----------------------------- | -------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ROLLHOOK_SECRET`             | yes      | Admin/static bearer token (min 7 chars)                                                                                                                                                            |
| `ROLLHOOK_URL`                | no       | Public server URL — OIDC `aud` check, ntfy click-through links                                                                                                                                     |
| `ROLLHOOK_OIDC_ISSUER`        | no       | OIDC issuer URL (default: GitHub Actions)                                                                                                                                                          |
| `DATA_DIR`                    | no       | SQLite DB, job logs and the push receiver's blob cache (image: `/data`, mount a volume)                                                                                                            |
| `PORT`                        | no       | HTTP listen port (default `7700`)                                                                                                                                                                  |
| `ROLLHOOK_HEALTH_TIMEOUT_MS`  | no       | Max wait for a new container to turn healthy (default `60000`)                                                                                                                                     |
| `ROLLHOOK_DRAIN_DELAY_MS`     | no       | Wait after new containers turn healthy before the old ones are stopped, so the reverse proxy routes to the new ones first (default `5000`, `0` disables)                                           |
| `ROLLHOOK_SYNC_TIMEOUT_MIN`   | no       | Max wait of a synchronous `/deploy` (default: health timeout + 5 min)                                                                                                                              |
| `ROLLHOOK_APPS_DIR`           | no       | Absolute directory of app compose files (read one level deep, mounted at the same path as on the host). An app with no running container is found there, so its first deploy needs no manual start |
| `DOCKER_HOST`                 | no       | Docker daemon endpoint (default: local socket)                                                                                                                                                     |
| `PUSHOVER_USER_KEY`           | no       | Pushover mobile notifications                                                                                                                                                                      |
| `PUSHOVER_APP_TOKEN`          | no       | Pushover mobile notifications                                                                                                                                                                      |
| `NOTIFICATION_WEBHOOK_URL`    | no       | POST full job result JSON on completion                                                                                                                                                            |
| `SLACK_WEBHOOK_URL`           | no       | Slack incoming-webhook URL for deploy notifications                                                                                                                                                |
| `NTFY_URL`                    | no       | ntfy topic URL, optional `https://:<token>@host/topic` basic auth                                                                                                                                  |
| `NTFY_TOKEN`                  | no       | ntfy access token, sent as Bearer (wins over URL credentials)                                                                                                                                      |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | no       | OTLP/HTTP base URL — sends traces, metrics and logs; telemetry is off without it                                                                                                                   |
| `OTEL_EXPORTER_OTLP_HEADERS`  | no       | Comma-separated `key=value` headers (e.g. `Authorization=Bearer ...`)                                                                                                                              |
| `DEPLOY_ENVIRONMENT`          | no       | Sets `deployment.environment.name` on the telemetry resource (`prod` or `dev`); omitted if unset                                                                                                   |
| `OTEL_RESOURCE_ATTRIBUTES`    | no       | Comma-separated `key=value` resource attributes (percent-encoded values); override the defaults below except `service.name`                                                                        |
| `ROLLHOOK_IMAGE_KEEP_COUNT`   | no       | Docker images kept per app on the host (default `5`, `0` = disable pruning)                                                                                                                        |
| `ROLLHOOK_LOG_RETENTION_DAYS` | no       | Days a job log file is kept (default `30`, `0` = disable pruning)                                                                                                                                  |

---

## Persistence and Docker socket access

**Data.** The image sets `DATA_DIR=/data`, owned by the non-root `rollhook` user. [`compose.yml`](compose.yml) mounts the `rollhook-data` volume there, so the database and job logs survive container recreation (images live in Docker on the host). If you mount your own volume or bind mount, mount it at `/data` (or change `DATA_DIR`) and make it writable for the `rollhook` user.

**Socket.** RollHook runs as a non-root user without the `docker` group, so a bind-mounted `/var/run/docker.sock` (`root:docker`, mode `0660`) is unreadable and `/ready` returns `503`. Grant the socket's group with `group_add`, and put the host's gid in your `.env`:

```bash
echo "DOCKER_GID=$(stat -c %g /var/run/docker.sock)" >> .env
```

The alternative is [docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy): point `DOCKER_HOST` at the proxy (for example `tcp://socket-proxy:2375`) and drop the socket mount and `group_add`. RollHook's deploys need container, image, network and compose-related endpoints, so the proxy must allow them with write access.

---

## API

Interactive docs at `/openapi` on your running instance. Key routes:

| Method | Route             | Auth         | Description                                                           |
| ------ | ----------------- | ------------ | --------------------------------------------------------------------- |
| `POST` | `/auth/token`     | OIDC JWT     | Exchange OIDC token for registry credential + scoped deploy token     |
| `POST` | `/deploy`         | bearer       | Trigger deploy (`?async=true` to not block, `?dry_run=true` to check) |
| `POST` | `/rollback`       | bearer       | Redeploy an earlier version still on the host (`?async=true`)         |
| `GET`  | `/services`       | bearer       | Deployable services: what runs, last job, versions to roll back to    |
| `GET`  | `/jobs/{id}`      | bearer       | Job status + metadata                                                 |
| `GET`  | `/jobs/{id}/logs` | bearer       | SSE log stream                                                        |
| `GET`  | `/jobs`           | bearer       | History (`?app=&status=&limit=`)                                      |
| `GET`  | `/health`         | none         | Liveness — `{ status, version }`                                      |
| `GET`  | `/ready`          | none         | Readiness — `{ status, docker }`                                      |
| `*`    | `/v2/*`           | bearer/basic | OCI push target (push only; other requests answer 404)                |

**Auth:** `POST /auth/token` accepts GitHub Actions OIDC JWTs and returns an image-scoped registry credential plus a short-lived deploy token (field `secret`, never `ROLLHOOK_SECRET`). The deploy token is bound to the full image repository (registry host + path) of the service it was issued for and to that Compose service. It is valid only for `POST /deploy` of that repository to that service and for `GET /jobs/{id}` / `GET /jobs/{id}/logs` of that repository's jobs. All other routes require `Bearer <ROLLHOOK_SECRET>` or, where the next paragraph allows it, an access token.

**Access tokens** are for agents and the dashboard, so that `ROLLHOOK_SECRET` stays out of their hands. Mint one inside the server container, for example `docker exec rollhook rollhook token create --scope read --name my-agent` (with `ROLLHOOK_URL` set it also prints the dashboard link `<url>/#token=<token>` on stderr). The token (prefix `rha_`) is signed with `ROLLHOOK_SECRET`, carries its scope and name, has no expiry and is not stored: rotating `ROLLHOOK_SECRET` revokes every one, and a leaked one cannot be revoked alone. `read` may call `GET /services`, `GET /jobs`, `GET /jobs/{id}` and `GET /jobs/{id}/logs`. `operate` may also `POST /deploy` an image that is already on the host (`409` otherwise; the job never pulls) and `POST /rollback`. Neither scope can push to `/v2/*` or call `/auth/token`. The container's command is `rollhook serve`; `rollhook` alone prints its usage and exits 2.

**Treat `secret` as a credential.** It deploys your service for 30 minutes and can only be invalidated early by rotating `ROLLHOOK_SECRET`. Never echo or log it; in GitHub Actions mask it before any other step can print it (`echo "::add-mask::$SECRET"`). `jkrumm/rollhook-action` must do this for the `secret` (and registry `token`) it receives.

**Image matching** (`image_name` on `/auth/token`, `image_tag` on `/deploy`). RollHook finds the running Compose container whose image repository matches:

1. exactly (`ghcr.io/org/my-api` == `ghcr.io/org/my-api`), else
2. on whole path segments from the end: `my-api` and `org/my-api` match `ghcr.io/org/my-api`; `other/my-api` and `evil.io/org/my-api` do not.

A registry-qualified name therefore only ever matches its own registry host. A deploy with a deploy token additionally requires the `image_tag` repository (tag/digest stripped) to **equal** the repository of the running service exactly — so CI must push and deploy under the same registry host and path the service's compose file runs, e.g. `rollhook.example.com/my-api:<sha>` for a service running `rollhook.example.com/my-api`.

If the name matches more than one repository, or the same repository runs in more than one Compose project/service (e.g. `web` and `worker` from one image), RollHook does not pick one: `POST /auth/token` answers `409`, and a `POST /deploy` with `ROLLHOOK_SECRET` is accepted and its job fails with an error naming the candidates. Pass `project` and `service` (the `com.docker.compose.project` / `com.docker.compose.service` labels) in the request body to select the service. Containers not started by Compose are ignored.

> **Behaviour change:** earlier versions fell back to matching on the last path segment alone, so `localhost:7700/my-api` could resolve a service running `registry.example.com/my-api`, and a shared image picked whichever container Docker listed first. Those now fail: with `403` (no matching service) or `409` (ambiguous) from `POST /auth/token`, and as a failed job for a deploy with `ROLLHOOK_SECRET`. Align the image reference with the one in the compose file, or pass `project`/`service`.

**Liveness vs readiness:** `/health` reports only that the process is up; `/ready` also verifies the Docker daemon is reachable and returns `503` when it is not. A RollHook that cannot reach Docker will fail every deploy, so point your **monitoring** (Uptime Kuma, Prometheus, …) at `/ready` — that is the alert you want, and polling it is also what drives RollHook's daemon-connectivity logging to stderr.

Keep **container and reverse-proxy healthchecks on `/health`**. Failing a container healthcheck on a downstream dependency cascades: Traefik's Docker provider drops containers that Docker reports as unhealthy from its configuration entirely, so a daemon blip would `404` every route on the host — including the push receiver at `/v2/*`, which does not touch the daemon — and suppress the `503` that names the endpoint RollHook failed to dial. Anonymous callers get the status fields only; a bearer token adds `docker_host` and the underlying `detail`, which are also always written to stderr.

---

## Command line

The `rollhook` binary is also the client: the same file runs the server (`rollhook serve`) and asks one (`rollhook status`). It reads the server from `ROLLHOOK_URL` and a token from `ROLLHOOK_TOKEN` (an access token, see above; `ROLLHOOK_SECRET` works too). There is no config file and no login. Releases attach `rollhook_<os>_<arch>.tar.gz` for `darwin_arm64`, `linux_amd64` and `linux_arm64` and a `checksums.txt` to the GitHub Release; the binary is static.

```bash
export ROLLHOOK_URL=https://rollhook.example.com
export ROLLHOOK_TOKEN=rha_...   # docker exec rollhook rollhook token create --scope operate

rollhook status                     # what runs: version, state, replicas, last deploy
rollhook deploy ghcr.io/acme/web:9f2c1ab --wait
rollhook deploy ghcr.io/acme/web:9f2c1ab --dry-run ; echo $?   # what would stop it, without a job
rollhook rollback web --wait        # back to the newest earlier version still on the host
rollhook validate compose.yml       # the same checks on a local file, no server
rollhook jobs --app web --status failed --limit 5
rollhook logs 7c1e0b2a --follow     # a job ID prefix of 4 or more characters works
rollhook verify web --sha 9f2c1ab ; echo $?
```

| Verb                                                   | Needs   | Does                                                                                                                                                                                                                      |
| ------------------------------------------------------ | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `status [service]`                                     | read    | `GET /services`: what runs, one row per service. `service` or `project/service` narrows it.                                                                                                                               |
| `deploy <image> [--wait] [--project --service]`        | operate | `POST /deploy?async=true`, prints the job ID. `--wait` streams the log to stderr and ends with the job: exit 0 on success, 1 on failure, 10 when the stream broke while the job still runs.                               |
| `deploy <image> --dry-run`                             | operate | `POST /deploy?dry_run=true`: discover, validate and the image check, no job. Prints `{ok, service, compose_path, current, next, problems: [{kind, message, hint}]}` and exits 1 when there are problems.                  |
| `rollback <service> [--to <tag>] [--project] [--wait]` | operate | `POST /rollback?async=true`: a normal deploy job (trigger `rollback`, health check included) of an earlier version from the service's `rollback_to`, newest by default; 409 lists the tags on the host.                   |
| `validate <compose.yml> [--service <s>]`               | none    | The checks of a deploy on a local file, every problem at once. Without `--service` it checks each service whose image references `IMAGE_TAG` or that has a rollhook label, and reports a file with none. Needs no server. |
| `jobs [--app --status --limit]`                        | read    | Recent deploy jobs, newest first.                                                                                                                                                                                         |
| `logs <job-id> [--follow]`                             | read    | The job's log. Without `--follow`, a job that has not finished prints what exists and exits 10.                                                                                                                           |
| `verify <service> --sha <sha>`                         | read    | Exit 0 when every replica is healthy on a tag that starts with the sha or the other way round (7 characters at least); 10 when a deploy of it is queued or running; 1 otherwise, naming what runs.                        |
| `version`                                              | none    | This binary's version.                                                                                                                                                                                                    |

Every verb takes `--format json|plain` (plain on a terminal, json otherwise) and `--help`, which shows one example. Data goes to stdout; an error is one line on stderr that ends with the next command to run. The user agent is `rollhook-cli/<version>`.

| Exit | Meaning                                                                                        |
| ---- | ---------------------------------------------------------------------------------------------- |
| 0    | ok                                                                                             |
| 1    | failed (a deploy that failed, a sha that does not run, a 5xx)                                  |
| 2    | usage (a bad flag, no `ROLLHOOK_URL`)                                                          |
| 3    | not authorised (no token, `401`, `403`)                                                        |
| 4    | not found                                                                                      |
| 5    | conflict (`409`, for example an operate deploy of an image not on the host)                    |
| 6    | confirmation needed (reserved for verbs that ask first)                                        |
| 7    | network: the server cannot be reached                                                          |
| 8    | rate limited                                                                                   |
| 9    | server too old or new: it has no `GET /services` or answers in a shape this binary cannot read |
| 10   | pending: a job is still queued or running                                                      |

---

## Notifications

Set `PUSHOVER_USER_KEY` + `PUSHOVER_APP_TOKEN` for mobile push on deploy completion.
Set `NOTIFICATION_WEBHOOK_URL` to POST the full `JobResult` JSON anywhere.
Set `SLACK_WEBHOOK_URL` (incoming webhook) for a plain-text deploy summary in Slack.
Set `NTFY_URL` (full topic URL, optional `https://:<token>@host/topic` basic-auth form) and optional `NTFY_TOKEN` (Bearer) for native ntfy push: title, tags, a short image reference, high priority on failure, and, when `ROLLHOOK_URL` is set, a click-through to the job in the dashboard.
Set `OTEL_EXPORTER_OTLP_ENDPOINT` to send OpenTelemetry traces, metrics and logs over OTLP/HTTP (protobuf, or JSON with `OTEL_EXPORTER_OTLP_PROTOCOL=http/json`). Without it RollHook sets up nothing. The standard `OTEL_*` variables work (`OTEL_EXPORTER_OTLP_HEADERS` for auth, `OTEL_METRIC_EXPORT_INTERVAL`, `OTEL_TRACES_SAMPLER`, …); `DEPLOY_ENVIRONMENT` sets `deployment.environment.name` and `OTEL_RESOURCE_ATTRIBUTES` adds or overrides resource attributes. An unreachable collector never slows or fails a deploy; telemetry is dropped, and a final flush on shutdown takes at most 5 s.

- **Traces:** every request is a server span named by its route (`/health` and `/ready` are left out) and continues an incoming `traceparent`. A job is a span `deploy <app>` in the trace of the request that created it, with the steps `discover`, `validate`, `image`, `rollout` (`scale up`, `wait healthy` per new container, `drain`) and `prune` as children. A push is one span `push <name>:<tag>` with `load image` below it. A failed job sets the span status and `failure.kind`. `GET /jobs/{id}` returns the job's `trace_id`; the CLI sends a `traceparent` when `TRACEPARENT` is set.
- **Metrics (every 60 s):** `rollhook.deploy.duration` (by `service`, `result`, `failure.kind`), `rollhook.image.load.duration`, `rollhook.push.bytes`, `rollhook.queue.depth`.
- **Logs:** RollHook's log lines go to the collector and still to stdout, with `trace_id` and `span_id` when written inside a span. Each finished job writes one record `Deploy: <app> <image>` (info on success, error on failure):

| Attribute                                  | Value                                                                  |
| ------------------------------------------ | ---------------------------------------------------------------------- |
| `service.name`                             | `rollhook` (the emitter; fixed)                                        |
| `service.namespace`                        | `rollhook`                                                             |
| `service.version`                          | short git SHA of the build (release images; omitted when not baked in) |
| `deployment.environment.name`              | from `DEPLOY_ENVIRONMENT` (omitted if unset)                           |
| `deploy.service`                           | deployed app name                                                      |
| `deploy.image_tag`                         | full image reference                                                   |
| `deploy.status`                            | `success` \| `failed`                                                  |
| `deploy.job_id`                            | RollHook job ID                                                        |
| `deploy.failure.kind`, `.message`, `.hint` | on a failed job                                                        |

Tokens, `Authorization` headers, environment values and container output are never recorded.

Notification failures are written to the job log — they never affect job status.

---

## Disk usage & retention

RollHook bounds disk growth on three fronts, all on by default and all configurable via env var:

- `ROLLHOOK_IMAGE_KEEP_COUNT` (default `5`) — after each successful deploy, RollHook prunes Docker images for the deployed app on the host, keeping the `N` most recent plus the just-deployed image. Images backing any container — running or stopped — are never removed. Set to `0` to disable image pruning. This only applies to images that still carry a repo tag: apps deployed with a unique/immutable tag per build (the recommended pattern) are pruned as described above, but apps that reuse a moving tag like `:latest` leave the predecessor's layers untagged (`<none>:<none>`) on every pull, which RollHook's reference-filtered prune structurally cannot see. Run `docker image prune` yourself for those.
- `ROLLHOOK_LOG_RETENTION_DAYS` (default `30`) — job log files older than `N` days are deleted on a daily sweep. Set to `0` to disable log pruning.

Pruning is best-effort: failures are logged but never fail a deploy.

Two scope notes worth knowing:

- **Host image pruning is deploy-triggered and repo-scoped.** It only prunes an app's images when that app deploys, so an app that stops deploying keeps its images indefinitely. Existing accumulation from before this feature is not swept either — run `docker image prune -af` once to reclaim it.
