# The 0.39.0 update converges

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` holds issues #5282, #5283 and #5284 and the owner's four briefs, unchanged. It was reconciled and planned on 2026-12-11.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1–F29 and decisions D4000–D4008 with the owner's answers. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 13 tasks for 0.39.1; nothing is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4000–D4029 (D4000–D4008 used), Checks 1140–1149 (1140–1141 used).

No typo was fixed in `spec.md`.

Until 0.39.1: if an installation keeps its GitHub App key only in per-repository containers, the owner pipes the repository's container into `fugaro creds set github-app-key` from their own terminal (D4007; the exact line is in the plan's After-deploy steps).
