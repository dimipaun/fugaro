# The secrets intake deploys on its own

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun. Reconciled and planned 2026-12-05 against `origin/main` at `41d6700e7`. Fixes CR2 of [the coupling audit](../coupling-rigidity-audit/report.md).

The intake's module and process need nothing from the credentials service, but `fugaro update` deploys the intake only beside it, takes its image from the service's block, fills its audience only when the service exists, and the client finds it by rewriting the service's URL. The plan deploys, moves and fills it on its own, keeps its block when the service arrives later, and records its own address, which is never published. Review found `offboard`, the launch ticket, mobile pairing, review-verify and the catalog reads can send a token or endpoint to an address read from the published shared config; by the owner's ruling of 2026-12-07 the class closes at one call site (`selectProject`, T6), on the address rather than the config's origin.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | A1–A2, findings F1–F17, resolutions R1–R11, decisions D3770–D3774, UNVERIFIED U1. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Eight tasks (T1–T8) in three levels. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:** D3770, a new `intake.url` key with the swap as fallback. D3771, store a value before the service exists and say what it waits for (wording amended after review); both as recommended. D3772 and D3773, fix the offboard gap and the whole class openly (2026-12-05) — **both reversed by the owner on 2026-12-07**: no command refuses a project because its config came from the shared one, and the fence is the address (D3774).

**Numbers reserved:** decisions D3770–D3779 (D3775–D3779 unused; the highest taken before was D3769, by `docs/retire-agent-auth`; D3780–D3789 belong to `docs/shared-table-removal`). No check.

**What waits on something external:** the owner's go for each task.

See [status](../status.md).
