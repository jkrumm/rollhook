# RollHook — Go Implementation Gotchas

Reference for LLMs working on this codebase. Organized by component. Each entry is a concrete trap with the fix.

---

## Go stdlib

### `strings.TrimPrefix` silently passes missing prefix
`strings.TrimPrefix(s, "Bearer ")` returns `s` unchanged if the prefix is absent — the raw secret becomes the token, bypassing auth.
**Fix:** use `strings.CutPrefix` (Go 1.20+): returns `(after string, found bool)`. If `!found`, reject immediately.
Applied in: `internal/middleware/auth.go`, `internal/receiver/auth.go`.

### `WriteHeader` must come after all `Header().Set()` calls
In Go's `net/http`, calling `w.WriteHeader(code)` before `w.Header().Set(...)` silently drops the headers. No error, no panic.
**Fix:** set all headers first, then call `WriteHeader`.

### `bufio.Reader` tail-follow at EOF returns the partial line once
`ReadString('\n')` returns `("partial", io.EOF)` when the writer has not finished the line, and the next call returns only the rest: the caller keeps the partial text itself and prepends it (`sendLines` in `internal/api/jobs.go`). The reader's position survives EOF, so no seek is needed.

### `time.RFC3339` vs SQLite `CURRENT_TIMESTAMP`
SQLite's `CURRENT_TIMESTAMP` default writes `"YYYY-MM-DD HH:MM:SS"` (no T, no Z). `time.RFC3339` won't parse it.
**Fix:** `parseTime` tries multiple layouts: `time.RFC3339`, `"2006-01-02 15:04:05"`. Needed for rows inserted by SQLite defaults or legacy data.

---

## modernc.org/sqlite

### Driver name is `"sqlite"`, not `"sqlite3"`
`sql.Open("sqlite3", ...)` panics: `sql: unknown driver "sqlite3"`. That name belongs to the CGO-based driver, which this repo does not use.
`modernc.org/sqlite` registers as `"sqlite"`.

### WAL mode cannot be set on `:memory:` databases
`PRAGMA journal_mode=WAL` is a no-op (and may error) on in-memory databases — the journal is already in-memory by definition.
**Fix:** in tests, call `migrate()` directly after `sql.Open("sqlite", ":memory:")` and skip the WAL pragma.

### `PRAGMA table_info` returns exactly 6 columns — scan all 6
`PRAGMA table_info(tablename)` returns `cid, name, type, notnull, dflt_value, pk`. Scanning fewer columns yields: `sql: expected N destination arguments in Scan, not M`.

### `SetMaxOpenConns(1)` — not `busy_timeout` — fixes SQLITE_BUSY
`PRAGMA busy_timeout=5000` is applied per-connection. New connections from `database/sql`'s pool don't inherit it.
When two goroutines write concurrently, the second connection has no timeout → immediate `SQLITE_BUSY` → 500.
**Fix:** `db.SetMaxOpenConns(1)`. Serializes all access through one connection, reads included: a query waits until open rows are closed. WAL mode only lets another process (the `sqlite3` shell) read while the server writes.

### `sql.NullString` required for nullable TEXT columns
Scanning a nullable TEXT column into a plain `string` panics on NULL. Use `sql.NullString`, then convert: `if ns.Valid { s := ns.String; return &s }`.

---

## Docker client (moby)

### Only `internal/docker` imports it
`github.com/moby/moby/client` (the successor of the old Docker SDK module, no longer used) is imported by `internal/docker` alone. Everything else takes `docker.API` and plain structs (`docker.Container`, `docker.ContainerDetail`, `docker.Image`); tests use `dockertest.Fake`. Version negotiation is the client's default; `DOCKER_HOST` and `DOCKER_API_VERSION` come from `client.FromEnv`.

### Calls take an options struct and return a result struct
`cli.ContainerList(ctx, client.ContainerListOptions{All: true})` returns `ContainerListResult{Items: ...}`; stop, remove, tag and the rest return an empty result next to the error. Filters are `client.Filters{}.Add("label", "k=v")`, not `filters.Args`.

### `Engine` classifies errors, callers branch on sentinels
`docker.ErrDaemonUnreachable`, `ErrNotFound` and `ErrConflict` come from `client.IsErrConnectionFailed` and `cerrdefs` predicates (`github.com/containerd/errdefs`) inside `Engine`, never by matching strings. `StopContainer` treats 304 and `RemoveContainer` treats 404 as success.

