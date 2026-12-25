<!-- about:start -->
# RollHook

Rolling zero-downtime Docker Compose deployments.

[![CI](https://github.com/jkrumm/rollhook/actions/workflows/ci.yml/badge.svg)](https://github.com/jkrumm/rollhook/actions/workflows/ci.yml) [![Scan](https://github.com/jkrumm/rollhook/actions/workflows/security.yml/badge.svg)](https://github.com/jkrumm/rollhook/actions/workflows/security.yml) [![Release](https://img.shields.io/github/v/release/jkrumm/rollhook)](https://github.com/jkrumm/rollhook/releases) [![Licence](https://img.shields.io/github/license/jkrumm/rollhook)](https://github.com/jkrumm/rollhook)

[Website](https://rollhook.com) · [GitHub](https://github.com/jkrumm/rollhook)

Built with [Basalt UI](https://basalt-ui.com).
<!-- about:end -->

```bash
rollhook ship my-api
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/dashboard-dark.webp">
  <img src="docs/assets/dashboard-light.webp" alt="The RollHook dashboard: eight services, the deploy that runs now with its steps, and a failed deploy with its reason and the next command">
</picture>

[Open the demo](https://rollhook.com/demo) to try the RollHook dashboard with recorded data.

One command builds your image, pushes it to your own server and starts it beside the running container. The old one is removed when the new one is healthy. Your server keeps its compose files; your CI gets a live log and a step that fails when the deploy does. RollHook is one 24 MB container with no accounts, no registry and no config file. It runs on one Linux host behind a proxy such as Traefik.

Ship from wherever you work: a terminal, a [GitHub workflow without a deploy secret](https://rollhook.com/docs/github-actions), `git ship`, any CI, one API request or a coding agent. [Ways to ship](https://rollhook.com/docs/ship)

## Start

```bash
curl -fsSL https://rollhook.com/install.sh | sh
```

Then follow the [quickstart](https://rollhook.com/docs/quickstart), or give your agent this prompt:

```text
Set this repository up to deploy with RollHook.
Read https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md first.
Ask me for the address of my RollHook server and the domain of this app.
```

**[Quickstart](https://rollhook.com/docs/quickstart)** · [Docs](https://rollhook.com/docs/introduction) · [GitHub Action](https://github.com/jkrumm/rollhook-action) · [Changelog](https://rollhook.com/changelog)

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

## Command line

```bash
rollhook ship my-api                # build, push, deploy, follow the log
rollhook status                     # what runs: version, state, replicas, last deploy
rollhook why my-api                 # why the last deploy failed, in one answer
rollhook rollback my-api --wait     # back to the version before the running one
rollhook doctor                     # is production fine? exit 0 yes, 1 no
```

Away from a terminal every command prints JSON, exit codes are fixed, and an error is one line that names the next command. Tokens carry one of three scopes: `read`, `operate` or `push`. [Command line](https://rollhook.com/docs/cli) · [Coding agents](https://rollhook.com/docs/agents)

## What it does not do

RollHook drives one Docker host, builds nothing and manages no databases. It needs write access to the Docker socket. [How it works](https://rollhook.com/docs/how-it-works)

## Develop

`make help` lists the targets and `make check` runs what CI runs. The server is Go (`cmd/`, `internal/`), the dashboard and rollhook.com are in `apps/`, and the docs are [`apps/marketing/src/docs`](apps/marketing/src/docs).

[GPL-3.0](LICENSE)
