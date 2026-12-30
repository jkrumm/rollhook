---
product: rollhook
name: Traced failures
title: A failed deploy reaches the factory naming its app and failure kind, and its trace shows what the rollout did
about:
  - rollhook
  - rollhook-action
  - vps
outcome: A failed deploy reaches the factory naming its app and failure kind, and its trace shows what the rollout did
---

Planned on Issue 13347 from the owner's words of 2026-12-30: "lets imrpove on the RollHook telemtry library and hipefulyl agreat wiring for it into our factory".

Read on 2026-12-30, production since 2026-12-17: RollHook exports traces, logs and metrics to ClickStack. 1011 rollouts have a trace. The two alerts (error logs, silence) and both Kuma monitors have factory door routes to `rollhook`. The one traced failure (25 Dec, `basalt-ui-marketing`, `compose_invalid`) became Issue 11635 within 11 minutes and its lead shipped a fix.

What that lead had to reconstruct: the Issue said only "1 meets or exceeds 1"; the rollback has no span of its own; the `scale up` span says 1 to 2 replicas although two new containers were waited for, and the lead wrote "inferred ... not traced". A red deploy job in an app's repository prints the error text only, no job trace.

Shared library or not: asked as decision_01a2c864-5d78-75fa-9aa8-447f70ee2ca6 and settled by its default, not chosen by the owner: the telemetry code stays in `internal/telemetry` and is improved in place (no other Go service of ours exports OpenTelemetry). If he changes it, the extraction is its own row.

Kept as today (no behaviour change): the RollHook alert stays routed to `rollhook` for every app. An app's own fault already reaches that app's repository through its red deploy job, which row tr-action-trace gives the trace id. Another route is one `factory door route-set`.

Not looked at: metrics and dashboard tiles beyond the two alerts; browser-side telemetry of the dashboard.
