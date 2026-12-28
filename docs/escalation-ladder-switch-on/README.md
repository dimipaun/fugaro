# Switch on the escalation ladder

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

Wires the escalation ladder and its merge judge into the orchestrator daemon, behind `escalation.enabled`, off by default (#6993).

- Owner: Dimi Paun. Written 2026-12-27.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `main` at `f48d383432`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 21 tasks in 6 levels. Nothing in it is approved.

Numbers taken: decisions **D5440 to D5479** (D5440 to D5472 written, the rest reserved). No new check: the plan uses Checks 231, 540, 541, 542 and 1450.
