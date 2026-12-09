# What the credentials service does when a run's credentials run out

**Status: plan only; nothing is implemented; no task approved.**

Spec owner: Dimi Paun. Date: 2026-12-09. Checked against `origin/main` at `dafd6f2434`.

One setting, `pause.on_exhausted` (an ordered list ending in `halt` or `pause`, default `[pause]`), says what a run does when its credentials are exhausted and the wait is over `wait_in_job`. It replaces `pause.mode` and deletes the retired `fallback` readers; `continue:<token>` (keep serving on an OAuth token past its included usage, spending extra credits) is a second slice behind an owner-run live check.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received, with no typo fixed |
| [reconciliation.md](reconciliation.md) | Findings F1 to F9, decisions D3850 to D3853, open items O1 and O2 |
| [implementation-plan.md](implementation-plan.md) | 12 tasks in 2 slices; nothing approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph |

Numbers taken: D3850 to D3859 (D3850 to D3853 used), Check 1040 (reserved for the extra-usage check), findings F1 to F9.
