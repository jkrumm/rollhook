# Dashboard

## The question

- **Who opens it:** the person who just pushed, or whose deploy just failed, often on a phone from an ntfy link (`?job=<id>`). They decide whether to leave or to fix.
- **The question:** is production fine, and if not, what do I do. Then: what was deployed, where its time went, and what keeps failing.
- **The figures that answer it:** how many services are healthy and which one is not (the headline), the seconds of the latest deploy and of each of its steps against the median of its service (the lead card), the commit that runs, its status and age per service, the median time of each step per service, how many deploys failed and of which kind.
- **From `DESIGN.md`:** one read-only screen, no shell, no control that operates.

## Data first

| Line | Here |
|-|-|
| Row | A deploy (`GET /jobs`, the last 30); a service (`GET /services`) |
| Measures | Duration of a deploy and of its six steps; healthy replicas of all replicas. Step medians of one service stack to a whole, durations of deploys are never added |
| Dimensions | Service, step, status, failure kind, trigger |
| Time step | One deploy after the other, in order, not on a clock |
| Reference | The median duration of the service's other successful deploys, per deploy and per step; "slower" is a median of the newer half over 1.2 times the older half's |
| Relationship | A service has many deploys, exactly one is its newest |

## Surface

| Part | Form | Why |
|-|-|-|
| Headline | `PageSummary` | The answer in one sentence, by the rules of `rollhook doctor` |
| Fault | `Alert`, one per service that is not fine | Reason, what still serves, the command to run next |
| Latest deploy | `Card`, commit message as its title, author, age and linked short sha, `CardFigure`, one `StepRail` of the steps | The message says what was deployed. The `StepRail` mark is the usual time of each step, on the rail's one scale |
| Services | `Card`, `DividedList`, one `MiniBars` lane a row | Name, message of the running version, status, age. A column is one deploy, the lanes share one focus, a deploy slower than usual is amber |
| Where the time goes | `BarList`, stacked by step, longest first | A part-to-whole per service, on one scale |
| Deploys | `RowList`, message first, short sha second, failure kind on a failed one | The same deploys as a list, joined to the lanes by id. Its subtitle counts the failures: `RowList` has no footer |
| Detail | `Sheet`, loaded on the first open | Message and author, the failure in words, next command, container output, steps, log |

- A deploy sent without a commit shows service and tag, a commit-hash tag cut to 7 characters, one recorded without step times reads its steps from the log and stays out of the medians.
- At 1800 and from the `wide` container up: services and "Where the time goes" take two columns, the latest deploy and the list the third. Headline, latest deploy and services stand without a scroll at 1440 by 900.
- At 390: headline, fault, latest deploy, services (name, message, status, age; no lane), where the time goes, deploys.
- `DataTable` fits the services by its rule, but adds 145 KB gzip to a page of 230 KB for eight rows that never sort. `StaticTable` cannot drop a column at 390.

## States

- **First run** (no deploy, nothing runs): the page is the guide to the first deploy, two commands with the image of a declared service.
- **Services fail to load:** the page asks `GET /ready` and says when Docker is the reason.
- **No token:** what the page is, the field, the command that mints a token. The server checks a token before it is stored.

## Pass criteria

1. The headline names the services that are not fine and agrees with `rollhook doctor`, but for a rollout that starts beside a healthy replica: it counts as healthy here. A service that waits for its first deploy is no fault either: the headline names how many wait, doctor counts them as stopped.
2. Every fault carries its reason and one command to copy.
3. The latest deploy shows its message, its seconds against the median of its service, and each step against the usual time of that step.
4. A step under one second reads in milliseconds, as `StepRail` writes it (`800 ms`).
5. Pointing at a deploy in a lane names it in the card's footer and marks it in the list, and the other way round. A row the list has scrolled past is marked out of sight (a gap in `RowList`, issue_13403).
6. Nothing scrolls sideways at 390; only a commit message is cut: under a service at two lines on a phone and one from the `regular` container up, in the list of deploys at two.
7. A deploy without a commit or without step times never leaves an empty line.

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
- 2026-12-30 shots-5: detect 100 (P0 0, P1 0); reviewer findings (P1 1)
- 2026-12-30, after shots-5: the P1 (the failed list stood as tall as the loaded one) is fixed, shots-6 detect 100. Both findings of 2026-12-22 are closed: issue_9737 ships in the installed basalt-ui, and the lane hover frame is captured. Kept on purpose: the failure count in the headline and above the list, "Where the time goes" below the first screen, and commit messages cut after two lines
- 2026-12-30 shots-7, with 1440 by 900 added to the two widths of the manifest: detect 100; reviewer findings (P1 3), its third round ends the loop. P1, the loading services were shorter than the loaded ones: fixed, shots-8 detect 100, not reviewed again. P1, no hover frame of a lane at 1440: the shot's pointer lands elsewhere; hovered by hand on the live demo, the footer names the deploy. P1, commit messages take two lines on a phone: open and kept, one line would cut most messages
- 2027-01-02 shots-9: detect P0 0, P1 0, P2 0, P3 0; reviewer not run
