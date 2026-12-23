# Dashboard

## The question

- **Who opens it:** the person who just pushed, or whose deploy just failed, often on a phone from an ntfy link (`?job=<id>`). They decide whether to leave or to fix.
- **The question:** is production fine, and if not, what do I do.
- **The figures that answer it:** how many services are healthy and which one is not (the headline), the seconds of the latest deploy against the median of its service (the lead card), the version, replicas and age of each service.
- **From `DESIGN.md`:** one read-only screen, no shell, no control that operates.

## Data first

| Line | Here |
|-|-|
| Row | A deploy (`GET /jobs`, the last 30); a service (`GET /services`) |
| Measures | Duration in seconds, never added; healthy replicas of all replicas |
| Dimensions | Service, status, trigger |
| Time step | One deploy after the other, in order, not on a clock |
| Reference | The median duration of the service's other successful deploys |
| Relationship | A service has many deploys, exactly one is its newest |

## Surface

| Part | Form | Why |
|-|-|-|
| Headline | `PageSummary` | The answer in one sentence, by the rules of `rollhook doctor` |
| Fault | `Alert`, one per service that is not fine | Reason, what still serves, the command to run next |
| Latest deploy | `Card`, `CardFigure`, `StepRail` | Live while it runs: elapsed seconds, the steps read from the log's timestamps |
| Services | `Card`, `DividedList`, one `MiniBars` lane a row | Newest deploy first. Every lane has a place for every deploy, so a column is one deploy and the lanes share one focus |
| Deploys | `RowList` | The same deploys as a list, joined to the lanes by id |
| Detail | `Sheet`, loaded on the first open | The failure in words, next command, container output, steps, log |

- At 1800 and from the `wide` container up: services take two columns, the latest deploy and the list the third, and both sides end level. Above the fold without a scroll.
- At 390: headline, fault, latest deploy, services (name, version, status, age; no lane), deploys.
- `DataTable` fits the services by its rule, but adds 145 KB gzip to a page of 230 KB for eight rows that never sort. `StaticTable` cannot drop a column at 390.

## States

- **First run** (no deploy, nothing runs): the page is the guide to the first deploy, two commands with the image of a declared service.
- **Services fail to load:** the page asks `GET /ready` and says when Docker is the reason.
- **No token:** what the page is, the field, the command that mints a token. The server checks a token before it is stored.

## Pass criteria

1. The headline names the services that are not fine and agrees with `rollhook doctor`, but for a rollout that starts beside a healthy replica: it counts as healthy here. A service that waits for its first deploy is no fault either: the headline names how many wait, doctor counts them as stopped.
2. Every fault carries its reason and one command to copy.
3. The latest deploy shows its seconds against the median of its service.
4. A step under one second shows its time and no length, as the log's clock counts seconds.
5. Pointing at a deploy in a lane names it in the card's footer and marks it in the list, and the other way round.
6. Nothing is cut or scrolls sideways at 390.

## Shots

```bash
bun run --filter @rollhook/dashboard build:demo
./node_modules/.bin/basalt-ui shot / --dist apps/dashboard/dist-demo --out apps/dashboard/shots-N --states rest,hover,loading,empty,error,keys
```

Both run at the repo root: `basalt-ui doctor` reads the round's record there.

The demo data is `src/demo/data.json`, moved to the moment the page opens: one deploy runs and ends live after 25 s.

## Pictures

`docs/assets/dashboard-{light,dark}.webp` (README, rollhook.com) are the demo build at 1800, ending 16 px under the Services card; `dashboard-phone-{light,dark}.webp` (rollhook.com below 48rem) are the same at 390 and 2x, ending 8 px under it. Take all four again together.

## Shot rounds

- 2026-12-22 shots-4: detect 100 (P0 0, P1 0); reviewer findings (P1 2), loop stopped with both open: RowList status column (issue_9737), lane hover frame not captured
