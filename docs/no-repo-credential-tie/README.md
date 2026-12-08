# No tie between repositories and credentials

**Status: plan only; nothing is implemented; no task approved.** Decisions D3800 to D3809 are unanswered.

**Owner:** Dimi Paun. Ruling of 2026-12-08, reconciled and planned the same day against `origin/main` at `f5227e1402`.

A Claude account's own `allow_data_to` becomes the only statement of which repositories it may serve, enforced by the credentials service at call time. The per-repository child record, the profile and repository account lists and the per-repository publish output go; `fugaro update` migrates in place, in two releases.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | Assumptions A1 to A4, findings F1 to F14, resolutions R1 to R6, decisions D3800 to D3809, open items O1 to O3, UNVERIFIED U1 to U4. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | 18 tasks in eight levels, in two releases. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**Numbers taken:** decisions D3800 to D3809, Checks 1020 and 1021, findings F1 onward.

**Also in this pull request:** a `docs/status.md` row; see [status](../status.md).
