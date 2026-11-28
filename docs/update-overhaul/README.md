# Update overhaul

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-11-28, against `origin/main` at `4e0a5041f`.

`fugaro update` becomes a fast, hands-off, project-wide command: a repeat run changes nothing and finishes in
well under a minute, a Fugaro or Claude Code version change rebuilds no image, independent steps run at once,
and one update covers every repository. A secrets audit asks what still bypasses the credentials service.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | The module map, findings F1–F39, decisions D3460–D3478 with the owner's answers, open items O1–O6, UNVERIFIED U1–U4. **It wins over the spec** |
| [secrets-audit.md](secrets-audit.md) | Requirement 5's report: items S1–S25 and couplings P1–P3, for the owner's review before any migration |
| [implementation-plan.md](implementation-plan.md) | 20 tasks in five slices and five levels, the critical path, the shared files and Checks 960–962. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:**
- decisions D3460–D3499: D3460–D3478 used, D3479–D3499 reserved and unused;
- Checks 960–969: 960–962 used, 963–969 reserved and unused.

The blocks start above D3459 and Check 959, the highest on `main` (`docs/ground-rules/README.md`).

**What this amends.**
- `docs/ground-rules/`: D3420 and task UO4a: `--repo` is hidden and deprecated, not deleted (D3461); D3446 and task VS3b: age leaves `update`'s stale set (D3468).
- `docs/update-from-anywhere/`: task U12 deletes `--repo` two releases after UO4a ships (D3461).

**What it builds on.** ground-rules UO2, VS3b and VS4, and update-from-anywhere I1. The tasks that need them
wait for them to merge.

No spec typo was fixed.
