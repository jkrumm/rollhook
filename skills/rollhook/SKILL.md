---
name: rollhook
description: Deploy a Docker Compose app without downtime on one Linux host with a proxy and healthchecks. docker compose up -d drops requests, so RollHook starts the new container beside the old one and switches once it is healthy. The first command is `rollhook ship <name> --dry-run`, which changes nothing. Use to set up a repository for it, deploy, check, debug a failed deploy or roll back. Not for several hosts, scale to zero, builds on the server or managed databases. Use also when a repository or server uses RollHook, the rollhook CLI or jkrumm/rollhook-action.
---

# RollHook

RollHook runs next to Docker Compose apps on one host. `rollhook ship <name>` builds an image, pushes it into the host's Docker
and deploys it: the new container starts beside the old one, and the old one is removed when the new one is healthy. Docs:
https://rollhook.com/llms.txt (each page also as `/docs/<page>.md`).

Use this skill to set up a repository, ship a version, check what runs, debug a failed deploy or roll back.

## Set up a repository

`rollhook.example.com`, `my-api` and `myorg/my-api` below are placeholders: never write them into the repository. Take the
repository from `git remote`, and the server from `ROLLHOOK_URL` or an existing workflow. Ask the human once, in one message, for
what is left: the address of the RollHook server, the domain of the app, and whether RollHook already runs. If it does not, give
them the commands of https://rollhook.com/docs/quickstart.md, step 1.

Install the CLI if `rollhook version` fails: `curl -fsSL https://rollhook.com/install.sh | sh` (to `~/.local/bin`).

Steps only the human can do, so list them for them: DNS names, installing RollHook on the server, placing the compose file in
the server's apps directory (often `/srv/rollhook/apps/my-api/`), and minting a token on the server with
`docker compose exec rollhook rollhook token create --scope read|operate|push --ttl 720h`.

1. Write the compose file. Every item is required unless marked:
   - service `image: rollhook.example.com/my-api:latest` (RollHook sets the tag on each deploy)
   - `healthcheck` in the compose file itself, testing a real endpoint with a tool the image contains
   - label `rollhook.allowed_repos=myorg/my-api` (the GitHub repository)
   - optional label `rollhook.allowed_refs`, full refs; default `refs/heads/main,refs/heads/master`
   - no `ports` and no `container_name`; reach it through the proxy network (`networks: [proxy]`, `external: true`)
   - proxy labels for HTTP services; workers need only the healthcheck
2. Make the app handle `SIGTERM`: answer `503` on `/health`, wait about 3 s, finish open requests, exit.
3. Run `rollhook validate compose.yml` until it exits 0. It needs no server.
4. For GitHub, set the repository variable `ROLLHOOK_URL` (no trailing slash) and add:

```yaml
on:
  push:
    branches: [main]
permissions:
  id-token: write
  contents: read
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

The action needs no secret. Build on a runner with the server's CPU architecture. An image in another registry is passed as
`image_tag`; the server pulls it without credentials, so it must be public.

Without GitHub, `rollhook ship my-api` with a push token does the same from any CI, script or git hook:
https://rollhook.com/docs/ship.md

## Ship and check

The client reads `ROLLHOOK_URL` and `ROLLHOOK_TOKEN` from the environment. `rollhook <verb> --help` lists flags and JSON fields.
`rollhook doctor` says whether the server and services are fine.

```bash
rollhook ship my-api --dry-run   # checks Docker, token, compose file and server; changes nothing
rollhook ship my-api             # build, push, deploy, follow; exit 0 when live; needs a push token
rollhook ship my-api -- -f docker/Dockerfile --build-arg KEY=value   # flags after -- go to docker build
rollhook ship my-api --image my-api:dev   # an image that is already built
rollhook verify my-api --sha "$(git rev-parse HEAD)" --wait   # is this commit live, for a deploy CI runs
```

Commit first: the tag is the commit, which `verify --sha` compares, and a dirty tree gets a tag that is no commit. `--clean` refuses a dirty tree. `ship` also sends the commit (sha, first line of the message, author, a link on GitHub or GitLab), which `status` and `jobs` show. `rollhook
deploy <image>` deploys an image already on the server and never pulls. A `docker push` alone deploys nothing. If the image matches several services, add `--project` and `--service`.

## When a deploy failed

Run `rollhook why my-api`. It gives the failure kind, a hint, the end of the job log and the failed container's output. For more,
use `rollhook jobs --service my-api`, `rollhook logs <job-id>` and `rollhook logs <job-id> --container`. The old containers keep
serving after a failed deploy, except as noted for `drain_failed`.

| Kind                  | Fix in                                                                           |
| --------------------- | -------------------------------------------------------------------------------- |
| `unhealthy`, `exited` | code or healthcheck                                                              |
| `health_timeout`      | code or healthcheck; or the server's `ROLLHOOK_HEALTH_TIMEOUT_MS` (default 60 s) |
| `compose_invalid`     | compose file                                                                     |
| `service_not_found`   | compose file in the server's apps directory, or the image name                   |
| `service_ambiguous`   | pass `--project` and `--service`                                                 |
| `image_missing`       | `rollhook ship`, or push the image and deploy                                    |
| `pull_failed`         | image name and tag; a private registry image must be pushed to RollHook          |
| `compose_up_failed`   | read the `[rollout]` log lines; compose file or host                             |
| `docker_unreachable`  | host                                                                             |
| `interrupted`         | deploy again                                                                     |
| `timeout`             | find the hung step in the log, then deploy again                                 |
| `drain_failed`        | new containers serve; a human removes the old one on the host                    |
| `internal`            | report it with the job log                                                       |

## Roll back

`rollhook rollback my-api --wait` returns to the successful version deployed before the running one; `--to <tag>` picks one.
`rollhook status my-api` lists them as `rollback_to`. It needs an `operate` or `push` token. Then fix the code, or the next
push deploys the fault again.

## Exit codes

| Code | Meaning                                   |
| ---- | ----------------------------------------- |
| 0    | ok                                        |
| 1    | failed                                    |
| 2    | usage                                     |
| 3    | not authorised                            |
| 4    | not found                                 |
| 5    | conflict, such as nothing to roll back to |
| 7    | server unreachable                        |
| 8    | rate limited                              |
| 9    | server too old or new                     |
| 10   | still pending                             |

An error is one line on stderr with the next command.

## Do not

- Print, log or commit a token or `ROLLHOOK_SECRET`; use CI secrets or the environment.
- Edit a running container; change the repository or compose file and deploy.
- Publish ports or set `container_name`: a second container could not start.
