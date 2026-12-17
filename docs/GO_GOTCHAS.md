# RollHook — Go Implementation Gotchas

Reference for LLMs working on this codebase. Organized by component. Each entry is a concrete trap with the fix.

---

## Go stdlib

### `strings.TrimPrefix` silently passes missing prefix
`strings.TrimPrefix(s, "Bearer ")` returns `s` unchanged if the prefix is absent — the raw secret becomes the token, bypassing auth.
**Fix:** use `strings.CutPrefix` (Go 1.20+): returns `(after string, found bool)`. If `!found`, reject immediately.
Applied in: `internal/middleware/auth.go`, `internal/registry/proxy.go`.

### `WriteHeader` must come after all `Header().Set()` calls
In Go's `net/http`, calling `w.WriteHeader(code)` before `w.Header().Set(...)` silently drops the headers. No error, no panic.
**Fix:** set all headers first, then call `WriteHeader`.

### `bufio.Reader` tail-follow at EOF preserves position
`ReadString('\n')` returns `("partial", io.EOF)` when the file hasn't been fully written yet. The reader's internal position does NOT reset — on the next call after a sleep it continues from where it left off, appending to the partial buffer correctly.
No seek required. Used in `GET /jobs/{id}/logs` SSE handler.

### `time.RFC3339` vs SQLite `CURRENT_TIMESTAMP`
SQLite's `CURRENT_TIMESTAMP` default writes `"YYYY-MM-DD HH:MM:SS"` (no T, no Z). `time.RFC3339` won't parse it.
**Fix:** `parseTime` tries multiple layouts: `time.RFC3339`, `"2006-01-02 15:04:05"`. Needed for rows inserted by SQLite defaults or legacy data.

---

## modernc.org/sqlite

### Driver name is `"sqlite"`, not `"sqlite3"`
`sql.Open("sqlite3", ...)` panics: `sql: unknown driver "sqlite3"`. That name belongs to `mattn/go-sqlite3` (CGO).
`modernc.org/sqlite` registers as `"sqlite"`.

### WAL mode cannot be set on `:memory:` databases
`PRAGMA journal_mode=WAL` is a no-op (and may error) on in-memory databases — the journal is already in-memory by definition.
**Fix:** in tests, call `migrate()` directly after `sql.Open("sqlite", ":memory:")` and skip the WAL pragma.

### `PRAGMA table_info` returns exactly 6 columns — scan all 6
`PRAGMA table_info(tablename)` returns `cid, name, type, notnull, dflt_value, pk`. Scanning fewer columns yields: `sql: expected N destination arguments in Scan, not M`.

### `SetMaxOpenConns(1)` — not `busy_timeout` — fixes SQLITE_BUSY
`PRAGMA busy_timeout=5000` is applied per-connection. New connections from `database/sql`'s pool don't inherit it.
When two goroutines write concurrently, the second connection has no timeout → immediate `SQLITE_BUSY` → 500.
**Fix:** `db.SetMaxOpenConns(1)`. Serializes all access through one connection. WAL mode ensures readers (SSE log streaming) don't block the single writer.

### `sql.NullString` required for nullable TEXT columns
Scanning a nullable TEXT column into a plain `string` panics on NULL. Use `sql.NullString`, then convert: `if ns.Valid { s := ns.String; return &s }`.

---

## Docker client (moby)

### Only `internal/docker` imports it
`github.com/moby/moby/client` (the successor of `github.com/docker/docker`, whose last release is v28.5.2) is imported by `internal/docker` alone. Everything else takes `docker.API` and plain structs (`docker.Container`, `docker.ContainerDetail`, `docker.Image`); tests use `dockertest.Fake`. Version negotiation is the client's default; `DOCKER_HOST` and `DOCKER_API_VERSION` come from `client.FromEnv`.

### Calls take an options struct and return a result struct
`cli.ContainerList(ctx, client.ContainerListOptions{All: true})` returns `ContainerListResult{Items: ...}`; stop, remove, tag and the rest return an empty result next to the error. Filters are `client.Filters{}.Add("label", "k=v")`, not `filters.Args`.

### `Engine` classifies errors, callers branch on sentinels
`docker.ErrDaemonUnreachable`, `ErrNotFound` and `ErrConflict` come from `client.IsErrConnectionFailed` and `cerrdefs` predicates (`github.com/containerd/errdefs`) inside `Engine`, never by matching strings. `StopContainer` treats 304 and `RemoveContainer` treats 404 as success.

### X-Registry-Auth for localhost pulls
macOS/OrbStack: Docker daemon keychain credentials not accessible when pulls are initiated via Docker API (vs Docker CLI).
**Fix:** for `isLocalhost(imageTag)`, build base64-encoded JSON credentials: `{"username": "rollhook", "password": ROLLHOOK_SECRET, "serveraddress": "localhost:PORT"}` and pass as the `X-Registry-Auth` header through `PullImage`.
`base64.StdEncoding` — not URL-safe — matches Docker daemon expectation.

