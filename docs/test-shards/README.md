# A workflow's test is a list of shards

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` was written by the agent in session on 2026-12-11 from issue #5265 and the owner's answers: shards in `fugaro.yaml` version 2 beside command-lists' list form, `env` conditions set by `fugaro run --env`, the agent's pick through `fugaro verify test --shard`, and the issue's final-verify rule. Reconciled and planned the same day.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as first written, less one out-of-scope line (below) |
| [reconciliation.md](reconciliation.md) | Findings F1–F24, resolutions R1–R11, decisions D3970–D3981 (D3973 amended after review) with the owner's answers; wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 14 tasks in four levels, in command-lists' release; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Depends on [docs/command-lists](../command-lists/README.md) (version 2, the list form of `run`).

Numbers taken: decisions D3970–D3989 (D3970–D3981 used), Checks 1130–1139 (1130 used).

No typo was fixed in `spec.md`. One line was removed from its out-of-scope list on the owner's word (2026-12-11): tying a cache entry's `warm` (#5264) to a shard, which belongs to another spec.
