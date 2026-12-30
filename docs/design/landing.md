# The landing page

**Reader.** A developer with one server and a few Docker Compose apps, who deploys by ssh, by Watchtower or not at all since the platform got expensive. Often their coding agent reads first.
**The one thing they take away.** You keep Docker Compose and get the deploys of a platform: push, the new container starts beside the old one, traffic moves when it is healthy, the log is in CI.
**What they do next.** Open the quickstart, or paste one prompt into their agent.

## The page

`apps/marketing/src/home/`, drawn from the arm "roll" on the owner's words about the live page (verdicts v6 to v11). The signature is one line of requests from edge to edge: it runs through the hero's containers, breaks at `docker compose up -d` and nowhere else. The line is a lit channel: a wide halo that falls off, a body light above and darker below, and each request a small light with a bright head and a fading tail (`light.ts` holds the weights). Only the deploy chart draws it thin, as the median. The section under the hero opens with the measured gap, two figures read from `e2e/bench/compose-gap.json` at the faster app boot, with the drawing under them. A section head is one line. The hero's card holds every way to ship, and each of them plays the same deploy. The other two arms, "ship" and "agent", are in pull request 189.

## Claims and their sources

A sentence on the page that states a fact has a row here. Nothing else is claimed.

|Claim|Source|
|-|-|
|Rolling zero-downtime Docker Compose deployments|the owner, 22 Dec 2026 (verdicts v6); `e2e/tests/zero-downtime.test.ts`|
|One command builds, pushes, deploys and follows; it checks the setup before it builds|`internal/cli/ship.go`|
|`docker compose up -d` stops the old container before the new one runs, so requests fail in between|Compose's recreate order for a changed image; no `start-first` outside Swarm|
|An alias pushes, then ships; a hook works too|`git config alias` with `!`, and git's `githooks` manual, `pre-push`|
|Simple, lightweight; no logins, no gateways, no accounts|the owner, 16 Dec 2026 (verdicts v1)|
|The new container starts beside the old one and must pass its healthcheck before the old one stops|`internal/jobs/steps/rollout.go` (`waitAllHealthy`, `drainOld`)|
|At 100 requests a second, `docker compose up -d` failed about 420 requests (4 s without an answer) with a 1 s app boot and about 750 (7.5 s) with 5 s; RollHook failed none. Always with: one host, Traefik, an app that drains 3 s on SIGTERM, measured 30 Dec 2026|`e2e/bench/compose-gap.json` (medians; `make bench-gap`, limits in `e2e/bench/README.md`). The page shows the failed and sent requests of the 1 s boot runs from that file (`home/gap.ts`)|
|No failed request during a deploy and during a rollback, one request every 50 ms|`e2e/tests/zero-downtime.test.ts`; say "in the test suite", never "guaranteed"|
|A version that does not get healthy is removed and the old one keeps serving|`rollout.go` (`cleanupNewContainers`); `e2e/tests/rollout-failure.test.ts`|
|`docker push` puts the image straight into the Docker of the host; no registry runs|`internal/receiver/load.go`|
|One container, 24 MB to download (amd64 23.9 MB, arm64 21.8 MB)|the layers of `ghcr.io/jkrumm/rollhook:1.30.0`, 22 Dec 2026|
|CLI archive 4 MB, macOS and Linux, amd64 and arm64|assets of release v1.30.0 (3.6 to 4.0 MB)|
|13 s median deploy, 200 deploys in a row without a failure, 8 to 27 s|`rollhook jobs --limit 200` on the author's server, 19 to 22 Dec 2026; the page says whose server and when|
|Runs the author's own sites: Free Planning Poker, basalt-ui.com|`rollhook status`, 22 Dec 2026|
|GitHub Actions without a deploy secret: the workflow's OIDC token is exchanged for a push credential and a 30-minute deploy token bound to one repository and service|`internal/api/auth.go`, `internal/token`|
|The log streams into the workflow, and the step fails when the deploy fails|`internal/api/jobs.go` (SSE); `jkrumm/rollhook-action`|
|Two files: a compose file with a healthcheck and one label, and a workflow with one step|`README.md` quickstart|
|Rollback to an earlier version still on the host; five images are kept|`internal/api/rollback.go`; `ROLLHOOK_IMAGE_KEEP_COUNT`|
|`rollhook why <service>` gives the failure, a hint, the job log and what the app printed in one object|`internal/cli/why.go`|
|JSON away from a terminal, fixed exit codes, an error is one line that names the next command|`internal/cli/output.go`|
|Tokens with three scopes: read, operate, push|`internal/token/token.go`|
|OpenTelemetry: each deploy is one trace|`internal/telemetry`|
|ntfy or webhook when a deploy ends|`internal/notifier`|
|Open source, GPL-3.0|`LICENSE`|
|Guides: every command block was run as written, by hand script, `docker rollout`, Swarm and RollHook, each with requests in flight|`make guides-verify` (`e2e/guides/verify.ts`)|
|Guides: a statement about Compose, Traefik, Swarm or docker rollout|the link beside it, read 30 Dec 2026|
|Guides: the figures of the gap|`e2e/bench/compose-gap.json`, read at build|
|Comparison pages (`guides/rollhook-vs-*`): every statement about docker rollout, Kamal, Coolify or Dokploy|the link in its row or bullet, the product's docs or source, read 30 Dec 2026 at the release the page names; a point no source settles is left out. `scripts/comparisons.test.ts` checks the links|
|Comparison pages: the RollHook column|the rows above and the docs page linked in the cell; the dashboard only reads (`docs/design/dashboard.md`)|
|The demo at `/demo` is the dashboard on recorded data|`apps/dashboard/src/demo/`, built by `apps/marketing/integrations/demo.ts`|

Never claimed: a user count, a rating, a logo wall, a testimonial, "production ready", "guaranteed zero downtime", "the only", "enterprise", a comparison with a named product that has no dated source.

## Honest limits, said on the page or one click away

One host. Traefik is the proxy of the reference stack; others need a healthcheck-aware setup. RollHook writes to the Docker socket. It builds nothing: CI or your machine does.

Why RollHook does not build is said in `/docs/ship`. Sign-in stays GitHub OIDC or a token: SSH keys would be a second identity system for the same right.

## Shot rounds

- 2026-12-30 shots-2: detect 100 (P0 0, P1 0); reviewer findings (P1 0), the request line
- 2026-12-30 shots-3: detect 100 (P0 0, P1 0); reviewer findings (P1 0)