---

## Zot Registry

### Alpine runner fails silently — use `debian:13-slim`
Zot pre-built binaries are dynamically linked against glibc. Alpine uses musl libc.
Symptom: `zot: not found` even though the file exists — the ELF interpreter `/lib/x86_64-linux-gnu/ld-linux-x86-64.so.2` is absent on musl.
**Fix:** runner stage must be `debian:13-slim`. The `tool-downloader` stage can remain Alpine (downloads static binaries only).

### `docker2s2` compat mode required — `distSpecVersion` alone is not sufficient
Without `http.compat: ["docker2s2"]` in Zot config, Zot rejects Docker v2 manifests (`application/vnd.docker.distribution.manifest.v2+json`) with 415.
`distSpecVersion: "1.1.1"` controls the OCI spec version advertised — it does NOT control media type acceptance.
Both are needed. See `internal/registry/config.go`.

### `cmd.Wait()` may only be called once
If both the watcher goroutine and `Stop()` call `Wait()`, the second call errors: "waitid: no child processes".
**Fix:** single watcher goroutine owns `cmd.Wait()` and closes a `done` channel. `Stop()` sends SIGTERM and blocks on `<-done`.

### `exec.CommandContext` vs `exec.Command` for Zot lifecycle
`exec.CommandContext` kills the process immediately on context cancellation — no SIGTERM, no graceful shutdown.
Zot needs: SIGTERM → wait for clean exit → SIGKILL if stuck.
**Fix:** use `exec.Command` and manage lifecycle manually in `Stop()`.

### `storage.gc: true` by default only collects UNTAGGED blobs — retention is the missing piece
Zot's `storage.gc` defaults to true, but GC only reclaims orphaned/untagged blobs. Every tag RollHook pushes stays tagged forever, so GC alone reclaims nothing. A `storage.retention` policy is required to untag old pushes before GC has anything to collect.

### Retention applies at startup — `gcDelay` does not delay it
The docs imply retention runs as part of the GC cycle, i.e. first pass after `gcDelay`. It does not.
Retention evaluates and deletes tags within ~2 s of Zot starting, and frees their blobs immediately — verified in production: container up at 11:41:23, `165 delete vs 5 keep` logged at 11:41:25, volume fully converged (9.0 G → 2.2 G) within 45 s, with `gcDelay: "2h"` set.
`gcDelay` gates the *orphaned-blob sweep*, not retention. **There is no grace period after a restart** — a wrong `ROLLHOOK_REGISTRY_KEEP_TAGS` takes effect instantly and is unrecoverable. Set it before restarting, not after.

### Retention requires `gc: true` to actually free disk
`storage.retention` on its own only untags blobs — it does not delete them. Without `gc: true`, untagged blobs accumulate exactly as before, just no longer referenced by a tag.

### `repositories` is glob, `keepTags.patterns` is regex
Easy to mix up: `storage.retention.policies[].repositories` matches with glob syntax (`"**"` for all repos), while `keepTags[].patterns` matches with regex (`".*"` for all tags). Using glob syntax in `patterns` (e.g. `"*"`) silently matches nothing.

### No config hot-reload
Zot re-reads its config only on process start — there's no SIGHUP or file-watch reload. A config change (e.g. `ROLLHOOK_REGISTRY_KEEP_TAGS`) only takes effect after Zot restarts, which RollHook does by writing a fresh config on every `Manager.Start`.

