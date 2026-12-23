# Bitbucket project patterns

Status: plan only; nothing is implemented; all 21 tasks approved by the owner on 2026-12-21, none launched.

Owner: Dimi Paun. `spec.md` was written in session on 2026-12-21 from the owner's request, then reconciled and planned the same day.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as written |
| [reconciliation.md](reconciliation.md) | Findings F1–F18, decisions D4740–D4750 with the owner's answers (D4741, D4747 not the recommendation; D4745 amended after review), resolutions R1–R14, UNVERIFIED UV1–UV3. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 21 tasks in 5 levels; contract C1 breaks 5 edges, integration I1 re-joins them |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Related: [repos-add-bulk](../repos-add-bulk/) (`exclude_repos`, D4371–D4373), [bitbucket-token-types](../bitbucket-token-types/) (project tokens), [workspace-pattern-enrolment](../workspace-pattern-enrolment/).

Numbers taken: decisions D4740–D4759 (D4740–D4750 used), Checks 1510–1519 (1510 used).

No typo was fixed in `spec.md`.
