# Project config publishing and update locking

**Status: plan only; nothing is implemented; no task approved.** Spec owner: Dimi Paun (the owner).
Date: 2026-12-12. Checked against `origin/main` at `9149a64649`.

Safe concurrent publishing of the project layer and the project document (every project key of
`<project>.yaml`) (a key-level three-way merge
over the versioned bucket), a fail-fast update lease taken by every converging door, history and
rollback, and an optional Git mirror pushed by the credentials service.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec, as received; no typo was fixed |
| [reconciliation.md](reconciliation.md) | The capability map (four modules), findings F1–F26, decisions D4090–D4105 with the owner's answers (D4095, D4098 and D4102 not the recommendation), resolutions R1–R28, open items O1–O7 (O4–O7 settled by R20–R22), UNVERIFIED U1–U4. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Tasks M0, B1, M1–M7, M5b–M5d, UL1–UL4, CH1–CH3, GM1–GM5 and K1 over six levels (critical path B1, M2, CH1, CH2, CH3, M6); no contract task (both drafted contracts showed no gain) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

Number blocks taken: decisions D4090–D4109 (D4090–D4105 used, D4106–D4109 reserved and unused);
Checks 1180–1189 (1180–1182 used); findings are numbered within this folder. The highest in use on
`main` was D4069 and Check 1162, and `docs/catalog-downloads-mirror` (then unpushed, since merged) holds
D4070–D4089 and Checks 1170–1179, so this folder starts above both.
