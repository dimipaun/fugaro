# The shared job table forgets what the project dropped

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun. Reconciled and planned 2026-12-05 against `origin/main` at `31146c3ab`. Fixes CR7 of [the coupling audit](../coupling-rigidity-audit/report.md), and CR11 with it.

With the job model switch off, `fugaro update` already retires a shared job the config stopped declaring, but leaves that job's row in the credentials service's tables. The plan has the update drop those rows in the same run, after the retirement, so a shared or review row lives as long as its job, a job kept for a run in flight included. Review found the ticket route admits on a row's repository list alone; the plan fixes that too.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | A1–A2, findings F1–F9, resolutions R1–R7, decisions D3760–D3761, open items O1–O2, UNVERIFIED U1–U2. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Four tasks (T1–T4) in two levels. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:** D3760, keep the row's `repos` list (as recommended; amended after review, O2 asks to confirm). D3761, fix the ticket route in this plan (not the recommendation).

**Numbers reserved:** decisions D3760–D3769 (D3762–D3769 unused; the highest taken before was D3759). No check.

**What waits on something external:** the owner's go for each task, and the owner's explicit word at landing T4 (a credentials-service path).

See [status](../status.md).
