# Waiting on an upstream release

**Status: implemented. Checks 1610 and 1611 are the owner's and have not run.** Usage: [upstream-handoff/usage.md](../upstream-handoff/usage.md).

Owner: paulkore (issue #6160). Reconciled 2026-12-23 against `75711599c8`.

A downstream run that pins an upstream run's unmerged publication says so in its record and pull request, is not landed while the upstream is open, and is bumped to the released version once the upstream merges. Builds on [docs/upstream-handoff](../upstream-handoff/README.md).

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The issue, as received |
| [reconciliation.md](reconciliation.md) | The amended spec: findings, decisions D4940–D4955, resolutions. Where it disagrees with `spec.md`, it wins |
| [implementation-plan.md](implementation-plan.md) | Slices `waits-on`, `daemon-followup`, `release-bump`; tasks, levels, critical path |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

Numbers taken: decisions D4940–D4959 (D4940–D4955 used), Checks 1610–1619 (1610–1611 used).

`spec.md` is byte for byte the issue body under a heading; no typo was fixed.
