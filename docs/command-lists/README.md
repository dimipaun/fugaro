# A workflow command is a list of lines

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` was written by the agent in session on 2026-12-11 from issue #5262 and the owner's answers (the list form only, lines joined at load, the six keys in `fugaro.yaml` and the project layer); reconciled and planned the same day.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as first written, unchanged since |
| [reconciliation.md](reconciliation.md) | Findings F1–F13, resolutions R1–R8, decisions D3950–D3954 (D3950 amended after review) with the owner's answers; wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 9 tasks in one release, plus T10 after it outside the graph; `fugaro.yaml` version 2; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D3950–D3969 (D3950–D3954 used), Checks 1120–1129 (1120 used).

No typo was fixed in `spec.md`.

The release that ships this plan also ships every task of [docs/test-shards](../test-shards/README.md) (D3974, D3978): its readers decode version 2 with shards.
