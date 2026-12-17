# RollHook — Project Configuration

## Validate

`make check` runs the local gates CI runs (`.github/workflows/ci.yml`), one make target per CI job: `make check-js` (job `js`: `bun install --frozen-lockfile`, `bun run lint` (oxlint --type-aware), `format:check` (oxfmt), `typecheck`, `check:basalt`, `make test-unit` (dashboard and `scripts/` `bun test`), the fragment-gate test and a changie dry run that every pending fragment parses), `make check-go` (job `go`: Go `build`, then `test`, `vet`, `golangci-lint` and the OpenAPI drift check side by side), and `make check-fragment` (the missing-fragment check: local only, as it compares the branch with `origin/master`). **`make check` needs no Docker.** `make check-full` adds `make image-smoke` and `make e2e` (Docker VM required). `make vuln` is the blocking govulncheck (job `vuln`). `make lanes` prints which CI lanes the branch touches.

**CI shape:** `.github/lanes` maps paths to the lanes `js`, `go` and `e2e` (`.github/lanes.sh` reads the diff); the three jobs start together and the last job `ci` (`.github/gate.sh`) is red when a due lane did not pass. A change of `apps/marketing` or documentation alone skips `e2e`; `package.json` and `bun.lock` start `js` only. A master push whose tree equals the merged pull request's green head skips everything (`scripts/ci-proven.ts`, job `proven`); any doubt runs the whole gate. Hosted runners only (public repository). With `FACTORY_JUNIT_DIR` set, the test targets write JUnit there (Go through gotestsum).

**Release notes:** a `feat` or `fix` commit under `cmd/`, `internal/`, `apps/dashboard/`, `packages/` or `Dockerfile` adds one sentence for the user in the same commit: `bunx changie new --kind <Added|Changed|Fixed|Removed|Security> --body "<sentence>" --interactive=false`. `make check` fails without it; a commit that needs none carries the trailer `Changelog: none`. The sentence rules are those of the `repo-standards` skill (`release.md`).

**Go:** `make check-go` runs the native `go` (go.mod's `toolchain go1.27.5` line makes `go` fetch that exact toolchain if the installed one is older) and requires `golangci-lint` v2.16.0 (the Makefile's `LINT_VERSION`). Direct commands:

```bash
# Build / test
go build ./...
go test ./...

# Regenerate openapi.json (redirect stderr first or go module logs corrupt the JSON):
go run ./cmd/gendocs 2>/dev/null > apps/dashboard/openapi.json

# Then regenerate TypeScript types:
bun run --filter @rollhook/dashboard generate:api
```

Go 1.27.5 is pinned in the Dockerfile, go.mod (`toolchain`, which CI's `go-version-file` reads), `tools/step-image/Dockerfile` and e2e fixtures; Bun 1.4.4 in `package.json` (`packageManager`, which CI's `bun-version-file` reads), the Dockerfiles, the pre-pulled `oven/bun` tag in `ci.yml` and e2e fixtures — bump them together.

The dashboard builds into `apps/dashboard/dist` (gitignored); the Dockerfile copies it to `/app/public`, which the server serves. `make image` builds the server image and `make image-smoke` checks its user, `DATA_DIR` and volume persistence.

**One gate everywhere:** `make doctor` (read-only) names each tool `check` lacks (Go, Bun at the `packageManager` version or newer, golangci-lint at exactly `LINT_VERSION`, Node, git) with its install command and exits 1 when the gate cannot run. `check-js` and `check-go` run as the factory steps `js` and `go` (`project.yaml`) through `factory slot run` when `factory` is on PATH, plainly otherwise; the install stays outside it. On a step host they run in `tools/step-image/Dockerfile` (`make step-image`), whose literal tool versions `scripts/step-image.test.ts` holds equal to go.mod and the Makefile. The container suite runs on the dev host, a MacBook and GitHub, never on the production server: RollHook and Traefik act on every container of the daemon they talk to, and that daemon runs live apps.

