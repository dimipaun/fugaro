# Account tokens reach the credentials bundle

Status: plan only; nothing is implemented; no task approved. Progress is in [docs/status.md](../status.md).

Owner: Dimi Paun. `spec.md` holds issue #5285 as filed, unchanged. It was reconciled and planned on 2026-12-13.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1–F14 and decisions D4150–D4154 with the owner's answers. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | 9 tasks in 2 levels; nothing is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph for `fugaro plan graph` |

Numbers taken: decisions D4150–D4169 (D4150–D4154 used), Checks 1190–1199 (1190 used).

No typo was fixed in `spec.md`.

Until the fix ships: an account whose token is only in its project container is served once the owner runs `gcloud secrets versions access latest --secret <the account's container> | fugaro creds set claude-oauth-token-<account>` from their own terminal.
