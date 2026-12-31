# Changelog

All notable changes to RollHook. Entries are written with each change (`bunx changie new`); this file is rebuilt by `changie merge` on release and never edited by hand.

## 1.37.0 - 2026-12-31 — A failed deploy tells you more
A failed deploy now leads you to its trace, which shows the rollback and how many new containers started. The dashboard also keeps a long image tag from running under a deploy's status.


### Added

* A failed deploy or rollback with --wait ends its error with the job's trace id, so the request is found in the collector.
* A failed deploy's trace shows the rollback and how many new containers the scale-up started.

### Fixed

* The dashboard shortens a long image tag, so it no longer runs under a deploy's status.
## 1.36.0 - 2026-12-30 — Deploy commits and step timing
See in the RollHook dashboard what was deployed, where a deploy's time goes and what fails. `rollhook ship` sends the commit it builds from, and jobs and services show it, rollbacks included. A finished deploy job lists how long each step took.


### Added

* POST /deploy takes the image's commit (sha, message, author, link); jobs and services show it, rollbacks included.
* A finished deploy job lists how long each step took, from waiting in the queue to stopping the old containers.
* rollhook ship sends the commit it builds from, and status and jobs show its message.

### Changed

* See in the RollHook dashboard what was deployed, where a deploy's time goes and what fails.
## 1.35.1 - 2026-12-27

### Fixed

* Opening the dashboard with a token while the browser is offline now says at once that the server does not answer, instead of waiting for the connection.
## 1.35.0 - 2026-12-26 — A deploy waits for your compose up
RollHook can now keep a deploy off your own `docker compose up`: create `.rollhook.lock` beside the compose file and run your command under `flock`. This release also fixes a rollback target that could be pruned and command-line advice that did not match the cause.


### Added

* A deploy waits while a process on the host holds a flock on .rollhook.lock in the compose directory, so it no longer runs in the middle of your own docker compose up.

### Fixed

* The image a rollback returns to is no longer removed when failed builds follow two rollbacks.
* The CLI's advice now matches the cause: a gateway error reads as an unreachable server, a 401 or 403 names the token scope the command needs, rerun lines keep their flags, a transient pull failure says to deploy again, and why and jobs refuse an older server's job list.
## 1.34.0 - 2026-12-26

### Fixed

* The dashboard no longer names a tallest deploy when there are no deploys.
* A deploy no longer fails with 'has no healthcheck' when a container of the service is created but not yet started.
## 1.33.1 - 2026-12-25

### Fixed

* The dashboard keeps its error on screen through a retry while the server is down, instead of showing skeletons.
* A deploy checks its new containers once more before it stops the old ones, leaves docker compose run containers alone, and retries a failed cleanup at the next start.
* A deploy keeps the project name, every compose file and every --env-file the stack was started with; two stacks started from one compose file no longer share deploy history or rollback versions.
* GET /services reads only the images of the repositories of the services it lists, instead of every image on the host.
* Errors say what happened: a deploy that times out names its job, verify --wait outlasts a server that briefly does not answer, a hanging token issuer no longer blocks new tokens, and /auth/token refusals name nothing of the host.
* RollHook now sends a failure notification for a deploy cut off by a crash or out-of-memory kill.
* A run of failed deploys no longer deletes the image to roll back to, a second rollback goes one version further back instead of returning to the one just left, and a queued deploy shows as the service's last job.
## 1.33.0 - 2026-12-24 — The dashboard stands on its own color
The dashboard now uses the background color of its own theme instead of the browser's near-black or white.


### Fixed

* The dashboard stands on the canvas color of its theme instead of the browser's own near-black or white.
## 1.32.3 - 2026-12-23

### Fixed

* Pushing a tag again removes the image it named before when no container uses it.
* The hint of a failed pull no longer suggests a docker login, which RollHook does not use.
* A server or host restart during the drain now finishes it, so only the new containers keep running.
## 1.32.2 - 2026-12-23

### Fixed

* The dashboard's deploy list starts every status at the same position, whatever the duration beside it.
## 1.32.1 - 2026-12-22

### Fixed

* The services card no longer leaves a large blank area below its message when the services fail to load.
* On a phone, a command on the dashboard now wraps between words instead of splitting a flag or image name.
## 1.32.0 - 2026-12-22 — Ship with one command
`rollhook ship my-api` builds your app, pushes it to your server and follows the deploy until it is live. It checks the setup first, so a mistake shows before the build. Install the command line with `curl -fsSL https://rollhook.com/install.sh | sh`, and see every way to ship at https://rollhook.com/docs/ship.


### Added

* rollhook ship builds a directory, pushes it to your server, deploys it and waits until it is healthy, in one command.
* Install the command line with one line, curl -fsSL https://rollhook.com/install.sh | sh, now on Intel Macs too.

### Removed

* ROLLHOOK_SECRET is no longer accepted as a login, as a bearer token or as a Docker password: use a token from rollhook token create, and docker pull an image of another registry on the server before deploying it by hand; ROLLHOOK_STRICT_TOKEN is gone.
## 1.31.0 - 2026-12-22 — A dashboard that answers
Open RollHook and read whether production is fine. A failed deploy shows its reason, the version that still serves and the command to run next. The docs now live at https://rollhook.com/docs.


### Changed

* The dashboard says in one line whether production is fine, shows a running deploy live with its steps, and opens a failed one on the reason and the next command.
## 1.30.0 - 2026-12-21 — Deploy diagnostics and push tokens
`rollhook why <service>` says why the last deploy failed in one call, and `rollhook doctor` or `rollhook status --check` answer by exit code whether production is fine. Tokens can now expire, and push-scope tokens double as the `docker login` password.


### Added

* rollhook why <service> answers why the last deploy failed in one call (kind, hint, job log and what the app printed), rollhook logs --service reads what the running replicas print through GET /services/{project}/{service}/logs, and rollhook jobs --service filters by Compose service.
* rollhook token create --scope push mints a token that is also the docker login password, and --ttl gives any token an expiry.
* rollhook doctor and rollhook status --check now tell you by exit code whether production is fine, rollhook --version prints the version, and GET /whoami returns your token's kind, scope and name.

### Changed

