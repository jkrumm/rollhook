# RollHook reference

The [README](../README.md) holds the quickstart and the settings table. This page holds the detail.

## Graceful shutdown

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

See [`e2e/hello-world/`](../e2e/hello-world/) for a complete reference app.

---

## Data and the Docker socket

**Data.** The image sets `DATA_DIR=/data`, owned by uid and gid 999, the user the server runs as. [`compose.yml`](../compose.yml) mounts the `rollhook-data` volume there, so the database and job logs survive container recreation (images live in Docker on the host). If you mount your own volume or bind mount, mount it at `/data` (or change `DATA_DIR`) and make it writable for uid 999.

**Socket.** The image starts as root and `rollhook serve` drops root before it opens anything: it reads the group of the Docker socket (the path of a `unix://` `DOCKER_HOST`, else `/var/run/docker.sock`), makes it the only supplementary group, sets gid and uid to 999 and logs one line with the ids. A bind-mounted socket (`root:docker`, mode `0660`) therefore needs no `group_add` and no host gid in your `.env`. If the socket is missing the server still drops to 999 and `/ready` returns `503`; if the drop fails the server exits instead of running as root. A compose file that sets `user:` (with `group_add` for the socket's group) runs as that user and the server changes nothing.

The alternative is [docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy): point `DOCKER_HOST` at the proxy (for example `tcp://socket-proxy:2375`) and drop the socket mount. The server still drops to 999, with no extra group. RollHook's deploys need container, image, network and compose-related endpoints, so the proxy must allow them with write access.

---

## API

Interactive docs at `/openapi` on your running instance. Key routes:

| Method | Route             | Auth         | Description                                                           |
| ------ | ----------------- | ------------ | --------------------------------------------------------------------- |
| `POST` | `/auth/token`     | OIDC JWT     | Exchange OIDC token for a push credential + scoped deploy token     |
| `POST` | `/deploy/check`   | bearer       | Dry run of a deploy under a read token: problems, no job              |
| `POST` | `/deploy`         | bearer       | Trigger deploy (`?async=true` to not block, `?dry_run=true` to check) |
| `POST` | `/rollback`       | bearer       | Redeploy an earlier version still on the host (`?async=true`)         |
| `GET`  | `/services`       | bearer       | Deployable services: what runs, last job, versions to roll back to. `?service=<name>[&project=<name>]` describes only that service, read fresh (404 lists the names); the full list may be 2 s old |
| `GET`  | `/services/{project}/{service}/logs` | bearer | What the running replicas print: `?tail=N` lines of each (default 200, at most 10000), 64 KB per replica at most (`truncated` says so). The output is the app's own: an access token or the secret, never a deploy token |
| `GET`  | `/jobs/{id}`      | bearer       | Job status + metadata; `{id}` may be a prefix of 4 or more characters (409 names both when two match) |
| `GET`  | `/jobs/{id}/logs` | bearer       | SSE log stream                                                        |
| `GET`  | `/jobs`           | bearer       | History (`?app=&service=&compose_path=&status=&limit=`, at most 200, default 50; `app` is the image name, `service` the Compose service, `compose_path` the compose file discovery recorded, which tells apart a service name two projects share)             |
| `GET`  | `/whoami`         | bearer       | What the caller's token is: `{ kind, scope, name }`; `kind` `access` or `secret`, `scope` `read`, `operate`, `push` or `full` (the secret). A deploy token is refused |
| `GET`  | `/health`         | none         | Liveness — `{ status, version }`                                      |
| `GET`  | `/ready`          | none         | Readiness — `{ status, docker }`                                      |
| `*`    | `/v2/*`           | bearer/basic | OCI push target (push only; other requests answer 404): a push token, the registry credential of `/auth/token`, or the secret |

**Auth:** `POST /auth/token` accepts GitHub Actions OIDC JWTs and returns an image-scoped push credential plus a short-lived deploy token (field `secret`, never `ROLLHOOK_SECRET`). The deploy token is bound to the full image repository (host + path) of the service it was issued for and to that Compose service. It is valid only for `POST /deploy` of that repository to that service and for `GET /jobs/{id}` / `GET /jobs/{id}/logs` of that repository's jobs. All other routes require `Bearer <ROLLHOOK_SECRET>` or, where the next paragraph allows it, an access token.

**The secret as a login.** `ROLLHOOK_SECRET` still works as the bearer on every route and as the Docker password for `/v2/*`, but use a token instead. The server logs one warning per UTC day when a request presents the secret, naming the method and path of the first such request.

**Access tokens** are what you hand to people, agents and the dashboard, so `ROLLHOOK_SECRET` stays out of their hands. Mint one inside the server container with `docker exec rollhook rollhook token create --scope read --name my-agent`; with `ROLLHOOK_URL` set, it also prints the dashboard link `<url>/#token=<token>` on stderr. `read` may call `GET /whoami`, `POST /deploy/check` (a dry run that creates no job and reports `image_not_on_host` for a missing image), `GET /services`, `GET /services/{project}/{service}/logs`, `GET /jobs`, `GET /jobs/{id}` and `GET /jobs/{id}/logs`. `operate` may also `POST /rollback` and `POST /deploy` an image already on the host (`409` otherwise, as the job never pulls). `push` may do what `operate` does and push to `/v2/*`, as a Bearer token or as the password in `docker login rollhook.example.com -u rollhook -p <token>` (or `--password-stdin`); `read` and `operate` get `401` there. No scope can call `/auth/token`. A token starts with `rha_`, carries its scope and name, is signed with `ROLLHOOK_SECRET` and is not stored. You therefore cannot revoke a leaked token alone; rotating `ROLLHOOK_SECRET` revokes every token. Tokens never expire unless minted with `--ttl <duration>` (at least `1s`, largest unit hours, such as `720h`), and an expired one gets `401` with its expiry time. The container's command is `rollhook serve`; `rollhook` alone prints its usage and exits 2. The image has no shell, so `docker exec rollhook sh` fails; `docker exec rollhook rollhook …` works for every verb. `rollhook health` is the image's healthcheck: it asks `http://localhost:$PORT/health` (default port 7700) and exits 0 for a 2xx, 1 otherwise.

**Treat `secret` as a credential.** It deploys your service for 30 minutes and can only be invalidated early by rotating `ROLLHOOK_SECRET`. Never echo or log it; in GitHub Actions mask it before any other step can print it (`echo "::add-mask::$SECRET"`). `jkrumm/rollhook-action` must do this for the `secret` (and push `token`) it receives.

**Image matching** (`image_name` on `/auth/token`, `image_tag` on `/deploy`). RollHook finds the Compose container whose image repository matches (a running one first, else the newest stopped one; with none, a service declared in a compose file under `ROLLHOOK_APPS_DIR`):

1. exactly (`ghcr.io/org/my-api` == `ghcr.io/org/my-api`), else
2. on whole path segments from the end: `my-api` and `org/my-api` match `ghcr.io/org/my-api`; `other/my-api` and `evil.io/org/my-api` do not.

A name with a host therefore only ever matches that host. A deploy with a deploy token additionally requires the `image_tag` repository (tag/digest stripped) to **equal** the repository of the service exactly — so CI must push and deploy under the same host and path the service's compose file runs, e.g. `rollhook.example.com/my-api:<sha>` for a service running `rollhook.example.com/my-api`.

If the name matches more than one repository, or the same repository runs in more than one Compose project/service (e.g. `web` and `worker` from one image), RollHook does not pick one: `POST /auth/token` answers `409`, and a `POST /deploy` with `ROLLHOOK_SECRET` is accepted and its job fails with an error naming the candidates. Pass `project` and `service` (the `com.docker.compose.project` / `com.docker.compose.service` labels) in the request body to select the service. Containers not started by Compose are ignored.

> **Behaviour change:** earlier versions fell back to matching on the last path segment alone, so `localhost:7700/my-api` could resolve a service running `images.example.com/my-api`, and a shared image picked whichever container Docker listed first. Those now fail: with `403` (no matching service) or `409` (ambiguous) from `POST /auth/token`, and as a failed job for a deploy with `ROLLHOOK_SECRET`. Align the image reference with the one in the compose file, or pass `project`/`service`.

**Liveness vs readiness:** `/health` reports only that the process is up; `/ready` also verifies the Docker daemon is reachable and returns `503` when it is not. A RollHook that cannot reach Docker will fail every deploy, so point your **monitoring** (Uptime Kuma, Prometheus, …) at `/ready` — that is the alert you want, and polling it is also what drives RollHook's daemon-connectivity logging to stderr.

Keep **container and reverse-proxy healthchecks on `/health`**. Failing a container healthcheck on a downstream dependency cascades: Traefik's Docker provider drops containers that Docker reports as unhealthy from its configuration entirely, so a daemon blip would `404` every route on the host — including the push receiver at `/v2/*`, which does not touch the daemon — and suppress the `503` that names the endpoint RollHook failed to dial. Anonymous callers get the status fields only; a bearer token adds `docker_host` and the underlying `detail`, which are also always written to stderr.

---

## Command line, every verb

The `rollhook` binary of the server image is also the client: it runs the server (`rollhook serve`) and asks one (`rollhook status`). The release archives hold the client alone (`cmd/rollhook-cli`, a test holds the server's database, Docker client and telemetry out of its imports): every verb but `serve` and `token`, which answer that they run in the server container. It reads the server from `ROLLHOOK_URL` and a token from `ROLLHOOK_TOKEN` (an access token, see above; `ROLLHOOK_SECRET` works too). With `ROLLHOOK_STRICT_TOKEN=1` the client refuses a `ROLLHOOK_TOKEN` without the `rha_` or `rhd_` prefix (exit 3) and sends nothing. There is no config file and no login. Releases attach `rollhook_<os>_<arch>.tar.gz` for `darwin_arm64`, `linux_amd64` and `linux_arm64` and a `checksums.txt` to the GitHub Release; the binaries are static.

```bash
export ROLLHOOK_URL=https://rollhook.example.com
export ROLLHOOK_TOKEN=rha_...   # docker exec rollhook rollhook token create --scope operate

rollhook doctor ; echo $?           # is production fine: 0 yes, 1 no
rollhook status                     # what runs: version, state, replicas, last deploy
rollhook deploy ghcr.io/acme/web:9f2c1ab --wait
rollhook deploy ghcr.io/acme/web:9f2c1ab --dry-run ; echo $?   # what would stop it, without a job
rollhook rollback web --wait        # back to the newest earlier version still on the host
rollhook validate compose.yml       # the same checks on a local file, no server
rollhook why web                    # why the last deploy of web failed: kind, hint, job log, what the app printed
rollhook jobs --service web --status failed --limit 5
rollhook logs 7c1e0b2a --follow     # a job ID prefix of 4 or more characters works
rollhook logs --service web --tail 100   # what the running replicas of web print now
rollhook verify web --sha 9f2c1ab ; echo $?
rollhook verify web --sha 9f2c1ab --wait   # after a push: wait for its deploy, up to 5 minutes
```

| Verb                                                   | Needs   | Does                                                                                                                                                                                                                      |
| ------------------------------------------------------ | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `status [service] [--check] [--full]`                                     | read    | `GET /services`: what runs, one row per service (shapes under [CLI output](#cli-output)). `service` or `project/service` narrows it and shows every field, as `--full` does. `--check` prints the same and exits 1 when one of them does not run healthy (state other than `running`) or its last deploy job failed, with one line naming them.                                                                                                                               |
| `doctor` | read | Is production fine: reads `/health`, `/ready`, `/whoami` and the services and prints `{server_version, cli_version, scope, docker, services: {total, unhealthy, stopped, last_failed}}`. The three lists hold service names: `unhealthy` runs but not healthy (`unhealthy`, `starting`), `stopped` runs nothing (`stopped`, `not_deployed`), `last_failed` is every service whose newest deploy job failed. `services` is `null` when the server cannot reach Docker. Exit 0 when nothing is wrong, 1 otherwise (also while the server shuts down); 3, 7 and 9 as below. A version difference is shown, not judged. |
| `deploy <image> [--wait] [--project --service]`        | operate | `POST /deploy?async=true`, prints the job ID. `--wait` streams the log to stderr and ends with the job: exit 0 on success, 1 on failure, 10 when the stream broke while the job still runs.                               |
| `deploy <image> --dry-run`                             | read    | `POST /deploy/check`: discover, validate and the image check, no job. Prints `{ok, service, compose_path, current, next, problems: [{kind, message, hint}]}` and exits 1 when there are problems.                  |
| `rollback <service> [--to <tag>] [--project] [--wait]` | operate | `POST /rollback?async=true`: a normal deploy job (trigger `rollback`, health check included) of an earlier version from the service's `rollback_to`, newest by default; 409 lists the tags on the host.                   |
| `validate <compose.yml> [--service <s>]`               | none    | The checks of a deploy on a local file, every problem at once. Without `--service` it checks each service that has a rollhook label or whose image references `IMAGE_TAG` (the old way to mark one), and reports a file with none. Needs no server. |
| `jobs [--app --service --status --limit] [--full]` | read | Recent deploy jobs, newest first, 10 unless `--limit` says otherwise (`0`: the server's 50). A `--app` or `--service` that matches none says so on stderr and exits 0. `--app` is the image name, `--service` the Compose service.                                                                                                                                                                                         |
| `logs <job-id> [--follow \| --container [--tail <n>]]`  | read    | The job's log. Without `--follow`, a job that has not finished prints what exists and exits 10. `--container` prints the output a failed rollout saved from the container it rolled back, the last `n` lines with `--tail`.   |
| `logs --service <name> [--tail <n>]`                   | read    | `GET /services/{project}/{service}/logs`: the last `n` lines (default 200, 64 KB at most) of each running replica; with several replicas each plain line starts with `[replica]`, each JSON line has `replica` and `msg`. A service with no running replica prints a note on stderr and exits 0. |
| `why <service>`                                        | read    | The last failed job of the service as one object: `failure` (kind, message, hint), the last 20 lines of the job log, and `container_output`: the last 40 lines the failed rollout's container printed (`source` `failed_rollout`), else, when the failed job is the service's newest, what the running replicas print (`running_replica`), else `none`. A service with no failed job exits 0 and says so (`failed` false). Environment and labels are never part of it. |
| `verify <service> --sha <sha> [--wait [--timeout 5m]]` | read    | Exit 0 when every replica is healthy on a tag that starts with the sha or the other way round (7 characters at least); 10 when a deploy is queued or running; 1 otherwise, naming what runs. When the newest deploy job failed on that sha, exit 1 with `deploy of <sha> failed (<kind>): <hint>` and the command that shows its log (`--container` when the rollout kept the new container's output). `--wait` follows a queued or running job without printing its log, and while no deploy of the sha exists looks again every 5 s; it ends at `--timeout` with exit 10, or at once on a failed deploy of the sha. |
| `version`, `--version`                                        | none    | This binary's version.                                                                                                                                                                                                    |

Every verb takes `--format json|plain` (plain on a terminal, json otherwise) and `--help`, which shows one example and the JSON fields with the exit codes. Data goes to stdout; an error is one line on stderr that ends with the next command to run. The user agent is `rollhook-cli/<version>`.

### CLI output

JSON is the default away from a terminal. An unknown field may appear in a later release.

| Verb | stdout |
|-|-|
| `status` | `[{name, version, state, replicas, replicas_healthy, last_job: {id, status, finished_at}}]`. `name` is `service`, or `project/service` when two projects share it; `last_job` is left out for a service RollHook never deployed. |
| `status <service>`, `status --full` | `[{project, service, image, version, digest, state, replicas: [{id, health, started_at}], last_job: {id, status, image_tag, finished_at, failure, has_container_log}, rollback_to}]` |
| `doctor` | `{server_version, cli_version, scope, docker, services: {total, unhealthy, stopped, last_failed}}` |
| `deploy`, `rollback` | `{job_id, app, status}` (`rollback` adds `image_tag`); with `--wait` the finished job, shaped as a `jobs` entry |
| `deploy --dry-run` | `{ok, service, compose_path, current, next, problems: [{kind, message, hint}]}` |
| `validate` | `{file, ok, services: [{service, ok, problems}]}` |
| `jobs` | `[{id, app, status, image_tag, trigger, service, error, failure, created_at, updated_at}]`; `--full` adds `compose_path` and `trace_id` |
| `logs` | One compact object a line: `{ts, step, msg}` for a job log (`ts` and `step` left out when the line has none), `{msg}` for `--container`, `{replica, msg}` for `--service` |
| `why` | `{project, service, state, failed, summary, job, failure: {kind, message, hint, container}, job_log, container_output: {source, lines}}` |
| `verify` | `{project, service, sha, version, state, replicas, replicas_healthy, verified, reason, failure: {job_id, kind, hint}}` |
| `version` | `{version}` |

A failure in JSON is one object on stderr, `{"error": "...", "code": 4, "next": "rollhook status"}`: `code` is the exit code, `next` the command to run next (empty when there is none). A name that matches no service lists the names that do.

| Exit | Meaning                                                                                        |
| ---- | ---------------------------------------------------------------------------------------------- |
| 0    | ok                                                                                             |
| 1    | failed (a deploy that failed, a sha that does not run, `doctor` or `status --check` finding something wrong, a 5xx)                                  |
| 2    | usage (a bad flag, no `ROLLHOOK_URL`)                                                          |
| 3    | not authorised (no token, `401`, `403`)                                                        |
| 4    | not found                                                                                      |
| 5    | conflict (`409`, for example an operate deploy of an image not on the host)                    |
| 6    | confirmation needed (reserved for verbs that ask first)                                        |
| 7    | network: the server cannot be reached                                                          |
| 8    | rate limited                                                                                   |
| 9    | server too old or new: it has no `GET /services` (`doctor`: or no `GET /whoami`) or answers in a shape this binary cannot read |
| 10   | pending: a job is still queued or running                                                      |

---

## Notifications and telemetry

Set `NOTIFICATION_WEBHOOK_URL` to POST the full `JobResult` JSON anywhere.
Set `NTFY_URL` (full topic URL) and optional `NTFY_TOKEN` (Bearer) for native ntfy push: title, tags, a short image reference, high priority on failure, and a click-through to the job in the dashboard.
Set `OTEL_EXPORTER_OTLP_ENDPOINT` to send OpenTelemetry traces, metrics and logs over OTLP/HTTP (protobuf, or JSON with `OTEL_EXPORTER_OTLP_PROTOCOL=http/json`). Without it RollHook sets up nothing. The standard `OTEL_*` variables work (`OTEL_EXPORTER_OTLP_HEADERS` for auth, `OTEL_METRIC_EXPORT_INTERVAL`, `OTEL_TRACES_SAMPLER`, …); `OTEL_RESOURCE_ATTRIBUTES` adds or overrides resource attributes (`deployment.environment.name=prod`, for example). An unreachable collector never slows or fails a deploy; telemetry is dropped, and a final flush on shutdown takes at most 5 s.

- **Traces:** every request is a server span named by its route (`/health` and `/ready` are left out) and continues an incoming `traceparent`. A job is a span `deploy <app>` in the trace of the request that created it, with the steps `discover`, `validate`, `image`, `rollout` (`scale up`, `wait healthy` per new container, `drain`) and `prune` as children. A push is one span `push <name>:<tag>` with `load image` below it. A failed job sets the span status and `failure.kind`. `GET /jobs/{id}` returns the job's `trace_id`; the CLI sends a `traceparent` when `TRACEPARENT` is set.
- **Metrics (every 60 s):** `rollhook.deploy.duration` (by `service`, `result`, `failure.kind`), `rollhook.image.load.duration`, `rollhook.push.bytes`, `rollhook.queue.depth`.
- **Logs:** RollHook's log lines go to the collector and still to stdout, with `trace_id` and `span_id` when written inside a span. Each finished job writes one record `Deploy: <app> <image>` (info on success, error on failure):

| Attribute                                  | Value                                                                  |
| ------------------------------------------ | ---------------------------------------------------------------------- |
| `service.name`                             | `rollhook` (the emitter; fixed)                                        |
| `service.namespace`                        | `rollhook`                                                             |
| `service.version`                          | short git SHA of the build (release images; omitted when not baked in) |
| `deploy.service`                           | deployed app name                                                      |
| `deploy.image_tag`                         | full image reference                                                   |
| `deploy.status`                            | `success` \| `failed`                                                  |
| `deploy.job_id`                            | RollHook job ID                                                        |
| `deploy.failure.kind`, `.message`, `.hint` | on a failed job                                                        |

Tokens, `Authorization` headers, environment values and container output are never recorded.

Notification failures are written to the job log — they never affect job status.

---

## Retention

RollHook bounds disk growth on four fronts, all on by default:

- `ROLLHOOK_IMAGE_KEEP_COUNT` (default `5`) — after every job, successful or not, RollHook prunes Docker images for the deployed app on the host, keeping the `N` most recent plus the job's image. Images backing any container — running or stopped — are never removed. Set to `0` to keep every tagged image. A failed deploy is pruned too, so an app that CI keeps pushing broken does not grow the disk by one image a push.
- **Reused tags.** After a successful rollout RollHook also removes the image the drained containers ran, when it differs from the new one, no container uses it and no tag names it any more (the predecessor of a moving tag like `:latest`, which the pull left as `<none>:<none>`). It never forces the removal, and `ROLLHOOK_IMAGE_KEEP_COUNT=0` does not stop it: an untagged image cannot be deployed again, so there is nothing to keep. An image that still carries a tag stays: it is a rollback target and belongs to the keep count above.
- **Push cache** (`DATA_DIR/receiver`, a constant, not configurable) — blobs untouched for 7 days go, then the least recently used go while blobs and unfinished uploads together exceed 2 GiB (never one used within the last hour); an unfinished upload older than 24 h goes. It is collected after every load and on the daily sweep, so a cache with no further pushes is bounded too. One request body larger than the cap is refused with 413.
- `ROLLHOOK_LOG_RETENTION_DAYS` (default `30`) — a finished job older than `N` days is deleted on a daily sweep, row and log files together, except the newest successful job of each tag a service still has a rollback to (the `ROLLHOOK_IMAGE_KEEP_COUNT` newest tags; every tag when that is `0`), which stays as a rollback target. Set to `0` to keep everything.

Pruning is best-effort: failures are logged but never fail a deploy.

Scope:

- **Host image pruning is deploy-triggered and repo-scoped.** It only prunes an app's images when that app deploys, so an app that stops deploying keeps its images indefinitely. Existing accumulation from before this feature is not swept either — run `docker image prune -af` once to reclaim it.
