# CI, the Go build and the check gates

Summary and the rules that bind every change: root `AGENTS.md` §Validate.

**CI shape:** `.github/lanes` maps paths to the lanes `js`, `go` and `e2e`, and to `suite` (`.github/lanes.sh` reads the diff); the three jobs start together and the last job `ci` (`.github/gate.sh`) is red when a due lane did not pass. A change of `apps/marketing` or documentation alone skips `e2e`. `suite` is no job: it is the e2e inputs without `apps/dashboard` and `*_test.go`. When it says `false`, job `e2e` skips its image pre-pull and the container suite (`make e2e`), so those changes still build and smoke-test the image. Job `go` also runs `make check-fragment` and the script tests that read Go files, because a Go-only change gets them from no other job. `package.json` and `bun.lock` start `js` only. A master push whose tree equals the merged pull request's green head skips everything (job `proven`, the action `jkrumm/basalt-server/.github/actions/proven`); any doubt runs the lanes the push touched. Hosted runners only (public repository). `release.yml` calls `ci.yml` as its job `gate` (`workflow_call`): there every lane runs and `proven` is skipped.

**Go cache:** Jobs `go` and `go-cache` use one cache key of their own (`go.sum`, `go.mod`, `.golangci.yml`), apart from the default one that job `vuln` and release.yml write. `go-cache` runs on every master push and runs `make check-go` when the key missed, so the entry holds the build and test cache a pull request restores.

**Image build cache:** a pull request only reads BuildKit's GitHub cache (scope `server`); job `image-cache` writes it on every master push, release.yml on a release. A rerun of a pull request that changes dependencies therefore rebuilds them. In the Dockerfile the dependency precompile takes the same compile flags as the final build (`-trimpath`), or it caches nothing. With `FACTORY_JUNIT_DIR` set, the test targets write JUnit there (Go through gotestsum).

**Go:** `make check-go` runs the native `go` (go.mod's `toolchain go1.27.5` line makes `go` fetch that exact toolchain if the installed one is older) and requires `golangci-lint` v2.16.0 (the Makefile's `LINT_VERSION`). Direct commands:

```bash
# Build / test
go build ./...
go mod tidy -diff
go test ./...

# Regenerate openapi.json (redirect stderr first or go module logs corrupt the JSON):
go run ./cmd/gendocs 2>/dev/null > apps/dashboard/openapi.json

# Then regenerate TypeScript types:
bun run --filter @rollhook/dashboard generate:api
```

The dashboard builds into `apps/dashboard/dist` (gitignored); the Dockerfile copies it to `/app/public`, which the server serves. `make image` builds the server image and `make image-smoke` (`scripts/image-smoke.sh`) checks, without a shell in the image, that no shell runs, the image starts as root (`0:0`) and the server runs as uid and gid 999 with no supplementary group (read from `/proc/1/status`), `DATA_DIR` is `/data`, the server answers `rollhook health` on a fresh volume and its data survives a recreate, and the compressed size stays under 36 MB.

**One gate everywhere:** `make doctor` (read-only) names each tool `check` lacks with its install command and exits 1 when the gate cannot run. `check-js` and `check-go` run as the factory steps `js` and `go` (`project.yaml`) through `factory slot run` when `factory` is on PATH, plainly otherwise; the install stays outside it. On a step host they run in `tools/step-image/Dockerfile` (`make step-image`; `scripts/step-image.test.ts` holds its tool versions equal to go.mod and the Makefile).

**Not in `make check` (Docker VM needed):** `make image` / `make image-smoke` and the E2E suite. `make e2e` (`e2e/run.ts`) runs two stacks side by side, each derived from its id (`e2e/setup/stack.ts`); files are split by `FILE_SECONDS` in `run.ts` (update it when a file's time changes). Tests take hosts and image names from `e2e/setup/fixtures.ts`, never a literal. Pushes go through `pushImage`; the deploying daemon holds only what the receiver loaded into it. The suite bind-mounts the checkout, so the Docker VM must share it: setup fails naming this when it does not. The dev host's Colima shares only an allow-list (`colima/mounts.mini.txt` in `dotfiles`).

**OpenAPI generation chain:** huma operations → `cmd/gendocs` → `openapi.json` → orval → `src/api/generated/`. Commit `openapi.json` + `src/api/generated/` together.

## Marketing site

rollhook.com is a Cloudflare Worker of static assets, built from `apps/marketing` and deployed by Alchemy; it is not in the server image. `.github/workflows/deploy-marketing.yml` runs `bun run alchemy deploy infra/alchemy.run.ts --stage prod --force` from the repo root.

| Event | Result |
|-|-|
| schedule, 06:00 and 18:00 UTC | deploys `prod` when a path the workflow lists changed since the last successful run; otherwise the run ends without a deploy |
| `workflow_dispatch`: a hand start, and the changelog step of Make Release | deploys `prod`, always |

The domain is `rollhook.com`, plus a Worker that redirects www to it (308, path and query kept). There are no pull request previews.

- **Demo:** `/demo` is `apps/dashboard` built in mode `demo` (recorded data, `src/demo/`) into the site by `integrations/demo.ts`, so a change to `apps/dashboard/**` redeploys the site too.
- **Built at deploy:** `llms.txt`, `robots.txt`, a Markdown twin of each docs page (`/docs/<page>.md`), a share image per page, the Pagefind index and `/.well-known/agent-skills/` from `skills/`. None is committed; `apps/marketing/astro.config.mjs` names each.
- **Sitemap dates:** each `lastmod` is the last commit of the page's source, the changelog's the newest release (`integrations/sitemap-dates.ts`), so the deploy checks out every commit without old file contents (`filter: blob:none`). A shallow clone builds a sitemap without dates.
- **Headers and cache rules:** `apps/marketing/public/_headers`. `'inline-hashes'` in its policy is replaced by the hashes of the pages' inline scripts (`integrations/csp-hashes.ts`): a script the build did not write is blocked. Worker assets ignore Zone Cache Rules and there is nothing to purge. Two rules that set the same header on one path are joined, so `/_astro/*` and the single-file media rules never overlap.
- **Earlier files:** a deploy replaces the Worker's whole file set, so production takes the hashed files (`/_astro/*`, `/demo/assets/*`) of the last 7 days with it: `integrations/keep-assets.ts` reads `/asset-history.json` of the live site (`KEEP_ASSETS_FROM`), downloads them into the build and publishes the list again. `infra/alchemy.run.ts` sets the variable for stage `prod`. A site that answers with an error fails the deploy; run the workflow again. A file or list it answers with 404 is gone already and is dropped.
- **Secrets:** GitHub secrets `CLOUDFLARE_API_TOKEN` (1Password `common/cloudflare` `DEPLOY_API_TOKEN`) and `CLOUDFLARE_ACCOUNT_ID`. State lives in the account's Secrets Store, shared with the other Alchemy stacks.
- **By hand:** `bun run alchemy plan|deploy infra/alchemy.run.ts --stage prod` from the repo root, with both variables set (`secrets-run run`). `prod` resources carry `RemovalPolicy.retain`.
- **Pins:** `alchemy`, `@alchemy.run/*` and `effect` are exact, as in the pilot (jkrumm.com `docs/alchemy.md`). `@alchemy.run/frontend-frameworks` is also a root devDependency: the deploy bundle resolves it from the root.
- **Domain cutover (done 2026-12-21):** deploy to workers.dev, record the hostname's DNS record, delete it, attach the Custom Domain, verify. Rollback: remove the Custom Domain, re-create the record.
