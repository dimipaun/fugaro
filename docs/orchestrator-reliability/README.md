# Orchestrator reliability

**Status: plan only; nothing is implemented; no task approved.**

Owner: Dimi Paun. Reconciled 2026-12-23 against `901e7245a4`.

The orchestrator recovers from outages by itself, never waits in silence, lands ready pull requests, and moves the others forward.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec, as received |
| [reconciliation.md](reconciliation.md) | The amended spec: findings, decisions, open items. Where it disagrees with `spec.md`, it wins |
| [implementation-plan.md](implementation-plan.md) | Six slices, tasks, levels, critical path |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

Numbers taken: decisions D4970–D4999 (D4970–D4981 used), Checks 1620–1629 (1620–1623 used).

`spec.md` is as pasted, without the wrapper line `document:` above it. No typo was fixed.
