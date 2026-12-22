# RollHook

Simple, lightweight, rolling Docker Compose deployments.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/dashboard-dark.webp">
  <img src="docs/assets/dashboard-light.webp" alt="The RollHook dashboard: eight services, the deploy that runs now with its steps, and a failed deploy with its reason and the next command">
</picture>

Push an image and RollHook starts it beside the running container, waits for its healthcheck, then removes the old one. Your server keeps its compose files; your CI gets a live log and a step that fails when the deploy does. RollHook is one 24 MB container with no accounts, no registry and no config file. It runs on one Linux host behind a proxy such as Traefik.

For your agent: read [the RollHook skill](https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md) and set this repository up for RollHook.

**[Quickstart](https://rollhook.com/docs/quickstart)** · [Docs](https://rollhook.com/docs/introduction) · [GitHub Action](https://github.com/jkrumm/rollhook-action) · [Releases](https://github.com/jkrumm/rollhook/releases)

## Two files

A compose file with a healthcheck and one label:

```yaml
services:
  my-api:
    image: rollhook.example.com/my-api:latest # RollHook swaps the tag at each deploy
    healthcheck:
      test: [CMD, curl, -f, http://localhost:3000/health]
    labels:
      - rollhook.allowed_repos=myorg/my-api # the GitHub repository that may deploy it
    networks: [proxy]
```

A workflow with one step and no deploy secret, because GitHub's own token signs the job in:

```yaml
permissions:
  id-token: write
  contents: read
steps:
  - uses: actions/checkout@v4
  - uses: jkrumm/rollhook-action@v1
    with:
      url: ${{ vars.ROLLHOOK_URL }}
      image_name: my-api
```

The [quickstart](https://rollhook.com/docs/quickstart) starts the server and ends in a live first deploy in four steps.

## Command line

```bash
rollhook status                     # what runs: version, state, replicas, last deploy
rollhook deploy <image> --wait      # follow the log, exit 0 when it is live
rollhook why my-api                 # why the last deploy failed, in one answer
rollhook rollback my-api --wait     # back to the newest earlier version on the host
rollhook doctor                     # is production fine? exit 0 yes, 1 no
```

Away from a terminal every command prints JSON, exit codes are fixed, and an error is one line that names the next command. Tokens carry one of three scopes: `read`, `operate` or `push`. [Command line](https://rollhook.com/docs/cli) · [Coding agents](https://rollhook.com/docs/agents)

## What it does not do

RollHook drives one Docker host, builds nothing and manages no databases. It needs write access to the Docker socket. [How it works](https://rollhook.com/docs/how-it-works)

## Develop

`make help` lists the targets and `make check` runs what CI runs. The server is Go (`cmd/`, `internal/`), the dashboard and rollhook.com are in `apps/`, and the docs are [`apps/marketing/src/docs`](apps/marketing/src/docs).

[GPL-3.0](LICENSE)
