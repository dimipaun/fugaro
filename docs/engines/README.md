# Engines

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

An engine is a named set of models, one for each craft (coder, review, senior review, security review, merge judge). The project picks one per repository or area, and a run can override it with `fugaro run --engine`. Rigor stays a separate axis.

- Owner: Dimi Paun. Written 2026-12-12.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): the spec checked against `main` at `5e950246a6`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 17 tasks in 6 levels. Nothing in it is approved.

Numbers taken: decisions **D4120–D4149** (D4120–D4136 written, D4133 withdrawn after review; the rest reserved and unused) and checks **1180–1189** (Check 1180 written). They sit above every number on `main` (highest D4089, Check 1171) and in open pull requests (#5333 holds up to D4109).

Out of scope, deferred to a later spec on the owner's word (D4121): auto-escalation, the ladder, the ceiling, and the effectiveness reports that depend on them.
