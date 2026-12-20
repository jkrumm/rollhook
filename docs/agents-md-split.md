# Root AGENTS.md split ledger

The root `AGENTS.md` was 12,106 bytes at 103d29f, over the 12,000-byte budget of `rules/writing-for-agents.md` (dotfiles) by 106. Each block moved keeps its words; the destination holds it under the heading shown. Root keeps the pointer and the rules that bind every change.

| Original section | Bytes | Destination |
|-|-|-|
| Validate: CI shape | 619 | `docs/ci.md` §CI shape |
| Validate: Go commands and the Go paragraph | 530 | `docs/ci.md` §Go |
| Validate: dashboard build output | 241 | `docs/ci.md` §Build output |
| Validate: One gate everywhere | 693 | `docs/ci.md` §One gate everywhere; the container guardrail stays in root §Validate |
| Validate: Not in `make check` | 664 | `docs/ci.md` §Not in make check |
| Validate: OpenAPI generation chain | 165 | `docs/ci.md` §OpenAPI; root keeps the commit-together rule |
| Deploy: release notes from changie fragments | 1137 | `docs/release.md`; root keeps a two-sentence summary |

Kept in root: the `make check` target map, the release-note fragment rule, the Go and Bun pins, the container-suite guardrail, `make doctor`, and the OpenAPI commit rule.

## Sizes

| File | Before | After |
|-|-|-|
| `AGENTS.md` | 12,106 | 8,700 |
| `docs/ci.md` | new | 2,888 |
| `docs/release.md` | new | 1,262 |

## Marker proof

Two unique markers were put in the moved text, one in `docs/ci.md` and one in `docs/release.md`. A fresh session got the root file and a task that needs both blocks (regenerate `openapi.json`, write a minor-release lead). It followed the root pointers, and its Read output held both markers, so each pointer reaches its file. The markers were removed after the proof.
