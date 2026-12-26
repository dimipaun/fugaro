# Reconciliation: a default engine, a removal that sticks, and the engines-one-home follow-ups

Checked against `integration/0.50.0` at `d3bb34439d`, 2026-12-25; amended the same day after review rounds 1, 2 and 3, and re-checked against `main` at `dbd9ddb0fb`, which took that branch in. The work lands on `main`; the spec's base line is out of date. Where this disagrees with [spec.md](spec.md), this wins.

One capability (the engines of a project), in four slices; no capability map.

**The weakest fallback is dropped** (D5168, the owner after review round 1): with no default a run uses no engine, as today. Spec §1.3, §1.6, §1.7, §1.10 and the fallback half of §1.8 are not built.

## Assumptions

- A1. "The project file" is this machine's `<project>.yaml` (`internal/localcfg`), which is also the runs bucket's project document.
- A2. "The node" is the published policy node (`internal/projectpolicy`), the only source a run and a launch resolve an engine from.
- A3. Withdrawn with the fallback (D5168).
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

- **F1 (Exists).** The default is `engine.default`, one scalar, so "at most one" holds by construction. `fugaro engines use NAME` writes it. → D5150.
- **F2 (Gap).** Nothing clears a pick. `engines use` takes exactly one argument (`cobra.ExactArgs(1)`) and only sets. `yamledit.RemoveKeyWithOptions` and `RemoveSeqItemByKey` already remove a scalar and a rule; nothing removes one member of a rule. Today `--name` without `--area` is refused. → D5151, D5166, T2.
- **F3 (Gap).** With no rank naming an engine, `resolveName` answers none and the run uses the project's own craft models (`engineLayer` returns the zero layer). The spec's fallback would be one new lowest rank there, reaching every caller of `engine.Resolve`. → D5152, D5168.
- **F4 (Exists).** `engine.FromDefault` is in `engine.Sources`, so `runstore` already accepts `from: default`. The console reads only the engine's name (`engine: 'label'` in `console/src/shared/schema.ts`). No wire version moves. → D5162 (withdrawn).
- **F5 (Rule).** `update` turned model grades into `grade-strong` (strength 10) and `grade-strongest` (20) with no default (`gradeEngines`, `internal/cli/update_grades_migrate.go`). `escalation.PickEngine` reads a run with no engine as below the lowest (D4572), so today such a project runs its craft models and rung 2 takes `grade-strong`. With the fallback every run starts on `grade-strong` and rung 2 takes `grade-strongest`. → D5153, D5168.
- **F6 (Gap).** "Starts running" needs a before and an after, and `update` keeps no marker (D5092 declined one). → D5154.
- **F7 (Exists).** `engines rm` already refuses an engine the default, a repository, an area or another engine's `extends` names (`enginePointers`): "is still used by the default: move them first". Only the wording changes. → D5163, T5.
- **F8 (Gap).** `publishedEngines` keeps an engine only the node holds, and `NodeRemovals` has no engines list (engines-one-home F14, O1). → D5155.
- **F9 (Rule).** `node_removals` is a local key (`localKeys`, `internal/localcfg/keyhome.go`), is cut from every published copy (`internal/localcfg/shared.go`) and is cleared once the node drops the name (`clearReconciledRemovals`). It cannot stop another machine's repos file. → D5157.
- **F10 (Gap).** The move takes this machine's repos-file engines even where a teammate's `update` already emptied the published layer (`enginesMoveStage.plan`, the `own` case), and the project file's merge keeps an engine one side added. So a removed engine returns from any stale repos file. → D5156, T7.
- **F11 (Exists, corrected after review round 1).** An older CLI does not refuse a key it does not know: at `v0.49.0` the load sets it aside (`setAsideUnknown`, `internal/localcfg/configfile.go`) with the warning "the config holds engines_removed, which this release does not know: left as it is", and its publish of the project file keeps the key in the bucket's copy (read at the tag in review round 3: `projectOurs` and `withBaseUnknownKeys` carry unknown keys, `mergeProjectKeys` keeps a key only the other side added; `withoutUnknownKeys` feeds validation only). So a teammate on 0.49.0 carries on, ignores the list and can republish a removed engine from their repos file until they upgrade. → D5167.
- **F12 (Rule, corrected after review round 1).** The copy that carries `engines_removed` is the project document, which only operators can write (`docs/bucket-iam/spec.md`; D4102 of docs/engines-one-home). In an agent's session `WithPublished` (`internal/localcfg/keyhome.go`) takes every project key from the published document and `publishProjectConfig` returns early on the agent mark; but where no project document is published yet the session reads the local file (`agentNoDoc`, `internal/cli/update_pin.go`), so the list needs its own fence there (D5174). The legacy shared config names what it never carries (`sharedForbidden`, `sharedNeverPublished` in `internal/cli/sharedcfg.go`; the drop in `internal/localcfg/shared.go`): the new key joins `engines` there for consistency, not as the fence. → T4, T6.
- **F13 (Gap).** A pick or an `extends` on the node can still name an engine this machine removes (a teammate's pick). Dropping it would leave the node naming an engine it lacks. → D5163.
- **F14 (Exists).** The stale machine's patch already names what it replaces (`replaced on the node:` in `policyMigrationForIn`), and the stage already knows whether the project file's merge ran (`takeMergedEngines` gets a nil `merged` when it did not). → D5158, T8.
- **F15 (Exists).** #6834 lists "the policy stage's `Check` plans before the project file's merge" with the fix `takeMergedEngines` on the dry-run merge. It is the same code as D5158 and is built with it. → T8.
- **F16 (Exists).** A bare `--strength` on a node-only engine copies the node's engine (`enginesNodeEngine`); a bare `--effort` does not. → D5161, T10.
- **F17 (Gap).** #6834 says the merged catalog is never checked with `config.ValidateEngines`. `EngineRoutingProblems` already refuses the publish at the two places the catalog is built (`policyNodeForPublish`, the generation-behind patch); its third caller, `unrouted` in the move, probes one engine and is left alone. → T11.
- **F18 (Rule, corrected after review round 1).** A new `Config` field needs a row in `internal/settings/registry.go` (`TestRegistryCoversEveryConfigField`, `internal/settings/registry_test.go`), the pinned row count (`cfmRegistryRows`, 609, stated in `docs/config-management`) and a `schemas/settings.schema.json` entry. → T4.
- **F19 (Rule, corrected after review rounds 1 and 2).** A run resolves its engine once per execution (`run.resolveEngine` is memoized in the process). A resume is a new task that copies the paused one (`resumeTask`, `internal/cli/resume_task.go`) and bootstraps through `resolvePolicy` and `applyEngine` again; `resolveEngine` refuses only a name the task itself carries. So a paused run launched with `--engine`, or a carried follow-up, ends `config_invalid` on a removed engine, and one whose engine came from a pick resumes on what the node then resolves. A `--pr` follow-up on a removed engine is refused (`unknownEngineErr`, D4137). → D5173, T6.
- **F20 (Wrong, in the issue).** #6835 names `reasonEngines` and `reasonEngineAreas` in `writers_labels.go`; no such symbol exists on the branch. T10 searches that file for the stale wording and says what it found.
- **F21 (Gap).** No `docs/releases/v0.50.0.md` exists yet; the notes are written when the release is cut (`docs/releases/README.md`). → After-deploy steps in the plan.
- **F22.** Withdrawn with the fallback (D5168).
- **F23 (Rule, review round 1).** `applyEngine` refuses a challenger arm whose engine names a coder model, and both grade engines name one: under the fallback every arm of a grade-migrated project would be refused. → D5168.
- **F24 (Rule, review round 1).** `launchEngine` feeds the resolved lineup into the launch's allowed-model and pool checks, so the fallback would judge every launch by the weakest engine's models from the `brew upgrade` on, before any `update`. → D5168.
- **F25 (Rule, review round 1).** A `--pr` follow-up carries the record's engine whatever rank chose it (`internal/cli/followup.go`, D4129), so under the fallback every pull request would be pinned to the weakest engine and refused once it was removed. → D5168.
- **F26 (Rule, review round 1).** `PickEngine` answers false with nothing above the run's engine: a project with one ranked engine would lose rung 2 under the fallback. → D5168.
- **F27 (Gap, review round 1).** `userSave` (`internal/cli/user.go`) renders from a whole `Config` and has 19 callers, several inside `update`. A compare-and-swap there is a new refusal inside `update`, and keeping comments needs another write path. → D5169.
- **F28 (Gap, review round 1).** `takeMergedEngines` copies only `Engines` and `Engine` from the merged project file; the removed list must come with them or the first `update` after a teammate's removal plans from the old list. → T6.
- **F29 (Rule, review round 1).** `website/content/cli-reference.md` is generated from the commands' help and pinned (`internal/cli/docs_website_cliref_test.go`): a task that changes a command's help edits it. → T2, T5, T10.
- **F30 (Gap, review rounds 1 and 2).** `publishedEngines` has four callers: `policyConfigDrift`, `buildProjectPolicy` (so `fugaro project policy publish` drops a removed engine too), the generation-behind patch, and `publishedEnginesCatalog` in the effort stage. → T6, which prints the same line at each publish and keeps the effort stage from adding the engine back.
- **F31 (Gap, review round 2).** `configmerge.mergeValue` merges mappings key by key and a list whole: two machines that each remove an engine between publishes would conflict on a list. → D5175.
- **F32 (Rule, review round 2).** `TestExplicitEmptyValueIsNotAnAbsentKey` (`internal/configmerge`) pins that a null and an absent key differ. #6834's null `defaults:` case is fixed where the move calls `configmerge.NodeEqual` (`enginesMoveStage.plan`), not in `configmerge`. → T12.
- **F33 (Rule, review round 2).** `TestUpdateEngineMovePublishesPastAStaleGeneration` (`internal/cli/update_engines_move_test.go`) pins `replaced on the node: deep` on a rig where no merge ran: the behaviour D5158 reverses. → T8 rewrites it.
- **F34 (Rule, review round 2).** A registry row with no proven writer must be listed in `internal/cli/testdata/writer_gaps.golden` (`TestWriterConformanceStrict`). → T4, T5.
- **F35 (Wrong, in the plan's first draft).** Check 1730 is not run, so no check can borrow its result. Project `fugaro` holds no engine today and routes `claude-opus-5-5` (read 2026-12-25 with `fugaro engines list` and `fugaro routing ls`). → Check 1750 names its own engine and that model.
- **F37 (Gap, review round 3).** `publishedEngines` overrides only a pick member the file states (`enginePickStated`; "a file that states neither keeps the node's whole"), and `engines list` reads the node. A removed `engine.default` is silence, so the node would keep the old default. → D5177, D5179, T21.
- **F38 (Rule, review round 3).** `config.ValidateEngines` refuses a pick that names no catalog engine, at 0.49.0 too: a teammate on 0.49.0 cannot load a project file whose pick is `none`. → D5177.
- **F39 (Gap, review round 3).** After the generation-behind patch, `policyConfigDrift` runs. If the node's engine is kept while the file differs, `engines` is drift on a machine behind the node: the D854 refusal on every `update`, or a silent overwrite on the next one. → D5178, T8.
- **F40 (Wrong, in the plan's second draft).** The helper that swaps in a longer fix after the cap is the `named` closure in `update_engines_move.go`, not `gradeMigration.named`. #6834's null `defaults:` conflict rises in the layer stage's merge after the move's cut, not at the move's `configmerge.NodeEqual` call. → T13, T12.
- **F36 (Exists, review round 2).** #6837 lists `internal/config/engines_validate.go`; it holds no "project layer" or `defaults.engine` wording. T19 leaves it alone.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5150 | How the default is stored (F1) | **The `engine.default` scalar; `fugaro engines use NAME` sets it.** Owner, 2026-12-25 (the recommendation). Declined: a `default: true` flag per engine, which needs a uniqueness check. |
| D5151 | How the default is cleared (F2) | **`fugaro engines use --none`**; with `--repo`, or `--area --name`, it clears that pick. Owner, 2026-12-25 (the recommendation). Declined: a new `engines default` command. How the clear is written is D5177. |
| D5152 | "Weakest" when strength is optional (F3) | First answer: the lowest strength, among engines that carry one (owner, 2026-12-25, the recommendation). **Withdrawn by D5168.** |
| D5153 | The fallback and the grade engines (F5) | First answer: it applies to every ranked catalog, the grade engines included (owner, 2026-12-25, the recommendation). **Withdrawn by D5168.** |
| D5154 | When `update` prints the weakest line (F6) | First answer: on every `update` while it holds (owner, 2026-12-25, the recommendation). **Withdrawn by D5168.** |
| D5155 | #6833.1: `engines rm` and the node (F8) | **The removal reaches the node at the next `update`**, which prints one line. Owner, 2026-12-25 (the recommendation). Declined: `rm` writing the node at once; leaving the node alone. |
| D5156 | #6833.2: a removed engine and an old repos file (F10) | **It stays removed.** The move skips a removed name and says so. `fugaro engines set NAME` takes the name back. Owner, 2026-12-25 (the recommendation). **Amends D5092.** |
| D5157 | Where the removed record lives (F9, F11) | **Shared, in the project file.** Owner, 2026-12-25 (the recommendation). Declined: `node_removals.engines`, which sticks on one machine only. The key's name and shape are D5175. |
| D5158 | #6833.3: a stale machine's engine over a teammate's (F14) | **Where no merge of the project file ran, `update` keeps the node's engine when the local one differs**, and prints one line naming it and `fugaro engines set`. Owner, 2026-12-25 (the recommendation). **Amends D5103.** How it converges is D5178. |
| D5159 | #6833.4: the unpublished-edit refusal | **It stays.** Owner, 2026-12-25 (not the recommendation, which was to carry the edit over). No task. |
| D5160 | #6833.5: an effort-only edit | **`update` prints one line**: the engine, that its models were kept from the published policy, and `fugaro engines set`. Owner, 2026-12-25 (the recommendation). **Amends D5095.** |
| D5161 | #6833.6: `--effort` on a node-only engine (F16) | **It copies the node's engine and sets the effort.** Owner, 2026-12-25 (the recommendation). Declined: a refusal; leaving it. |
| D5162 | The fallback's rank and wire shape (F4) | Withdrawn by D5168. `engines list` already prints `default: none` and needs no change. |
| D5163 | Removing an engine something still names (F7, F13) | Resolution: `engines rm` keeps its refusal and names `fugaro engines use --none` when the default is the pointer. At publish, a removed engine the node's pick or an `extends` still names stays on the node, and `update` prints one line naming the pointer. Nothing is refused. **Confirmed by the owner, 2026-12-25** (the recommendation). Resolution beside it: `engines rm` on a node-only engine checks this file's pointers only. |
| D5164 | A name in both `engines` and `engines_removed` | Resolution: the stated engine wins and the list entry is ignored; `engines set NAME` removes the entry in the same write. The load refuses neither. |
| D5165 | A launch ahead of its job image (F22) | Withdrawn by D5168. |
| D5166 | `--none`'s shape (F2) | Resolution, **amended after review rounds 1, 2 and 3**: `--none` takes no NAME and a NAME with it is refused. Bare, it writes `engine.default: none`; with `--repo`, `engine.repos.REPO: none`; with `--area GLOB --name RULE`, it removes the rule whose `match` is GLOB, refused when its name is not RULE; with `--name RULE` alone, it removes the rule of that name that has no `match` (the one `use --area --name --repo` writes). `--repo` with `--area` is refused under `--none`: nothing removes one member of a rule. Clearing what is already clear writes nothing, says so and exits 0. |
| D5167 | A teammate on an older CLI (F11) | Resolution, **amended after review round 1**: for `engines_removed` nothing is refused. A teammate on 0.49.0 ignores it with a warning and keeps it in the bucket's copy, so D5156 holds for them only once they upgrade; if they republish a removed engine, `engines rm` removes it again. No task. |
| D5168 | The fallback, after review round 1 (F23–F26) | **Dropped.** With no default a run uses no engine, as today. Owner, 2026-12-25 (not the recommendation, which was to keep it behind guards). Withdraws D5152, D5153, D5154, D5162 and D5165. |
| D5169 | #6834's `userSave` item (F27) | **Its own spec; not built here.** Owner, 2026-12-25 (the recommendation). It stays open on #6834. |
| D5170 | T11: a catalog the merge would make invalid (F17) | **The publish is refused**, at the place the unrouted-model refusal is, naming the engine and the fix. Owner, 2026-12-25 (not the recommendation, which was to skip that engine and say so). Resolution beside it: a problem the node already holds without this file is printed as one line and does not stop `update`. |
| D5171 | #6834's "a model with shell characters still prints" | Resolution: the unrouted line prints a model only when it passes the check the effort line already uses; `config.ModelIDProblem` is not tightened, because real model IDs carry `:` and `[`. |
| D5172 | D5156 on a machine whose project file never merges (F14) | Resolution: it yields there. Such a machine never reads the bucket's list, so it still adds an engine the node lacks, a removed one included; T8's line names every engine it adds. **Confirmed by the owner, 2026-12-25** (the recommendation). That machine's own `engines rm` still reaches the node: the publish reads this file's list. |
| D5173 | A removed engine a live or paused run carries (F19) | **It is dropped, and `update` names it in its in-flight lines.** Owner, 2026-12-25 (not the recommendation, which was to keep it until those runs end). The line prints whenever an engine is dropped while runs are in flight, whatever they carry. A paused run whose task names the engine ends `config_invalid` when it resumes; one whose engine came from a pick resumes on what the node then resolves (F19). |
| D5174 | The list in an agent's session (F12) | Resolution: in an agent's session no publish drops an engine for `engines_removed`, whatever file the session reads; the owner's `update` does it. D5100's shape. |
| D5175 | `engines_removed`'s shape (F31) | Resolution: a mapping, `engines_removed: {NAME: true}`, so two machines' removals merge key by key. A name leaves it by `fugaro engines set NAME` only. |
| D5176 | #6835: `resolveEngine`'s refusal and its lost offer | **Shortened and pinned without the offer of another engine.** Owner, 2026-12-25 (the recommendation). |

| D5177 | How a cleared pick reaches the node (F37, F38) | **The reserved word `none`.** Owner, 2026-12-25 (the recommendation), asked again the same day with F38's cost and kept: a machine still on 0.49.0 cannot load the project file once a pick is `none`, until `brew upgrade`. Declined: a second shared key of cleared picks; dropping `--none`. |
| D5178 | How D5158 converges (F39) | **`update` takes the node's engine into this machine's file** and names it, so file and node agree and later updates are quiet. Owner, 2026-12-25 (the recommendation). `fugaro engines set` afterwards is a new edit, which publishes. Declined: back to overwrite-and-name. |
| D5179 | `none`'s details (F37) | Resolution: `none` is accepted as `engine.default` and as an `engine.repos` value, never as an area's engine. The publish writes it to the node as the member's absence, so no reader of the node meets the word. An area list the file states empty (`areas: []`) is published as no areas. `fugaro engines set none` is refused; where a catalog already holds an engine named `none`, `use --none` is refused naming it. |

The owner's rulings of 2026-12-26, made while the tasks were built:

| # | Question | Answer |
| --- | --- | --- |
| D5420 | T8 in one pull request or two | **Split: the rest lands now.** Owner, 2026-12-26. The merge retry that keeps a cure for any refusal landed first (#6926); the stale machine's take (D5158, D5178) landed after it, alone (#6912). Amends the plan's T8, which stays one task. |
| D5421 | The move and an engine that extends a removed one (T7) | **It moves flattened**: where the repos file holds the parent, each craft takes the parent's model where it names none; `extends` is dropped. An inherited effort or `models` list is named and not moved, as any in the repos file is. Owner, 2026-12-26 (#6938). The engine then runs the models it ran, and the parent stays removed. Completes D5156; D5163's kept `extends` stays the publish's rule. |
| D5422 | Whether dropping a removed engine needs a terminal (T6) | **No: a removal is not a widening.** `fugaro update` drops it from the node with no terminal, cron included; an added engine, or any other widening, in the same write still needs one. An agent's session drops nothing (D5174). Owner, 2026-12-26 (#6944). A removal grants nothing. Built beside it in #6944's fix round, not part of the ruling: an engine a teammate took back is kept, because the merged project file, or the bucket's where no merge ran, states it. Amends D5155 and the plan's T6, which dropped it "on any machine, merged or not". |
| D5423 | T12's case of a published pick or `extends` that names an engine only the published file holds | **Not built.** The move copies nothing in and waits one update, as before (#6988). Owner, 2026-12-26. Three reviews each found a new way the copy-in broke: an engine deleted by hand came back, twice, and one with no local route stopped the update. Amends the plan's T12. |

The block D5150–D5179 is used whole. D5420–D5423 are the next free numbers above known-failing-tests' D5400–D5419.

## Open items

None.

## Open tensions

None.

## UNVERIFIED

- **U1.** Answered in review round 3 (F19).
- **U2.** #6834's open question from E1: whether a real installation with no default profile needs two updates to write one (`init_policy_migrate.go`). T15 checks it against the test rig and says so; only the owner's live `update` settles it. T15's answer (#7024), for the test rig only: it needs two. The first update prints `wrote the default profile standard to the local config`, and neither the local config nor the node holds it afterwards; the second writes and publishes it. The cause was not traced.
- **U3.** #6836's 300 MB figure for a deeply nested `preflight` value is the issue's computation, not a measurement. T17's test measures it.
- **U4.** Each bullet of #6834 to #6837 was checked for the symbol or file it names (all exist except F20's), not reproduced.
- **U5.** Answered in review round 3 (F11): a 0.49.0 publish keeps `engines_removed`. Not read: `fugaro config rollback`, and a bucket with no object generations.
- **U6.** Whether every save path of the local config keeps a stated empty `engine.areas: []` (D5179), or drops it as an empty value. T21's test settles it; if a path drops it, T21 fixes that path and names the file in its pull request.
- **U7.** Whether a test outside `update_engines_move_test.go` pins the replace on a rig where no merge ran (F33). T8's Command runs the candidates.
