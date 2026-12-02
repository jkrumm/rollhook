# RollHook — Project Configuration

## Validate

`make check` runs exactly the local gates CI runs (`.github/workflows/ci.yml`): `bun install --frozen-lockfile`, `bun run lint` (oxlint --type-aware), `bun run format:check` (oxfmt), `bun run typecheck`, `bun run check:basalt`, `bun run test:unit` (dashboard `bun test`), then Go `build` / `vet` / `test`, `golangci-lint` and the OpenAPI drift check (`make check-go`), plus the release-notes gate (`make check-fragment`: the missing-fragment check is local only, as it compares the branch with `origin/master`; that every pending fragment parses also runs in CI). **`make check` needs no Docker:** Go runs natively. The image steps are separate: `make image` and `make image-smoke` (Docker VM required), plus the E2E suite below.

**Release notes:** a `feat` or `fix` commit under `cmd/`, `internal/`, `apps/dashboard/`, `packages/` or `Dockerfile` adds one sentence for the user in the same commit: `bunx changie new --kind <Added|Changed|Fixed|Removed|Security> --body "<sentence>" --interactive=false`. `make check` fails without it; a commit that needs none carries the trailer `Changelog: none`. The sentence rules are those of the `repo-standards` skill (`release.md`).

**Go:** `make check-go` runs the native `go` (go.mod's `toolchain go1.27.3` line makes `go` fetch that exact toolchain if the installed one is older) and requires `golangci-lint` v2.15.0 (the Makefile's `LINT_VERSION`; it fails with the wanted version otherwise). `GO_VIA=docker make check-go` runs the same steps in the pinned images (`golang:1.27.3-alpine`, `golangci/golangci-lint:v2.15.0`) for a machine without Go; the bind-mounted checkout must be visible to the Docker VM. Direct commands:

```bash
# Build / test
go build ./...
go test ./...

# Regenerate openapi.json (redirect stderr first or go module logs corrupt the JSON):
go run ./cmd/gendocs 2>/dev/null > apps/dashboard/openapi.json

# Then regenerate TypeScript types:
bun run --filter @rollhook/dashboard generate:api
```

CI runs Go natively (`go build ./...`, `go vet ./...`, `go test ./...`, `govulncheck ./...`, `golangci-lint`). Go 1.27.3 is pinned in the Dockerfile, go.mod (`toolchain`), Makefile, workflows and e2e fixtures; Bun 1.4.4 in `package.json` (`packageManager`), the Dockerfiles, workflows and e2e fixtures — bump them together.

The dashboard builds into `apps/dashboard/dist` (gitignored); the Dockerfile copies it to `/app/public`, which the server serves. `make image` builds the server image and `make image-smoke` checks its user, `DATA_DIR` and volume persistence.

**Not covered by `make check` (these need the Docker VM):** `make image` / `make image-smoke`, and the E2E suite (`bun run test:e2e`, CI job `e2e-test`) — it builds and starts Docker containers and runs ~12 min; run it separately.

**OpenAPI generation chain:** huma operations → `cmd/gendocs` → `openapi.json` → orval → `src/api/generated/`. Commit `openapi.json` + `src/api/generated/` together.

---

## Deploy

**The server image ships through CI, not from a checkout.** `.github/workflows/release.yml` (the **Make Release** workflow, manual `workflow_dispatch`) runs semantic-release on `master` (it alone computes the version from the commits), then builds and pushes `ghcr.io/jkrumm/rollhook:<version>` and `:latest` to GHCR. The VPS runs `ghcr.io/jkrumm/rollhook:latest`; Watchtower pulls it at the 04:00 sweep, and `make rollhook-update` in `~/SourceRoot/vps` takes a fresh release immediately. RollHook cannot deploy itself.

