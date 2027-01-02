# rollhook — Design

> Seeded by `basalt-ui init`, then yours: `sync` never rewrites it and no version is stamped here
> (run `basalt-ui doctor` for the version). It records this app's intent and its narrow deltas; the law is in
> the `basalt-*` rules the `AGENTS.md` block points at. The managed `AGENTS.md` block states the precedence once and does not
> import this file, so an agent reads it by name before it designs a screen.

## Identity

rollhook inherits the basalt-ui identity. Every color is derived by `basalt-ui tokens:css` from
the flags recorded in `.basalt/manifest.json`, so this region names no value. Silence means "the defaults, unchanged".

- **Accent hue:** blue (one accent, spent where a decision turns on it)
- **Palette flags:** none set. Record a non-default `--accent`, `--neutral`, `--vibrancy` or `--accents` here, with its reason.
- **Density:** the `data-density` default (`dense`, `normal` or `comfortable`) if not `normal`, with its reason. Radius has no knob and the three faces ship in `fonts.css`.

## Direction

One read-only screen for the person who just deployed or whose deploy failed: is production fine, and if not, what to do. The answer is one sentence on top, a fault carries its reason and the next command, the deploy that runs is live with its steps. Restraint over decoration: no shell, no navigation, no controls that operate (the CLI does that), no axis chart; the drawings are a lane of deploys per service in the status tones, a step rail of the latest deploy, each step marked at its usual time and one bar per service split into its steps. The plan of the screen is `docs/design/dashboard.md`.

## Series

The color of a metric is authored once, as a `{ light, dark }` pair under `series.<group>.<key>` in
apps/dashboard/src/basalt.tokens.ts; a chart takes the pair, an HTML mark `groupTokens('<group>', …)`'s variable. A
series earns a hue for a trend, a status or a split a reader must tell apart; the rest stay neutral.

| Series | Key                                       | Why it earned a hue                                                 |
| ------ | ----------------------------------------- | ------------------------------------------------------------------- |
| step   | queue, check, image, start, health, drain | "Where the time goes" splits one bar into the six steps of a deploy |

## Deviations

A deviation only narrows a default (a smaller set, a stricter limit) and carries its reason on the
same line, set off by " — ", " -- ", " because " or "reason:" (`- no dark charts — print needs light`). A deviation that widens the law is an eject or a waiver, recorded where it lives.

- _none yet_
