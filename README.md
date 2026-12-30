<!-- about:start -->
# RollHook

Rolling zero-downtime Docker Compose deployments.

[![CI](https://github.com/jkrumm/rollhook/actions/workflows/ci.yml/badge.svg)](https://github.com/jkrumm/rollhook/actions/workflows/ci.yml) [![Scan](https://github.com/jkrumm/rollhook/actions/workflows/security.yml/badge.svg)](https://github.com/jkrumm/rollhook/actions/workflows/security.yml) [![Release](https://img.shields.io/github/v/release/jkrumm/rollhook)](https://github.com/jkrumm/rollhook/releases) [![Licence](https://img.shields.io/github/license/jkrumm/rollhook)](https://github.com/jkrumm/rollhook)

[Website](https://rollhook.com) · [GitHub](https://github.com/jkrumm/rollhook)

Built with [Basalt UI](https://basalt-ui.com).
<!-- about:end -->

A deploy with `docker compose up -d` drops requests: at a one-second boot it failed 421 of 1,820, and at five seconds 748 of 2,150. RollHook failed none in either run (100 requests a second, one host). [Method and every run](https://rollhook.com/guides/zero-downtime-docker-compose).

```bash
rollhook ship my-api
```

The command builds the image, pushes it to your own server and starts it beside the running container. The old one is removed once the new one is healthy, and your CI gets a live log. RollHook is one 24 MB container, with no logins and no accounts.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/dashboard-dark.webp">
  <img src="docs/assets/dashboard-light.webp" alt="The RollHook dashboard: services, a deploy that runs, and a failed deploy with its reason">
</picture>

[Open the demo](https://rollhook.com/demo) to try the RollHook dashboard with recorded data.

```bash
curl -fsSL https://rollhook.com/install.sh | sh
```

Then follow the [quickstart](https://rollhook.com/docs/quickstart), or give your agent this prompt:

```text
Set this repository up to deploy with RollHook.
Read https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md first.
Ask me for the address of my RollHook server and the domain of this app.
```

<details>
<summary>The two files: a compose file and a workflow</summary>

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

</details>

## What it does not do

It drives one Docker host: no builds on the server, no databases, no scale to zero, no several hosts. It needs write access to the Docker socket.

Develop with `make help`; `make check` runs what CI runs.

**[Quickstart](https://rollhook.com/docs/quickstart)** · [Docs](https://rollhook.com/docs/introduction) · [GitHub Action](https://github.com/jkrumm/rollhook-action) · [Changelog](https://rollhook.com/changelog)

[GPL-3.0](LICENSE)
