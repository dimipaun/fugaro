# Bitbucket project patterns

Status: plan only; nothing is implemented; no task approved.

Owner: Dimi Paun. `spec.md` was written in session on 2026-12-21 from the owner's request, then reconciled and planned the same day.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as written |
| [reconciliation.md](reconciliation.md) | Findings F1–F10, decisions D4740–D4746 with the owner's answers (D4741 not the recommendation), resolutions R1–R8, UNVERIFIED U1–U2. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 19 tasks in 5 levels; contract C1 breaks 3 edges, integration I1 re-joins them |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Related: [repos-add-bulk](../repos-add-bulk/) (`exclude_repos`, D4371–D4373), [bitbucket-token-types](../bitbucket-token-types/) (project tokens), [workspace-pattern-enrolment](../workspace-pattern-enrolment/).

Numbers taken: decisions D4740–D4759 (D4740–D4746 used), Checks 1510–1519 (1510 used).

No typo was fixed in `spec.md`.
