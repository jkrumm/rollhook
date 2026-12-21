---
product: rollhook
name: RollHook solid
about:
  - rollhook
outcome: RollHook survives hung and crashed deploys, ships in a 33 MB image for both architectures, answers an agent in one call, and a new user sets it up with two files
title: RollHook survives hung and crashed deploys, ships in a 33 MB image for both architectures, answers an agent in one call, and a new user sets it up with two files
appetite: {usd: 60, days: 7}
decided:
  - {date: 2026-12-21, words: "investigate modern rollhook and 100x its efficiency, stability, footprint, agentic usability, simplicity lets improve EVERYWHERE we possibily can"}
  - {date: 2026-12-21, words: "Isnt 1 a security thread (on running the container as root): so it starts as root and drops to an unprivileged user"}
  - {date: 2026-12-21, words: "yes sounds good (a push-scope token, the master secret no longer a login)"}
  - {date: 2026-12-21, words: "We move marketing page to deploy to cloudflare workers using alchemy; it stays in this repo, the action stays its own repo"}
---

The owner asked for the next order of improvement after the lean plan. Four read-only audits (runtime, footprint, agent surface, simplicity) and a measured baseline gave the rows: a deploy job that cannot hang or leave two versions running, bounded disk, a smaller image and CLI, one-call answers for an agent, and a shorter setup.

Kept on purpose: Docker Compose as the engine, SQLite, huma, compose-go, the CI lane and skip scripts, semantic-release with changie. Declined: an MCP server, an events stream, a restart verb, a schema verb.

Baseline, 2026-12-21: image 60.6 MB compressed (amd64 only), CLI archive 10.6 MB, `rollhook status` 1.4 to 1.8 s and 7,985 bytes for nine services, pull request with the container suite about 4.5 min.
