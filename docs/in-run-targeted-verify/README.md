# In-run targeted verification

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-11-28, against `origin/main` at `c5f777f72`.

A run's stages verify only what changed since the last passing verify; the last verify before the outcome runs the whole run's selection. The memory peak that stalled a probe is cut first.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1-F6, decisions D3500-D3502, open item O1. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | Tasks TV1-TV5. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D3500-D3519 (D3500-D3502 used). No typo was fixed in the spec.
