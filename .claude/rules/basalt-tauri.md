---
source: basalt-ui
description: The Tauri desktop shell — what a browser test does not see, and how its Rust is written.
paths:
  - 'apps/dashboard/src-tauri/**'
---

Paths in this rule are relative to the app directory: `apps/dashboard`.

# Basalt Tauri

Faults a browser test does not see, each one found in a real WKWebView app, and the law of the shell's Rust.

not guarded:

- Route transitions: a Tauri window on WebKit runs none (`routerDefaults` turns them off), because WKWebView keeps the snapshots of every animated view transition, about 9 MiB per route change. Don't turn `defaultViewTransition` back on, and call no `startViewTransition` per screen.
- Arrival motion: the starter has none, because with one graphics memory grew on every visit, also off `Element.animate`. Where the app adds one, run it from JavaScript, with `onUpdate` on the motion element, never through `Element.animate`: WKWebView keeps every removed screen that ran one. `motion` uses `Element.animate` for `opacity` and `transform` unless the element has `onUpdate`.
- Memory and frames: a headless browser stays flat where WKWebView grows and says nothing about missed refreshes, so measure the real app on an unlocked Mac. After a change to routes, animation or anything that mounts per screen, `bash src-tauri/memory-visits.sh` fails above 100 MiB of growth between visit 5 and visit 30. After a change to a photo grid or stage, `bash src-tauri/scroll-frames.sh /<route>` fails on a gap over 50 ms, more than one over 29 ms, 2 % blank cells or a key-to-picture p95 over 2 frames; run it with no build beside it, as a loaded machine drops frames by itself (locked, it skips).
- Focus: closing any overlay (dialog, sheet, menu, popover) returns focus to what opened it. A control removed while it has focus hands focus on to another one, never to `body`.
- Narrow window: every control stays reachable at the minimum window width (`min_inner_size` in `src-tauri/src/window.rs`, 720): no sideways scroll, nothing covered.
- `e2e/tauri.spec.ts` holds focus, width, DOM growth and `Element.animate` in the Playwright lane. Add each new overlay and route to what it covers.
- Never sign or notarize by hand: the `release:mac` script (`src-tauri/mac-release.sh`) does.
- A command is listed in `build.rs` and granted in the capabilities. Menus come from `src/commands.ts`; a tray and a global shortcut are added in Rust and run a command id.
- A red lint is an instruction: fix it, and excuse only with `#[expect]` and a reason on the smallest item. Run `cargo check -p <crate>` after an edit, and read the pinned version's source for an API.
- Start a new module once a file passes 800 lines. A new crate, dependency or `pub` item gets its reason in the commit.
- A public error is its own type, never a plain string or a `Box<dyn Error>`. A trait sits only at an I/O boundary, with its fake.
- Files a user owns are written only by the module that owns writes. Blocking work goes through `error::blocking`. Regenerate a lock conflict, never merge it.
