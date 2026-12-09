# One provider key per provider

**Status: implemented (7/7); the owner's live check passed 2026-12-08 on the installation `fugaro` (the equal-entry collapse is covered by tests, not observed live).** Spec owner: Dimi Paun (the owner). Date: 2026-12-02. Checked against `origin/main` at `7e6b92a8d`.

A provider key (OpenRouter's, for one) is held once for the project instead of once per repository, and `fugaro update` collapses the per-repository copies it proves equal. It amends D3008 of [keys-through-service](../keys-through-service/README.md).

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec, as received; no typo was fixed |
| [reconciliation.md](reconciliation.md) | Findings F1–F19, decisions D3670–D3674 with the owner's answers (D3670 is not the recommendation), decision D3676 answered (not the recommendation; D3675 withdrawn), open tension T1, UNVERIFIED U1, U3, U4 (U2 and U5 verified). **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Tasks PK1–PK6 and E1 over four levels (critical path PK1, PK5, PK2, PK3, E1); no contract task (the pass found no gain) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

Number blocks taken: decisions D3670–D3679 (main's highest is D3629, open pull requests' D3659); findings are numbered within this folder; no check number.