## Docker images

### `reference` filter never matches untagged images
Docker's `ImageList` `reference` filter only matches images that still carry a matching `RepoTag`. `All: true` does not change this — it surfaces stopped-container images, not dangling ones. An app deployed with a moving tag (e.g. `:latest`) untags its predecessor on every pull, leaving `<none>:<none>` images; a reference-filtered `ImageList` is structurally blind to them, so a pruner built on it (`internal/docker.PruneImages`) never sees them. Deliberately not fixed by widening the filter to dangling images — that would prune images RollHook doesn't own on a shared host. The one case that matters is handled where the id is known: after a successful rollout `RemoveSupersededImages` removes the image the drained containers ran when it has lost its tag and no container uses it. A failed job on a moving tag still leaves its pulled image behind once the next pull moves the tag.

### A `compose run` container looks like a replica
It carries the project and service labels of its service, so a label filter counts it. `docker.IsOneOff` reads `com.docker.compose.oneoff` ("True" on a one-off, "False" on a replica); `ListServiceContainers`, discovery and `GET /services` skip those containers in Go. Do not turn it into a label filter: a container without the label would vanish from the list.

---

## huma/v2

### `out.Status = 0` panics
huma passes `out.Status` directly to `http.ResponseWriter.WriteHeader()`. Go zero value (0) → `WriteHeader(0)` → panic: "invalid WriteHeader code 0".
**Fix:** always set `out.Status = http.StatusOK` immediately after `out := &FooOutput{}`, before any early returns.

### `DefaultConfig` enables SwaggerUI at `/docs`
`huma.DefaultConfig` sets `DocsPath = "/docs"` (SwaggerUI) and `SpecPath = "/openapi"` (serves `.json`/`.yaml`). The base `/openapi` path is NOT registered by huma — no conflict when registering a custom Scalar handler there.
Set `DocsPath = ""` to disable default SwaggerUI.

### SSE endpoints cannot go through huma
huma has no SSE support. Register SSE handlers directly on the chi router after calling huma.NewAPI (`routes` in `internal/server/server.go`). Send the headers and flush before the first line, or a client of a job that has written nothing yet waits for response headers.
huma routes and chi direct routes coexist on the same underlying chi router — chi's radix tree treats them as distinct routes.
**Auth:** SSE handler must use `middleware.ChiAuth(secret, verifier, "stream-job-logs")` explicitly (chi middleware), not huma's security middleware. Both adapters call `authenticate` in `internal/middleware/auth.go`, so the order of checks lives there once.

### A log stream waits for the job, it does not poll
`GET /jobs/{id}/logs` subscribes to `jobs.LogFeed` before it reads the job; the executor notifies after every log line and after the job's outcome is stored. The stream reads the status before the file, so a job that is finished at that moment has written every line it will write, and a finished job is read once. Notifications coalesce into one pending wake per reader. While it waits, the stream writes a `: keep-alive` comment every 15 s of silence; clients ignore it, and a proxy's idle limit does not cut the stream. A synchronous deploy or rollback (`awaitJob`) waits on the same feed, reading the job after each wake and at a 5 s safety tick.

### `huma.Register` is safe with nil handler deps for spec generation
`api.RegisterDeploy(humaAPI, nil, nil, nil, 0, "")` works in `cmd/gendocs` because huma only invokes the handler closure on HTTP requests, not during registration. Spec is generated without any running deps.

---

## compose-go v2

### `cli.WithSkipValidation` does not exist
`cli.WithSkipValidation` is not an exported option. The field lives on `loader.Options`:
```go
cli.WithLoadOptions(func(o *loader.Options) { o.SkipValidation = true })
```

### `cli.WithOsEnv` exposes all process env vars to compose interpolation
This is correct behavior (matches `docker compose` CLI), but means any secret env var with a name that collides with a compose variable will be interpolated. Intentional — document if this becomes a concern.

---

## orval / gendocs

### orval v8 fetch client signature is `customInstance(url, RequestInit)` — not `{method, params, body}`
Context7 docs show an older object-based signature. orval v8 generates calls to `customInstance(url, init)` where `url` already contains query params.
**Fix:** inspect the generated output first, then write `client.ts` to match. See `apps/dashboard/src/api/client.ts`.

