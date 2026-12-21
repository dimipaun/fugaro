# Who may start a profile job

**Status: plan only; nothing is implemented; no task approved.** O1–O4 are answered (O2 is not the recommendation); O5 (accepted as today), O6 (refuse) and O7 (design review: fix the plan first, applied) are answered.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-20, against `89494fecb2`.

Since #5670 nothing grants `run.jobs.run` on a profile job, so only an owner can launch. The credentials service
takes the right, per profile job, and every launch goes through it. A caller sends a task ID and checked launch fields; the
service checks them, mints the run's ticket and starts the job. The CLI's direct launch goes in the same release.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1–F17, the owner's D4601–D4604, resolutions D4605–D4620, the answers to O1–O7, O7's follow-ups, and F17, UNVERIFIED U1–U6. **It wins over the spec** |
| [implementation-plan.md](implementation-plan.md) | 16 tasks in six slices and six levels, one contract, the critical path, the shared files and Checks 1451–1452. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D4601–D4620 (all used); Checks 1451–1452. They start above D4600 and Check 1450, the
highest on `main`.

Whoever merges this pull request adds its row to `docs/status.md` (CLAUDE.md, "`docs/status.md` follows the specs").

Round 3's fixes, the `PutLaunch` and ETag state machine of the launch mark (D4609), had a design security review on
2026-12-20 (O7). Its six fixes are applied to D4609, SVM and SV2; no task is approved.
