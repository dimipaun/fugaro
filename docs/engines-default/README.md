# Engines: a default engine and a removal that sticks

**Status: 19 of 20 tasks are merged; the one left is CK1, the owner's Check 1750, after the 0.50.0 release.** All 20 were approved by the owner 2026-12-26; the other 19 were built by local agents on `main`. Open follow-ups: #6897, #6898, #6901, #6905, #6906, #6907, #6911, #6974, #6977, #6982, #7002 and #7026; #6834 stays open for `userSave` (D5169). See [docs/status.md](../status.md).

`fugaro engines use --none` clears a pick by writing the reserved word `none`, and `fugaro engines rm` reaches the published policy, and the removal is shared with every upgraded machine. It also settles #6833 and schedules #6834 to #6837. The spec's weakest-engine fallback was dropped by the owner after review (D5168).

- Owner: Dimi Paun. Written 2026-12-25, from a brainstorm in the owner's session and issues #6833 to #6837.
- [spec.md](spec.md): the spec as received, byte for byte (no typo fixed).
- [reconciliation.md](reconciliation.md): checked against `integration/0.50.0` at `d3bb34439d` and again against `main` at `dbd9ddb0fb`, which now holds that branch, with the owner's answers; amended after review rounds 1, 2 and 3, and by the owner's four rulings of 2026-12-26 (D5420–D5423). Where it disagrees with the spec, it wins.
- [implementation-plan.md](implementation-plan.md) and [its graph](implementation-plan.graph.json): 20 tasks in 6 levels, all approved 2026-12-26.

Numbers taken: decisions **D5150–D5179** (all used), above reuse-passed-tests' D5140–D5149, and **D5420–D5423** (2026-12-26), above known-failing-tests' D5400–D5419. **Checks 1750–1759** (1750 used), above pool-management's Check 1740.

Amends [docs/engines-one-home](../engines-one-home/README.md): D5092 (D5156), D5095 (D5160) and D5103 (D5158). Closes its open item O1 (D5155).