**Release notes come from changie fragments, not commit subjects.** `scripts/release-notes.mjs` is the semantic-release notes step (`.releaserc.json`): it prints `changie batch <version>` (pinned in `package.json`) as the GitHub Release body, then consumes `.changes/unreleased/`, writes `.changes/<version>.md` and rebuilds `CHANGELOG.md` with `changie merge` (never edit it by hand; the entries up to 1.22.0 live in `.changes/1.0.0.md` to `1.22.0.md`). `.changes/` and `CHANGELOG.md` go into the release commit (`[skip ci]`). A real release with no fragment is refused; a dry run (`dry_run: true`) prints the notes and changes nothing. A minor or major release opens with a lead of one to three sentences: whoever cuts the release writes it from the fragments only, as `.changes/unreleased/lead.md` (no trailing newline needed), committed before the workflow runs; the notes step passes it to `changie batch --header-path`. A minor or major release has a title: the lead's first line is `# <title>`, which the notes step strips from the lead and appends to the version heading as `## 1.24.0 - 2026-12-02 — <title>` (the GitHub Release body, `.changes/<version>.md` and `CHANGELOG.md`), and `releaseNameTemplate` in `.releaserc.json` names the Release `v1.24.0 — <title>` from that heading; a patch has no title and stays `v1.23.1`. A lead of only a title adds no lead text. Releases are not reserved for the owner: the lead of a change that shipped fragments may cut one.

`make deploy` ships nothing: it prints `deployed by CI on push` (plus a note that the server image goes through the manual release workflow) and exits 0.

The marketing site (`rollhook.com`) is separate: `.github/workflows/deploy-marketing.yml` deploys it after CI succeeds on a `master` push that touches it, via `jkrumm/rollhook-action@v1`.

**Factory manifest:** `project.yaml` declares `deploy.mode none` (a merge deploys nothing the factory can verify) and `ship via pr` (this repo is PR-required). `make verify` remains a standalone production probe; there is no `make version` because the deployed image is not tied to a master commit.

**Rollback:** pushed image tags are immutable. Roll the server back by pointing the VPS at the previous tag (or reverting the commit and cutting a new release). Revert a marketing change and push — the workflow redeploys it.

---

## Verify & Monitor

- **Liveness — `https://<rollhook-domain>/health`:** 200 while the HTTP process is up, 503 during graceful shutdown. Container and Traefik healthchecks target this.
- **Readiness — `https://<rollhook-domain>/ready`:** also pings the Docker daemon; 503 with `"docker":"unreachable"` when it is not. **Point monitoring at `/ready`, not `/health`.**
- **Uptime Kuma** monitors (exact names, `~/SourceRoot/homelab/uptime-kuma/monitors.yaml`): `RollHook - HTTP` (type http, `/health`) and `RollHook - Ready - HTTP` (type keyword, `/ready`, keyword `"docker":"ok"`).
- **OTel resource** (`internal/notifier/otlp.go`): `service.name` and `service.namespace` are `rollhook`; `service.version` is the short SHA from the `GIT_SHA` build arg (set in `release.yml`); `deployment.environment.name` comes from `DEPLOY_ENVIRONMENT=prod`; `OTEL_RESOURCE_ATTRIBUTES` overrides all but `service.name`. The deprecated `deployment.environment` key is not sent.
- `make verify` probes `/ready` at `$ROLLHOOK_URL` (base URL, e.g. `https://<rollhook-domain>`); `make logs` tails the last 200 lines of the production container over ssh to `$ROLLHOOK_SSH_HOST`. Both variables have defaults in the Makefile (the public prod domain and the `vps` ssh alias), so plain `make verify` / `make logs` work with no env; set the variable to override.

---

## Gotchas

**huma response status:** always set `out.Status = http.StatusOK` immediately after `out := &FooOutput{}`. Zero value → `WriteHeader(0)` → panic.

**RollHook compose `stop_grace_period: 3m`** — Docker's default 10 s SIGKILLs the process mid-deploy. Required in production:

```yaml
services:
  rollhook:
    stop_grace_period: 3m
```

**SQLite:** `SetMaxOpenConns(1)` is the fix for `SQLITE_BUSY`, not `busy_timeout`. `busy_timeout` is per-connection and new pool connections don't inherit it.

**`bun run X --cwd Y` recurses infinitely** in package.json scripts. Use `bun run --filter @pkg X` instead.

**`/ready` must stay off the container healthcheck.** Traefik's Docker provider drops containers whose Docker health status is not `healthy`, so routing a daemon blip through it would 404 every route on this host — including the bundled registry at `/v2/*`. Keep container and load-balancer healthchecks on `/health`; point uptime monitoring at `/ready`. Details: `docs/GO_GOTCHAS.md`.

