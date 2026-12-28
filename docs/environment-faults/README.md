# Environment faults (#6700, suites that die)

Status: plan only; nothing is implemented; all four tasks approved by the owner on 2026-12-27, none launched: work starts on the owner's word.

Owner: Dimi Paun. Reconciled and planned on 2026-12-27.

A run whose test suite died says so instead of "tests failing", and says when memory killed it.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received, after the owner took the rerun on the base commit out of it |
| [reconciliation.md](reconciliation.md) | Findings F1–F9, decisions D5480–D5483 with the owner's answers, resolutions R1–R5, U1. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 4 tasks in two slices and three levels |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D5480–D5489 (D5480–D5483 used), Checks 1810–1819 (1810 used).

No typo was fixed in `spec.md`.
