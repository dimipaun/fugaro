# Release safety audit

**Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md) for the current table. Spec owner: Dimi Paun (the owner). Date: 2026-12-01. Checked against `origin/main` at `19a991aff`, re-checked at `8beac5ca5` after review rounds 1, 2 and 3.

An audit of the paths where one mistake stops every user (release, update, the identity claim, CI), written after the 0.32.0 outage. The plan proves each released runner with a canary run on a sandbox installation after the tag, keeps one refused repository from stopping `fugaro update`, and fixes five smaller things (`credentials_service_ready` went in #4645) the audit found.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The audit, as received; no typo fixed |
| [reconciliation.md](reconciliation.md) | The capability map, assumptions A1–A4, findings F1–F35, decisions D3640–D3649 with the owner's answers (D3641 and D3644 amended after review; D3646 superseded by #4645), resolutions R1–R10, open items O1–O5, UNVERIFIED U1–U6. **Where it disagrees with spec.md, it wins** |
| [implementation-plan.md](implementation-plan.md) | 19 tasks in seven live slices and five levels, one of them owner-run (SB0); slice F (RF1, RF1d, RF2, RF3 and Check 991) is superseded by #4645; no contract (two were weighed and dropped). Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**Numbers:** decisions D3640–D3649 (all used; D3650–D3659 reserved and unused); Checks 990–999 (Check 990 used; 991 dropped with slice F).

**Not the recommendation, and followed through:** D3641 as amended (a post-tag canary only) and D3648 (`runs show` gains the run's status and outcome, and Check 50 and the canary read it).
