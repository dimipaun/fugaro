# Merge judge gets its own slot

**Status: built. The ladder launches the judge only with `escalation.enabled` on ([switch-on](../escalation-ladder-switch-on/reconciliation.md)); Check 1450 is the owner's to run.** See [docs/status.md](../status.md).

The merge judge may run any model, not only the coder's. An engine's or a layer's `merge-judge` model is honoured. Grades are being retired ([docs/grade-engines](../grade-engines/README.md)), so a grade moves only the coder slot.

- Owner: Dimi Paun. Written 2026-12-19.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `main` at `56d5fad125`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 4 tasks in 2 levels.

Numbers taken: decisions **D4591–D4600** (D4591–D4596 written, the rest reserved and unused), above write-output's D4560–D4569, grade-engines' D4570–D4589 and D4590. Check 1450, the live read of J1 to J3, added to the checklist 2026-12-20.
