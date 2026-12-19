# What a config-writing command prints

**Status: plan only; nothing is implemented; no task approved (CP, added 2026-12-19 at the owner's word, is not yet approved).** Every decision is answered.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-19, against `origin/main` at `f4c2601b48`.

A command that writes config and then publishes it (`models use`, `models provider`, `settings set`, `secrets`
expiry, `accounts` cascade/craft/pool, project binaries) prints three lines for a one-key layer change: what changed,
where it is saved, and how many repositories read it. Hashes, backups and internal copies go to the command's log.
`config publish` loses the same detail lines. `fugaro update` and every other command print what they print today.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received. Its sample's two 64-character hashes are shortened with "…"; nothing else changed |
| [reconciliation.md](reconciliation.md) | Findings F1–F9, decisions D4560–D4562 with the owner's answers, resolutions D4563–D4569 and D4590, nothing UNVERIFIED. **It wins over the spec** |
| [implementation-plan.md](implementation-plan.md) | 11 tasks in three slices and four levels, the critical path, the shared files and Check 1440. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D4560–D4569 (all used) and D4590 (CP; D4570–D4589 are docs/grade-engines'); Checks 1440–1449 (1440 used, 1441–1449 reserved and unused).
They start above D4559 and Check 1432 (docs/cloud-skills-plugins), the highest on `main`.

**Builds on** [update-output](../update-output/)'s reporter, merged. That plan leaves these commands' lines alone (its
S1); this one takes them.
