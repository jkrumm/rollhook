---
description: Tailwind v4 and basalt-ui tokens for the dashboard and marketing styles: every colour, surface, radius and font routes through the --vx-* token layer.
paths:
  - 'apps/dashboard/**'
  - 'apps/marketing/**'
---

**Styling: Tailwind v4 + basalt-ui tokens only.** basalt-ui 2.x is a Mantine/React framework; both apps consume only its `--vx-*` token layer, via the `basalt-ui tokens:css` committed emit, and stay on Tailwind. Never import `basalt-ui/css` (dropped in 1.0), `basalt-ui/tokens.css` (dropped in 2.0) or `basalt-ui/styles.css` (needs Mantine). Both apps declare `"basalt": { "profile": "tokens-only" }` — without it `check-theme` reports 16 Mantine-only kinds (e.g. "use `TextInput` from `@mantine/core`") against apps that have no React chrome.

| App              | Route                                                                                    | Wiring                         |
| ---------------- | ---------------------------------------------------------------------------------------- | ------------------------------ |
| `apps/dashboard` | committed emit — `bun run --filter @rollhook/dashboard tokens` (devDep, build-time only) | `src/styles/basalt-tokens.css` |
| `apps/marketing` | committed emit — `bun run --filter @rollhook/marketing tokens` (devDep, nothing ships)   | `src/styles/basalt-tokens.css` |

Each `global.css` maps `--vx-*` onto Tailwind's `@theme inline` namespaces (`--color-*`, `--radius-*`, `--font-*`); use those utilities (`text-muted-foreground`, `bg-status-success`, `border-border` …; the full vocabulary is that `@theme` block), not raw hex. Both apps are `<html class="dark">` and dark-only. Both emits use `--selector-class dark --only core` (`:root, :root.dark`).

**Fonts stay ours.** RollHook is Instrument Sans + JetBrains Mono (`@fontsource-variable` in the dashboard, `astro:fonts` in `astro.config.mjs`). basalt-ui 2.x ships Nunito Sans + Hubot Sans, so `basalt-ui fonts:css` would rebrand both apps — do not adopt it.

`apps/marketing/src/styles/basalt-tokens.css` is oxfmt-ignored (the emit is byte-exact, `tokens:css --check` fails on any reformat). `public/site.webmanifest`'s `theme_color`/`background_color` must be kept equal to `--vx-surface-bg` dark (`#27272a`) by hand; the file declares its own exception with a `"basalt:theme-allow-file"` member on line 2 — no `basalt.exemptRules` anywhere. `check-theme --audit-allows` proves every waiver still suppresses something and exits 1 when one does not.