### `reference` filter never matches untagged images
Docker's `ImageList` `reference` filter only matches images that still carry a matching `RepoTag`. `All: true` does not change this — it surfaces stopped-container images, not dangling ones. An app deployed with a moving tag (e.g. `:latest`) untags its predecessor on every pull, leaving `<none>:<none>` images; a reference-filtered `ImageList` is structurally blind to them, so a pruner built on it (`internal/docker.PruneImages`) never sees them. Deliberately not fixed by widening the filter to dangling images — that would prune images RollHook doesn't own on a shared host. Documented as a known limitation instead (see README's "Disk usage & retention").

### `httputil.ReverseProxy.Director` override — capture original first
`httputil.NewSingleHostReverseProxy(target)` sets a `Director` that rewrites the request URL. Overriding `proxy.Director` without capturing and calling the original means the URL is never rewritten → all proxied requests hit the wrong host.
**Fix:**
```go
original := proxy.Director
proxy.Director = func(r *http.Request) {
    original(r)
    // then add auth headers etc.
}
```

---

## huma/v2

### `out.Status = 0` panics
huma passes `out.Status` directly to `http.ResponseWriter.WriteHeader()`. Go zero value (0) → `WriteHeader(0)` → panic: "invalid WriteHeader code 0".
**Fix:** always set `out.Status = http.StatusOK` immediately after `out := &FooOutput{}`, before any early returns.

### `DefaultConfig` enables SwaggerUI at `/docs`
`huma.DefaultConfig` sets `DocsPath = "/docs"` (SwaggerUI) and `SpecPath = "/openapi"` (serves `.json`/`.yaml`). The base `/openapi` path is NOT registered by huma — no conflict when registering a custom Scalar handler there.
Set `DocsPath = ""` to disable default SwaggerUI.

### SSE endpoints cannot go through huma
huma has no SSE support. Register SSE handlers directly on the chi router after calling huma.NewAPI.
huma routes and chi direct routes coexist on the same underlying chi router — chi's radix tree treats them as distinct routes.
**Auth:** SSE handler must use `middleware.RequireAuthAllowScoped(secret)` explicitly (chi middleware; plain `RequireAuth` refuses deploy tokens), not huma's security middleware.

### `huma.Register` is safe with nil handler deps for spec generation
`api.RegisterDeploy(humaAPI, nil, nil, nil)` works in `cmd/gendocs` because huma only invokes the handler closure on HTTP requests, not during registration. Spec is generated without any running deps.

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
`docker run ... go run ./cmd/gendocs > openapi.json 2>&1` merges go module download logs into the JSON file → invalid JSON.
**Fix:** `docker run ... go run ./cmd/gendocs 2>/dev/null > openapi.json`.

### `mode: 'tags-split'` generates `'.././models'` relative imports
orval splits by OpenAPI tag (`deploy.ts`, `jobs.ts`, `health.ts`) + `models/` directory. The relative import path `'.././models'` is intentional and valid TypeScript.

---

## Go Module / Dependency Gotchas

### `GOTOOLCHAIN=local` with version mismatch fails hard
If `go.mod` specifies `go 1.24` but the local toolchain is older, `GOTOOLCHAIN=local` hard-errors.
**Fix:** use `GOTOOLCHAIN=auto` or ensure go.mod matches the installed version.

### Library minimum Go versions can jump within a minor series
`google/go-containerregistry` went from requiring Go 1.24.0 (v0.20.6) to Go 1.25.6 (v0.20.8) — within the same minor.
Check release notes before minor bumps. Pinned: `go-containerregistry@v0.20.6` for Go 1.24 compatibility.
Similarly: `huma/v2@v2.36.0` is the last version compatible with Go 1.24 (v2.37+ requires 1.25).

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
- Every route on that host 404s, including ones unrelated to what the healthcheck probes — RollHook's bundled registry at `/v2/*` has no Docker-daemon dependency, but it dies with the rest.
- The container can no longer serve its own diagnostic error, which is usually the whole reason the probe was pointed at a dependency.

Two knobs change the failure shape; neither makes a dependency-driven healthcheck safe:
- **`providers.docker.allowEmptyServices=true`** (static provider option, `Shared.AllowEmptyServices`) — short-circuits the filter above, so the service stays in the configuration. `buildServiceConfiguration()` still returns early on a non-`healthy` container ("Keep an empty server load-balancer for unhealthy containers"), so the server pool is empty → **503** instead of 404. Different status, still not the app's response.
- **`traefik.docker.allowNonRunning=true`** — a per-**container label**, not a provider option (decoded via `label.Decode(labels, &conf, "traefik.docker.", "traefik.enable")` in `shared_labels.go`; added by traefik/traefik#10645, merged 2025-10-24, shipped in v3.6). It returns `true` from `keepContainer()` before the status *and* health checks, so routers are published — but the same `buildServiceConfiguration()` early return leaves zero servers → 503 again.

**Fix:** container `HEALTHCHECK` answers "is this process alive?" only — probe a pure liveness endpoint (`/health`). Dependency health belongs in monitoring, which polls the readiness endpoint (`/ready`) out of band and pages a human without taking the routing layer down. See the comments in `Dockerfile` and `compose.yml`.

---

## Dockerfile

### Multi-stage: tool-downloader can stay Alpine, runner must be Debian
`tool-downloader` stage only downloads static binaries (docker CLI, docker-compose) — Alpine is fine.
`runner` stage executes Zot (glibc-linked) — must be `debian:13-slim`.

### `.env` file conflict with docker compose scale-up
`docker compose` auto-reads `.env` from the project directory, potentially overriding `IMAGE_TAG` set by the rollout step.
**Fix:** write a temp env file, pass via `--env-file <tmpfile>`. The temp file contains the existing `.env` contents with `IMAGE_TAG` merged/replaced. `setEnvLine` handles duplicate key edge cases.
Temp file removed via `defer os.Remove(tmpFile)`.
