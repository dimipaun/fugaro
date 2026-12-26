# Implementation plan: a default engine, a removal that sticks, and the engines-one-home follow-ups

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), on `integration/0.50.0`. **Nothing is implemented. No task is approved**: each needs the owner's explicit go.

Answers that shaped it (owner, 2026-12-25): the default stays the `engine.default` scalar (D5120) and `engines use --none` clears it (D5121); the fallback is the lowest strength and reaches the grade engines too (D5122, D5123); `update` says so on every run while it holds (D5124); a removal reaches the node, sticks on every machine and is recorded in the shared `engines_removed` (D5125–D5127); a stale machine does not overwrite (D5128); the unpublished-edit refusal stays (D5129); an effort-only edit gets a line (D5130); `--effort` copies the node's engine (D5131).

## Conventions

- `CLAUDE.md`: targeted tests only, hermetic tests, no secret-shaped literal, comments say why, laconic messages, `fugaro update` is the whole upgrade and is safe with runs in flight, independent components ignore what they do not know.
- `.claude/rules/tests.md`: every new or changed `_test.go` in `internal/cli` carries its `//fugaro:labels`.
- Always: the red step first; `go build ./... && gofmt -l . && go vet ./...` before the commit.
- Ask first: a new dependency, a node version bump, a new confirmation step, a second new config key.
- Never: a `.github/workflows` edit, a live cloud action, an owner-run check.

## Global constraints and review focus

- A line a person reads is at most 140 characters, names included; a long name shortens the line, never cuts the fix off its end.
- No node version bump and no `*Since` gate: the node's shape does not change (D5132, D5135).
- `update` asks nothing, refuses nothing new and waits for no run (F19). Every new outcome is a printed line.
- One new config key, `engines_removed`, and no other.
- `engines_removed` never reaches a launcher-writable copy (F12).
- The three writers stay refused in an agent's session, before any read (D5091, D5093).
- Not tested by any single task: a second `update` after a removal writes nothing, and a second machine's stale repos file does not bring the engine back. E1 pins both.
- Not tested by any single task: a catalog with one strength tie never reaches the node. T11 pins it, and T1 relies on it.

## Slices

1. **The default** (T1, T2, T3): the fallback, the clear and `update`'s line. T1 and T2 are each useful alone.
2. **A removal that sticks** (T4, T5, T6, T7, E1).
3. **The other rulings** (T8, T9, T10).
4. **The follow-ups** (T11 to T20, CK1). T11 ships with or before T1.

## Tasks

