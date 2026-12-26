# Removing one pool member (#6677)

Status: implemented; T1 (#6803), T2 (#6808) and T3 (#6814) are merged on `integration/0.50.0`.

Owner: Dimi Paun. Filed by paulkore. Reconciled and planned on 2026-12-25.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The issue and its comment as filed |
| [reconciliation.md](reconciliation.md) | Findings F1–F14, decisions D5110–D5114. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | Three tasks: `accounts rm` (T1) and the pool commands (T2) together, then the shared check (T3) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D5110–D5119 (D5110–D5114 used). No check.

These were D5090–D5094 until 2026-12-25; engines-one-home landed with the same numbers.

No typo was fixed in `spec.md`.
