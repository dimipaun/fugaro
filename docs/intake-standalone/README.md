# The secrets intake deploys on its own

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun. Reconciled and planned 2026-12-05 against `origin/main` at `41d6700e7`. Fixes CR2 of [the coupling audit](../coupling-rigidity-audit/report.md).

The intake's module and process need nothing from the credentials service, but `fugaro update` deploys the intake only beside it, takes its image from the service's block, fills its audience only when the service exists, and the client finds it by rewriting the service's URL. The plan deploys, moves and fills it on its own, keeps its block when the service arrives later, and records its own address, which is never published. Review found `offboard` would send an admin's token to an address read from the published shared config; T3 closes that.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | A1–A2, findings F1–F14, resolutions R1–R8, decisions D3770–D3772, UNVERIFIED U1. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Five tasks (T1–T5) in three levels. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:** D3770, a new `intake.url` key with the swap as fallback. D3771, store a value before the service exists and say what it waits for (wording amended after review); both as recommended. D3772, every caller of the intake's address refuses the published shared config, fixed openly (not the recommendation).

**Numbers reserved:** decisions D3770–D3779 (D3773–D3779 unused; D3760–D3769 are reserved by `docs/shared-table-removal`, #4905). No check.

**What waits on something external:** the owner's go for each task.

See [status](../status.md).
