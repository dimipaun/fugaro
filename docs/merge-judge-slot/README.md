# Merge judge gets its own slot

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

The merge judge may run any model, not only the coder's. An engine's or a layer's `merge-judge` model is honoured. Grades are being retired ([docs/grade-engines](../grade-engines/README.md)), so a grade moves only the coder slot.

- Owner: Dimi Paun. Written 2026-12-19.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `main` at `56d5fad125`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 4 tasks in 2 levels. Nothing in it is approved.

Numbers taken: decisions **D4560–D4569** (D4560–D4565 written, the rest reserved and unused), above the highest on `main` (D4559). No check number.
