# Engines: a default engine and a removal that sticks

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md).

`fugaro engines use --none` clears a pick, and `fugaro engines rm` reaches the published policy and sticks on every upgraded machine. It also settles #6833 and schedules #6834 to #6837. The spec's weakest-engine fallback was dropped by the owner after review (D5158).

- Owner: Dimi Paun. Written 2026-12-25, from a brainstorm in the owner's session and issues #6833 to #6837.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `integration/0.50.0` at `d3bb34439d` and again against `main` at `dbd9ddb0fb`, which now holds that branch, with the owner's answers; amended after review round 1. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 19 tasks in 5 levels. Nothing in it is approved.

Numbers taken: decisions **D5140–D5169** (D5140–D5162 written, D5163–D5169 reserved and unused; the block is D5140–D5169), above pool-management's D5120–D5139. **Checks 1750–1759** (1750 used), above pool-management's Check 1740.

Amends [docs/engines-one-home](../engines-one-home/README.md): D5092 (D5146), D5095 (D5150) and D5103 (D5148). Closes its open item O1 (D5145).
