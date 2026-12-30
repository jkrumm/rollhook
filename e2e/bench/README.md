# Deploy gap benchmark

One command compares failed requests during a deploy with plain `docker compose up -d` and with RollHook. In the measured result, Compose failed requests and RollHook none.

## Run it

Run `make bench-gap` from the repo root. It needs Docker, with the checkout visible to the Docker daemon. Its 20 runs take about 10 minutes on a 4-core GitHub runner and write every run and the medians to `compose-gap.json` in this directory.

**Never run it on a server that serves live apps.**

## What it does

Both tools make the same v1 to v2 change to the same app on one Docker host behind one Traefik, with the same healthcheck and image pair. Load is 100 requests a second, from 3 s before the deploy until 10 s after v2 first answers. Each tool gets 5 runs at 1 s and at 5 s app boot time, taking turns.

## Result

Medians on a GitHub runner, 30 December 2026:

| App boot | Compose failed requests | Compose seconds without an answer | RollHook failed requests |
|-|-|-|-|
| 1 s | 421 of 1820 | 4.2 | 0 |
| 5 s | 748 of 2150 | 7.5 | 0 |

A second run on another runner gave medians within 2 %. "Without an answer" runs from an outage's first failed request to the next answered one.

Under Compose the requests get HTTP 503 while the old container shuts down, then HTTP 404 while Traefik has no container (in the first of the five runs: 191 at 1 s boot and 531 at 5 s).

Versions: Docker 28.0.4, Compose 2.38.2 (RollHook's own: 5.8.1), Traefik 3.7.23, RollHook v1.35.1.

## What it does not show

After SIGTERM, the app answers 503 on `/health` and keeps serving for 3 s, as RollHook's graceful-shutdown guide asks. Under Compose, Traefik stops routing to it in that time, so those seconds count as failures: an app that exits at once would show a shorter gap.

Not measured: image pulls, long requests, WebSockets, database migrations, several replicas, other proxies, apps or hosts.
