# Guide: zero-downtime-docker-compose

Research for `apps/marketing/src/guides/zero-downtime-docker-compose.mdx`, searched 30 Dec 2026. No search volume is known.

## Titles considered

- Zero-downtime deploys with Docker Compose on one server (chosen: names the searcher's setup)
- Docker Compose deployment without downtime
- Why docker compose up -d drops requests
- Deploy with Docker Compose without dropping requests

## Phrasings searched

- zero downtime deployment docker compose
- docker compose deploy without downtime single server
- why does docker compose up -d cause downtime

## What the top results argue

- opscrew.dev: replicas behind Caddy and a short script; counts failed requests of one `up -d`.
- temps.sh: blue-green with healthcheck, draining and an atomic switch.
- inframan.cloud: repeated redeploys under load, `up -d` drops most requests.
- cloudspinx: failed requests and the length of the gap for one setup.
- Docker's production how-to: how to redeploy a service, nothing about the gap.

## The gap

Each shows one script or one tool. This page has a measurement with its method, a tested app and script, and says when to use something else.
