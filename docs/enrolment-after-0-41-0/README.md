# Enrolment after 0.41.0

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` holds #5528, #5530 and the last two comments of #5217, unchanged, with #5442 (a merged pull request) as context. It was reconciled and planned on 2026-12-14.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | The capability map, findings F1–F22 and decisions D4190–D4199 with the owner's answers. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 7 tasks in two levels. Nothing is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4190–D4199 (all used), Checks 1220–1229 (1220 used).

D4195 amends workspace-pattern-enrolment's D3930: an unmapped workflow runs on the marked default entry's job, not on `base`.

D4196–D4198 (no credential carries a repository list: accounts, the default account, key credentials and providers) are the owner's rulings, moved to their own spec, `retire-allow-data-to` (D4199). That spec is not written yet.

No typo was fixed in `spec.md`.
