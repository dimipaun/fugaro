# Reconciliation: a default engine, a removal that sticks, and the engines-one-home follow-ups

Checked against `integration/0.50.0` at `d3bb34439d`, 2026-12-25. Where this disagrees with [spec.md](spec.md), this wins.

One capability (the engines of a project), in four slices; no capability map.

## Assumptions

- A1. "The project file" is this machine's `<project>.yaml` (`internal/localcfg`), which is also the runs bucket's project document.
- A2. "The node" is the published policy node (`internal/projectpolicy`), the only source a run and a launch resolve an engine from.
- A3. "The weakest engine" ranks by `config.Engine.Strength` alone; a name never breaks a tie, because strengths are unique (`validateEngineStrengths`).
- A4. The release is 0.50.0, the one `integration/0.50.0` becomes.
- A5. The follow-ups of #6834 to #6837 are taken as the issues wrote them; an item this document does not name is built as filed.

## Spec concept, what the repository has

| Spec | Repository |
| --- | --- |
| The default engine | `config.LayerEngine.Default` (`engine.default`), read as `engine.Config.Project`; written by `runEnginesUse` (`internal/cli/engines_use.go`) |
| The resolution's ranks | `engine.Resolve`, `resolveName` (`internal/engine/resolve.go`); `engine.Sources` |
| `from: default` | `engine.FromDefault`, in the vocabulary and named by no resolution today |
| Strength | `config.Engine.Strength`, read by `escalation.PickEngine` and nothing in the resolver |
| `engines list` | `runEnginesList`, `enginesListDoc`, `writeEnginesList` (`internal/cli/engines.go`) |
| `engines rm` and what points at an engine | `runEnginesRm`, `enginePointers` (`internal/cli/engines_set.go`) |
| A removal that reaches the node | `localcfg.NodeRemovals` (`node_removals`), `removedNames`, `clearReconciledRemovals`: pools, crafts and craft credentials only |
| The publish | `publishedEngines` (`internal/cli/project_cmd.go`), `policyNodeForPublish` (`internal/cli/init_policy_publish.go`) |
| The move | `enginesMoveStage`, `mergeReposEngines` (`internal/cli/update_engines_move.go`) |
| The stale machine's patch | the engines branch of `policyMigrationForIn`, `takeMergedEngines` (`internal/cli/init_policy_migrate.go`) |
| The effort stage | `effortsOnto`, `effortPublishWhat` (`internal/cli/update_effort_publish_stage.go`) |
| The node copy of `--strength` | `enginesNodeEngine`, the `bareStrength` case of `runEnginesSet` |

## Findings

