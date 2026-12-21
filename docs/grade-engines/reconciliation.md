# Grades pick an engine: reconciliation

Checked against `main` at `3872153aae` on 2026-12-19. Where this disagrees with [spec.md](spec.md), this wins.

The owner's direction, given while reconciling: grades duplicate engines, so **grades go**. Engines gain a `strength`, and the escalation ladder picks the next engine up. The spec's overlay question and its credential question fall away: the owner chose the whole engine, and dropped the grade's credential.

## Assumptions

- "Nuke the grades" means every grade surface goes: `model_grades` in the project layer, the policy node and a repository file; the task's `model_grade`; `applyGrade`; and the credentials service's per-grade list. The ladder's rung numbers stay.
- Rung 2 is the only rung that changes its model (`internal/escalation/decide.go`, "only rung 2 has one"). Rung 3's review and merge judge run on the repository's own engine, as today.

## Findings

- **F1 (Duplicate).** A grade is a one-craft engine plus a credential under a name the ladder knows. `config.ModelGrades` (`internal/config/grades.go`) holds `strong` and `strongest`, each a `config.Craft`, and is project-only (`internal/config/lifted.go`). An engine (`config.Engine`, `internal/config/engines.go`) names a model per craft and is project-only too (D4122). → D4570.
- **F2 (Not wired).** The ladder never launches in production. `tick.Ladder` (`internal/orchestrator/tick.go`) is set by no non-test code, and `LadderLauncher` has only test stubs. No production code writes `task.Spec.ModelGrade`. A grade reaches a run only through a hand-written task. → D4577; wiring the launcher is out of scope.
- **F3 (Already retired, half; mostly dead).** A grade's credential is already retired as a write: `fugaro accounts grade set` refuses (`internal/cli/accounts_craft.go`), and `model_grades.*.access` has a retired writer (`internal/cli/writers_craft_access.go`; docs/model-credentials-routing F46). The read side remains: `applyGrade` writes `grade.Access` into the coder and judge crafts (`internal/runner/routing.go`), `stubAccess` serves `resolved.Grades` (`internal/runner/access_stub.go`), `craft.Resolved.Grades` (`internal/craft/access.go`), `LegacyAccess` (`internal/craft/legacy.go`), and the per-repository record's `Grades` (`internal/creds/repoaccess.go`). Of these, only `applyGrade`'s write and `stubAccess` run: nothing outside `internal/creds` reads or writes the record, and nothing reads `X-Fugaro-Access-Grade` (`internal/credsvc/access_wire.go`, `internal/gateway/accesswire.go`). → D4575.
- **F4 (Constraint).** `applyGrade` writes the coder slot, re-applies a `roles: {reviewer: coder}` mapping, and writes the coder's and judge's access. A challenger arm refuses a grade (`internal/runner/shadow.go`). The launch adds the grade's model to its checks (`launchRunModels`, `internal/cli/run.go`). The orchestrator's launcher lists a grade among fields it does not carry (`internal/cli/orchestrator_launcher.go`). → D4574, D4577.
- **F5 (Constraint).** The ladder speaks grades: `escalation.Grade`, `Row.Grade` and the rigor defaults (`internal/escalation/thresholds.go`: `strong` for poc, startup and pro; `strongest` for critical and hotfix), `r2Grade` raising a critical-path item to `strongest` (`decide.go`), `Step.Grade`, `LadderRequest.Grade` and the launch line (`internal/orchestrator/escalate_launch.go`), and `escalation.r2_coder` in the local config (`internal/localcfg/escalation.go`). `escalation.merge_judge` names a grade and has no reader (docs/merge-judge-slot F9). → D4572, D4578.
- **F6 (Fits).** The run's request is already the narrowest engine rank (`engine.Resolve`, `internal/engine/resolve.go`), and the runner reads engines from the published node (`internal/runner/engine.go`). A rung-2 launch that sets `task.Engine` therefore needs no new resolution, and images one release behind run it correctly. → D4574.
- **F7 (Gap).** An engine has no order. `config.Engine` holds a description, `extends` and crafts. → D4571.
- **F8 (Interaction).** docs/merge-judge-slot (#5986) rules that a grade beats the judge craft (D4592) and makes the launch grade-aware (D4596). With no grade, both become dead code. → D4579.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4570 | Keep grades beside engines? | **Remove grades** (owner, 2026-12-19): they duplicate engines. |
| D4571 | How does the ladder order engines? | **`strength`, an optional integer on an engine** (owner, 2026-12-19). Strengths are unique across the catalog: publish refuses two engines with the same one, naming both (owner). An engine with no strength is never escalated to. `extends` does not pass a strength down. |
| D4572 | Which engine does rung 2 pick? | **The next strength above the run's own engine; critical and hotfix take the highest** (owner, 2026-12-19). A critical-path item also takes the highest, as `r2Grade` raises it to `strongest` today. |
| D4573 | And when the run has no engine, or one with no strength? | **The lowest strength** (the highest for critical and hotfix) (owner, 2026-12-19). When nothing above the run's engine exists, or no engine has a strength, the rung refuses and asks, as an unset grade does (D2039). |
| D4574 | Does rung 2 run the whole engine or overlay it? | **Whole engine** (owner, 2026-12-19). The rung sets `task.Engine`; "my engine plus a stronger coder" is an engine that `extends` the repository's. |
| D4575 | What happens to a grade's credential? | **Removed** (owner, 2026-12-19). The write side is already retired (F3); the read side goes: `applyGrade`'s access write, `stubAccess`'s grade branch, `craft.Resolved.Grades`, `LegacyAccess`'s grade rule and the per-repository record's `Grades`. The record and the handed access keep reading a `grades` member they meet and ignore it; they stop writing it. Security path: lands on the owner's word. |
| D4576 | Resolution: migration. | `fugaro update` turns each grade the published layer sets into an engine: `grade-strong` (strength 10) and `grade-strongest` (strength 20), each with the grade's model as its `coder` craft. The judge and the first-line review follow the coder by craft inheritance, as they followed the grade. It drops `defaults.model_grades` from the layer and publishes. An engine already holding one of those names keeps it, and update says in one line that the grade was not migrated. A strength already taken leaves the migrated engine without one, with one line naming `--strength` (amended after review round 3). A grade's `access`, if any, is dropped with one line naming the routing table. Runs in flight are untouched: none carries a grade from the ladder (F2), and each holds its own copy of the layer. |
| D4577 | Resolution: retired inputs. | `model_grades` in a repository's `fugaro.yaml` stays a lifted key, dropped and named, now pointing at `fugaro engines set --strength`. `defaults.model_grades` in the project layer is lifted the same way after migration. The task's `model_grade` stays in the schema, marked retired, so the task format keeps its version; a runner refuses a task that carries one, naming `--engine`. `escalation.r2_coder` and `escalation.merge_judge` in the local config are read, warned about once and ignored. `fugaro accounts grade` is deleted. |
| D4578 | Resolution: the ladder's vocabulary. | `escalation.Grade` becomes a pick, `next` or `highest`. The rigor defaults keep today's split: `next` for poc, startup and pro, `highest` for critical and hotfix. `Step` and `LadderRequest` carry the picked engine's name, and the launch line names it ("at engine grade-strong"). The pick is a pure function of the catalog's strengths, the run's engine and the pick. |
| D4579 | #5986 (merge-judge slot) has grade rules that this makes dead. Amend it before it lands, or land it and remove them here? | **Amend #5986 now** (owner, 2026-12-19). #5986's D4592 now says the judge craft wins over a grade, and D4596 is withdrawn: no code is written only to be deleted. |

## Open tensions and items

None.

## UNVERIFIED

- Whether any person launches hand-written tasks with `model_grade` today. No production writer was found (F2).
- Whether the website's escalation pages describe grades beyond `website/content/cli-reference.md`.

Implementation note (X1a): a repository file's `model_grades.<grade>.access`, and a grade name other than `strong` and `strongest`, are dropped with the block and named nowhere. Only `model_grades.strong.model` and `model_grades.strongest.model` stay lifted keys a file is told about.
