# Engines

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

An engine is a named set of models, one for each craft (coder, review, senior review, security review, merge judge). The project picks one per repository or area, and a run can override it with `fugaro run --engine`. Rigor stays a separate axis.

- Owner: Dimi Paun. Written 2026-12-12.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): the spec checked against `main` at `5e950246a6`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 20 tasks in 7 levels. Nothing in it is approved.
- [wire.md](wire.md): what a reader of `engine` may rely on, in the task and in the run record.

Numbers taken: decisions **D4120–D4149** (D4120–D4139 written, D4133 withdrawn after review; the rest reserved and unused) and checks **1180–1189** (Check 1180 written). They sit above every number on `main` (highest D4109, from #5333, merged; Check 1171).

Out of scope, deferred to a later spec on the owner's word (D4121): auto-escalation, the ladder, the ceiling, and the effectiveness reports that depend on them.

Amendment ([grade-engines](../grade-engines/README.md), D4570–D4579): an engine may carry a `strength`, a positive integer unique in the catalog. The escalation ladder's rung 2 picks by it; the model grades are retired.

Amendment (2026-12-25, [engines-one-home](../engines-one-home/README.md), D5090–D5092): an engine's home is `engines` in the local config `<project>.yaml`, not the repos file; `engines set`, `rm` and `use` are refused in an agent's session; `fugaro update` moves the repos file's engines.

Amendment (2026-12-26, [engines-default](../engines-default/README.md)): `fugaro engines use --none` clears a pick, and `fugaro engines rm` reaches the published policy, and the removal is shared with every upgraded machine.
