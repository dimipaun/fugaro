# Every git credential goes through the credentials service

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` was written by the agent in session on 2026-12-09 from the owner's words ("make all access go through the credsrv proxy", every git credential); reconciled and planned the same day.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as first written, unchanged since |
| [reconciliation.md](reconciliation.md) | Findings F1–F21, decisions D3900–D3910 with the owner's answers; wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 37 tasks in two releases; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D3900–D3929 (D3900–D3910 used), Checks 1100–1109 (1100–1102 used).

No typo was fixed in `spec.md`.
