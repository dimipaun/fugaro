# Upstream hand-off

**Status: implemented; the owner's Checks 1570–1572 are not recorded as passed.**

Owner: paulkore (issues #6142 and #6154, 2026-12-21). Reconciled 2026-12-22 against `924775ae13`.

A downstream run builds against an upstream run's unmerged work: an orchestrator item names another item's branch as context (#6142), and an upstream run publishes a prerelease once for its consumers to pin (#6154).

| File | Role |
| --- | --- |
| [usage.md](usage.md) | How to publish and take a version |
| [spec.md](spec.md) | The two issues, as received |
| [reconciliation.md](reconciliation.md) | The amended spec: findings, decisions D4870–D4881, resolutions. Where it disagrees with `spec.md`, it wins |
| [implementation-plan.md](implementation-plan.md) | Slices `item-context`, `publications`, `publication-handoff`; tasks, levels, critical path |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

Numbers taken: decisions D4870–D4889 (D4870–D4881 used), Checks 1570–1574 (1570–1572 used).

`spec.md` is byte for byte the two issue bodies under a heading each; no typo was fixed.
