# Retire allow_data_to

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` holds the owner's words and answers from reconciling `enrolment-after-0-41-0` (PR #5557), where this work was split out (D4199 there). It was reconciled and planned on 2026-12-14.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | The capability map, findings F1–F21 and decisions D4200–D4212 with the owner's answers. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 17 tasks in four levels. Nothing is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4200–D4219 (D4200–D4212 used), Checks 1230–1239 (1230 used).

D4206 was first answered as a v16 marker (not the recommendation). Round 1 showed that the break was wider than runs in flight, and the owner amended it to the derived list, with no version bump. D4207 is moot.

A1 and A5 start after #5557's T3 and T8 merge.

No typo was fixed in `spec.md`.
