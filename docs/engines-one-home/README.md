# An engine has one home

**Status: nothing is implemented; all 8 tasks approved by the owner 2026-12-25, built on `integration/0.50.0`.** See [docs/status.md](../status.md).

An engine's models, efforts and picks live in `<project>.yaml` and nowhere else. `fugaro engines set`, `rm` and `use` write there, and `fugaro update` moves what earlier releases wrote to the repos file. From issue #6790; closes #6785.

- Owner: Dimi Paun. Written 2026-12-25.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `main` at `673b055b4d`, with the owner's answers; amended after review rounds 1, 2 and 3. Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 8 tasks in 3 levels, all approved 2026-12-25.

Numbers taken: decisions **D5090–D5109** (D5090–D5103 written, the rest reserved and unused), above D5080–D5089. **Checks 1730–1739** (1730 used), above fatal-environment's 1720–1729.

Amends [docs/engines](../engines/README.md): D4128's file and D4138 (D5090, D5091).