**Not in `make check` (Docker VM needed):** `make image` / `make image-smoke` and the E2E suite (`make e2e`, CI job `e2e`). `make e2e` (`e2e/run.ts`) runs two stacks side by side, each derived from its id (`e2e/setup/stack.ts`); files are split by `FILE_SECONDS` in `run.ts` (update it when a file's time changes). Tests take hosts and image names from `e2e/setup/fixtures.ts`, never a literal. Pushes go through `pushImage` (`e2e/setup/stack.ts`); the deploying daemon holds only what the receiver loaded into it. The suite bind-mounts the checkout, so the Docker VM must share it: setup fails naming this when it does not. The dev host's Colima shares only an allow-list (`colima/mounts.mini.txt` in `dotfiles`).

**OpenAPI generation chain:** huma operations → `cmd/gendocs` → `openapi.json` → orval → `src/api/generated/`. Commit `openapi.json` + `src/api/generated/` together.

---

## Deploy

**The server image ships through CI, not from a checkout.** `.github/workflows/release.yml` (the **Make Release** workflow, manual `workflow_dispatch`) runs semantic-release on `master`, then builds and pushes `ghcr.io/jkrumm/rollhook:<version>` and `:latest` to GHCR. The VPS runs `ghcr.io/jkrumm/rollhook:latest`; Watchtower pulls it at the 04:00 sweep, and `make rollhook-update` in `~/SourceRoot/vps` takes a fresh release immediately. RollHook cannot deploy itself.

**Release notes come from changie fragments, not commit subjects.** `scripts/release-notes.mjs` is the semantic-release notes step (`.releaserc.json`): it prints `changie batch <version>` (pinned in `package.json`) as the GitHub Release body, then consumes `.changes/unreleased/`, writes `.changes/<version>.md` and rebuilds `CHANGELOG.md` with `changie merge` (never edit it by hand; the entries up to 1.22.0 live in `.changes/1.0.0.md` to `1.22.0.md`). `.changes/` and `CHANGELOG.md` go into the release commit (`[skip ci]`). A real release with no fragment is refused; a dry run (`dry_run: true`) prints the notes and changes nothing. A minor or major release opens with a lead of one to three sentences, written from the fragments only as `.changes/unreleased/lead.md` and committed before the workflow runs (the notes step passes it to `changie batch --header-path`). Its first line `# <title>` is stripped and appended to the version heading (`## 1.24.0 - 2026-12-02 — <title>`), and `releaseNameTemplate` in `.releaserc.json` names the Release `v1.24.0 — <title>`; a patch has no title; a lead of only a title adds no lead text. Releases are not reserved for the owner: the lead of a change that shipped fragments may cut one.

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
- `make verify` probes `/ready` at `$ROLLHOOK_URL` (base URL, e.g. `https://<rollhook-domain>`); `make logs` tails the last 200 lines of the production container over ssh to `$ROLLHOOK_SSH_HOST`. Both have Makefile defaults (the public prod domain, the `vps` ssh alias); set the variable to override.

---

## Gotchas

**huma response status:** always set `out.Status = http.StatusOK` immediately after `out := &FooOutput{}`. Zero value → `WriteHeader(0)` → panic.

**RollHook compose `stop_grace_period: 3m`** — required: the 10 s default SIGKILLs a deploy. Sizing: `docs/GO_GOTCHAS.md`.

**SQLite:** `SetMaxOpenConns(1)` is the fix for `SQLITE_BUSY`, not `busy_timeout`. `busy_timeout` is per-connection and new pool connections don't inherit it.

**`bun run X --cwd Y` recurses infinitely** in package.json scripts. Use `bun run --filter @pkg X` instead.

**`/ready` must stay off the container healthcheck.** Traefik's Docker provider drops containers whose Docker health status is not `healthy`, so routing a daemon blip through it would 404 every route on this host — including the push receiver at `/v2/*`. Keep container and load-balancer healthchecks on `/health`; point uptime monitoring at `/ready`. Details: `docs/GO_GOTCHAS.md`.

---

## Project-Specific Conventions

**Companion repo:** `~/SourceRoot/rollhook-action` (`jkrumm/rollhook-action`) — versioned independently (`v1.x`). Users reference as `uses: jkrumm/rollhook-action@v1`.

**No `!` or `BREAKING CHANGE` in commits** — greenfield, no external consumers. All changes are `feat:` or `fix:`.

**TypeScript:** root (`ui`, `dashboard`) is on 7.x; `apps/marketing` stays on 6.0.x because `astro check` refuses TypeScript 7 (revisit when Astro ships stable TS 7 support); bump marketing together with that.

**Dashboard:** one read-only screen on basalt-ui's `parts` profile (`apps/dashboard/src`): the generated orval client (`src/api/generated/`, types included) behind `src/queries/`, one query cache polling every 5 s. The token comes from the `#token=` fragment the server prints (`rollhook token create` with `ROLLHOOK_URL` set), is stored on the device and leaves the address bar. No deploy or rollback in the browser: the CLI operates, so the dashboard never holds the operate token.

**CI gate: `bun run check:basalt`** — `tokens:css --check` in both apps (the committed emit must match what the pinned CLI emits) + `basalt-ui lint` and `sync --check` in both apps. Bump `basalt-ui` and re-run `bun run --filter '*' tokens` in the same commit.

---

## References

- `docs/GO_GOTCHAS.md` — fixes for Go stdlib, SQLite, Docker client, huma, orval, compose-go
- `compose.yml` — canonical production stack (Traefik + RollHook + example app service)
- `IMPROVEMENTS.md` — open backlog items (SSE polling, remaining E2E gaps)
- `e2e/hello-world/` — reference app with healthcheck + graceful shutdown

---

## When Something Seems Wrong

If you encounter confusing code, contradictory patterns, or something that doesn't match expectations — flag it explicitly rather than silently working around it. Suggest a codebase fix over a docs fix. Check `docs/GO_GOTCHAS.md` before researching library quirks externally.

<!-- basalt:begin 3.34.0 -->

## basalt-ui (managed — do not hand-edit)

Refreshed by `basalt-ui sync`, profile `parts`. Edit `DESIGN.md`, not this block.

**Precedence** (highest wins): `DESIGN.md` > the `basalt-*` rules > the `basalt-*` skills > any other skill or general design advice. Restraint over a bold aesthetic; basalt charts over general charting advice.

**Installed:** the `basalt-*` rules in `.claude/rules/` (Claude Code loads each by its paths; any other agent reads the one whose paths match before it edits); skills `/basalt-design`, `/basalt-charts`, `/basalt-app` in `.claude/skills/` (Claude Code); the `basalt-design-reviewer` subagent.

**Feedback and icons.** A command's result is a `notify` toast, never a line in the page flow; a result that must stay is inline. An action button takes an icon (`lucide-react`).

**Run the local bin** (`./node_modules/.bin/basalt-ui`; in a workspace the app package's), never `bunx`, `init` included. **The edit hook.** `.basalt/hook.mjs` lints each edit in Claude Code as it is written and refuses an edit of a managed file. `bun run check` is the gate.

**A defect in basalt-ui:** send it with a minimal reproduction (file, command, output) to the tracker in `bugs.url` of `node_modules/basalt-ui/package.json`. Never patch it locally: no edit under `node_modules`, no local copy of a part, and a waiver only where the `basalt-*ui` rule allows one.

<!-- basalt:end -->
