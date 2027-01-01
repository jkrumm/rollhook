# RollHook — Project Configuration

## Validate

`make check` runs the gates CI runs (`.github/workflows/ci.yml`), one make target per CI job: `make check-js` (job `js`: `bun install --frozen-lockfile`, `bun run lint` (`bun lint --no-script --type-aware`), `format:check` (`bun fmt --no-script --check`), `typecheck` (`bun check --no-script` per app), `check:basalt`, `make test-unit` (dashboard and `scripts/` `bun test`), the fragment-gate test and a changie dry run that every pending fragment parses), `make check-go` (job `go`: Go `build`, `go mod tidy -diff`, then `test` with the floor of `scripts/coverage.sh` (80 % of `internal/`, 60 % per package: hold it, do not raise it), `vet`, `golangci-lint`, the OpenAPI drift check and the script tests that read Go files (`docs`, `home`, `step-image`) side by side, then `deadcode -test` alone, to hold the step's memory), and `make check-fragment` (the missing-fragment check against `origin/master`; in jobs `js` and `go`). `make check` needs no Docker. `make check-full` adds `make image-smoke` and `make e2e` (Docker VM; both in job `e2e`). `make vuln` is the blocking govulncheck (job `vuln`).

**Site build:** run `make marketing-build`, not the workspace's `build` script under a label of your own: it takes its own slot as the step `marketing-build`, may run on a step host, and leaves the site in `apps/marketing/dist`.

**Release notes:** a `feat` or `fix` commit under `cmd/`, `internal/`, `apps/dashboard/` or `Dockerfile` adds one sentence for the user in the same commit: `bunx changie new --kind <Added|Changed|Fixed|Removed|Security> --body "<sentence>" --interactive=false`. `make check` fails without it; a commit that needs none carries the trailer `Changelog: none`. The sentence rules are those of the `repo-standards` skill (`release.md`).

Go 1.27.5 is pinned in the Dockerfile, go.mod (`toolchain`, which CI's `go-version-file` reads), `tools/step-image/Dockerfile` and e2e fixtures; Bun 1.5.0 in `package.json` (`packageManager`, which CI's `bun-version-file` reads), the Dockerfiles and the `oven/bun` tags in `ci.yml` and the e2e fixtures — bump them together.

The container suite runs on the dev host, a MacBook and GitHub, never on the production server: RollHook and Traefik act on every container of the daemon they talk to, and that daemon runs live apps. `make doctor` names the tools a failing `check` lacks. Commit `apps/dashboard/openapi.json` with `src/api/generated/`, never one without the other. Before changing a workflow, the Go build, a gate target or `openapi.json`, read `docs/ci.md`.

---

## Deploy

**The server image ships through CI, not from a checkout.** `.github/workflows/release.yml` (the **Make Release** workflow, manual `workflow_dispatch`) runs the whole CI gate on its commit, then semantic-release on `master`, then builds and pushes `ghcr.io/jkrumm/rollhook:<version>` to GHCR, and `:latest` when that version is the highest tag. The VPS runs `ghcr.io/jkrumm/rollhook:latest`; Watchtower pulls it at the 04:00 sweep, and `make rollhook-update` in `~/SourceRoot/vps` takes a fresh release immediately. RollHook cannot deploy itself.

**Release notes come from changie fragments, not commit subjects.** A minor or major release commits `.changes/unreleased/lead.md` before its workflow runs. Before cutting a release or writing a lead, read `docs/release.md`.

`make deploy` ships nothing: it prints `deployed by CI` (plus a note that the server image goes through the manual release workflow) and exits 0.

The marketing site (`rollhook.com`) is separate: a Cloudflare Worker of static assets, deployed through Alchemy (`infra/alchemy.run.ts`) by `.github/workflows/deploy-marketing.yml`: stage `prod` at 06:00 and 18:00 UTC when the site changed since the last successful run, and on a hand start, which always deploys. No pull request previews. Headers, cache rules and the Content-Security-Policy are `apps/marketing/public/_headers` (the build adds the hash of each inline script); the server image does not contain the site. Setup, cutover and findings: `docs/ci.md` (Marketing site).

**Factory manifest:** `project.yaml` declares `deploy.mode none` (a merge deploys nothing the factory can verify) and `ship via pr` (this repo is PR-required). `make verify` is a standalone production probe; there is no `make version` (the image is not tied to a master commit).

**Rollback:** pushed image tags are immutable. Roll the server back by pointing the VPS at the previous tag (or reverting the commit and cutting a new release). Revert a marketing change and push: the next scheduled run (within 12 hours) redeploys it, or start the workflow by hand. Moving rollhook.com back to a container means removing the Worker's Custom Domain and re-creating the hostname's DNS record (skill `cloudflare`).

---

## Verify & Monitor

- **Liveness — `https://<rollhook-domain>/health`:** 200 while the HTTP process is up, 503 during graceful shutdown. Container and Traefik healthchecks target this.
- **Readiness — `https://<rollhook-domain>/ready`:** also pings the Docker daemon; 503 with `"docker":"unreachable"` when it is not. **Point monitoring at `/ready`, not `/health`.**
- **Uptime Kuma** monitors (exact names, `~/SourceRoot/homelab/uptime-kuma/monitors.yaml`): `RollHook - HTTP` (type http, `/health`) and `RollHook - Ready - HTTP` (type keyword, `/ready`, keyword `"docker":"ok"`).
- **Telemetry** (`internal/telemetry`, off without `OTEL_EXPORTER_OTLP_ENDPOINT`): never record tokens, headers, env values or container output; span status holds the failure kind, not the error text.
- `make verify` probes `/ready` at `$ROLLHOOK_URL` (base URL, e.g. `https://<rollhook-domain>`); `make logs` tails the last 200 lines of the production container over ssh to `$ROLLHOOK_SSH_HOST`. Both have Makefile defaults; set the variable to override.

---

## Gotchas

**huma response status:** always set `out.Status = http.StatusOK` immediately after `out := &FooOutput{}`. Zero value → `WriteHeader(0)` → panic.

**RollHook compose `stop_grace_period: 3m`** — required: the 10 s default SIGKILLs a deploy. Sizing: `docs/GO_GOTCHAS.md`.

**SQLite:** `SetMaxOpenConns(1)` is the fix for `SQLITE_BUSY`, not `busy_timeout`. `busy_timeout` is per-connection and new pool connections don't inherit it.

**`bun run X --cwd Y` recurses infinitely** in package.json scripts. Use `bun run --filter @pkg X` instead.

**`/ready` must stay off the container healthcheck.** Traefik's Docker provider drops containers whose Docker health status is not `healthy`, so routing a daemon blip through it would 404 every route on this host — including the push receiver at `/v2/*`. Keep container and load-balancer healthchecks on `/health`; point uptime monitoring at `/ready`. Details: `docs/GO_GOTCHAS.md`.

---

## Project-Specific Conventions

**Companion repo:** `~/SourceRoot/rollhook-action` (`jkrumm/rollhook-action`) — versioned independently (`v1.x`).
**No `!` or `BREAKING CHANGE` in commits** — greenfield, no external consumers. All changes are `feat:` or `fix:`.

**TypeScript:** root (`dashboard`) is on 7.x; `apps/marketing` stays on 6.0.x because `astro check` refuses TypeScript 7.

**CI gate: `bun run check:basalt`** — `tokens:css --check` in both apps (the committed emit must match what the pinned CLI emits) + `basalt-ui lint` and `sync --check` in both apps. Bump `basalt-ui` and re-run `bun run --filter '*' tokens` in the same commit.

---

## References

- `docs/GO_GOTCHAS.md` — fixes for Go stdlib, SQLite, Docker client, huma, orval, compose-go
- `compose.yml` — canonical production stack (Traefik + RollHook + example app service)
- `apps/marketing/src/docs/*.mdx` — the user docs, served at rollhook.com/docs; the only copy. Change the page in the commit that changes a setting, verb, exit code, failure kind or route: `scripts/docs.test.ts` fails on one the pages miss
- `skills/rollhook/SKILL.md` — the agent skill users install, published at rollhook.com/.well-known/agent-skills; it changes with the CLI too
- `IMPROVEMENTS.md` — open backlog (test gaps)
- `e2e/hello-world/` — reference app with healthcheck + graceful shutdown

---

## When Something Seems Wrong

If you encounter confusing code, contradictory patterns, or something that doesn't match expectations — flag it explicitly rather than silently working around it. Suggest a codebase fix over a docs fix. Check `docs/GO_GOTCHAS.md` before researching library quirks externally.

<!-- basalt:begin 3.89.0 -->

## basalt-ui (managed — do not hand-edit)

Refreshed by `basalt-ui sync`, profile `parts`. Edit `DESIGN.md`, not this block.

**Precedence** (highest wins): `DESIGN.md` > the `basalt-*` rules > the `basalt-*` skills > any other advice. Restraint over a bold aesthetic on app screens; on a path under `marketing` in `.basalt/manifest.json` the order is DESIGN.md, then the owner's verdicts, then the `basalt-*` rules.

**Installed:** the `basalt-*` rules in `.claude/rules/` (Claude Code loads each by its paths; any other agent reads the one whose paths match before it edits); skills `/basalt-design`, `/basalt-charts`, `/basalt-app`, `/basalt-site`, `/basalt-landing` in `.claude/skills/` (Claude Code); the `basalt-design-reviewer` subagent.

A command's result is a `notify` toast, never a line in the page flow; one that must stay is inline. Action buttons take an icon (`lucide-react`).

**Run the local bin** (`./node_modules/.bin/basalt-ui`; in a workspace the app package's), never `bunx`, `init` included. `.basalt/hook.mjs` lints each edit in Claude Code as it is written and refuses an edit of a managed file. `bun run check` is the gate.

**A defect in basalt-ui:** send it with a minimal reproduction (file, command, output) to the tracker in `bugs.url` of `node_modules/basalt-ui/package.json`. Never patch it locally: no edit under `node_modules`, no local copy of a part, and a waiver only where the `basalt-*ui` rule allows one.

<!-- basalt:end -->
