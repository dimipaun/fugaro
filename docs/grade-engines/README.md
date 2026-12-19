# Grades pick an engine

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

Model grades go. An engine gains an optional, unique `strength`, and rung 2 of the escalation ladder runs the next engine up (critical and hotfix: the strongest). `fugaro update` turns existing grades into the engines `grade-strong` and `grade-strongest`.

- Owner: Dimi Paun. Written 2026-12-19, from issue #5987.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `main` at `3872153aae`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 17 tasks in 5 levels. Nothing in it is approved.

Numbers taken: decisions **D4570–D4589** (D4570–D4579 written, the rest reserved and unused), above #5986's D4560–D4569 and the highest on `main` (D4559). No check number.
