# Engines: a default engine and a removal that sticks

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

With no default engine a run uses the weakest ranked one; `fugaro engines use --none` clears a pick; `fugaro engines rm` reaches the published policy and sticks on every machine. It also settles #6833 and schedules #6834 to #6837.

- Owner: Dimi Paun. Written 2026-12-25, from a brainstorm in the owner's session and issues #6833 to #6837.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `integration/0.50.0` at `d3bb34439d`, with the owner's answers. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 22 tasks in 5 levels. Nothing in it is approved.

Numbers taken: decisions **D5120–D5139** (D5120–D5137 written, the rest reserved and unused), above D5110–D5119. **Checks 1740–1749** (1740 used), above engines-one-home's 1730–1739.

Amends [docs/engines-one-home](../engines-one-home/README.md): D5092 (D5126), D5095 (D5130) and D5103 (D5128). Closes its open item O1 (D5125).