### T1: the weakest engine is the fallback
- Acceptance: with a catalog and no rank naming an engine, `engine.Resolve` answers the engine with the lowest strength, `From: engine.FromDefault`; with no engine carrying a strength it answers none, as today. `engine.Weakest(config.Engines) (string, bool)` is exported. `fugaro engines list` prints `default: none (weakest: NAME)` when it applies, and `--json` carries `weakest` only then, with `effective.from` `default` (D5122, D5123, D5132).
- Files: `internal/engine/resolve.go`, `internal/engine/engine.go` (`FromDefault`'s comment), `internal/engine/resolve_test.go`, `internal/cli/engines.go`, `internal/cli/engines_test.go`; and each test this turns red that asserts no engine for a ranked catalog with no default (find with the command below; name them in the pull request).
- Reuses: `resolveName`'s rank order; `catalogName`; `enginesListDoc`.
- Interfaces: produces `engine.Weakest`, which T3 calls.
- Tests: new `TestResolveFallsBackToTheWeakest` (ranked and unranked engines mixed; none ranked; a default set; a request), `TestEnginesListNamesTheWeakest`, `TestEnginesListJSON` (gains `weakest`).
- Command: `go test ./internal/engine/ -count=1 && go test ./internal/cli/ -run 'TestEnginesList|TestRunEngine|TestRunsEngine' -count=1 && go test ./internal/runner/ -run 'Engine' -count=1 && go test ./internal/escalation/ -count=1`
- Red step: `TestResolveFallsBackToTheWeakest` fails with an empty name.
- Depends on: none. Ships with or after T11.
- Commit: `feat(engines): with no default, a run uses the weakest engine (D5122)`
- Reviewer tier: opus (it changes the model every run of an upgraded project starts on).

### T2: `engines use --none`
- Acceptance: `fugaro engines use --none` removes `engine.default`; with `--repo` that `engine.repos` entry; with `--area G --name R` the rule; with all three that repository's member of the rule. A NAME with `--none`, or neither, is refused in one line. Clearing what is not set writes nothing, says so and exits 0. The agent-session refusal is unchanged (D5121, D5136).
- Files: `internal/cli/engines_use.go`, `internal/cli/engines_write_test.go`, `scripts/live-checks/lib/fugaro-surface.tsv`, `website/content/cli-reference.md`.
- Reuses: `yamledit.RemoveKeyWithOptions` with `DropEmptyParents`, `RemoveSeqItemByKey`, `RemoveSeqItemFieldByKey`; `runEnginesWrite`; `enginesRefuseAgentSession`.
- Interfaces: none.
- Tests: new `TestEnginesUseNoneClears` (the four shapes, the two refusals, the nothing-set case), `TestEnginesRefuseAnAgentSessionWhole` (gains `use --none`).
- Command: `go test ./internal/cli/ -run 'TestEnginesUse|TestEnginesRefuse|TestEnginesWrite|Docs' -count=1 && go test ./scripts -run TestLiveCheckCLISurface -count=1`
- Red step: `TestEnginesUseNoneClears` fails with cobra's "accepts 1 arg(s)".
- Depends on: none.
- Commit: `feat(engines): engines use --none clears a pick (D5121)`
- Reviewer tier: opus (a write fence).

### T3: `update` names the weakest engine
- Acceptance: after the policy stage, an `update` of a project whose published pick has no default and whose catalog has a strength prints "no default engine: runs use NAME, the weakest; pick one with `fugaro engines use`", once per run, under both doors; with a default, or no strength, it prints nothing (D5124).
- Files: `internal/cli/update_engines_weakest.go` (new), `internal/cli/update_engines_weakest_test.go` (new), `internal/cli/init_policy_migrate.go` (the call).
- Reuses: `engine.Weakest`; `engineNodeCatalog`; the stage's `warn`.
- Interfaces: consumes `engine.Weakest` (T1).
- Tests: new `TestUpdateNamesTheWeakestEngine` (a grade-migrated node; a node with a default; a node with no strength; a second `update` prints it again).
- Command: `go test ./internal/cli/ -run 'TestUpdateNamesTheWeakestEngine|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: the new test finds no such line.
- Depends on: T1 (the function's behaviour, in a small task); T6 (one file, `init_policy_migrate.go`).
- Commit: `feat(update): name the weakest engine while no default is set (D5124)`
- Reviewer tier: standard.

### T4: the `engines_removed` key
- Acceptance: `localcfg.Config.EnginesRemoved []string` (`engines_removed`) loads and saves, is a project key (`KeyHome`), is dropped from the launcher-writable copy beside `engines` (`shared.go`), has its registry row, its schema entry and the bumped row count. A name both stated in `engines` and listed is no load error (D5127, D5134, F12, F18). The pull request says what a 0.49.0 binary does with a file that carries the key (U1).
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/engines_removed_test.go` (new), `internal/cli/settings_read.go`, `internal/cli/settings_set.go`, `schemas/settings.schema.json`, `internal/cli/docs_config_management_test.go` (`cfmRegistryRows`), `docs/config-management/README.md`, `docs/config-management/reconciliation.md` (the stated count). Forced together: `TestRegistryCoversEveryConfigField` fails on the field alone.
- Reuses: the rows and entries `engines` and `node_removals` already have in each of those files.
- Interfaces: produces `Config.EnginesRemoved`, which T5 writes and T6 and T7 read.
- Tests: new `TestEnginesRemovedLoadsAndIsNotShared`; `TestRegistryCoversEveryConfigField`; `TestKeyHome`.
- Command: `go test ./internal/localcfg/ -run 'EnginesRemoved|KeyHome|Shared' -count=1 && go test ./internal/cli/ -run 'TestRegistryCoversEveryConfigField|Docs' -count=1`
- Red step: `TestEnginesRemovedLoadsAndIsNotShared` fails on the unknown key.
- Depends on: none.
- Commit: `feat(config): the engines_removed project key (D5127)`
- Reviewer tier: opus, independent review (a list whose publication deletes).

### T5: `engines rm` records, `engines set` takes back
- Acceptance: `engines rm NAME` removes `engines.NAME` and adds NAME to `engines_removed` in one write; on an engine only the node holds it adds the name alone. `engines set NAME ...` removes NAME from the list in the same write. The pointer refusal names `fugaro engines use --none` when the default is the pointer, in at most 140 characters (D5125, D5126, D5133, D5134).
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_rm_removed_test.go` (new).
- Reuses: `enginePointers`; `yamledit.SetSequence`, `RemoveListItemWithOptions`; `enginesNodeEngine` for the node-only read.
- Interfaces: consumes `Config.EnginesRemoved` (T4).
- Tests: new `TestEnginesRmRecordsTheRemoval`, `TestEnginesSetTakesTheRemovalBack`, `TestEnginesRmOnANodeOnlyEngine`; `TestEnginesRmRefusesWhileUsed` (gains the wording).
- Command: `go test ./internal/cli/ -run 'TestEnginesRm|TestEnginesSet' -count=1`
- Red step: `TestEnginesRmRecordsTheRemoval` finds no `engines_removed` in the file.
- Depends on: T4 (the key must load before a writer can write it).
- Commit: `feat(engines): rm records the removal and set takes it back (D5125)`
- Reviewer tier: opus (a write fence).

### T6: the publish drops a removed engine
- Acceptance: `publishedEngines` leaves out an engine the file lists in `engines_removed` and does not state; one the node's pick or an `extends` still names stays, and `update` prints one line naming the pointer; each engine dropped gets one line. The generation-behind patch drops it too. A second `update` writes no policy. `docs/design/update-in-flight.md` names the removal and what a later `--pr` follow-up on that engine meets. `publishedEngines`' comment names the effort-only exception (#6835) (D5125, D5133, F19).
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_engines_removed_test.go` (new), `docs/design/update-in-flight.md`.
- Reuses: `publishedEngines`; `withheldLine`; `projectpolicy.Change`; `policyConfigDrift`.
- Interfaces: consumes `Config.EnginesRemoved` (T4).
- Tests: new `TestUpdateDropsARemovedEngine`, `TestUpdateKeepsARemovedEngineStillNamed`, `TestUpdateDropsARemovedEngineBehindTheNode`; `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateDropsARemovedEngine|TestUpdateKeepsARemovedEngine|TestPublishEngines|TestUpdateLeavesARunInFlightRunning|Docs' -count=1`
- Red step: `TestUpdateDropsARemovedEngine` finds the engine still on the node.
- Depends on: T4 (the key); T11 and T8 (one file each, `init_policy_publish.go` and `init_policy_migrate.go`); T9 (one file, `update-in-flight.md`).
- Commit: `feat(update): a removed engine leaves the node (D5125)`
- Reviewer tier: opus, independent review (the policy publish path, a deletion).

### T7: the move skips a removed engine
- Acceptance: `mergeReposEngines` moves no engine listed in `engines_removed`, read from this file and the bucket's project file; the engine is still cut from the repos file, and `update` prints one line naming it and `fugaro engines set`. A pick that names it is named and not moved (D5126; amends D5092).
- Files: `internal/cli/update_engines_move.go`, `internal/cli/update_engines_move_test.go`.
- Reuses: `publishedProject`; `enginesLine`; `mergeReposEngines`' `lost` reporting.
- Interfaces: consumes `Config.EnginesRemoved` (T4).
- Tests: new `TestEnginesMoveSkipsARemovedEngine` (listed here; listed only in the bucket's file; a pick naming it).
- Command: `go test ./internal/cli/ -run 'TestEnginesMove' -count=1`
- Red step: the new test finds the engine in the local config after the move.
- Depends on: T4 (the key).
- Commit: `fix(update): the move leaves a removed engine removed (D5126)`
- Reviewer tier: opus (it decides what `update` writes into the owner's config).

### E1: a removal, end to end
- Acceptance: one test, two machines on one bucket: machine A runs `engines rm deep` and `update`; the node and the bucket's project file lose `deep`; machine B, with an untouched repos file that holds `deep`, runs `update`; `deep` is on neither the node nor B's file, B's line names it, and a second `update` on each writes nothing. `engines set deep` on B then publishes it again.
- Files: `internal/cli/engines_removed_e2e_test.go` (new).
- Reuses: `TestEnginesOneHomeEndToEnd`'s rig.
- Interfaces: consumes T5, T6 and T7.
- Tests: new `TestEnginesRemovalEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestEnginesRemovalEndToEnd' -count=1`
- Red step: without T7 the test finds `deep` back on the node.
- Depends on: T5, T6, T7 (it drives all three).
- Commit: `test(engines): a removal sticks across two machines`
- Reviewer tier: standard.

### T8: a stale machine does not replace a teammate's engine
- Acceptance: in the generation-behind patch of `policyMigrationForIn`, when the project file's merge did not run in this `update`, an engine the node holds with a different value keeps the node's value, and `update` prints one line naming it and `fugaro engines set`; an engine the node lacks is still added; where the merge ran, today's replace and its `replaced on the node` line stand. The policy stage's `Check` takes the merged engines from the dry-run merge before its first plan, so a teammate's route removal converges in one run (D5128; amends D5103; #6834).
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/update_engines_stale_test.go` (new).
- Reuses: `takeMergedEngines`; `mergeRefusal`'s dry-run merge; `withheldLine`.
- Interfaces: none.
- Tests: new `TestUpdateStaleMachineKeepsTheNodesEngine` (a non-default runs bucket; a merge that ran), `TestUpdateRouteRemovalConvergesInOneRun`.
- Command: `go test ./internal/cli/ -run 'TestUpdateStaleMachine|TestUpdateRouteRemoval|TestUpdatePublishingEngines' -count=1`
- Red step: the first new test finds the local value on the node.
- Depends on: T11 (one file, `init_policy_migrate.go`).
- Commit: `fix(update): with no merge, the node's engine stays (D5128)`
- Reviewer tier: opus, independent review (the policy publish path).

### T9: an effort-only edit says the models were kept
- Acceptance: when the file states an engine with efforts alone and the node holds that engine, `update` prints "engine NAME: models kept from the published policy; replace them with `fugaro engines set NAME`", once per engine. `effortPublishWhat`, the stage's Todo and Done text and `docs/design/update-in-flight.md` name an engine the stage adds; a test pins the `--json` skip of an added engine (D5130; amends D5095; #6835).
- Files: `internal/cli/update_effort_publish_stage.go`, `internal/cli/update_effort_only_test.go` (new), `docs/design/update-in-flight.md`.
- Reuses: `effortOnlyEngine`; `effortsOnto`; `unknownWidening`.
- Interfaces: none.
- Tests: new `TestUpdateEffortOnlyEngineSaysModelsKept`, `TestEffortStageSkipsAnAddedEngineUnderJSON`.
- Command: `go test ./internal/cli/ -run 'TestUpdateEffortOnly|TestEffortStage|TestUpdateHeldEffortOnlyEngineIsNoDrift|Docs' -count=1`
- Red step: the first new test finds no such line.
- Depends on: none.
- Commit: `fix(update): say when an effort-only engine keeps the node's models (D5130)`
- Reviewer tier: standard.

### T10: `--effort` copies the node's engine
- Acceptance: a bare `engines set NAME --effort C=E` on an engine only the node holds writes the node's whole engine plus the effort. The `--strength` and `--effort` copies skip a node effort on a craft whose copied model this machine's providers serve, as D5101 does. `runEnginesWrite` reads the file once, inside the compare-and-swap. `TestEnginesSetStrengthCopiesANodeOnlyEngine` pins the copied effort. The stale wording in `writers_labels.go` and `craftEffortWrite`'s `what` is fixed; the pull request says what F20's search found (D5131; #6835).
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_strength_test.go`, `internal/cli/writers_labels.go`, `internal/cli/models_use.go`.
- Reuses: `enginesNodeEngine`; `config.CraftEffortProblems`; the `bareStrength` case.
- Interfaces: none.
- Tests: new `TestEnginesSetEffortCopiesANodeOnlyEngine`, `TestEnginesSetCopySkipsAServedCraftsEffort`; `TestEnginesSetStrengthCopiesANodeOnlyEngine`.
- Command: `go test ./internal/cli/ -run 'TestEnginesSet|TestCraftEffort' -count=1`
- Red step: `TestEnginesSetEffortCopiesANodeOnlyEngine` finds an engine with no model.
- Depends on: T5 (one file, `engines_set.go`).
- Commit: `fix(engines): a bare --effort copies the node's engine (D5131)`
- Reviewer tier: opus (a write fence).

### T11: the merged catalog is validated before it is published
- Acceptance: the catalog and pick `publishedEngines` returns are checked with `config.ValidateEngines` wherever `EngineRoutingProblems` is asked today (`policyNodeForPublish` and the generation-behind patch): a strength tie or a two-level `extends` writes nothing and the error names the engine and `fugaro engines set`, in at most 140 characters (#6834, F17).
- Files: `internal/projectpolicy/engines.go`, `internal/projectpolicy/engines_test.go`, `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_engines_validate_test.go` (new).
- Reuses: `config.ValidateEngines`; `(*Policy).EngineRoutingProblems`' call sites.
- Interfaces: produces `(*projectpolicy.Policy).EngineProblems() []config.Problem`: `ValidateEngines`' problems, then the routing ones. Both call sites switch to it.
- Tests: new `TestEngineProblemsNamesAStrengthTie`, `TestUpdateRefusesAStrengthTieOnTheMergedCatalog` (the node holds `a` at 1, the file adds `b` at 1).
- Command: `go test ./internal/projectpolicy/ -run 'Engine' -count=1 && go test ./internal/cli/ -run 'TestUpdateRefusesAStrengthTie|TestUpdatePublishingEngines' -count=1`
- Red step: the second new test finds both engines on the node.
- Depends on: none.
- Commit: `fix(update): validate the merged engines catalog before the publish`
- Reviewer tier: opus (the policy publish path).

### T12: the move's convergence edges
- Acceptance, each with its own test (#6834): a null published `defaults:` reads equal to an absent one in the layer merge; a published layer with no engines and every local engine unrouted neither conflicts nor drops them with a fix that leads nowhere; a teammate's removal of all of `defaults` wins where it would have without the cut; a pick or an `extends` taken from the published file brings the engine it names in the same run; a kill between the seeding write and the config save leaves a backup a line names; a probe error that is not a failed read moves the engines and names the cause.
- Files: `internal/cli/update_engines_move.go`, `internal/cli/update_engines_move_test.go`, `internal/configmerge/merge.go` (the null case of `NodeEqual`), `internal/configmerge/merge_test.go`.
- Reuses: `enginesMoveStage.plan`, `mergeReposEngines`, `writeReposFile`, `unrouted`.
- Interfaces: none.
- Tests: one `TestEnginesMove...` per bullet, named for its case.
- Command: `go test ./internal/cli/ -run 'TestEnginesMove' -count=1 && go test ./internal/configmerge/ -count=1`
- Red step: the null-`defaults` test fails with the layer conflict.
- Depends on: T7 (one file, `update_engines_move.go`); T18 (one file, `merge.go`).
- Commit: `fix(update): the engine move converges on its rare edges (#6834)`
- Reviewer tier: opus (it decides what `update` writes into the owner's config).

### T13: the move's printed lines
- Acceptance, each pinned (#6834): the `access` line prints only a validated engine and craft name; `config.ModelIDProblem` refuses shell characters, so the unrouted line cannot print them; `named` picks the longer fix before the 140 cap, so "fugaro engines set" keeps its end; the pick line no longer says "which stays"; "kept X from this machine's config" prints only when X is what the merge left; the wait line names `fugaro config pull` or `fugaro config rollback` when that is the fix, and an invalid merge's problem survives the cap; a block of the wrong type prints its type error, not "yaml: unmarshal errors:".
- Files: `internal/cli/update_engines_move.go`, `internal/cli/update_engines_move_test.go`, `internal/cli/update_grades_migrate.go` (`named`), `internal/config/validate.go`, `internal/config/validate_test.go`.
- Reuses: `enginesLine`, `oneLineCLI`, `safetext.Field`.
- Interfaces: none.
- Tests: `TestEnginesMoveLines` (a table, one row per bullet), `TestModelIDProblemRefusesShellCharacters`.
- Command: `go test ./internal/cli/ -run 'TestEnginesMove|TestGrades' -count=1 && go test ./internal/config/ -run 'ModelID' -count=1`
- Red step: the `named` row fails with a line cut inside the fix.
- Depends on: T12 (one file).
- Commit: `fix(update): the engine move's lines say the right thing (#6834)`
- Reviewer tier: standard.

### T14: the local config write keeps its comments and its base
- Acceptance: `userSave` refuses a file that changed since `old` was read (a compare-and-swap on the bytes) and edits in place, so the file's comments survive (#6834).
- Files: `internal/cli/user.go`, `internal/cli/user_save_test.go` (new). The repos file's rendered fallback is `internal/config/layer.go`'s, so T17 keeps its comments.
- Reuses: `localcfg.WriteConfigFile`; `yamledit`'s in-place edits; `applySettingsEdit`'s own compare-and-swap, as the shape.
- Interfaces: none.
- Tests: new `TestUserSaveRefusesAChangedFile`, `TestUserSaveKeepsComments`.
- Command: `go test ./internal/cli/ -run 'TestUserSave' -count=1`
- Red step: `TestUserSaveKeepsComments` finds the comment gone.
- Depends on: none.
- Commit: `fix(config): a local config save keeps comments and checks its base (#6834)`
- Reviewer tier: opus (a write guard).

### T15: the engine move's test gaps
- Acceptance: tests only (#6834): the dry run writes no object, generation or file; a stale machine and a teammate's change to one engine through a whole `update`; moving `areas`; a second `update` with unrouted leftovers; an agent's session through a whole `update`; the shell-file case after the `defaults` cut; a pick that stays when both blocks are cut. `TestEnginesOneHomeEndToEnd` compares write counts on the second `update` and the bytes of the published layer and project file. The pull request answers U2 for the test rig.
- Files: `internal/cli/update_engines_move_test.go`, `internal/cli/engines_one_home_e2e_test.go`.
- Reuses: the existing rigs.
- Interfaces: none.
- Tests: the ones the acceptance names.
- Command: `go test ./internal/cli/ -run 'TestEnginesMove|TestEnginesOneHomeEndToEnd' -count=1`
- Red step: none is expected red; a test that is red is a bug, reported in the pull request and not fixed there.
- Depends on: T13 (one file, and the tests pin its final lines).
- Commit: `test(update): close the engine move's test gaps (#6834)`
- Reviewer tier: standard.

### T16: the launch refusals
- Acceptance: the two `unknownEngineErr` lines stay within 140 characters at a 32-character engine name, in the forms #6835 gives; `resolveEngine`'s refusal is pinned by a test and names `fugaro engines set`; `engineConfig` no longer reads an unreadable node as "not published": the run ends with the read's own error.
- Files: `internal/cli/recipes_skew.go`, `internal/cli/run_engine_test.go`, `internal/runner/engine.go`, `internal/runner/engine_test.go`.
- Reuses: `unknownEngineErr`; `run.projectPolicy`'s error.
- Interfaces: none.
- Tests: `TestUnknownEngineErrFitsTheLine`, new `TestResolveEngineRefusalText`, `TestEngineConfigKeepsThePolicyReadError`.
- Command: `go test ./internal/cli/ -run 'TestRunEngine|TestUnknownEngine' -count=1 && go test ./internal/runner/ -run 'Engine' -count=1`
- Red step: `TestUnknownEngineErrFitsTheLine` fails at 144 characters.
- Depends on: none.
- Commit: `fix(engines): shorter launch refusals, and an unreadable node says so (#6835)`
- Reviewer tier: standard.

### T17: the repos-file cut, hardened
- Acceptance (#6836): `cutLayerDefaultsKeys` returns `data` when `layerShape` refuses the parsed tree; `layerShape` caps depth and a test measures the fallback render under it (U3); a block the splice cannot cut beside a literal list item with a leading space no longer ends in "field engines not found"; a strict-decode error with a leftover block reports the line of the file, not of the cut text; the retired-key note names `fugaro engines set`; a test pins the `layerShape` call in `splicedReadsAs` alone; the rendered repos-file fallback keeps the file's comments (#6834).
- Files: `internal/config/layer.go`, `internal/config/layer_test.go`, `internal/config/retired.go`, `internal/config/retired_test.go`.
- Reuses: `layerShape`, `splicedReadsAs`, `IgnoredKeyNote`.
- Interfaces: none.
- Tests: one per bullet, in `layer_test.go`.
- Command: `go test ./internal/config/ -run 'Layer|Retired|Cut' -count=1`
- Red step: the depth test allocates past its bound.
- Depends on: none.
- Commit: `fix(config): harden the repos-file cut (#6836)`
- Reviewer tier: opus (a parser over operator-written bytes).

### T18: guarded decodes
- Acceptance (#6836): `yamledit.RemoveKeyWithOptions` compares block siblings before it trusts a cut; `StripCraftMaxOutput`, `configmerge.Marshal` and `configmerge`'s `readsAs` decode through `yamledit.SafeDecode`; `dropRetiredGradesBytes` no longer re-renders with plain `yaml.Marshal`.
- Files: `internal/yamledit/yamledit.go`, `internal/yamledit/yamledit_test.go`, `internal/config/craft_max_output_strip.go`, `internal/configmerge/merge.go`, `internal/config/retired_grades.go`. `merge.go` is shared with T12, one level later.
- Reuses: `yamledit.SafeDecode`; the sibling check the layer cut already has.
- Interfaces: none.
- Tests: one per function: an alias bomb through each decode; a cut that would take a sibling.
- Command: `go test ./internal/yamledit/ ./internal/configmerge/ -count=1 && go test ./internal/config/ -run 'Strip|RetiredGrades' -count=1`
- Red step: the alias test on `StripCraftMaxOutput` exceeds its bound.
- Depends on: none.
- Commit: `fix(config): guard the remaining decodes of the publish path (#6836)`
- Reviewer tier: opus (a parser over operator-written bytes).

### T19: Check 1730's wording and the stale comments
- Acceptance (#6837): Check 1730's steps read as the issue asks (step 3's "only what a `stays in the repos file` or `is not moved` line named", step 1's missing exemption and split paragraph, step 2's capped `kept` line, step 4's wording); D5102's row in `docs/engines-one-home/reconciliation.md` carries the exception; its plan no longer says the second update "publishes nothing"; no comment in the eleven listed files says the project layer or `defaults.engines` for an engine.
- Files: `docs/gcp-live-checklist.md`, `docs/engines-one-home/reconciliation.md`, `docs/engines-one-home/implementation-plan.md`, and comments only in `internal/runstore/engine.go`, `internal/task/task.go`, `internal/engine/engine.go`, `internal/engine/resolve.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/engines_test.go`, `internal/config/engines.go`, `internal/config/engines_validate.go`, `internal/craft/model.go`, `internal/projectpolicy/policy.go`, `internal/cli/update_engines_test.go`. More than five files because each is a one-line comment edit; they land together or drift apart.
- Reuses: none.
- Interfaces: none.
- Tests: the docs tests that pin Check 1730 and the engines-one-home documents.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go build ./...`
- Red step: none; a pinned sentence that changes is changed in its test in the same commit.
- Depends on: T1 (`resolve.go`, `engine.go`) and T4 (`localcfg.go`), one file each.
- Commit: `docs(engines): Check 1730's wording and the stale engine comments (#6837)`
- Reviewer tier: standard.

### T20: the documents say the new behaviour
- Acceptance: `docs/repo-settings.md` documents `engine.default`'s fallback and `engines_removed`; `docs/multi-model.md` says a run with no default uses the weakest ranked engine, and that `report --by engine` shows `none` only for a catalog with no strength; `website/content/cli-reference.md` matches the commands; `docs/gcp-live-checklist.md` gains Check 1740 (below); `docs/engines/README.md` links this folder.
- Files: `docs/repo-settings.md`, `docs/multi-model.md`, `website/content/cli-reference.md`, `docs/gcp-live-checklist.md`, `docs/engines/README.md`, `internal/cli/docs_engines_test.go` (the pins).
- Reuses: none.
- Interfaces: none.
- Tests: `TestDocsEngines*`; the website's check.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: a new pin in `docs_engines_test.go` for the fallback sentence fails first.
- Depends on: T2 (one file, `cli-reference.md`); T19 (one file, `gcp-live-checklist.md`).
- Commit: `docs(engines): the default's fallback, --none and removal`
- Reviewer tier: standard.

### CK1: Check 1740
- Acceptance: the owner has run Check 1740 and its result is recorded in `docs/gcp-live-checklist.md`.
- Files: `docs/gcp-live-checklist.md` (the recorded result).
- Reuses, Interfaces, Tests, Command, Red step: none.
- Depends on: T20 (the check's text) and the 0.50.0 release.
- Commit: `docs(checklist): Check 1740 passed`
- Reviewer tier: standard.
- Owner-run: after 0.50.0 and `fugaro update`, on the project Check 1730 used: (1) `fugaro engines use --none`, then `fugaro update` prints the "no default engine" line and `fugaro engines list` shows `default: none (weakest: NAME)`; (2) one run launched there records that engine with `from: default`; (3) `fugaro engines set check-1740 --craft coder=<a routed model>`, `fugaro update`, `fugaro engines rm check-1740`, `fugaro update`: the second names the removal and `fugaro engines list` no longer shows it; (4) a third `fugaro update` publishes no policy. No agent performs any step.

## Parallel execution

Edges: T4 → T5, T6, T7; T11 → T8 → T6; T9 → T6; T1, T6 → T3; T5 → T10; T7 → T12 → T13 → T15; T5, T6, T7 → E1; T1, T4 → T19; T18 → T12; T2, T19 → T20; T20 → CK1.

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T4, T9, T11, T14, T16, T17, T18 |
| 1 | T5, T7, T8, T19 |
| 2 | T6, T10, T12, T20 |
| 3 | T3, T13, E1, CK1 |
| 4 | T15 |

Critical path: T4 → T7 → T12 → T13 → T15, five levels. Three of its four edges are one file, `update_engines_move.go`.

Shared files, one writer per level:

| File | Writers | Levels |
| --- | --- | --- |
| `internal/cli/init_policy_migrate.go` | T11, T8, T6, T3 | 0, 1, 2, 3 |
| `internal/cli/init_policy_publish.go` | T11, T6 | 0, 2 |
| `internal/cli/engines_set.go` | T5, T10 | 1, 2 |
| `internal/cli/update_engines_move.go` and its test | T7, T12, T13, T15 (test only) | 1, 2, 3, 4 |
| `internal/configmerge/merge.go` | T18, T12 | 0, 2 |
| `docs/design/update-in-flight.md` | T9, T6 | 0, 2 |
| `docs/gcp-live-checklist.md` | T19, T20, CK1 | 1, 2, 3 |
| `website/content/cli-reference.md` | T2, T20 | 0, 2 |
| `internal/engine/resolve.go`, `engine.go` | T1, T19 | 0, 1 |
| `internal/localcfg/localcfg.go` | T4, T19 | 0, 1 |
| `internal/cli/engines_strength_test.go` | T10 | 2 |
| every other file | one task | — |

Each task's new tests go in a new file where the table above would otherwise gain a row.

## Dependencies broken and kept

The pass is on (`planning.decoupling` is `true`). No edge is broken:

- **T4 → T5, T6, T7 (kept).** The three need the key's field, which is an interface, but T4 is that interface and nothing else: a contract task would be T4 again with a stub in place of a real field.
- **T1 → T3 (kept).** T3 needs `engine.Weakest`'s answer on a real catalog, and T1 is a small task; a contract and an integration task would cost more than the edge.
- **T5, T6, T7 → E1 (kept).** E1 drives the three behaviours.
- **Every other edge (kept).** It is one file with two writers; a contract cannot split a file.

The gain: none; the path is five levels before and after.

Contract changes anticipated: none, as there is no contract. A task that finds `engines_removed`'s shape wrong raises a change to T4's files and does not work around it; it would reach T5, T6, T7 and E1.

## The graph read

`fugaro plan graph --plan docs/engines-default/implementation-plan.md` (the installed 0.49.0, and the branch's own build) reads the graph with no refusal: 22 nodes, 5 levels, critical path T4 → T7 → T12 → T13 → T15, bottleneck T4, no edge broken. Neither build printed an estimate line, so the plan quotes none.

## Checks the plan takes

- **Check 1740** (owner-run, after the release): CK1's steps. Block 1740–1749; 1741–1749 are reserved and unused.

## After-deploy steps

None beyond `fugaro update`. The 0.50.0 notes are written when the release is cut (`docs/releases/README.md`); their `### For operators` is that one command, and their Highlights say that a project with a ranked engine and no default now starts every run on its weakest engine (D5123), which for a project migrated from model grades is `grade-strong`.
