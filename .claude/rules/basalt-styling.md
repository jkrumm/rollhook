---
description: Tailwind v4 and basalt-ui 3 tokens for the dashboard and marketing styles: every colour, surface and radius routes through the --basalt-* token layer.
paths:
  - 'apps/dashboard/**'
  - 'apps/marketing/**'
  - 'packages/ui/**'
---

**Styling: Tailwind v4 + basalt-ui 3 tokens only.** Both apps consume only basalt-ui's `--basalt-*` token layer, via the `basalt-ui tokens:css` committed emit, and stay on Tailwind with their own components. Both declare the `tokens` profile in `.basalt/manifest.json` (set by `basalt-ui init`, never by hand); the managed block in `AGENTS.md` and `basalt-ui sync --check` are the freshness gates. Never import `basalt-ui/tailwind.css`, `bridge.css`, `fonts.css` or any `basalt-ui/*` JS: that is the `bridge` or `site` profile, which rebrands the fonts and radii.

| App              | Route                                                                                    | Wiring                         |
| ---------------- | ---------------------------------------------------------------------------------------- | ------------------------------ |
| `apps/dashboard` | committed emit — `bun run --filter @rollhook/dashboard tokens` (devDep, build-time only) | `src/styles/basalt-tokens.css` |
| `apps/marketing` | committed emit — `bun run --filter @rollhook/marketing tokens` (devDep, nothing ships)   | `src/styles/basalt-tokens.css` |

basalt-ui 3 refuses an app `@theme` block and any authored `--color-*`, `--radius-*` or `--font-*`, so no Tailwind theme names are mapped. Read tokens straight from the emit with Tailwind's variable syntax: `bg-(color:--basalt-canvas)`, `text-(color:--basalt-ink-muted)`, `border-(color:--basalt-hairline)`, `rounded-(--basalt-radius-ctrl)`, with opacity as `/10`. Colours: `canvas` page, `card`, `raised`, `ink`, `ink-muted`, `hairline`, `hover`, `brand`, `brand-fill` with `on-brand`, `good`, `warn`, `bad`. Radii: `chip`, `ctrl`, `card`, `inset`. A value with no token (the mono face, the log "pull" tag mix) is an app-owned `--rh-*` property in `global.css`. Never a raw hex. Both apps are `<html class="dark" data-theme="dark">` and dark-only: the 3.x dark palette keys on `data-theme`.

**Fonts stay ours.** RollHook is Instrument Sans + JetBrains Mono (`@fontsource-variable` in the dashboard, `astro:fonts` in `astro.config.mjs`), set in `body` and `--rh-font-mono`. basalt-ui ships its own faces, so `basalt-ui fonts:css` would rebrand both apps — do not adopt it.

`apps/*/src/styles/basalt-tokens.css` is oxfmt-ignored (the emit is byte-exact, `tokens:css --check` fails on any reformat). `public/site.webmanifest`'s `theme_color`/`background_color` must be kept equal to `--basalt-canvas` dark (`#27272a`) by hand. `basalt-ui lint` runs in both apps as `check:theme`; fix a finding, never waive it.