---

## Project-Specific Conventions

**Companion repo:** `~/SourceRoot/rollhook-action` (`jkrumm/rollhook-action`) — versioned independently (`v1.x`). Users reference as `uses: jkrumm/rollhook-action@v1`.

**No `!` or `BREAKING CHANGE` in commits** — greenfield, no external consumers. All changes are `feat:` or `fix:`.

**TypeScript:** root (`ui`, `dashboard`) is on 7.x; `apps/marketing` stays on 6.0.x because `astro check` refuses TypeScript 7 (revisit when Astro ships stable TS 7 support or `@astrojs/ts-content-mapper` is viable). Bump marketing together with that.

**Types shared between packages** (`JobResult`, `JobStatus`) live in `packages/ui/src/types.ts`, exported from `@rollhook/ui`.

**Styling: Tailwind v4 + basalt-ui tokens only.** basalt-ui 2.x is a Mantine/React framework; both apps consume only its `--vx-*` token layer, via the `basalt-ui tokens:css` committed emit, and stay on Tailwind. Never import `basalt-ui/css` (dropped in 1.0), `basalt-ui/tokens.css` (dropped in 2.0) or `basalt-ui/styles.css` (needs Mantine). Both apps declare `"basalt": { "profile": "tokens-only" }` — without it `check-theme` reports 16 Mantine-only kinds (e.g. "use `TextInput` from `@mantine/core`") against apps that have no React chrome.

| App              | Route                                                                                    | Wiring                         |
| ---------------- | ---------------------------------------------------------------------------------------- | ------------------------------ |
| `apps/dashboard` | committed emit — `bun run --filter @rollhook/dashboard tokens` (devDep, build-time only) | `src/styles/basalt-tokens.css` |
| `apps/marketing` | committed emit — `bun run --filter @rollhook/marketing tokens` (devDep, nothing ships)   | `src/styles/basalt-tokens.css` |

Each `global.css` maps `--vx-*` onto Tailwind's `@theme inline` namespaces (`--color-*`, `--radius-*`, `--font-*`); use those utilities (`text-muted-foreground`, `bg-status-success`, `border-border` …; the full vocabulary is that `@theme` block), not raw hex. Both apps are `<html class="dark">` and dark-only. Both emits use `--selector-class dark --only core` (`:root, :root.dark`).

**CI gate: `bun run check:basalt`** — `tokens:css --check` in both apps (the committed emit must match what the pinned CLI emits) + `check-theme` and `check-theme --audit-allows` in both apps. Bump `basalt-ui` and re-run `bun run --filter '*' tokens` in the same commit.

**Fonts stay ours.** RollHook is Instrument Sans + JetBrains Mono (`@fontsource-variable` in the dashboard, `astro:fonts` in `astro.config.mjs`). basalt-ui 2.x ships Nunito Sans + Hubot Sans, so `basalt-ui fonts:css` would rebrand both apps — do not adopt it.

`apps/marketing/src/styles/basalt-tokens.css` is oxfmt-ignored (the emit is byte-exact, `tokens:css --check` fails on any reformat). `public/site.webmanifest`'s `theme_color`/`background_color` must be kept equal to `--vx-surface-bg` dark (`#27272a`) by hand; the file declares its own exception with a `"basalt:theme-allow-file"` member on line 2 — no `basalt.exemptRules` anywhere. `check-theme --audit-allows` proves every waiver still suppresses something and exits 1 when one does not.

---

## References

- `docs/GO_GOTCHAS.md` — battle-tested fixes for Go stdlib, SQLite, Docker SDK, Zot, huma, orval, compose-go
- `compose.yml` — canonical production stack (Traefik + RollHook + example app service)
- `IMPROVEMENTS.md` — open backlog items (SSE polling, remaining E2E gaps)
- `e2e/hello-world/` — reference app with healthcheck + graceful shutdown

---

## When Something Seems Wrong

If you encounter confusing code, contradictory patterns, or something that doesn't match expectations — flag it explicitly rather than silently working around it. Suggest a codebase fix over a docs fix. Check `docs/GO_GOTCHAS.md` before researching library quirks externally.