* The downloadable rollhook CLI is a client-only build of about 9 MB instead of the 29 MB server binary: every verb works except serve and token, which stay in the server image.
* A read token can check a deploy: rollhook deploy --dry-run now calls the new POST /deploy/check, which needs no operate token.
* rollhook status and jobs print a short result by default (--full shows everything), logs --format json prints one object a line, a JSON-format error is {error, code, next}, and an unknown service name answers with the names that exist.
## 1.29.0 - 2026-12-21 — Starts without GitHub
RollHook starts while GitHub cannot be reached and requires `ROLLHOOK_URL` for `rollhook serve`, and the settings nobody used are removed.


### Added

* A deploy job now has a deadline (the health timeout plus 5 minutes) and fails with kind timeout when it runs past it, and a deploy whose old container cannot be stopped fails with kind drain_failed while the healthy new containers stay.
* verify --wait follows a queued or running deploy and waits for the deploy of the commit, a failed deploy of the commit exits 1 with its failure kind and hint, and GET /services reports the failure and has_container_log of the last job.

### Changed

* rollhook status, verify and rollback read only the service they name, and an open dashboard no longer repeats a full scan of the host on every request.
* A job ID prefix of 4 or more characters now resolves on the server for GET /jobs/{id} and its log routes (409 when two jobs match), GET /jobs returns at most 200 rows, and finished jobs older than ROLLHOOK_LOG_RETENTION_DAYS are deleted with their logs.
* The server image is about 22 MB on arm64 instead of 61 MB, runs on amd64 and arm64, and has no shell, Docker CLI or curl: `docker exec rollhook sh` fails, `docker exec rollhook rollhook token create` still works, and a healthcheck of your own for this container is `rollhook health`.
* The server now starts while GitHub cannot be reached and fetches the OIDC keys on the first CI deploy, trying again on the next one if that fails, so a boot before the network is up no longer fails /health or disables CI deploys until a restart.
* ROLLHOOK_URL is required for rollhook serve: the server exits without it, names every pushed image under its host and always checks the audience of OIDC tokens; a ROLLHOOK_SECRET under 32 characters logs a warning.
* A synchronous deploy or rollback now waits for its job on the job's log feed and reads the database after each wake from that feed and at least every 5 seconds, instead of every 200 ms.
* The server image starts as root and rollhook serve reads the group of the Docker socket itself, then runs as uid 999, so compose.yml needs no group_add and no DOCKER_GID, and its apps directory is /srv/rollhook/apps.
* A compose file with a plain image line deploys with no IMAGE_TAG: RollHook swaps the image through an override file and no longer copies the app's .env, and a file written with IMAGE_TAG still works.

### Fixed

* When RollHook is killed in the middle of a rollout, the next start removes the half-deployed containers and keeps the version that ran before, instead of leaving both running.
* A failed deploy is pruned like a successful one, the image a drained container ran is removed once nothing uses it, and the push cache counts unfinished uploads, is swept daily and refuses a request body above its 2 GiB cap.
* A service whose containers all exited is found by its last container, so a deploy starts it again instead of failing with service_not_found.
* A job that writes nothing for a while, such as a long pull or a queued job, now gets a keep-alive comment on its log stream every 15 seconds, so a proxy with an idle limit no longer cuts rollhook logs --follow.

### Removed

* ROLLHOOK_SYNC_TIMEOUT_MIN (the deploy deadline is the health timeout plus 5 minutes), DEPLOY_ENVIRONMENT (set deployment.environment.name in OTEL_RESOURCE_ATTRIBUTES), the user:password form of NTFY_URL (use NTFY_TOKEN), and the startup warnings about the old registry directory and the Pushover and Slack variables.
## 1.28.4 - 2026-12-21

### Fixed

* The metrics, trace and log exports no longer fail when the collector has closed an idle connection: the export is sent again on a new one.
## 1.28.3 - 2026-12-20

### Changed

* The fourth chart series in dark mode uses a brighter teal.
## 1.28.2 - 2026-12-19

### Fixed

* Reading a compose file no longer writes warnings for unset variables to the server log, including variables its .env file references.
## 1.28.1 - 2026-12-19

### Fixed

* Reading a compose file no longer writes a warning to the server log for each unset variable; an image that an unset variable leaves without a repository is reported as a problem of its service.
## 1.28.0 - 2026-12-17 — README and rollhook.com say what RollHook is now
The README and rollhook.com describe RollHook as it works today: an image pushed into the host's Docker, deployed from GitHub Actions or the command line, with notifications through a webhook or ntfy.


### Changed

* The README and rollhook.com describe the push into Docker, the rollhook command line and notifications through a webhook or ntfy, and the long reference moved to docs/REFERENCE.md.
## 1.27.1 - 2026-12-17

### Fixed

* A deploy of a tag that is already running no longer fails with "service not found": discovery reads the image a container was created from when the daemon lists it by image ID.
## 1.27.0 - 2026-12-17

### Added

* The first deploy of an app needs no container started by hand: set `ROLLHOOK_APPS_DIR` and RollHook finds the service in its compose file there, checks `rollhook.allowed_repos` from the file, starts one replica and removes it again when it does not turn healthy; `GET /services` lists it as `not_deployed` until then.

### Changed

* The dashboard is one screen: the services and what runs now with the last deploy of each, the 20 most recent deploys with the reason a failed one gave, and a click on a deploy opens its log (live while it runs) and the container output of a failed rollout. It is read only: open it with the link that rollhook token create prints, which carries a read token.
* Every deploy is one OpenTelemetry trace from the request to the last drained container, with metrics and logs beside it, when OTEL_EXPORTER_OTLP_ENDPOINT is set: the job is a span of the request that created it, GET /jobs/{id} returns its trace_id and the CLI passes TRACEPARENT on.
## 1.26.0 - 2026-12-17 — Rollback, clear failures and a dry run
RollHook can now roll a service back to an earlier version still on the host, check a deploy or a compose file before it runs, and say why a failed deploy failed. Pushover and Slack notifications are gone: send to NOTIFICATION_WEBHOOK_URL instead.


### Added

* `POST /rollback` and `rollhook rollback <service>` deploy an earlier version that is still on the host as a normal, health-checked rollout; the jobs list now says whether a job was a deploy or a rollback.
* A failed deploy now says why: the job carries a failure with a kind, a hint that names the fix and the container that failed, and the new container's last output, exit code and health check output are saved before the rollback removes it (rollhook logs <job-id> --container, GET /jobs/{id}/container-logs for the secret and read or operate tokens).
* `POST /deploy?dry_run=true` and `rollhook deploy --dry-run` report what would stop a deploy without creating a job, and `rollhook validate <compose.yml>` runs the same checks on a local file; validation now lists every problem at once instead of the first.

