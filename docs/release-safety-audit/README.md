# Release safety audit

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md) for the current table. Spec owner: Dimi Paun (the owner). Date: 2026-12-01. Checked against `origin/main` at `19a991aff`, re-checked at `8beac5ca5` after review rounds 1, 2 and 3.

An audit of the paths where one mistake stops every user (release, update, the identity claim, CI), written after the 0.32.0 outage. The plan proves each released runner with a canary run on a sandbox installation after the tag, keeps one refused repository from stopping `fugaro update`, removes `credentials_service_ready`, and fixes five smaller things the audit found.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The audit, as received; no typo fixed |
| [reconciliation.md](reconciliation.md) | The capability map, assumptions A1–A4, findings F1–F35, decisions D3640–D3649 with the owner's answers (D3641, D3644 and D3646 amended after review), resolutions R1–R10, open items O1–O5, UNVERIFIED U1–U6. **Where it disagrees with spec.md, it wins** |
| [implementation-plan.md](implementation-plan.md) | 22 tasks in eight slices and seven levels, one of them owner-run (SB0), plus owner-run Check 991 gating RF1; no contract (two were weighed and dropped). Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**Numbers:** decisions D3640–D3649 (all used; D3650–D3659 reserved and unused); Checks 990–999 (Checks 990 and 991 used).

**Not the recommendation, and followed through:** D3641 as amended (a post-tag canary only) and D3648 (`runs show` gains the run's status and outcome, and Check 50 and the canary read it).