- **F1 (Exists).** The default is `engine.default`, one scalar, so "at most one" holds by construction. `fugaro engines use NAME` writes it. → D5120.
- **F2 (Gap).** Nothing clears a pick. `engines use` takes exactly one argument (`cobra.ExactArgs(1)`) and only sets. `yamledit.RemoveKeyWithOptions`, `RemoveSeqItemByKey` and `RemoveSeqItemFieldByKey` already remove a scalar, a rule and a rule's member. → D5121, D5136, T2.
- **F3 (Gap).** With no rank naming an engine, `resolveName` answers none and the run uses the project's own craft models (`engineLayer` returns the zero layer). The fallback is one new lowest rank in `resolveName`; every caller goes through `engine.Resolve` (`launchEngine`, `run.resolveEngine`, `runEnginesList`), so no caller changes. → D5122, T1.
- **F4 (Exists).** `engine.FromDefault` is in `engine.Sources`, so `runstore` already accepts `from: default`. The console reads only the engine's name (`engine: 'label'` in `console/src/shared/schema.ts`). No wire version moves. → D5132.
- **F5 (Rule).** `update` turned model grades into `grade-strong` (strength 10) and `grade-strongest` (20) with no default (`gradeEngines`, `internal/cli/update_grades_migrate.go`). `escalation.PickEngine` reads a run with no engine as below the lowest (D4572), so today such a project runs its craft models and rung 2 takes `grade-strong`. With the fallback every run starts on `grade-strong` and rung 2 takes `grade-strongest`. → D5123, D5124, T3.
- **F6 (Gap).** "Starts running" needs a before and an after, and `update` keeps no marker (D5092 declined one). → D5124.
- **F7 (Exists).** `engines rm` already refuses an engine the default, a repository, an area or another engine's `extends` names (`enginePointers`): "is still used by the default: move them first". Only the wording changes. → D5133, T5.
- **F8 (Gap).** `publishedEngines` keeps an engine only the node holds, and `NodeRemovals` has no engines list (engines-one-home F14, O1). → D5125.
- **F9 (Rule).** `node_removals` is a local key (`localKeys`, `internal/localcfg/keyhome.go`), is cut from every published copy (`internal/localcfg/shared.go`) and is cleared once the node drops the name (`clearReconciledRemovals`). It cannot stop another machine's repos file. → D5127.
- **F10 (Gap).** The move takes this machine's repos-file engines even where a teammate's `update` already emptied the published layer (`enginesMoveStage.plan`, the `own` case), and the project file's merge keeps an engine one side added. So a removed engine returns from any stale repos file. → D5126, T7.
- **F11 (Rule).** `localcfg.Parse` decodes with `KnownFields(true)`. A new project key in the bucket's project file reaches a teammate's file through the merge. → D5137, U1.
- **F12 (Rule).** A removed list in a launcher-writable copy would let a launcher delete an engine; `shared.go` drops `node_removals`, `engines` and `engine` for that reason (D4130, D2607). The new key is dropped there too. → C-removed.
- **F13 (Gap).** A pick or an `extends` on the node can still name an engine this machine removes (a teammate's pick). Dropping it would leave the node naming an engine it lacks. → D5133.
- **F14 (Exists).** The stale machine's patch already names what it replaces (`replaced on the node:` in `policyMigrationForIn`), and the stage already knows whether the project file's merge ran (`takeMergedEngines` gets a nil `merged` when it did not). → D5128, T8.
- **F15 (Exists).** #6834 lists "the policy stage's `Check` plans before the project file's merge" with the fix `takeMergedEngines` on the dry-run merge. It is the same code as D5128 and is built with it. → T8.
- **F16 (Exists).** A bare `--strength` on a node-only engine copies the node's engine (`enginesNodeEngine`); a bare `--effort` does not. → D5131, T10.
- **F17 (Gap).** #6834 says the merged catalog is never checked with `config.ValidateEngines`; a strength tie on the node would make "weakest" ambiguous. → T11, which the fallback's release needs.
- **F18 (Rule).** A new `Config` field needs a registry row, the pinned row count (`cfmRegistryRows`, 609, stated in `docs/config-management`) and a `schemas/settings.schema.json` entry. → C-removed.
- **F19 (Rule).** `update` is safe with runs in flight: a run resolved its engine at bootstrap (`run.resolveEngine`, memoized), so neither the fallback nor a removal changes what it holds. A `--pr` follow-up that carries a removed engine is refused as today (`unknownEngineErr`, D4137). `docs/design/update-in-flight.md` gains the removal beside the retirement. → T6.
- **F20 (Wrong, in the issue).** #6835 names `reasonEngines` and `reasonEngineAreas` in `writers_labels.go`; no such symbol exists on the branch. T10 searches that file for the stale wording and says what it found.
- **F21 (Gap).** No `docs/releases/v0.50.0.md` exists yet; the notes are written when the release is cut (`docs/releases/README.md`). → After-deploy steps in the plan.
- **F22 (Gap).** A launch on this release with a job image behind it resolves the weakest engine at the launch and none in the run, until the nightly rebuild. → D5135.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5120 | How the default is stored (F1) | **The `engine.default` scalar; `fugaro engines use NAME` sets it.** Owner, 2026-12-25 (the recommendation). Declined: a `default: true` flag per engine, which needs a uniqueness check. |
| D5121 | How the default is cleared (F2) | **`fugaro engines use --none`**; with `--repo`, or `--area --name`, it clears that pick. Owner, 2026-12-25 (the recommendation). Declined: a new `engines default` command. |
| D5122 | "Weakest" when strength is optional (F3) | **The lowest strength, among engines that carry one; with none, no engine, as today.** Owner, 2026-12-25 (the recommendation). Declined: requiring a strength; ranking an unranked engine lowest. |
| D5123 | The fallback and the grade engines (F5) | **The fallback applies to every catalog with a strength, the grade engines included.** Owner, 2026-12-25 (the recommendation). A project that wants its old base adds a weaker engine (strengths 1 to 9 are free) or sets a default. Declined: skipping untouched grade engines; dropping the fallback. |
| D5124 | When `update` prints the weakest line (F6) | **On every `update` while no default is published and an engine has a strength.** Owner, 2026-12-25 (the recommendation). One line naming the engine and `fugaro engines use`. Declined: no line in `update`. |
| D5125 | #6833.1: `engines rm` and the node (F8) | **The removal reaches the node at the next `update`**, which prints one line. Owner, 2026-12-25 (the recommendation). Declined: `rm` writing the node at once; leaving the node alone. |
| D5126 | #6833.2: a removed engine and an old repos file (F10) | **It stays removed.** The move skips a removed name and says so. `fugaro engines set NAME` takes the name back. Owner, 2026-12-25 (the recommendation). **Amends D5092.** |
| D5127 | Where the removed record lives (F9, F11) | **A shared key in the project file, `engines_removed`**, a list of names that stays until `engines set NAME`. Owner, 2026-12-25 (the recommendation). Declined: `node_removals.engines`, which sticks on one machine only. |
| D5128 | #6833.3: a stale machine's engine over a teammate's (F14) | **Where no merge of the project file ran, `update` keeps the node's engine when the local one differs**, and prints one line naming it and `fugaro engines set`. Owner, 2026-12-25 (the recommendation). **Amends D5103.** |
| D5129 | #6833.4: the unpublished-edit refusal | **It stays.** Owner, 2026-12-25 (not the recommendation, which was to carry the edit over). No task. |
| D5130 | #6833.5: an effort-only edit | **`update` prints one line**: the engine, that its models were kept from the published policy, and `fugaro engines set`. Owner, 2026-12-25 (the recommendation). **Amends D5095.** |
| D5131 | #6833.6: `--effort` on a node-only engine (F16) | **It copies the node's engine and sets the effort.** Owner, 2026-12-25 (the recommendation). Declined: a refusal; leaving it. |
| D5132 | The fallback's rank and wire shape (F4) | Resolution: `from: default`, the existing `engine.FromDefault`. `engines list --json` keeps `default` as the pick and gains `weakest`, the name the fallback answers, present only when no default is set. |
| D5133 | Removing an engine something still names (F7, F13) | Resolution: `engines rm` keeps its refusal and names `fugaro engines use --none` when the default is the pointer. At publish, a removed engine the node's pick or an `extends` still names stays on the node, and `update` prints one line naming the pointer. Nothing is refused. |
| D5134 | A name in both `engines` and `engines_removed` | Resolution: the stated engine wins and the list entry is ignored; `engines set NAME` removes the entry in the same write. The load refuses neither. |
| D5135 | A launch ahead of its job image (F22) | Resolution: no gate. The run's own resolution is the answer, and the nightly rebuild closes the gap ("a writer never judges a reader's release"). |
| D5136 | `--none`'s shape (F2) | Resolution: `--none` takes no NAME and a NAME with it is refused. Bare, it removes `engine.default`; with `--repo`, that `engine.repos` entry; with `--area --name`, the rule; with all three, that repository's member of the rule. Clearing what is not set writes nothing, says so and exits 0. |
| D5137 | A teammate on an older CLI (F11) | Resolution: `engines_removed` is written only by `engines rm`, so a project that never removes an engine never carries it. Where it is carried, an older CLI's refusal names the key and `brew upgrade` is the fix; U1 says whether it is refused at all. |

D5138–D5139 are reserved and unused.

## Open items

None.

## Open tensions

None.

## UNVERIFIED

- **U1.** Whether a CLI of 0.49.0 refuses a project file that carries `engines_removed` (F11). `localcfg.Parse` is strict on this branch; the 0.49.0 merge path was not run. C-removed's builder runs a 0.49.0 binary against a file with the key and writes what it meets in the pull request.
- **U2.** #6834's open question from E1: whether a real installation with no default profile needs two updates to write one (`init_policy_migrate.go`). T15 checks it against the test rig and says so; only the owner's live `update` settles it.
- **U3.** #6836's 300 MB figure for a deeply nested `preflight` value is the issue's computation, not a measurement. T17's test measures it.
- **U4.** Each bullet of #6834 to #6837 was checked for the symbol or file it names (all exist except F20's), not reproduced.