### Removed

* Pushover and Slack notifications are gone with PUSHOVER_USER_KEY, PUSHOVER_APP_TOKEN and SLACK_WEBHOOK_URL; send to NOTIFICATION_WEBHOOK_URL instead (RollHook logs a line at start when one of them is set).
## 1.25.0 - 2026-12-17 — Pushes load straight into Docker
A docker push to RollHook now loads the image directly into Docker on the host, so deploys no longer pull from a bundled registry and the server image shrinks. The binary is also a command-line client for status, deploys, logs and tokens, and agents get scoped access tokens.


### Added

* GET /services lists the services RollHook can deploy, and rollhook token create mints read and operate access tokens for agents, so they no longer need ROLLHOOK_SECRET.
* The rollhook binary is now also a command-line client — status, deploy, jobs, logs, verify and version, with json or plain output and fixed exit codes — and each release attaches builds for macOS arm64 and Linux amd64 and arm64.

### Changed

* A docker push to RollHook now loads the image straight into Docker on the host, so a deploy no longer pulls from RollHook and the server image is much smaller.

### Fixed

* A restart or docker stop no longer leaves a half-finished rollout behind - the server waits for the running deploy inside the 3 minute grace period, cleans up if it must cancel it, and answers 503 with Retry-After to new pushes and deploys meanwhile.

### Removed

* RollHook no longer serves images: nobody can docker pull from it, and the bundled registry, its tag retention and ROLLHOOK_REGISTRY_KEEP_TAGS are gone.
## 1.24.1 - 2026-12-16

### Fixed

* A deploy no longer fails when an image download stalls once: the pull is tried again.
## 1.24.0 - 2026-12-10 — Deploys leave sibling services alone
A deploy now rolls only the service you deploy, so another service in the same Compose project can no longer fail it.


### Fixed

* A deploy now touches only the deployed service: it no longer pulls, creates or starts the other services of the Compose project, including its depends_on dependencies, so a missing sibling image no longer fails it.
## 1.23.0 - 2026-12-01
A deploy from GitHub Actions now gets a short-lived token for the one image and service it deploys, never the server's secret. When an image name matches more than one service, the token request or deploy fails instead of picking one.

### Security

* POST /auth/token returns a 30-minute deploy token bound to one image repository and Compose service instead of ROLLHOOK_SECRET, and a deploy whose image_tag names another repository than the running container is refused.
* An image name that matches more than one repository or Compose service is no longer resolved by picking one: POST /auth/token answers 409 and a deploy fails; pass project and service to choose.
* The API reference page at /openapi loads one pinned, integrity-checked script under a Content Security Policy.
# [1.22.0](https://github.com/jkrumm/rollhook/compare/v1.21.1...v1.22.0) (2026-11-18)


### Bug Fixes