### `bun run X --cwd Y` in package.json recurses infinitely
`"generate:api": "bun run generate:api --cwd apps/dashboard"` appends `--cwd` on every invocation → infinite loop.
**Fix:** `bun run --filter @rollhook/dashboard generate:api`.

### Redirect stderr before stdout when capturing JSON from `go run`
`go run ./cmd/gendocs > openapi.json 2>&1` merges go module download logs into the JSON file → invalid JSON.
**Fix:** `go run ./cmd/gendocs 2>/dev/null > apps/dashboard/openapi.json`.

### `mode: 'tags-split'` generates `'.././models'` relative imports
orval splits by OpenAPI tag (`deploy.ts`, `jobs.ts`, `health.ts`) + `models/` directory. The relative import path `'.././models'` is intentional and valid TypeScript.

---

## Go Module / Dependency Gotchas

### `GOTOOLCHAIN=local` with version mismatch fails hard
If `go.mod` names a `go` line newer than the local toolchain, `GOTOOLCHAIN=local` hard-errors.
**Fix:** use `GOTOOLCHAIN=auto` or ensure go.mod matches the installed version.

### Library minimum Go versions can jump within a minor series
A library's minimum Go version can rise between releases of the same minor series.
Read the release notes before bumping a library or the `go` line in go.mod.

### `go mod tidy` required after adding compose-go
`go get github.com/compose-spec/compose-go/v2` adds direct dep but doesn't update transitive deps in `go.sum`. `go build` fails until `go mod tidy` is run.

---

## Traefik (reference stack)

### A failing Docker HEALTHCHECK deregisters the container — 404, not 503
Traefik v3's Docker provider filters containers by their **Docker health status** before building dynamic configuration. `keepContainer()` in `pkg/provider/docker/config.go`:

```go
if !p.AllowEmptyServices && container.Health != "" && container.Health != containertypes.Healthy {
    logger.Debug().Msg("Filtering unhealthy or starting container")
    return false
}
```

The router, service and servers are never published, so clients get a **404 from Traefik**, not a response from the app. This is independent of any `loadbalancer.healthcheck.path` label — that label configures Traefik's *own* probe, which never runs because the container is gone from the config — and it is not mentioned on the Docker-provider docs page. Note `container.Health != ""`: only containers that actually declare a `HEALTHCHECK` are subject to this, which is why adding one can take a working route down.

Consequences for a container that serves more than one concern:
- Every route on that host 404s, including ones unrelated to what the healthcheck probes — RollHook's push receiver at `/v2/*` has no Docker-daemon dependency for its uploads, but it dies with the rest.
- The container can no longer serve its own diagnostic error, which is usually the whole reason the probe was pointed at a dependency.

