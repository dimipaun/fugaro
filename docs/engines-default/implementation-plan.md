# Implementation plan: a default engine, a removal that sticks, and the engines-one-home follow-ups

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), on `main`, which holds `integration/0.50.0`. **19 of 20 tasks are merged; the one left is CK1, the owner's Check 1750, after the 0.50.0 release.** All 20 were approved by the owner 2026-12-26; the other 19 were built by local agents on `main`.

Answers that shaped it (owner, 2026-12-25): the default stays the `engine.default` scalar (D5150) and `engines use --none` clears it (D5151) by writing the reserved word `none` (D5177); **the weakest fallback is dropped** after review round 1 (D5168); a removal reaches the node, sticks on every upgraded machine and is recorded in the shared `engines_removed` (D5155–D5157); it is dropped even while a run carries it, and `update` says so (D5173); a pick that still names it keeps it (D5163); a merge that would make the catalog invalid is refused (D5170); a stale machine does not overwrite and takes the node's engine into its file (D5158, D5178); the unpublished-edit refusal stays (D5159); an effort-only edit gets a line (D5160); `--effort` copies the node's engine (D5161); `userSave` gets its own spec (D5169).

## Conventions

- `CLAUDE.md`: targeted tests only, hermetic tests, no secret-shaped literal, comments say why, laconic messages, `fugaro update` is the whole upgrade and is safe with runs in flight, independent components ignore what they do not know.
- `.claude/rules/tests.md`: every new or changed `_test.go` in `internal/cli` carries its `//fugaro:labels`.
- Always: the red step first; `go build ./... && gofmt -l . && go vet ./...` before the commit.
- Ask first: a new dependency, a node version bump, a new confirmation step, a second new config key.
- Never: a `.github/workflows` edit, a live cloud action, an owner-run check.

## Global constraints and review focus

- A line a person reads is at most 140 characters with a 32-character engine name in it; a long name shortens the line, never cuts the fix off its end.
- No node version bump and no `*Since` gate: the node's shape does not change.
- `update` asks nothing and waits for no run. It gains one refusal, T11's, at the place the routing refusal already is, and only for a problem the merge adds (D5170). Every other new outcome is a printed line.
- One new config key, `engines_removed`, and no other. No `localcfg.ConfigVersion` bump: a 0.49.0 CLI refuses a newer version outright.
- `none` never reaches the node (D5179). A 0.49.0 CLI cannot load a project file whose pick is `none` (F38): the release notes say so.
- An agent's session cannot delete an engine: the three writers stay refused there before any read (D5091, D5093), and no publish from it drops an engine for `engines_removed` (D5174). T6 pins the second, with and without a published project document.
- A removal can end a paused run whose task names the engine (D5173, F19): `update` names it in its in-flight lines. T6 pins that line, that the run's record, ledger and counters are untouched, and what the resume meets.
- Not tested by any single task: a second `update` after a removal writes nothing, and a second machine's stale repos file does not bring the engine back. E1 pins both.

## Slices

1. **The clear** (T2, T21).
2. **A removal that sticks** (T4, T5, T6, T7, E1).
3. **The other rulings** (T8, T9, T10).

`website/content/cli-reference.md` is generated: a task that changes a command's help runs `go run ./ee/clidoc` and commits the result.
4. **The follow-ups** (T11, T12, T13, T15 to T20, CK1).

Considered and declined, with their ids retired: **T1** (the weakest fallback) and **T3** (`update`'s line for it), by D5168; **T14** (`userSave`'s compare-and-swap and comments), by D5169. Spec §1.8's "marks the default" is already true: `engines list` prints `default: NAME` or `default: none`.

## Tasks

