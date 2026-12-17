---
product: rollhook
title: Push straight into Docker, and let agents drive it
appetite: {usd: 60, days: 18}
decided:
  - {date: 2026-12-17, words: "definitely start with highly optimizing the CI scripts for efficiency and throughput [...] everything can run also on the MacBook and the VPS machine [...] great deep open telemetry wiring, great agentic and CLI interfaces, most up to date packages, highly optimized, highly stabilized, highly matured, clean architecture, very good maintainability, good test coverage while being an efficient test coverage"}
  - {date: 2026-12-17, words: "Simple, lightweight, rolling Docker Compose deployments. It should feel like Vercel or such. Super easy configurable. [...] no logins, no gateways, no accounts. Super easy, super stable, super open source, super. Agentically integrated for the new era of software development"}
  - {date: 2026-12-16, words: "Not sure if we need that full blown app shell here as it is actually a simpler dashboard requiring much less and api or CLI etc. for agents is probably way more important"}
chunks:
  CI first: [ci, moby]
  Lean core: [pusher, receiver, cutover, shutdown, keep, live]
  Agent surface: [services, cli, failure, rollback, mail]
  Setup and face: [dashboard, first, docs, bootstrap]
  Maturity: [otel, clean]
---

**Destination.** A `docker push` to RollHook puts the image into the host's Docker, and a deploy rolls it out. There is no registry.
An agent can ask what runs, deploy, go back and learn why a deploy failed with one CLI and a token that cannot push.

**Decided.** The quotes above, and the owner's yes of 2026-12-17 to: a read and an operate token; no more pulls from RollHook in a
normal minor; one dashboard screen with services on top; Pushover and Slack cut; validate and a dry run; a first deploy without a container
started by hand. Declined: an MCP server. Later: deploy locks and cancel, resuming a deploy after a crash, automatic rollback after a
healthy start.

**Bounds.** No new service, database or account system, and no setting without a default except ROLLHOOK_SECRET. `rollhook-action` keeps working
unchanged. External images are still pulled. After lean-cutover only
lean-live, lean-cli-live, lean-otel-live and lean-docs cut a release, because a release reaches production by itself at 04:00. The Queue Manager may reorder and split rows. It asks the owner before it changes the token
scopes, brings image reads back, or deletes data other than the old registry directory.

**Re-plan when** a push through the production proxy fails for a reason the receiver cannot fix, or loading an image takes longer than 60 s.
