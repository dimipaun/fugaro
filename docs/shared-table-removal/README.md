# The shared job table forgets what the project dropped

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun. Reconciled and planned 2026-12-05 against `origin/main` at `31146c3ab`. Fixes CR7 of [the coupling audit](../coupling-rigidity-audit/report.md), and CR11 with it.

With the job model switch off, `fugaro update` already retires a shared job the config stopped declaring, but leaves that job's row in the credentials service's tables. The plan has the update drop those rows in the same run, after the retirement, so a shared or review row lives as long as its job, a job kept for a run in flight included. Review found the ticket route reads a row's repository list alone; every credential call such a run makes is still refused, so it is recorded, not changed.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | A1–A2, findings F1–F9, resolutions R1–R8, decisions D3780–D3782, open item O1, UNVERIFIED U1–U2. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Three tasks (T1–T3) in two levels. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:** D3780, keep the row's `repos` list (confirmed after review). D3781, no ticket-route change (amended after review). D3782, the row follows the job.

**Numbers reserved:** decisions D3780–D3789 (D3783–D3789 unused; renumbered from D3760–D3769, which `docs/retire-agent-auth` took first; D3770–D3779 are reserved by `docs/intake-standalone`). No check.

**What waits on something external:** the owner's go for each task.

See [status](../status.md).
