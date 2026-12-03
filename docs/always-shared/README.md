# Every repository is shared

**Status: plan only; nothing is implemented; no task approved.** Spec owner: Dimi Paun (the owner). Date: 2026-12-02. Checked against `origin/main` at `8baa297b6`.

`RepoSpec.Shared` goes: every repository runs on its profile's shared job, and `fugaro update` never applies a per-repository root again. This makes ground-rules UO6's premise true (D3451).

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec, as received; no typo was fixed |
| [reconciliation.md](reconciliation.md) | Findings F1–F21, decisions D3680–D3682 with the owner's answers (all as recommended; D3681 and D3682 amended after review, D3682 asked again 2026-12-03), resolutions R1–R8, UNVERIFIED U1–U2, open items O1–O2. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Tasks AS1–AS9 and AS5b over five levels (critical path AS9, AS1, AS2, AS3, AS4); AS1 and AS6 wait on job-model J4 (#4684); no contract task (no edge carries only an interface) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

Number blocks taken: decisions D3680–D3689 (D3683–D3689 reserved and unused; the highest taken before was D3679); findings are numbered within this folder; no check number.
