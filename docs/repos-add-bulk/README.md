# `repos add` enrols many repositories at once

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: the author of issue #5780 (`paulkore`), with its two comments. Reconciled and planned on 2026-12-16.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | Issue #5780 and its comments, as received |
| [reconciliation.md](reconciliation.md) | Findings F1–F15, decisions D4360–D4365 with the answers (D4364 and D4365 amended after review), resolutions R1–R7. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 4 tasks in three levels. Nothing is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4360–D4369 (D4360–D4365 used), Checks 1330–1339 (1330 used).

D4361 is not the recommendation: an `exclude_repos` list per provider replaces a `--bitbucket-project` flag.

No typo was fixed in `spec.md`.
