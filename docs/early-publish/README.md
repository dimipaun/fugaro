# Early publish

**Status: all 10 tasks merged 2026-12-29; the owner's Checks 1830 and 1831 are left.**

Owner: paulkore (issue #7370). Reconciled 2026-12-29 against `d6ebbcbf39`.

A run may publish a prerelease while its agent is still working, when the agent asks, so a downstream run starts sooner. Builds on [docs/upstream-handoff](../upstream-handoff/README.md) and [docs/prerelease-wait](../prerelease-wait/README.md).

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The issue, as received |
| [reconciliation.md](reconciliation.md) | The amended spec: findings, decisions D5500–D5503, resolutions. Where it disagrees with `spec.md`, it wins |
| [implementation-plan.md](implementation-plan.md) | The runner, the consumers, the proof; tasks, levels, critical path |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

Numbers taken: decisions D5500–D5509 (D5500–D5503 used), Checks 1830–1839 (1830–1831 used).

`spec.md` is byte for byte the issue body under a heading; no typo was fixed.
