# Fence egress and passwd

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` was written from issues #5288 and #5289 (quoted in it verbatim); reconciled and planned 2026-12-11.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec, with the two issues |
| [reconciliation.md](reconciliation.md) | Capability map, findings F1–F18, resolutions R1–R6, decisions D4050–D4060 with the owner's answers; wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 11 tasks in 4 levels; P1 and K1 for 0.39.1; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

This pull request also amends cache-fallback-warm T5, T6 and T11 and its R5 in place (D4054, D4057): `warm` runs with the job's network.

Numbers taken: decisions D4050–D4069 (D4050–D4060 used), Checks 1160–1169 (1160–1162 used).

No typo was fixed in `spec.md`.
