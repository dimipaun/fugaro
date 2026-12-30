# A person's commits are theirs (#7345)

Status: done. All five tasks are merged: T1 #7386, T2 #7384, T3 #7397, T4 #7417, T5 #7408.

Owner: Dimi Paun. Reconciled and planned on 2026-12-29.

The daemon does not retry on a pull request that has moved on, and no run undoes a person's commit unless a person asked it to.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as approved |
| [reconciliation.md](reconciliation.md) | Findings F1–F22, decisions D5510–D5512 with the owner's answers, resolutions R1–R10, U1. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 5 tasks in two slices and two levels |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D5510–D5519 (D5510–D5512 used). No check number is taken.

No typo was fixed in `spec.md`.
