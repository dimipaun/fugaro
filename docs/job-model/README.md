# A job is a profile and an image

**Status: plan only; nothing is implemented; no task is approved.** Owner: the project owner.
Written 2026-11-29. Numbers taken: D3600–D3614, Checks 980–981.

A Cloud Run job becomes (profile, catalog entry), a profile becomes cpu and memory, and every access
a run has comes from the credentials service against the run's identity. Per-repository jobs,
per-account jobs and review twins retire.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The owner's spec, as written |
| [reconciliation.md](reconciliation.md) | Findings against the code and the answered decisions; wins over the spec |
| [implementation-plan.md](implementation-plan.md) | Modules `run-scope`, `profile`, `images`, `jobs`; 65 tasks across two releases (J5d-b is 21 of them) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, read by `fugaro plan graph` |
| [spike-rs0.md](spike-rs0.md) | RS0: what the platform spike found, for RS3 and RS5 |

Supersedes the scheduling of [docs/repo-image-removal](../repo-image-removal/README.md) (resumed here
as `images`, D3605) and takes over the job naming of model-credentials-routing X6, X7 and X9.
