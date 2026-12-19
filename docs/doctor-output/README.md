# `fugaro doctor` output

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-18, against `origin/main` at `65e1deb9a5`.

`fugaro doctor` shows progress while it reads, runs its checks in parallel, and prints one layout for every view:
the action blocks, security first, one short line and one fix command per finding, the long text behind
`--explain`, counts that match, and a summary when something is listed. Five display bugs are fixed, and the
update behaviour behind two stale pieces of advice is investigated.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Modules, findings F1–F16, decisions D4490–D4493 with the owner's answers, resolutions D4494–D4506, UNVERIFIED U1–U4. **It wins over the spec** |
| [implementation-plan.md](implementation-plan.md) | 11 tasks in three slices and five levels, the critical path, the shared files and Checks 1400–1401. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:**
- decisions D4490–D4509: D4490–D4506 used, D4507–D4509 reserved and unused;
- Checks 1400–1409: 1400–1401 used, 1402–1409 reserved and unused.

The blocks start above D4480–D4489 (docs/one-project-file) and Checks 1390–1399 (docs/fixes-after-0-43-0-followups),
the highest on `main`; no documents pull request was open.

**What this amends.** The owner's doctor-screen rulings of 2026-10-30 (PR #1428) and 2026-12-08 (PR #5046) stand;
D4491 keeps their action blocks against the spec's D2, and D4492 keeps the one-line clean run against the spec's D6.

**Builds on** [update-output](../update-output/)'s summary block, `report.SummaryBlock`, already merged (#5932).

No spec typo was fixed.