* **deps:** override fast-uri to 3.1.9 ([aeb7333](https://github.com/jkrumm/rollhook/commit/aeb7333611ebe15b676ce570e9a22ad83fc6c098))
* **deps:** override transitive packages past their high advisories ([36f41b4](https://github.com/jkrumm/rollhook/commit/36f41b449a203a6724c09d8e6ebe8e964f36459c))
* **factory:** settle project.yaml findings ([290df17](https://github.com/jkrumm/rollhook/commit/290df17e88003330c446c6785b82fc242a92bdc9))


### Features

* **otlp:** send service.namespace, service.version and deployment.environment.name ([52cb0ef](https://github.com/jkrumm/rollhook/commit/52cb0efeaa13c8dba30d5e789fceb5d9ec0ba480))
## [1.21.1](https://github.com/jkrumm/rollhook/compare/v1.21.0...v1.21.1) (2026-11-15)


### Bug Fixes

* **rollout:** wait before draining old containers so the proxy routes to the new ones first ([b394ffe](https://github.com/jkrumm/rollhook/commit/b394ffeb323b6839772ea5110d65f11ecf78c1a0))
* **validate:** load the app's .env so required compose variables resolve ([0a411b6](https://github.com/jkrumm/rollhook/commit/0a411b6ce3f975ff8788cc43838cb9c916c18bc0))
# [1.21.0](https://github.com/jkrumm/rollhook/compare/v1.20.1...v1.21.0) (2026-11-09)


### Bug Fixes

* bump basalt-ui to 2.29.0 and regenerate token emits ([fc32213](https://github.com/jkrumm/rollhook/commit/fc32213b332f5612065b85dbd258bbcda9ec2cc5))
* bump golangci-lint to v2.15.0 for Go 1.26 ([f94911b](https://github.com/jkrumm/rollhook/commit/f94911bc3470690d433e11993e6c2102498d874d))
* bump orval to 8.46.0 and regenerate API client ([45f1240](https://github.com/jkrumm/rollhook/commit/45f12402a7ceeffd930888abb08b8161b7330139))
* bump patch and minor JS dependencies ([768ba83](https://github.com/jkrumm/rollhook/commit/768ba8308695401c3d028a1229c376741da790f1))
* **dashboard:** drop reassigned locals in log streaming effect ([2ea5447](https://github.com/jkrumm/rollhook/commit/2ea544738513e062dfc97ae9670ef98ec85b951d))
* **dashboard:** hide [DONE] sentinel, stop log refetch flicker, compare full dates ([c68b085](https://github.com/jkrumm/rollhook/commit/c68b0852e747f6f5b502ab90d77756262b8c3903))
* **db:** mark queued jobs failed on restart ([01443a5](https://github.com/jkrumm/rollhook/commit/01443a50742dfeb9e10d3f569b7df63357d63655))
* **docker:** persist data in /data, document socket group_add, per-arch CLI, Go 1.27 ([bff2a60](https://github.com/jkrumm/rollhook/commit/bff2a60eccbeea8101ca91146770a0e3d99634c5))
* **jobs:** roll back partial rollouts, isolate compose env, parallel health wait ([72a207a](https://github.com/jkrumm/rollhook/commit/72a207a505ef12701ea5977351fb4d2dbad3cf3b))
* move Go toolchain to 1.26 ([6c12f5e](https://github.com/jkrumm/rollhook/commit/6c12f5e18d2303a421c4e3d5e300f9f51130b23c))
* **notifier:** bound notification sends and drain them on shutdown ([84ceb93](https://github.com/jkrumm/rollhook/commit/84ceb9332188794988c6adf123c142e1a5c96ecd))
* **notifier:** make ntfy deploy messages readable ([508721e](https://github.com/jkrumm/rollhook/commit/508721e0884b8147d1e1520bc8adc2a82ff7454a))
* **registry:** count failed zot starts as crashes, drop duplicate defaults, shorten chart ticks ([3c2b5db](https://github.com/jkrumm/rollhook/commit/3c2b5db99b0827cf08d188e1dd790fd15bf33ac2))
* **registry:** give up on crash-looping zot, drain long log lines, dedupe token validation ([6fff56d](https://github.com/jkrumm/rollhook/commit/6fff56d72e41d8fc1f083c061bf89d1233331792))
* replace deprecated ReverseProxy Director in registry proxy ([b629ff0](https://github.com/jkrumm/rollhook/commit/b629ff09ff049318fe1000d453352687a8993dfe))
* upgrade commitlint to 21.2.4 ([e3f853e](https://github.com/jkrumm/rollhook/commit/e3f853ebed69cbbe8c31742ab9ee6f0a62286891))
* upgrade dashboard to Vite 8 and @vitejs/plugin-react 6 ([ef5648c](https://github.com/jkrumm/rollhook/commit/ef5648c97b56a9704952ac719c58daffa07b90ba))
* upgrade lucide-react to 1.66.0 ([c9af502](https://github.com/jkrumm/rollhook/commit/c9af502f31da93d6730564eabcd63de2dd774b68))
* upgrade marketing site to Astro 7 ([28cc89b](https://github.com/jkrumm/rollhook/commit/28cc89b58813201c0ab417290545dcdbcbe9add8))
* upgrade modernc sqlite and golang.org/x dependencies ([3462fc5](https://github.com/jkrumm/rollhook/commit/3462fc5af098c4a3325abea09b6b65560b916de2))
* upgrade remaining Go module dependencies ([962f0fc](https://github.com/jkrumm/rollhook/commit/962f0fce441f7bf05ea796bc88ef25161678db12))
* upgrade TypeScript to 6.0.3 ([f14526a](https://github.com/jkrumm/rollhook/commit/f14526a64deb3e47889345f8477be2b312319961))
* upgrade vitest to 5.0.5 for the e2e suite ([25bccec](https://github.com/jkrumm/rollhook/commit/25bccec064d952bf7e7b459ab4b97d9f2c489205))


### Features

* bump basalt-ui to 2.11.1 ([17f5cc3](https://github.com/jkrumm/rollhook/commit/17f5cc361cec93d940324ce71e4a2098ac55477a))
* bump basalt-ui to 2.9.0 ([9861ffa](https://github.com/jkrumm/rollhook/commit/9861ffa93d36911b90b6d16282073fdd331f8402))
* **notifier:** native ntfy sender for deploy notices ([c33f8fa](https://github.com/jkrumm/rollhook/commit/c33f8fae6f431bf3580a825a3213054bbb8e9d8d))
## [1.20.1](https://github.com/jkrumm/rollhook/compare/v1.20.0...v1.20.1) (2026-10-15)


### Bug Fixes

* configure the API client before any child can fetch ([30422ba](https://github.com/jkrumm/rollhook/commit/30422bad8d193928fca553c2b0a105a9f8274094))
* configure the demo session through the same path and harden the session test ([93dd4b9](https://github.com/jkrumm/rollhook/commit/93dd4b9b988b51d9f17937b6d80fc11601cf0600))
* match Headers trimming in the session test ([d3cdcc4](https://github.com/jkrumm/rollhook/commit/d3cdcc4251dc7574d29d343660817d605feeafc7))
# [1.20.0](https://github.com/jkrumm/rollhook/compare/v1.19.1...v1.20.0) (2026-10-15)


### Bug Fixes

* **deps:** pin direct deps to exact versions, typescript beta→5.9.3 ([3b1e4d3](https://github.com/jkrumm/rollhook/commit/3b1e4d349199c614a1c97073b34ec02682b3d144))
* drop regenerated demo data and derive tokens:check from tokens ([a6f576b](https://github.com/jkrumm/rollhook/commit/a6f576b8c56466eb628af76c88bdbfd8e350c960))
* **e2e:** bump traefik to v3.6 and move mock-oidc off host port 8080 ([4609808](https://github.com/jkrumm/rollhook/commit/4609808062ff38071fa18a2a9a7241b61817bc8e))
* **e2e:** rename e2e test script to dodge check's 180s cap ([b11569f](https://github.com/jkrumm/rollhook/commit/b11569fc153303aaea661cd151077e59fbc3459f))
* **e2e:** update stale localhost:8080 comment to 18080 ([d43dbb2](https://github.com/jkrumm/rollhook/commit/d43dbb27edabd60d507896c52e530da2b9a68645))


### Features

* bump basalt-ui to 2.8.0 and emit dashboard tokens via tokens:css ([38c4cd7](https://github.com/jkrumm/rollhook/commit/38c4cd79b645e3fe755d0f5e57eef924fa40d1c1))
* migrate both apps to basalt-ui 1.19.1 framework-free tokens ([f2c078b](https://github.com/jkrumm/rollhook/commit/f2c078bf70badbd9f3e1c83ee70fcf9a5943b708))
* upgrade basalt-ui to 1.20.0 and gate the token layer in CI ([dfd83a8](https://github.com/jkrumm/rollhook/commit/dfd83a82d5efb3e35ff9a5fd97f5c5217ce0c20a)), closes [#27272a](https://github.com/jkrumm/rollhook/issues/27272a)
* upgrade basalt-ui to 1.21.0 and retire both blanket exemptions ([0fcc161](https://github.com/jkrumm/rollhook/commit/0fcc161f5acbf8343703cc825bf3866fa3647e09))


### Reverts

* Revert "fix(e2e): rename e2e test script to dodge check's 180s cap" ([ecec910](https://github.com/jkrumm/rollhook/commit/ecec910ff24545d577a61a348e620ffffb0aa815))
## [1.19.1](https://github.com/jkrumm/rollhook/compare/v1.19.0...v1.19.1) (2026-07-31)


### Bug Fixes

* **health:** keep container HEALTHCHECK on liveness, not Docker readiness ([cfa783f](https://github.com/jkrumm/rollhook/commit/cfa783f4c4fe3b672dcc4b126534caef1b40eada))
# [1.19.0](https://github.com/jkrumm/rollhook/compare/v1.18.0...v1.19.0) (2026-07-31)


### Features

* **health:** report Docker daemon reachability ([58c1160](https://github.com/jkrumm/rollhook/commit/58c11603a4136e1e5b8e4b71e72a8d17a78e28a9))
# [1.18.0](https://github.com/jkrumm/rollhook/compare/v1.17.0...v1.18.0) (2026-07-16)


### Features

* **retention:** bound registry, image, and log disk growth ([7880aa5](https://github.com/jkrumm/rollhook/commit/7880aa5772cdeedb65b0e1f92478e491890ee073))
# [1.17.0](https://github.com/jkrumm/rollhook/compare/v1.16.0...v1.17.0) (2026-05-18)


### Features

* **notifier:** native Slack + OTLP deploy-marker notifications ([a36d150](https://github.com/jkrumm/rollhook/commit/a36d15029130d57967c9049ec1864e7a5a864e16)), closes [#15](https://github.com/jkrumm/rollhook/issues/15)
# [1.16.0](https://github.com/jkrumm/rollhook/compare/v1.15.0...v1.16.0) (2026-05-06)


### Features

* **docker:** inject auth for self-hosted external registry ([dc2b695](https://github.com/jkrumm/rollhook/commit/dc2b69506b75454b8e6b6df5edb28ee14b9bbf3d))
# [1.15.0](https://github.com/jkrumm/rollhook/compare/v1.14.0...v1.15.0) (2026-03-17)


### Features

* **api:** return secret from /auth/token, restrict OIDC to token exchange ([701c7d7](https://github.com/jkrumm/rollhook/commit/701c7d7ddd576a30d45c334e70841a8d2f8ce5d4))
# [1.14.0](https://github.com/jkrumm/rollhook/compare/v1.13.0...v1.14.0) (2026-03-17)


### Features

* **deploy:** push marketing to GHCR, deploy via image_tag ([44ef669](https://github.com/jkrumm/rollhook/commit/44ef669039ee30a6f1aaa08d7f1eacd5e4e8d97a))
# [1.13.0](https://github.com/jkrumm/rollhook/compare/v1.12.0...v1.13.0) (2026-03-17)


### Features

* **dashboard:** serve SPA from Go server ([5335b8a](https://github.com/jkrumm/rollhook/commit/5335b8a236794b45b03ad67d10bb7fe8650aadeb))
# [1.12.0](https://github.com/jkrumm/rollhook/compare/v1.11.0...v1.12.0) (2026-03-17)


### Features

* **dashboard:** serve SPA from Go server ([d573888](https://github.com/jkrumm/rollhook/commit/d573888cb528e260d4a8aaf247f84e74a884994a))
# [1.11.0](https://github.com/jkrumm/rollhook/compare/v1.10.0...v1.11.0) (2026-03-17)


### Features

* **dashboard:** serve SPA from Go server ([e486a71](https://github.com/jkrumm/rollhook/commit/e486a7143751fd64de07271164b50b2bdad48751))
# [1.10.0](https://github.com/jkrumm/rollhook/compare/v1.9.0...v1.10.0) (2026-03-17)


### Features

* **dashboard:** serve SPA from Go server ([eea6ade](https://github.com/jkrumm/rollhook/commit/eea6adeea27dddb30a56601efc8d7309e636c40f))
# [1.9.0](https://github.com/jkrumm/rollhook/compare/v1.8.1...v1.9.0) (2026-03-17)


### Features

* **api:** add POST /auth/token for OIDC registry credential exchange ([d8c2a2d](https://github.com/jkrumm/rollhook/commit/d8c2a2d8fcf3c0be42ef567f907c56a2e73644da))
## [1.8.1](https://github.com/jkrumm/rollhook/compare/v1.8.0...v1.8.1) (2026-03-16)


### Bug Fixes

* **release:** correct Dockerfile path in docker build step ([fdeb50f](https://github.com/jkrumm/rollhook/commit/fdeb50fb5add2a46e20dd5beb8f70b4ab9a6999a))
# [1.8.0](https://github.com/jkrumm/rollhook/compare/v1.7.0...v1.8.0) (2026-03-16)


### Bug Fixes

* address CodeRabbit review findings ([cd58df4](https://github.com/jkrumm/rollhook/commit/cd58df4bf6a58453c2f7b84b5d74b35dba04a6f2))
* **coderabbit:** address all critical review findings ([1a84af3](https://github.com/jkrumm/rollhook/commit/1a84af392dade9796f2edbf2fcbfa1fe4048f3c9))
* **dashboard:** handle responsive layout on narrow viewports ([d47bf2c](https://github.com/jkrumm/rollhook/commit/d47bf2cc0c53f884513214f32246a976b73cefd8))
* **dev:** align demo:export token with dev server and auto-run on startup ([519f0d5](https://github.com/jkrumm/rollhook/commit/519f0d5a1fc973e302d31ea6e50c7f29f91b370c))
* **dev:** restore demo data and drop harmful dev:demo script ([e129eed](https://github.com/jkrumm/rollhook/commit/e129eedadbc28e681d3aa50b29c4af32fb7e1b6c))
* **docs:** update README, compose.yml, and mock-oidc for OIDC rollout ([443456a](https://github.com/jkrumm/rollhook/commit/443456a960f5617423349881bbfc4f2ec3b332a1))
* **examples:** replace stale bun healthcheck with curl ([a3b5224](https://github.com/jkrumm/rollhook/commit/a3b5224182bae7c3f3c3ab1c95ad9486e0727ade))
* **oidc:** address CodeRabbit follow-up findings ([c64c7c6](https://github.com/jkrumm/rollhook/commit/c64c7c6c5919798deb5f868e03d0cb9a5a05c2fb))
* **registry:** drop stream-json output format (requires --verbose) ([60b732a](https://github.com/jkrumm/rollhook/commit/60b732a279a350ef2f8169488e70b8b03b160e76))
* **registry:** fix RALPH runner hanging with empty log ([a1bbdc9](https://github.com/jkrumm/rollhook/commit/a1bbdc9f42b07dd0a254de8e82061012c02728d6))
* **registry:** resolve E2E test failures with Zot docker2s2 compat and auth fixes ([1b0c41d](https://github.com/jkrumm/rollhook/commit/1b0c41d50e14afbd5cc812b5b0015847aaa45f37))
* **registry:** use stream-json+verbose for realtime stdout flushing ([e043186](https://github.com/jkrumm/rollhook/commit/e0431861ced86888ab33cd8cf7301cc66a990400))
* remove WriteTimeout and upgrade Go to 1.24.13 ([6a7b079](https://github.com/jkrumm/rollhook/commit/6a7b079cb2527b0407e37d617d12b96cb323c335))
* resolve CodeRabbit findings for error handling and context cancellation ([d392040](https://github.com/jkrumm/rollhook/commit/d3920403396d40cff0d083dd6daf1391b4c6c9eb))
* **rollout:** log each docker compose output line separately ([2a415d6](https://github.com/jkrumm/rollhook/commit/2a415d662d3e581472ab5c46beed0743b7f9643e))


### Features

* **auth:** implement GitHub Actions OIDC for RollHook deploys ([c8c8cd1](https://github.com/jkrumm/rollhook/commit/c8c8cd191ce5209f26e9ea5bebd33ca95dd92428))
* **auth:** replace dual-token model with single ROLLHOOK_SECRET + startup validation ([5acda13](https://github.com/jkrumm/rollhook/commit/5acda13dc582cb87d75ade4aaf81a518125ac8e6))
* **dashboard,ui:** add RollHook dashboard with shared UI component library ([3a4d027](https://github.com/jkrumm/rollhook/commit/3a4d027ae9c3fb297d03788cb7c640adcf43101c))
* **dashboard:** add orval API client generation from Go OpenAPI spec ([7d9a7f2](https://github.com/jkrumm/rollhook/commit/7d9a7f29f95dc4d1b9f05103f5456a72df9d545b))
* **dev:** add dev:server script for local Go development ([b5f008a](https://github.com/jkrumm/rollhook/commit/b5f008a35a25df6ad5de57f4d12a1e08c304d3bb))
* **go-rewrite:** add 10-group RALPH loop for Go server migration ([6e847cd](https://github.com/jkrumm/rollhook/commit/6e847cd275119ba0b6ec8cd3c7b8bce415b29300))
* **logging:** reduce noise and add stale job cleanup ([1f0d911](https://github.com/jkrumm/rollhook/commit/1f0d9117bbdb742d1c18b1d160da3705556c9c93))
* **marketing:** upgrade to Astro 6 with native Fonts API ([2ee0422](https://github.com/jkrumm/rollhook/commit/2ee0422de6f06c1a1cd92fbc35e051bd86a8a6f8))
* **registry:** add OCI reverse proxy and migrate E2E off registry:2 ([863cc98](https://github.com/jkrumm/rollhook/commit/863cc98e05f5c34515a09e6dcc574e3d13679d6f))
* **registry:** add Zot binary to Docker image and process manager ([0d2f5ce](https://github.com/jkrumm/rollhook/commit/0d2f5cef11665576fc8a33c199be7d1b003fe4d4))
* **release:** publish server image to ghcr.io ([e7273a1](https://github.com/jkrumm/rollhook/commit/e7273a117674c0fd9580cff4ba8e85204833166c))
* **server:** add auth middleware, huma OpenAPI 3.1, and Scalar docs ([14e5515](https://github.com/jkrumm/rollhook/commit/14e5515b2146fd36e5917532b5b77135709dcbd8))
* **server:** add job queue, service discovery, and compose validation ([15b084a](https://github.com/jkrumm/rollhook/commit/15b084a6a5e24052325e02ef66173ed22db43757))
* **server:** add SQLite persistence layer and job CRUD ([78ee266](https://github.com/jkrumm/rollhook/commit/78ee26668cd86cd40dc08f7c99491bc2a72118ac))
* **server:** add Zot process manager and streaming OCI proxy ([0fba52f](https://github.com/jkrumm/rollhook/commit/0fba52f1be7ce91d2e3d10de9011a6a6f08dc4e5))
* **server:** implement full Go HTTP API surface and wire all components ([8bb0ba7](https://github.com/jkrumm/rollhook/commit/8bb0ba70a7a3e7ec64d450a0bb9d3c81b98f3aaa))
* **server:** implement pull, rolling deploy, and notification pipeline ([df69e36](https://github.com/jkrumm/rollhook/commit/df69e36fe67e176d94da40f8807519110d4bbc7d))
* **server:** initialize Go module and project skeleton ([43e6f65](https://github.com/jkrumm/rollhook/commit/43e6f651d0ce5ad72bcbb451118652fcbbd29c88))
* **server:** initialize Go module and project skeleton ([9222e71](https://github.com/jkrumm/rollhook/commit/9222e71e52905481733f0a55466630f399662fde))
* **server:** replace hand-rolled Docker HTTP layer with official Go SDK ([43a49f0](https://github.com/jkrumm/rollhook/commit/43a49f0e6dddc134a9ce0f209c0bf06053a3f8d2)), closes [hi#signal](https://github.com/hi/issues/signal)
* **validate:** enforce deployment validation rules + expand E2E coverage ([7a1786e](https://github.com/jkrumm/rollhook/commit/7a1786e1341147d41e68ccd683eb6094b4b42a40))
# [1.7.0](https://github.com/jkrumm/rollhook/compare/v1.6.0...v1.7.0) (2026-03-01)


### Bug Fixes

* **deploy:** fix critical bugs in rolling deploy, harden Docker adapter ([c5d6d0a](https://github.com/jkrumm/rollhook/commit/c5d6d0a019f8af96e19a0debd50f6bd94225ad53)), closes [hi#level](https://github.com/hi/issues/level)
* **e2e:** update tests for stateless app derivation from image tag ([30e979d](https://github.com/jkrumm/rollhook/commit/30e979d469db7382bf24a29168e852486ba3dd20))
* **review:** address all CodeRabbit review findings ([8913aa2](https://github.com/jkrumm/rollhook/commit/8913aa28d2df53019158916a2f81e6f48f00789e))


### Features

* **deploy:** replace docker-rollout with TypeScript rolling deploy via Docker API ([4aed7be](https://github.com/jkrumm/rollhook/commit/4aed7bed21f44710b0dcffffd99219a7034c7e61))
* **e2e,examples:** containerize RollHook in E2E, add production reference stacks ([d498ce4](https://github.com/jkrumm/rollhook/commit/d498ce4a315c46d4d1872765a36033abb48eec1b))
# [1.6.0](https://github.com/jkrumm/rollhook/compare/v1.5.1...v1.6.0) (2026-02-28)


### Features

* derive app from image_tag, remove :app from deploy route ([3621aad](https://github.com/jkrumm/rollhook/commit/3621aad73481a79e515dacc591e5a7e61ea13523))
## [1.5.1](https://github.com/jkrumm/rollhook/compare/v1.5.0...v1.5.1) (2026-02-28)


### Bug Fixes

* **docs:** add app input to rollhook-action example, clarify default ([8dca5f9](https://github.com/jkrumm/rollhook/commit/8dca5f98a15f8a4bbc1c1ae104896c21a43bca45))
# [1.5.0](https://github.com/jkrumm/rollhook/compare/v1.4.2...v1.5.0) (2026-02-28)


### Features

* stateless discovery, improved E2E and auth ([b12777f](https://github.com/jkrumm/rollhook/commit/b12777fd717ebf08ed8df2e5adb98674cf7c783d))
## [1.4.2](https://github.com/jkrumm/rollhook/compare/v1.4.1...v1.4.2) (2026-02-28)


### Bug Fixes

* **ci:** pass admin_token to rollhook-action for job polling ([9676173](https://github.com/jkrumm/rollhook/commit/96761734e2464d8505e8ec5fb2e80e943d2da63b))
## [1.4.1](https://github.com/jkrumm/rollhook/compare/v1.4.0...v1.4.1) (2026-02-28)


### Bug Fixes

* **ci:** show response body on failed deploy webhook curl ([569f3cc](https://github.com/jkrumm/rollhook/commit/569f3cc2b09dea7e9827fd5f87180d4e21c58bdf))
* **infra:** add NETWORKS=1 and registry credential mount to socket proxy reference ([386cddd](https://github.com/jkrumm/rollhook/commit/386cddd5340a470813df7912ce28fce5a9697507))
# [1.4.0](https://github.com/jkrumm/rollhook/compare/v1.3.0...v1.4.0) (2026-02-27)


### Features

* **ci:** deploy marketing site to VPS via RollHook after release ([900c0f2](https://github.com/jkrumm/rollhook/commit/900c0f2d529d70f28ae03a2f6ca42d133dd4a5cc))
* **e2e:** comprehensive test suite with server stability fixes ([5c2e6e1](https://github.com/jkrumm/rollhook/commit/5c2e6e1ee494b31b4387ca69a488f4918000c140))
* **marketing:** implement comprehensive SEO improvements ([505dd7d](https://github.com/jkrumm/rollhook/commit/505dd7d816a1c1e83bdd69785488fda1c6f34f05)), closes [#1e1f25](https://github.com/jkrumm/rollhook/issues/1e1f25)


### Performance Improvements

* **marketing:** compress og.png 1.5MB → 504KB via pngquant ([5eedec9](https://github.com/jkrumm/rollhook/commit/5eedec9a87a7b55e0311a52b183eeebb4ab1905e))
# [1.3.0](https://github.com/jkrumm/rollhook/compare/v1.2.0...v1.3.0) (2026-02-27)


### Bug Fixes

* **e2e:** use async deploy in zero-downtime test ([67dba14](https://github.com/jkrumm/rollhook/commit/67dba142bc6e11be1b446eb338970dcc5882f19d))
* **examples:** replace direct docker.sock mount with read-only socket proxy for Traefik ([ff90437](https://github.com/jkrumm/rollhook/commit/ff904374cfdc7b786735ea498a5385ea738b65b6))
* **executor:** avoid Bun spawn ENOENT by mutating process.env for IMAGE_TAG ([1e39597](https://github.com/jkrumm/rollhook/commit/1e39597731b86d91d8da63e2dffd3abe597b31e9))
* **executor:** warm up posix_spawn to prevent ENOENT on first docker rollout ([70415d3](https://github.com/jkrumm/rollhook/commit/70415d3ddeb0e79b19b3995e56b7b87ab41f197f))
* import order and HTML tag in test/marketing files ([9a0878d](https://github.com/jkrumm/rollhook/commit/9a0878d86041bec81323aa815b96f2b44d55f5a4))
* **lint:** pin @antfu/eslint-config and treat bun:* as builtins ([efdd18c](https://github.com/jkrumm/rollhook/commit/efdd18c0b3ce199979ce439f993be088c5f4c222))


### Features

* bundle docker-compose, expose version in /health endpoint ([d50ed7d](https://github.com/jkrumm/rollhook/commit/d50ed7d1e00893f67a6da535ba20c02fcb963aca))
# [1.2.0](https://github.com/jkrumm/rollhook/compare/v1.1.1...v1.2.0) (2026-02-26)


### Bug Fixes

* **ci:** add explicit OCI url label to Docker images ([dfe0ef1](https://github.com/jkrumm/rollhook/commit/dfe0ef13a47085cf75fe638e026c206a8c605854))


### Features

* **deploy:** make deployment endpoint synchronous by default ([d65ee09](https://github.com/jkrumm/rollhook/commit/d65ee090520faa1ae9076921b11f47233062d501))
* **jobs:** add timestamps to logs and queued deployment entry ([7b0fefa](https://github.com/jkrumm/rollhook/commit/7b0fefae3ad1e2a5b9c390211a2ac7581cfbd9ab))
* **marketing:** sharpen brand voice and redesign homepage ([80ef7f3](https://github.com/jkrumm/rollhook/commit/80ef7f3a1e157ed234d3f0d58bb97bba156e1a47))
## [1.1.1](https://github.com/jkrumm/rollhook/compare/v1.1.0...v1.1.1) (2026-02-26)


### Bug Fixes

* **docker:** run bun install in runner stage to fix broken symlinks ([37efe65](https://github.com/jkrumm/rollhook/commit/37efe65e7ec1f09d510fcc7c56e304b23911a76f))
# [1.1.0](https://github.com/jkrumm/rollhook/compare/v1.0.8...v1.1.0) (2026-02-26)


### Features

* **registry:** persist config changes to rollhook.config.yaml ([d76ce71](https://github.com/jkrumm/rollhook/commit/d76ce71fedf21a603bed6fbbc1cbf0be0a365d65))
## [1.0.8](https://github.com/jkrumm/rollhook/compare/v1.0.7...v1.0.8) (2026-02-25)


### Bug Fixes

* **ci:** drop --new-bundle-format flag, keep --tlog-upload=false for cosign v3 ([6173089](https://github.com/jkrumm/rollhook/commit/617308957b807a8547472acaa688103e4e10b21b))
## [1.0.7](https://github.com/jkrumm/rollhook/compare/v1.0.6...v1.0.7) (2026-02-25)


### Bug Fixes

* **ci:** add --tlog-upload=false for cosign v3 Zot-compatible signing ([f33fd0a](https://github.com/jkrumm/rollhook/commit/f33fd0a180b11900da4f247e24d2f21b7a9bdd99))
## [1.0.6](https://github.com/jkrumm/rollhook/compare/v1.0.5...v1.0.6) (2026-02-25)


### Bug Fixes

* **ci:** use old cosign bundle format for Zot compatibility ([ab80efb](https://github.com/jkrumm/rollhook/commit/ab80efbf27e5cb8d4af3573c7c4a08a49ef4d332))
## [1.0.5](https://github.com/jkrumm/rollhook/compare/v1.0.4...v1.0.5) (2026-02-25)


### Bug Fixes

* **ci:** pin cosign-installer to v4.0.0 SHA ([0c42614](https://github.com/jkrumm/rollhook/commit/0c4261470a612f362dd3b22a550370e43ff80a7b))
## [1.0.4](https://github.com/jkrumm/rollhook/compare/v1.0.3...v1.0.4) (2026-02-25)


### Bug Fixes

* **docker:** skip lifecycle scripts during bun install ([1b81b35](https://github.com/jkrumm/rollhook/commit/1b81b351fc975a903f263d40de05a3bd71bf9802))
## [1.0.3](https://github.com/jkrumm/rollhook/compare/v1.0.2...v1.0.3) (2026-02-25)


### Bug Fixes

* **rollout:** resolve docker binary path at module load via Bun.which ([0a79143](https://github.com/jkrumm/rollhook/commit/0a79143a480b62d64d669c7097defaf2199c83d9))
## [1.0.2](https://github.com/jkrumm/rollhook/compare/v1.0.1...v1.0.2) (2026-02-25)


### Bug Fixes

* **docker:** exclude e2e dir but keep e2e/package.json for bun workspace ([baa4b4a](https://github.com/jkrumm/rollhook/commit/baa4b4a249a2dc53fc077312933c2da750f701ee))
## [1.0.1](https://github.com/jkrumm/rollhook/compare/v1.0.0...v1.0.1) (2026-02-25)


### Bug Fixes

* **docker:** copy all workspace package.json files to satisfy bun workspace resolution ([7435509](https://github.com/jkrumm/rollhook/commit/7435509a14d55d456632cf31554f3e25f415d988))
# 1.0.0 (2026-02-25)


### Bug Fixes

* **ci:** disable commitlint body-max-line-length for semantic-release compatibility ([46130a6](https://github.com/jkrumm/rollhook/commit/46130a6be15c40196d950262883f6719eac53a62))
* **ci:** pin vite@6 in web app to fix typecheck, add E2E log artifact on failure ([2096722](https://github.com/jkrumm/rollhook/commit/20967224996999187874fb07511c6b207a80b97b))
* **ci:** track bun.lock + fix docker-rollout download URL ([595d208](https://github.com/jkrumm/rollhook/commit/595d20851a41c08f237d2cee90c9562f82337664))
* **e2e:** fix three root causes blocking test suite ([06014f6](https://github.com/jkrumm/rollhook/commit/06014f661b55fb40a3b0e52eb3410ff19b01b813))
* **executor:** ensure loadConfig errors mark jobs as failed ([f5db01a](https://github.com/jkrumm/rollhook/commit/f5db01a99012e597c47efd478509f094c5c2516b))
* **release:** use Node LTS + npm for semantic-release (requires Node 22.14+) ([6a9d5f3](https://github.com/jkrumm/rollhook/commit/6a9d5f3ca0feb3a9c1e06994be5e665812d31a1f))
* resolve Vite HMR port conflict in web app ([9c0998a](https://github.com/jkrumm/rollhook/commit/9c0998a89d90be98f98446b7fc113129d256d1ab))
* **test:** reduce container proliferation and fix E2E test failures ([c96278b](https://github.com/jkrumm/rollhook/commit/c96278b6f159354fa6be239be1ee25ab9fc7fe4b))


### Features

* **api:** set up Eden Treaty isomorphic client with file-based store ([ee661e6](https://github.com/jkrumm/rollhook/commit/ee661e6b0b0e7974b8fd8ebd7d1d7321b3ba2e66))
* **apps/web:** scaffold Astro marketing site with basalt-ui ([1daac56](https://github.com/jkrumm/rollhook/commit/1daac56f88be228891192155367e9c50ed077aaa))
* **config:** move Pushover credentials to environment variables ([5517a1f](https://github.com/jkrumm/rollhook/commit/5517a1fbd8646ad84658eb627322e59dfcd8a6cd))
* implement single-server architecture on port 7700 ([d54292c](https://github.com/jkrumm/rollhook/commit/d54292cbcabe2bc4b8445900fd77751686b1d855))
* pivot to webhook-driven deployment orchestrator ([25f5bb2](https://github.com/jkrumm/rollhook/commit/25f5bb27697102339ce32beaa5cadf30d1701c46))
* **rollhook:** implement core deployment orchestrator with path aliases ([71ff781](https://github.com/jkrumm/rollhook/commit/71ff7810ced846f0d3febb7ed319f02e475597f9))
* **web:** add Astro marketing site with basalt-ui ([8224303](https://github.com/jkrumm/rollhook/commit/8224303abb390e980ac1c3042f1a92881f4fd8dd))
