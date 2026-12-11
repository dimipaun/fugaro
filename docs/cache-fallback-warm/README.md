# Cache: fallback on a miss, a rollover period, and a warm gate

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` is issues #5263 and #5264 as written; reconciled and planned 2026-12-11.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The two issues, verbatim |
| [reconciliation.md](reconciliation.md) | Findings F1–F25 (F14–F25 from review), resolutions R1–R8, decisions D3970–D3980 with the owner's answers (D3971 amended by the owner); wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 10 tasks in 5 levels after the hotfix H0 (D3970), plus T10 after command-lists T1–T3, outside the graph; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |
| [h0-cache-root.md](h0-cache-root.md) | The hotfix H0 (D3970): the cache root follows how the bucket opened (F1, F16, F25) |

Numbers taken: decisions D3970–D3989 (D3970–D3980 used), Checks 1130–1139 (1130 used).

No typo was fixed in `spec.md`.