### T2: `engines use --none`
- Acceptance: `fugaro engines use --none` writes `engine.default: none`; with `--repo`, `engine.repos.REPO: none`; with `--area GLOB --name RULE` it removes the rule whose `match` is GLOB, refused when that rule's name is not RULE, and leaves `areas: []` when it was the last; with `--name RULE` alone it removes the rule of that name that has no `match`. A NAME with `--none`, neither, or `--repo` with `--area` under `--none`, is refused in one line that says nothing was written. Without `--none`, `--name` without `--area` stays refused. Clearing what is already clear writes nothing, says so and exits 0. `config.ValidateEngines` accepts `none` as the default and as a repos value, never as an area's engine. `fugaro engines set none` is refused; where the catalog holds an engine named `none`, `use --none` is refused naming it. The agent-session refusal is unchanged (D5151, D5166, D5177, D5179).
- Files: `internal/cli/engines_use.go`, `internal/config/engines_validate.go` (the `set none` refusal lives here too: the write's reparse already runs it), `internal/config/engines_validate_test.go`, `internal/cli/engines_write_test.go`, `scripts/live-checks/lib/fugaro-surface.tsv`, `website/content/cli-reference.md` (F29). Six files: the command cannot write a word the loader refuses.
- Reuses: `yamledit.SetScalar` for the two scalars; `yamledit.RemoveSeqItemByKeyWithOptions` by `match` and by `name`; `runEnginesWrite`; `enginesRefuseAgentSession`.
- Interfaces: produces the constant `config.EngineNone = "none"`, which T21 reads.
- Tests: new `TestEnginesUseNoneClears` (the four shapes, the refusals, the already-clear case, a catalog holding `none`), new `TestValidateEnginesAcceptsNoneAsAPick`, `TestEnginesRefuseAnAgentSessionWhole` (gains `use --none`).
- Command: `go test ./internal/config/ -run 'Engines' -count=1 && go test ./internal/cli/ -run 'TestEnginesUse|TestEnginesRefuse|TestEnginesWrite|TestCliReference|Docs' -count=1 && go test ./scripts -run TestLiveCheckCLISurface -count=1`
- Red step: `TestEnginesUseNoneClears` fails with "unknown flag: --none".
- Depends on: none.
- Commit: `feat(engines): engines use --none clears a pick (D5151)`
- Reviewer tier: opus (a write fence).

### T21: the publish carries a cleared pick
- Acceptance: `publishedEngines` reads `engine.default: none` and `engine.repos.REPO: none` as a statement and writes the node without that member; it reads a stated empty `engine.areas: []` as no areas. The word `none` is never written to the node. Its four callers agree, so `update` (the policy stage and the generation-behind patch) and `fugaro project policy publish` clear the pick, `policyConfigDrift` reports no drift after it, and a second `update` writes no policy. `fugaro engines list` then prints `default: none`. The registry rows and schema entries of `engine.default` and `engine.repos.*` say that `none` clears the pick (D5177, D5179, F37, U6).
- Files: `internal/cli/project_cmd.go`, `internal/cli/update_engines_none_test.go` (new), `internal/settings/registry.go`, `schemas/settings.schema.json`.
- Reuses: `publishedEngines`, `enginePickStated`; `config.EngineNone` (T2).
- Interfaces: consumes `config.EngineNone` (T2).
- Tests: new `TestUpdateClearsTheDefault`, `TestUpdateClearsARepoPick`, `TestUpdateClearsTheLastArea`, `TestPolicyPublishClearsTheDefault`, each ending with a second publish that writes nothing; `TestPublishEngines*`.
- Command: `go test ./internal/cli/ -run 'TestUpdateClears|TestPolicyPublishClearsTheDefault|TestPublishEngines|TestUpdatePublishingEngines|Docs' -count=1 && go test ./internal/settings/ -count=1 && go test ./schemas -run TestSettingsSchema -count=1`
- Red step: `TestUpdateClearsTheDefault` finds the old default on the node.
- Depends on: T2 (a file with `none` must load); T4 (two files, `registry.go` and the schema).
- Commit: `feat(update): a cleared engine pick reaches the node (D5177)`
- Reviewer tier: opus, independent review (the policy publish path).

### T4: the `engines_removed` key
- Acceptance: `localcfg.Config.EnginesRemoved map[string]bool` (`engines_removed`, a mapping of engine name to `true`) loads and saves and is a project key (`KeyHome`); two files that each add a different name merge with no conflict. It has its registry row, its schema entry, the bumped row count and its line in the writer-gaps list, as the `engines` rows have. The legacy shared config never carries it: it is dropped in `shared.go` beside `engines`, and named in `sharedForbidden` and `sharedNeverPublished`, so `ParseShared` refuses a shared config that holds it. A name both stated in `engines` and listed is no load error (D5157, D5164, D5175, F12, F18, F34).
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/engines_removed_test.go` (new), `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/sharedcfg.go`, `internal/cli/sharedcfg_test.go` (the table of `TestSharedNeverPublishedCatchesTheDecodedSections`), `internal/cli/testdata/writer_gaps.golden`, `internal/cli/docs_config_management_test.go` (`cfmRegistryRows`), `docs/config-management/README.md`, `docs/config-management/reconciliation.md` (the stated count). Forced together: `TestRegistryCoversEveryConfigField` and `TestWriterConformanceStrict` fail on the field alone, and the count is pinned in three places.
- Reuses: the rows and entries `engines` and `node_removals` already have in each of those files; `configmerge.Merge3` for the merge test.
- Interfaces: produces `Config.EnginesRemoved`, which T5 writes and T6 and T7 read.
- Tests: new `TestEnginesRemovedLoadsAndIsNotShared`, `TestEnginesRemovedMergesByName`; `TestRegistryCoversEveryConfigField`; `TestKeyHomeCoversEveryField`; `TestSharedNeverPublishedCatchesTheDecodedSections`; `TestWriterConformanceStrict`.
- Command: `go test ./internal/localcfg/ -run 'EnginesRemoved|KeyHome|Shared' -count=1 && go test ./internal/settings/ -run 'TestRegistryCoversEveryConfigField' -count=1 && go test ./schemas -run TestSettingsSchema -count=1 && go test ./internal/cli/ -run 'TestSharedNeverPublished|TestWriterConformanceStrict|Docs' -count=1`
- Red step: `TestEnginesRemovedLoadsAndIsNotShared` finds the key set aside as unknown.
- Depends on: none.
- Commit: `feat(config): the engines_removed project key (D5157)`
- Reviewer tier: opus, independent review (a key whose publication deletes).

### T5: `engines rm` records, `engines set` takes back
- Acceptance: `engines rm NAME` removes `engines.NAME` and sets `engines_removed.NAME` in one `runEnginesWrite` edit (its `keyPath` stays `engines.NAME`, or `engines_removed.NAME` for a node-only name). On an engine only the node holds it sets the name alone, after this file's pointer check; on a name in neither it says "no engine named NAME here or in the published policy; nothing was removed"; with the node unreadable it fails with the read's own error and writes nothing. `engines set NAME ...` removes `engines_removed.NAME` in the same write. The pointer refusal names `fugaro engines use --none` when the default is the pointer. Each new line is within the cap (D5155, D5156, D5163, D5164).
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_rm_removed_test.go` (new), `internal/cli/engines_write_test.go` (`TestEnginesRmRefusesWhileUsed`), `website/content/cli-reference.md` (`rm`'s help, F29).
- Reuses: `enginePointers`; `yamledit.SetScalar`, `RemoveKeyWithOptions` with `DropEmptyParents`; `publishedNode` and `engineNodeCatalog` for the node read (not `enginesNodeEngine`, whose error says "give --craft").
- Interfaces: consumes `Config.EnginesRemoved` (T4).
- Tests: new `TestEnginesRmRecordsTheRemoval`, `TestEnginesSetTakesTheRemovalBack`, `TestEnginesRmOnANodeOnlyEngine` (held by the node; in neither; node unreadable); `TestEnginesRmRefusesWhileUsed` (gains the wording).
- Command: `go test ./internal/cli/ -run 'TestEnginesRm|TestEnginesSet|TestWriterConformanceStrict|TestCliReference|Docs' -count=1`
- Red step: `TestEnginesRmRecordsTheRemoval` finds no `engines_removed` in the file.
- Depends on: T4 (the key must load before a writer can write it); T2 (two files, `engines_write_test.go` and `cli-reference.md`).
- Commit: `feat(engines): rm records the removal and set takes it back (D5155)`
- Reviewer tier: opus (a write fence).

### T6: the publish drops a removed engine
- Acceptance: `publishedEngines` leaves out an engine the file lists in `engines_removed` and does not state, on any machine, with no terminal too: a removal is not a widening. One a teammate took back, which the merged project file or the bucket's states, is kept (D5422). One the node's pick or an `extends` still names stays, with one line naming the pointer; each engine dropped gets one line. Its four callers agree: `update`'s policy stage and its generation-behind patch, `fugaro project policy publish` (the same lines), `policyConfigDrift` (no drift row for a dropped engine), and the effort stage, which does not add a dropped engine back (F30). `takeMergedEngines` takes the merged file's `EnginesRemoved` with its engines (F28). In an agent's session nothing is dropped: with a published project document that holds the key, with one that lacks it, and with none (D5174). With runs in flight, an `update` that drops an engine prints one line naming it: at the door (`inFlightSteps`) for this file's own removal, and from the policy stage for one a teammate's merge brought. The run's record, ledger and counters are untouched; a resume whose task names that engine ends `config_invalid` naming it, and one whose engine came from a pick resumes on what the node resolves (D5173, F19). A second `update` writes no policy. `docs/design/update-in-flight.md` says all of this. `publishedEngines`' comment names the effort-only exception (#6835) (D5155, D5163).
- Files: `internal/cli/project_cmd.go`, `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_in_flight.go`, `internal/cli/update_engines_removed_test.go` (new), `internal/runner/engine_removed_test.go` (new), `docs/design/update-in-flight.md`. Seven files: the publish and the in-flight line are one behaviour and ship together.
- Reuses: `publishedEngines`; `withheldLine`; `projectpolicy.Change`; `inFlightSteps`; the session mark `settingsEditConditions` reads; `TestUpdateLeavesARunInFlightRunning`'s rig.
- Interfaces: consumes `Config.EnginesRemoved` (T4).
- Tests: new `TestUpdateDropsARemovedEngine`, `TestUpdateKeepsARemovedEngineStillNamed`, `TestUpdateDropsARemovedEngineBehindTheNode`, `TestUpdateTakesATeammatesRemoval`, `TestPolicyPublishDropsARemovedEngine`, `TestEffortStageLeavesARemovedEngineOff`, `TestAgentSessionRemovalDeletesNothing` (the three cases), `TestUpdateRemovalNamesTheRunInFlight`; in `internal/runner`, `TestResumeOnARemovedEngineEndsConfigInvalid` (the task names it) and `TestResumeAfterARemovalResolvesAgain` (it came from a pick).
- Command: `go test ./internal/cli/ -run 'TestUpdateDropsARemovedEngine|TestUpdateKeepsARemovedEngine|TestUpdateTakesATeammatesRemoval|TestPolicyPublishDropsARemovedEngine|TestEffortStageLeavesARemovedEngineOff|TestAgentSessionRemoval|TestUpdateRemovalNamesTheRunInFlight|TestPublishEngines|TestUpdateLeavesARunInFlightRunning|Docs' -count=1 && go test ./internal/runner/ -run 'TestResumeOnARemovedEngine|TestResumeAfterARemoval' -count=1`
- Red step: `TestUpdateDropsARemovedEngine` finds the engine still on the node.
- Depends on: T4 (the key); T21 (one file, `project_cmd.go`, and one function, `publishedEngines`); T11 and T8 (one file each, `init_policy_publish.go` and `init_policy_migrate.go`); T9 (one file, `update-in-flight.md`, and the effort stage's final text).
- Commit: `feat(update): a removed engine leaves the node (D5155)`
- Reviewer tier: opus, independent review (the policy publish path, a deletion).

### T7: the move skips a removed engine
- Acceptance: `mergeReposEngines` moves no engine named in `engines_removed`, read from this file and the bucket's project file; the engine is still cut from the repos file, and `update` prints one line naming it and `fugaro engines set`. A pick that names it is named and not moved (D5156; amends D5092).
- Files: `internal/cli/update_engines_move.go`, `internal/cli/update_engines_move_test.go`.
- Reuses: `publishedProject`; `enginesLine`; `mergeReposEngines`' `lost` reporting.
- Interfaces: consumes `Config.EnginesRemoved` (T4).
- Tests: new `TestEnginesMoveSkipsARemovedEngine` (named here; named only in the bucket's file; a pick naming it).
- Command: `go test ./internal/cli/ -run 'TestEnginesMove|TestUpdateEngineMove|TestUpdateMovesReposFileEngines|TestEnginesLine|TestPolicyStageTakesTheMergedEngines' -count=1`
- Red step: the new test finds the engine in the local config after the move.
- Depends on: T4 (the key); T8 (one file, `update_engines_move_test.go`).
- Commit: `fix(update): the move leaves a removed engine removed (D5156)`
- Reviewer tier: opus (it decides what `update` writes into the owner's config).

### E1: a removal, end to end
- Acceptance: one test, two machines on one bucket: machine A runs `engines rm deep` and `update`; the node and the bucket's project file lose `deep`; machine B, with an untouched repos file that holds `deep`, runs `update`; `deep` is on neither the node nor B's file, B's line names it, and a second `update` on each writes nothing. A and B each removing a different engine before either publishes merge with no conflict. `engines set deep` on B then publishes it again.
- Files: `internal/cli/engines_removed_e2e_test.go` (new).
- Reuses: `TestEnginesOneHomeEndToEnd`'s rig.
- Interfaces: consumes T5, T6 and T7.
- Tests: new `TestEnginesRemovalEndToEnd`.
- Command: `go test ./internal/cli/ -run 'TestEnginesRemovalEndToEnd' -count=1`
- Red step: none; it joins merged behaviour. A red result is a bug in T5, T6 or T7, reported and not fixed here.
- Depends on: T5, T6, T7 (it drives all three).
- Commit: `test(engines): a removal sticks across two machines`
- Reviewer tier: standard.

### T8: a stale machine takes the node's engine
- Acceptance: in the generation-behind patch of `policyMigrationForIn`, when this `update` is the owner's session and its project-file publish returned no merged document (`publishProjectConfig`'s `Merged` is nil), an engine the node holds with a different value keeps the node's value, and `update` writes the node's engine over this file's and prints "engine NAME: took the published one; change it with `fugaro engines set`". File and node then agree: `policyConfigDrift` reports no `engines` row, the generation is recorded, and a second `update` writes nothing and prints no such line. An engine the node lacks is still added and named in one line (D5172). In an agent's session, and where the merge ran, today's replace and its `replaced on the node` line stand. The fact reaches the patch as a field of the stage, set where `takeMergedEngines` is called. The policy stage's `Check` takes the merged engines from a dry run of `publishProjectConfig` before its first plan, so a teammate's route removal converges in one run (D5158, D5178; amends D5103; #6834; F33, F39).
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/update_engines_stale_test.go` (new), `internal/cli/update_engines_move_test.go` (`TestUpdateEngineMovePublishesPastAStaleGeneration` and the stale-generation tests beside it, which pin the replace on a rig with no merge). Any other test that pins it (U7) is added and named in the pull request.
- Reuses: `takeMergedEngines`; `publishProjectConfig`; `withheldLine`; the local-config write `enginesMoveStage.Apply` makes, called and not edited. Not `enginesMoveStage.mergeRefusal`.
- Interfaces: none.
- Tests: new `TestUpdateStaleMachineTakesTheNodesEngine` (a non-default runs bucket; an engine the node lacks; a merge that ran; an agent's session; a second `update`; `engines set` after it publishes), `TestUpdateRouteRemovalConvergesInOneRun`; `TestUpdateEngineMovePublishesPastAStaleGeneration` (rewritten).
- Command: `go test ./internal/cli/ -run 'TestUpdateStaleMachine|TestUpdateStaleFile|TestUpdateRouteRemoval|TestUpdatePublishingEngines|TestUpdateEngineMove|TestPolicyStageTakesTheMergedEngines|TestEnginesOneHomeEndToEnd' -count=1`
- Red step: the first new test finds the local value on the node.
- Depends on: T11 (one file, `init_policy_migrate.go`).
- Commit: `fix(update): with no merge, a stale machine takes the node's engine (D5158)`
- Reviewer tier: opus, independent review (the policy publish path, a write into the owner's config).

### T9: an effort-only edit says the models were kept
- Acceptance: when the file states an engine with efforts alone and the node holds that engine, `update` prints "engine NAME keeps its published models; replace them with `fugaro engines set`", once per engine. `effortPublishWhat`, the stage's Todo and Done text and `docs/design/update-in-flight.md` name an engine the stage adds; a test pins the `--json` skip of an added engine (D5160; amends D5095; #6835).
- Files: `internal/cli/update_effort_publish_stage.go`, `internal/cli/update_effort_only_test.go` (new), `docs/design/update-in-flight.md`.
- Reuses: `effortOnlyEngine`; `effortsOnto`; `unknownWidening`.
- Interfaces: none.
- Tests: new `TestUpdateEffortOnlyEngineSaysModelsKept`, `TestEffortStageSkipsAnAddedEngineUnderJSON`.
- Command: `go test ./internal/cli/ -run 'TestUpdateEffortOnly|TestEffortStage|TestEffortPublish|TestUpdateHoldsEffort|TestUpdateHeldEffortOnlyEngine|Docs' -count=1`
- Red step: the first new test finds no such line.
- Depends on: none.
- Commit: `fix(update): say when an effort-only engine keeps the node's models (D5160)`
- Reviewer tier: standard.

### T10: `--effort` copies the node's engine
- Acceptance: a bare `engines set NAME --effort C=E` on an engine only the node holds writes the node's whole engine plus the effort, and the command's help says so. The `--strength` and `--effort` copies skip a node effort on a craft whose copied model this machine's providers serve, as D5101 does. `runEnginesWrite` reads the file once, inside the compare-and-swap. `TestEnginesSetStrengthCopiesANodeOnlyEngine` pins the copied effort. `craftEffortWrite`'s `what` and any label in `writers_labels.go` that still says the project layer for an engine are fixed; if that file holds none (F20), it is not edited and the pull request says so (D5161; #6835).
- Files: `internal/cli/engines_set.go`, `internal/cli/engines_strength_test.go`, `internal/cli/writers_labels.go`, `internal/cli/models_use.go`, `website/content/cli-reference.md` (`set`'s help, F29).
- Reuses: `enginesNodeEngine`; `config.CraftEffortProblems`; the `bareStrength` case.
- Interfaces: none.
- Tests: new `TestEnginesSetEffortCopiesANodeOnlyEngine`, `TestEnginesSetCopySkipsAServedCraftsEffort`; `TestEnginesSetStrengthCopiesANodeOnlyEngine`.
- Command: `go test ./internal/cli/ -run 'TestEnginesSet|TestCraftEffort|TestCliReference|Docs' -count=1`
- Red step: `TestEnginesSetEffortCopiesANodeOnlyEngine` finds an engine with no model.
- Depends on: T5 (two files, `engines_set.go` and `cli-reference.md`).
- Commit: `fix(engines): a bare --effort copies the node's engine (D5161)`
- Reviewer tier: opus (a write fence).

### T11: the merged catalog is validated before it is published
- Acceptance: the merged catalog and pick are checked with `config.ValidateEngines` at the two places `EngineRoutingProblems` is asked for a catalog to publish (`policyNodeForPublish` and the generation-behind patch). A problem the merge adds (a strength tie, a two-level `extends`) writes nothing, and the error names the engine and `fugaro engines set` within the cap. A problem the node already holds without this file is printed as one line and does not stop `update` (D5170). `unrouted` in the move keeps calling `EngineRoutingProblems` on its one-engine probe (#6834, F17).
- Files: `internal/projectpolicy/engines.go`, `internal/projectpolicy/engines_test.go`, `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_engines_validate_test.go` (new).
- Reuses: `config.ValidateEngines`; `(*Policy).EngineRoutingProblems`.
- Interfaces: produces `(*projectpolicy.Policy).EngineProblems() []config.Problem`: `ValidateEngines`' problems, then the routing ones. The two publish call sites switch to it.
- Tests: new `TestEngineProblemsNamesAStrengthTie`, `TestUpdateRefusesAStrengthTieTheMergeAdds` (the node holds `a` at 1, the file adds `b` at 1), `TestUpdateNamesATieTheNodeAlreadyHolds` (it prints the line and publishes the rest).
- Command: `go test ./internal/projectpolicy/ -run 'Engine' -count=1 && go test ./internal/cli/ -run 'TestUpdateRefusesAStrengthTie|TestUpdateNamesATie|TestUpdatePublishingEngines' -count=1`
- Red step: `TestUpdateRefusesAStrengthTieTheMergeAdds` finds both engines on the node.
- Depends on: none.
- Commit: `fix(update): validate the merged engines catalog before the publish`
- Reviewer tier: opus (the policy publish path).

### T12: the move's convergence edges
- Acceptance, each with its own test (#6834; six cases kept in one task because each rewrites `plan` or `mergeReposEngines`): a null published `defaults:` no longer conflicts in the layer stage's merge: the move's cut leaves `defaults:` null where the published layer holds it null, so the two sides are equal (`configmerge` itself is not changed, F32, F40); a published layer with no engines and every local engine unrouted neither conflicts nor drops them with a fix that leads nowhere; a teammate's removal of all of `defaults` wins where it would have without the cut; a pick or an `extends` taken from the published file that names an engine only that file holds waits one update, as before: the copy-in is not built (D5423); a kill between the seeding write and the config save leaves a backup a line names; a probe error that is not a failed read moves the engines and names the cause.
- Files: `internal/cli/update_engines_move.go`, `internal/cli/update_engines_move_test.go`.
- Reuses: `enginesMoveStage.plan`, `mergeReposEngines`, `writeReposFile`, `unrouted`.
- Interfaces: none.
- Tests: one new `TestEnginesMove...` per bullet, named for its case; every existing move test stays green.
- Command: `go test ./internal/cli/ -run 'TestEnginesMove|TestUpdateEngineMove|TestUpdateMovesReposFileEngines|TestEnginesLine|TestPolicyStageTakesTheMergedEngines' -count=1`
- Red step: the null-`defaults` test fails with the layer conflict.
- Depends on: T7 (one file, `update_engines_move.go`).
- Commit: `fix(update): the engine move converges on its rare edges (#6834)`
- Reviewer tier: opus (it decides what `update` writes into the owner's config).

### T13: the move's printed lines
- Acceptance, each pinned (#6834): the `access` line prints only a validated engine and craft name; the unrouted line prints a model only when it passes the check the effort line uses, and `config.ModelIDProblem` is not changed (D5171); `named` picks the longer fix before the 140 cap, so "fugaro engines set" keeps its end; the pick line no longer says "which stays"; "kept X from this machine's config" prints only when X is what the merge left; the wait line names `fugaro config pull` or `fugaro config rollback` when that is the fix, and an invalid merge's problem survives the cap; a block of the wrong type prints its type error, not "yaml: unmarshal errors:".
- Files: `internal/cli/update_engines_move.go`, `internal/cli/update_engines_move_test.go` (`named` is the closure in the move, F40).
- Reuses: `enginesLine`, `oneLineCLI`, `safetext.Field`.
- Interfaces: none.
- Tests: new `TestEnginesMoveLines` (a table, one row per bullet, one of them a model with shell characters).
- Command: `go test ./internal/cli/ -run 'TestEnginesMove|TestUpdateEngineMove|TestUpdateMovesReposFileEngines|TestEnginesLine|TestPolicyStageTakesTheMergedEngines' -count=1`
- Red step: the `named` row fails with a line cut inside the fix.
- Depends on: T12 (one file).
- Commit: `fix(update): the engine move's lines say the right thing (#6834)`
- Reviewer tier: standard.

### T15: the engine move's test gaps
- Acceptance: tests only (#6834): the dry run writes no object, generation or file; a stale machine and a teammate's change to one engine through a whole `update`; moving `areas`; a second `update` with unrouted leftovers; an agent's session through a whole `update`; the shell-file case after the `defaults` cut; a pick that stays when both blocks are cut. `TestEnginesOneHomeEndToEnd` compares write counts on the second `update` and the bytes of the published layer and project file. The pull request answers U2 for the test rig.
- Files: `internal/cli/update_engines_move_test.go`, `internal/cli/engines_one_home_e2e_test.go`.
- Reuses: the existing rigs.
- Interfaces: none.
- Tests: the ones the acceptance names.
- Command: `go test ./internal/cli/ -run 'TestEnginesMove|TestUpdateEngineMove|TestUpdateMovesReposFileEngines|TestEnginesLine|TestPolicyStageTakesTheMergedEngines|TestEnginesOneHomeEndToEnd' -count=1`
- Red step: none is expected red; a test that is red is a bug, reported in the pull request and not fixed there.
- Depends on: T13 (one file, and the tests pin its final lines).
- Commit: `test(update): close the engine move's test gaps (#6834)`
- Reviewer tier: standard.

### T16: the launch refusals
- Acceptance: every case of `unknownEngineErr` and `resolveEngine`'s refusal stays within 140 characters at a 32-character engine name; the two cases that list the catalog cut the list the way `withheldLine` does, and the two that do not take the forms #6835 gives. `resolveEngine`'s names `fugaro engines set`, is pinned by a test and does not offer another published engine (D5176). `engineConfig` returns the policy read error instead of dropping it. If `resolvePolicy` already ends the run on that error before `applyEngine` runs, the change is that return and its test alone, and the pull request says so.
- Files: `internal/cli/recipes_skew.go`, `internal/cli/run_engine_test.go`, `internal/runner/engine.go`, `internal/runner/engine_internal_test.go`.
- Reuses: `unknownEngineErr`; `withheldLine`'s shape; `run.projectPolicy`'s error.
- Interfaces: none.
- Tests: new `TestUnknownEngineErrFitsTheLine` (the four cases, a 12-engine catalog), new `TestResolveEngineRefusalText`, new `TestEngineConfigKeepsThePolicyReadError`.
- Command: `go test ./internal/cli/ -run 'TestRunEngine|TestUnknownEngine' -count=1 && go test ./internal/runner/ -run 'Engine' -count=1`
- Red step: `TestResolveEngineRefusalText` fails at 144 characters.
- Depends on: none.
- Commit: `fix(engines): launch refusals fit the line, and an unreadable node says so (#6835)`
- Reviewer tier: standard.

### T17: the repos-file cut, hardened
- Acceptance (#6836): `cutLayerDefaultsKeys` returns `data` when `layerShape` refuses the parsed tree; `layerShape` caps depth and a test measures the fallback render under it (U3); a strict-decode error with a leftover block reports the line of the file, not of the cut text; the retired-key note names `fugaro engines set`; a test pins the `layerShape` call in `splicedReadsAs` alone; the rendered repos-file fallback keeps the file's comments (#6834).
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
- Acceptance (#6836): `yamledit.RemoveKeyWithOptions` compares block siblings before it trusts a cut; `StripCraftMaxOutput`, `configmerge.Marshal` and `configmerge`'s `readsAs` decode through `yamledit.SafeDecode`; `dropRetiredGradesBytes` no longer re-renders with plain `yaml.Marshal`; a block the splice cannot cut beside a literal list item with a leading space no longer makes `configmerge.Marshal` fail with "field engines not found".
- Files: `internal/yamledit/yamledit.go`, `internal/yamledit/yamledit_test.go`, `internal/config/craft_max_output_strip.go`, `internal/config/craft_max_output_strip_test.go`, `internal/configmerge/merge.go`, `internal/configmerge/merge_test.go`, `internal/config/retired_grades.go`, `internal/config/retired_grades_test.go`. Eight files: four functions, each with its test. 
- Reuses: `yamledit.SafeDecode`; the sibling check the layer cut already has.
- Interfaces: none.
- Tests: one per function: an alias bomb through each decode; a cut that would take a sibling.
- Command: `go test ./internal/yamledit/ ./internal/configmerge/ -count=1 && go test ./internal/config/ -run 'Strip|RetiredGrades' -count=1 && go test ./internal/cli/ -run 'TestEngines|TestRigor|TestAccounts' -count=1` (the last runs `RemoveKeyWithOptions`' callers)
- Red step: the alias test on `StripCraftMaxOutput` exceeds its bound.
- Depends on: none.
- Commit: `fix(config): guard the remaining decodes of the publish path (#6836)`
- Reviewer tier: opus (a parser over operator-written bytes).

### T19: Check 1730's wording and the stale comments
- Acceptance (#6837): Check 1730's steps read as the issue asks (step 3's "only what a `stays in the repos file` or `is not moved` line named", step 1's missing exemption and split paragraph, step 2's capped `kept` line, step 4's wording); D5102's row in `docs/engines-one-home/reconciliation.md` carries the exception; its plan no longer says the second update "publishes nothing"; no comment in the listed files says the project layer or `defaults.engines` for an engine (`engines_validate.go` holds none, F36, and is not edited).
- Files: `docs/gcp-live-checklist.md`, `docs/engines-one-home/reconciliation.md`, `docs/engines-one-home/implementation-plan.md`, and comments only in `internal/runstore/engine.go`, `internal/task/task.go`, `internal/engine/engine.go`, `internal/engine/resolve.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/engines_test.go`, `internal/config/engines.go`, `internal/craft/model.go`, `internal/projectpolicy/policy.go`, `internal/cli/update_engines_test.go`; and `internal/cli/docs_engines_one_home_test.go` for a pinned sentence that changes. More than five files because each is a one-line comment edit; they land together or drift apart.
- Reuses: none.
- Interfaces: none.
- Tests: the docs tests that pin Check 1730 and the engines-one-home documents.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go build ./...`
- Red step: none; a pinned sentence that changes is changed in its test in the same commit.
- Depends on: T4 (one file, `localcfg.go`).
- Commit: `docs(engines): Check 1730's wording and the stale engine comments (#6837)`
- Reviewer tier: standard.

### T20: the documents say the new behaviour
- Acceptance: `docs/repo-settings.md` documents `engines_removed` and that a pick is cleared with `fugaro engines use --none`; `docs/multi-model.md` says how an engine is removed, that the removal reaches every upgraded machine, that a pick still naming it keeps it, and that a paused run launched with `--engine` on it fails when it resumes; that `none` clears a pick and needs every machine on this release; `docs/gcp-live-checklist.md` gains Check 1750 as CK1 writes it, every line complete, under the guard block Check 1730 has; `docs/engines/README.md` links this folder.
- Files: `docs/repo-settings.md`, `docs/multi-model.md`, `docs/gcp-live-checklist.md`, `docs/engines/README.md`, `internal/cli/docs_engines_test.go` (the pins).
- Reuses: none.
- Interfaces: none.
- Tests: `TestDocsEngines*`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: a new pin in `docs_engines_test.go` for the `engines_removed` sentence fails first.
- Depends on: T19 (one file, `gcp-live-checklist.md`); T2, T21, T5 and T6 (it documents what they shipped, with their final lines).
- Commit: `docs(engines): --none and a removal that sticks`
- Reviewer tier: standard.

### CK1: Check 1750
- Acceptance: the owner has run Check 1750 and its result is recorded in `docs/gcp-live-checklist.md`.
- Files: `docs/gcp-live-checklist.md` (the recorded result).
- Reuses, Interfaces, Tests, Command, Red step: none.
- Depends on: T20 (the check's text), E1 (the whole removal is in) and the 0.50.0 release.
- Commit: `docs(checklist): Check 1750 passed`
- Reviewer tier: standard.
- Owner-run, on project `fugaro` (never `belong`), after 0.50.0 and `fugaro update`. It holds no engine and routes `claude-opus-5-5` (F35). No agent performs any step.
  1. `fugaro engines set check-1750 --craft coder=claude-opus-5-5 --project fugaro`, then `fugaro engines use check-1750 --project fugaro`, then `fugaro update --project fugaro`: `fugaro engines list --project fugaro` shows `default: check-1750`.
  2. `fugaro engines rm check-1750 --project fugaro` is refused and names `fugaro engines use --none`.
  3. `fugaro engines use --none --project fugaro`, then `fugaro update --project fugaro`: the list shows `default: none`.
  4. `fugaro engines rm check-1750 --project fugaro`, then `fugaro update --project fugaro`: the update names the removal, and the list shows no `check-1750`.
  5. A second `fugaro update --project fugaro` publishes no policy.

## Parallel execution

Edges: T4 → T5, T6, T7, T19, T21; T2 → T5 → T10; T2 → T21 → T6; T11 → T8 → T6, T7; T11, T9 → T6; T7 → T12 → T13 → T15; T5, T6, T7 → E1; T2, T21, T5, T6, T19 → T20; T20, E1 → CK1.

| Level | Tasks |
| --- | --- |
| 0 | T2, T4, T9, T11, T16, T17, T18 |
| 1 | T5, T8, T19, T21 |
| 2 | T6, T7, T10 |
| 3 | T12, T20, E1 |
| 4 | T13, CK1 |
| 5 | T15 |

Critical path: T11 → T8 → T7 → T12 → T13 → T15, six levels. Each of its five edges is one file, the move or its test.

Shared files, one writer per level, each pair joined by an edge:

| File | Writers | Levels |
| --- | --- | --- |
| `internal/cli/init_policy_migrate.go` | T11, T8, T6 | 0, 1, 2 |
| `internal/cli/init_policy_publish.go` | T11, T6 | 0, 2 |
| `internal/cli/engines_set.go` | T5, T10 | 1, 2 |
| `internal/cli/engines_write_test.go` | T2, T5 | 0, 1 |
| `internal/cli/project_cmd.go` | T21, T6 | 1, 2 |
| `internal/settings/registry.go`, `schemas/settings.schema.json` | T4, T21 | 0, 1 |
| `website/content/cli-reference.md` | T2, T5, T10 | 0, 1, 2 |
| `internal/cli/update_engines_move_test.go` | T8, T7, T12, T13, T15 | 1, 2, 3, 4, 5 |
| `internal/cli/update_engines_move.go` | T7, T12, T13 | 2, 3, 4 |
| `docs/design/update-in-flight.md` | T9, T6 | 0, 2 |
| `docs/gcp-live-checklist.md` | T19, T20, CK1 | 1, 3, 4 |
| `internal/localcfg/localcfg.go` | T4, T19 | 0, 1 |
| every other file | one task | — |

Each task's new tests go in a new file where the table above would otherwise gain a row.

## Dependencies broken and kept

The pass is on (`planning.decoupling` is `true`). No edge is broken:

- **T4 → T5, T6, T7 (kept).** The three need the key's field, which is an interface, but T4 is that interface and nothing else: a contract task would be T4 again with a stub in place of a real field.
- **T5, T6, T7 → E1 and T2, T5, T6 → T20 (kept).** E1 drives the behaviours and T20 quotes their final lines.
- **Every other edge (kept).** It is one file with two writers; a contract cannot split a file.

The gain: none; the path is six levels before and after.

Contract changes anticipated: none, as there is no contract. A task that finds `engines_removed`'s shape wrong raises a change to T4's files and does not work around it; it would reach T5, T6, T7 and E1.

## The graph read

`fugaro plan graph --plan docs/engines-default/implementation-plan.md` (the installed 0.49.0, and the branch's own build) reads the graph with no refusal: 20 nodes, 6 levels, critical path T11 → T8 → T7 → T12 → T13 → T15, no edge broken. Neither build printed an estimate line, so the plan quotes none.

## Checks the plan takes

- **Check 1750** (owner-run, after the release, project `fugaro`): CK1's five steps. Block 1750–1759; 1751–1759 are reserved and unused.

## After-deploy steps

None beyond `fugaro update`. The 0.50.0 notes are written when the release is cut (`docs/releases/README.md`); their `### For operators` is that one command, and they say that `fugaro engines use --none` needs every machine of the project on this release (F38).
