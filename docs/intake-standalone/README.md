# The secrets intake deploys on its own

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun. Reconciled and planned 2026-12-05 against `origin/main` at `41d6700e7`. Fixes CR2 of [the coupling audit](../coupling-rigidity-audit/report.md).

The intake's module and process need nothing from the credentials service, but `fugaro update` deploys the intake only beside it, takes its image from the service's block, fills its audience only when the service exists, and the client finds it by rewriting the service's URL. The plan deploys it on its own, fills its audience on its own, and records its own address.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | A1–A2, findings F1–F8, resolutions R1–R5, decisions D3770–D3771, UNVERIFIED U1–U2. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Three tasks (T1–T3) in two levels. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:** D3770, a new `intake.url` key with the swap as fallback. D3771, store a value before the service exists and say so. Both as recommended.

**Numbers reserved:** decisions D3770–D3779 (D3772–D3779 unused; D3760–D3769 are reserved by `docs/shared-table-removal`, #4905). No check.

**What waits on something external:** the owner's go for each task.

See [status](../status.md).