Two knobs change the failure shape; neither makes a dependency-driven healthcheck safe:
- **`providers.docker.allowEmptyServices=true`** (static provider option, `Shared.AllowEmptyServices`) — short-circuits the filter above, so the service stays in the configuration. `buildServiceConfiguration()` still returns early on a non-`healthy` container ("Keep an empty server load-balancer for unhealthy containers"), so the server pool is empty → **503** instead of 404. Different status, still not the app's response.
- **`traefik.docker.allowNonRunning=true`** — a per-**container label**, not a provider option (decoded via `label.Decode(labels, &conf, "traefik.docker.", "traefik.enable")` in `shared_labels.go`; added by traefik/traefik#10645, merged 2025-10-24, shipped in v3.6). It returns `true` from `keepContainer()` before the status *and* health checks, so routers are published — but the same `buildServiceConfiguration()` early return leaves zero servers → 503 again.

**Fix:** container `HEALTHCHECK` answers "is this process alive?" only — probe a pure liveness endpoint (`/health`). Dependency health belongs in monitoring, which polls the readiness endpoint (`/ready`) out of band and pages a human without taking the routing layer down. See the comments in `Dockerfile` and `compose.yml`.

---

## Shutdown

### The whole shutdown fits `stop_grace_period: 3m`

Docker SIGKILLs the server when it runs past the grace period. A kill in the middle of a rollout leaves the old and the new containers running until the next start (below). The numbers are one const block in `internal/server/server.go`: 3 s for the proxy to see `/health` 503, a 120 s drain, 40 s for the rollout's cleanup after a cancel (it covers a drain or a rollback in progress for the default 10 s stop grace; a service with a longer `stop_grace_period` can outlast it, and the old replicas the drain had not stopped stay up), 10 s for the HTTP server, 5 s to flush telemetry, 178 s in all (`TestShutdownFitsTheGracePeriod` keeps the sum under 180 s).

During the drain `POST /deploy` and a new upload or load (`POST .../blobs/uploads/`, `PUT .../manifests/<tag>`) answer 503 with `Retry-After`; a request that continues an upload or reads is let in, and a load already running finishes. When the drain runs out the job context is cancelled: the running rollout rolls back its new containers (`cleanupNewContainers`, its own context, all containers in parallel so one stop, not the replica count, bounds it), and jobs still queued are failed as `interrupted` without starting. `Executor.Shutdown` waits for that cleanup; `Queue.Drain` may be called twice and waits both times.

### A start after a kill cleans up the interrupted rollout

A rollout stores the IDs of the containers that ran before it on the job row (`jobs.rollout`) before it creates one. The next start marks the job `interrupted` and, before the drain began, if one of those containers runs, stops and removes every container of the service that is not among them (`internal/jobs/reconcile.go`). It writes `[reconcile]` lines to the job log. The IDs stay on the row until the new containers are cleaned up or the job succeeds, so a second crash, or a daemon that refuses a removal, does not lose them: the next start tries again. A rollout that cannot store them, or the start of its drain, fails.

- Without a running old container it removes nothing: the new ones may be all that serves. It waits up to 30 s for an old one to come up, since after a host reboot the daemon may start RollHook first.
- A job killed during its drain goes forward: once a container outside the stored set runs healthy (or has no healthcheck), the stored ones that still exist are stopped and removed, since a host reboot starts both sets again. With none healthy within 30 s nothing is removed.
- A failed job whose own cleanup failed keeps its rollout too (`Store.FailWithRollout`), with the new containers it could not remove as `leftovers`. The next start removes only those, since a person may have started others meanwhile. When the daemon did not list the containers, `leftovers` are the new ones the rollout had found; when it had found none, the next start works as after a crash.
- The write that marks a rollout as draining drops every other stored rollout of the same service in the same transaction (`Store.StartDrain`). Left behind, an older one would make the next start remove the containers that serve now.
- The cleanup is the first entry of the job queue. A deploy that ran beside it would lose its own new containers, which are not in the stored set.

## Dockerfile

### The runner is `scratch`: no shell, no Docker CLI, no curl
The image holds the CA bundle, `rollhook`, the standalone `docker-compose` release binary and the dashboard (each `.js` and `.css` with a `.gz` beside it that the server sends to a client that accepts gzip). The Docker CLI only dispatches `docker compose` to Compose, so the rollout runs `docker-compose` directly, and the healthcheck is `rollhook health` (`GET /health` on `$PORT`). There is no `/etc/passwd`: the image's user is the number `0:0` and the server drops to `999:999` itself (`internal/server/privdrop.go`), `HOME=/app`, and `/data` and `/tmp` are copied in owned by it. `docker exec rollhook sh` fails; `docker exec rollhook rollhook token create …` works. A tool a debug session needs goes in a throw-away container that shares the volume or the PID namespace, not in the image.

The Go, Bun and download stages run on the build platform (`FROM --platform=$BUILDPLATFORM`) and cross-compile, so a `linux/amd64,linux/arm64` build needs no QEMU. Compose's checksums are per architecture (`COMPOSE_AMD64_SHA256`, `COMPOSE_ARM64_SHA256`); bump the version and both together.

### The new image travels in an override file, never in a copy of the app's `.env`
The rollout runs `docker-compose -p <project> [--env-file <file>…] -f <app file>… -f <override>`, with the project, env files and compose files the discovered container's labels name. The override (`services.<service>.image: <ref>`, in a `0700` directory of its own that the rollout removes) sets the image; Compose keeps the first file's directory and its `.env`, so the app's variables are read where they are and its secrets are copied nowhere. `IMAGE_TAG=<ref>` is also set in the command's environment, so a file written `image: ${IMAGE_TAG:-...}` resolves to the same image. Passing the image by `--env-file` instead would replace the `.env` Compose loads and need a copy of it. Compose records the override in the new containers' `config_files` label, though the file is gone after the rollout: `steps.ConfigFiles` drops it, or every second deploy would fail.
