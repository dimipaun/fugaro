# Cache: restore an entry only when a shard that uses it runs

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun (the issue names none; the person who asked for it). `spec.md` is issue #5668 as written; reconciled and planned 2026-12-15.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | Issue #5668, verbatim |
| [reconciliation.md](reconciliation.md) | Findings F1–F12, resolutions R1–R10, decisions D4300–D4305 with the owner's answers; wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 9 tasks in 4 levels; T4 waits on cache-fallback-warm T4 and T5; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4300–D4309 (D4300–D4305 used), Checks 1270–1279 (1270 planned).

No typo was fixed in `spec.md`.
