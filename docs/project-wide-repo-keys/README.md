# Follow-up trust and workflow secrets, set once for the project

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. The agent wrote `spec.md` in session on 2026-12-11 from issues #5281 and #5280 and the owner's answers (one spec, `allow_public` with `trusted`, one flat list, `allow_data_to` alone gates a workflow secret's fetch). The spec was reconciled and planned the same day.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as first written, unchanged since |
| [reconciliation.md](reconciliation.md) | Two modules (`followup-trust`, `profile-secrets`); findings F1–F24, resolutions R1–R11, decisions D4030–D4034 with the owner's answers (D4031 not the recommendation, D4034 withdrawn); wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 14 tasks in one release, 4 levels; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4030–D4049 (D4030–D4034 used), Checks 1150–1159 (1150–1151 used).

No typo was fixed in `spec.md`.
