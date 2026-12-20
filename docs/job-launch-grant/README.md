# Who may start a profile job

**Status: plan only; nothing is implemented; no task approved.** D4601–D4604 are answered; O1–O4 wait on the owner.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-20, against `89494fecb2`.

Since #5670 nothing grants `run.jobs.run` on a profile job, so only an owner can launch. The credentials service
takes the right, per profile job, and every launch goes through it. A caller sends a task ID and the service checks
it, mints the run's ticket and starts the job.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1–F16, the owner's D4601–D4604, resolutions D4605–D4620, open items O1–O4, UNVERIFIED U1–U6. **It wins over the spec** |
| [implementation-plan.md](implementation-plan.md) | 12 tasks in six slices and four levels, one contract, the critical path, the shared files and Checks 1451–1452. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D4601–D4620 (all used); Checks 1451–1452. They start above D4600 and Check 1450, the
highest on `main`.
