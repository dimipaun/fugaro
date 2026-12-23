# Waiting on an upstream release: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's own explicit go. Answers that shaped it: D4920 (the bump is the downstream item's own follow-up under its approval; amended after review to its own action, F14), D4921 (one short check, the daemon retries; not the recommendation), D4922 (the launcher writes the upstream's repo and PR), D4923 (the landing skill and a shared daemon predicate), D4924 (every 15 minutes, 8 tries), D4925 (bump tries spend no attempts), D4926 (no `released`: the agent looks the version up).

## Conventions

- Rules files: `.claude/rules/tests.md` (a new test file in `internal/cli` carries `//fugaro:labels`; every task that adds one also runs `go test ./internal/testlabels/ -run OptedIn -count=1`), `.claude/rules/console.md` (W3), `.claude/rules/credentials-service.md` (D1 edits `SECURITY.md` only and regenerates the website page with `go run ./internal/clidoc`), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic** (as upstream-handoff): no code, test, doc or skill names a build tool or a registry; fixtures use neutral names and `echo` commands.
- Always: targeted tests only; hermetic fakes (`internal/gcpfake`, `internal/testutil`, `gitprov/fake`); no secret-shaped literal; a skill that names a field or an outcome changes with it.
- Ask first: anything that would activate the stalled step or the ladder (setting `Tick.Stalled` or `Tick.Ladder`): this plan wires a follow-up launcher for the bump only.
- Never: a confirmation prompt; a change to an outcome a run already decides (F2); a launcher gate on the runner's release (an older runner refuses a task with the new fields at bootstrap, loudly, F10); an edit under `.github/workflows/`; a live registry or cloud action by an agent.
- **A field never changes meaning**: `waits_on`, `bumped` (record), `release_bump` (task), `repo` and `pr` (publication input), `released` (config), `bump` and the intent's `pr`, `branch` and `previous_run` (state), outcome `release_pending` are new names.
- Release notes are written at the cut; `### For operators` is "run `fugaro update`" (it migrates the orchestrator state to schema 7 and rebuilds the images on the new base, A6). No task writes one.
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: S0, F2 and B5 (the resident fence), F0 (the interface a launch path is built on), W2 and B2 (the agent's prompt; B2 also runs another repository's commands), W4a and B3 (plugin skills, `CLAUDE.md`), D1 (`SECURITY.md`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| Nothing reads a version string for meaning; `waits_on` is built from the inputs alone | W2 |
| A run's outcome is never changed by an input or a bump | W2, B2 |
| The resident fence refuses `release_bump` from the first task on, then admits a follow-up only when its `PR`, `Branch` and `PreviousRun` equal the intent's, and compares its context, inputs and `release_bump` | S0, F2, B5 |
| An orchestrator state at schema 6 migrates to 7 with no approval revoked | S1 |
| A `release_pending` try writes nothing to the pull request and leaves its five-state word as it was | B2, B3 |
| `released` runs with no secret, no git or model credential, under `childFence`, in the upstream's default-branch checkout, for at most 2 minutes | B2 |
| A bump spends none of the approval's attempts and starts only with room in the cycle | B7, B4 |
| A downstream whose pull request merged or closed gets no bump; a downstream launched after its upstream merged still does | B4 |
| The eighth `release_pending` try blocks the item with a note naming the release | B4 |
| Nothing lands while a `waits_on` pull request is open or its pin is unbumped; the daemon's answer never comes from the downstream's record | W4a, W4b |
| A follow-up after a bump pins the released version | B6 |
| Nothing sets `Tick.Stalled` or `Tick.Ladder` | B5 |

## Slice 0: the shapes

### S0: task and record shapes, fenced from the start
- Acceptance: `task.PublicationInput` gains `Repo` (`repo`, canonical `owner/name`, optional) and `PR` (`pr`, optional, positive); `task.Spec.ReleaseBump []ReleaseBump{Name}` (`release_bump`), names as publication names, each naming an input; `runstore.Record` gains `WaitsOn []WaitsOn{Repo, PR, Publication, Version, Run}` (`waits_on,omitempty`) and `Bumped []Bump{Name, From, To, By}` (`bumped,omitempty`, `By` in `released`, `agent`); `runstore.OutcomeReleasePending = "release_pending"`; both schemas carry the fields; the two direct conversions `task.PublicationInput(in)` in `orchestrator_launcher.go` become explicit field copies; the resident fence's presence list refuses a stored task with `release_bump` (F10), until B5 replaces the entry with a comparison.
- Files: `internal/task/task.go`, `internal/runstore/runstore.go`, `schemas/task.schema.json`, `schemas/result.schema.json`, `internal/cli/orchestrator_launcher.go`.
- Interfaces: produces the types, the outcome and the fence entry; consumed by the W, B6, B2, B3, B4 and F2 tasks.
- Tests: `TestTaskReleaseBump*`, `TestPublicationInputRepoPR`, `TestResultSchemaWaitsOn`, `TestResidentFenceRefusesReleaseBump`.
- Command: `go test ./internal/task/ ./internal/runstore/ ./schemas/ -run 'ReleaseBump|PublicationInputRepoPR|WaitsOn' -count=1 && go test ./internal/cli/ -run 'ResidentFenceRefusesReleaseBump' -count=1`.
- Red step: a task with `release_bump` is refused as an unknown field by `task.Parse`'s strict decode.
- Depends on: none.
- Commit: `feat(task,runstore): waits_on, release_bump and release_pending shapes; the resident fence refuses release_bump (D4922)`.
- Reviewer tier: opus, independent review and the owner's word (a wire format, and the resident fence).

### S1: orchestrator state, schema 7
- Acceptance: `orchestrator.PublicationInput` gains `Repo` and `PR`; `Intent` gains `PR`, `Branch`, `PreviousRun` and `ReleaseBump` (`omitempty` each); `Spec` and `attemptSpec` carry the same four from the intent; `WorkItem` gains bookkeeping `Bump *BumpState{Tries int, NextAt int64}` (`bump,omitempty`), left out of `SpecDigest`; `SchemaVersion` is 7 and `Migrate` raises 6 with no re-digest, so an approved item stays approved; the state schema carries the fields.
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/validate.go`, `internal/orchestrator/launch.go`, `schemas/orchestrator-state.schema.json`, `internal/orchestrator/state_v7_test.go` (new).
- Interfaces: produces the fields; consumed by W1, F1, F2, B7, B4.
- Tests: `TestMigrateV6KeepsApprovals`, `TestBumpStateNotDigested`, `TestIntentFollowUpFields`, `TestAttemptSpecCarriesFollowUp`.
- Command: `go test ./internal/orchestrator/ ./schemas/ -run 'MigrateV6|BumpStateNotDigested|IntentFollowUpFields|AttemptSpecCarriesFollowUp|OrchestratorState' -count=1`.
- Red step: a state carrying `bump` is refused by `decodeStrict`.
- Depends on: none.
- Commit: `feat(orchestrator): publication inputs name their upstream; follow-up intents; bump bookkeeping (schema 7)`.
- Reviewer tier: standard.

### F0: the follow-up launch interface
- Acceptance: a new file declares `FollowUpRequest{Item WorkItem, RunID string, Spec Spec}` (the spec carries `PR`, `Branch`, `PreviousRun`, context, inputs and `release_bump` once S1 lands) and `FollowUpLauncher` with `LaunchFollowUp(ctx, FollowUpRequest) error`, with its doc comment: the launcher starts exactly the run the request names, builds its task from `Spec` alone (R9), and an error leaves the committed intent for re-issue (D1231). B4 tests against a fake, F1 implements it, B5 wires it. `StalledLauncher` is untouched.
- Files: `internal/orchestrator/followup_launch.go` (new).
- Interfaces: produces the interface F1 implements and B4 calls.
- Tests: `go build` and `go vet` of the package (an interface and a type).
- Command: `go build ./internal/orchestrator/ && go vet ./internal/orchestrator/`.
- Red step: none (a declaration); the review checks it against R6 and R9.
- Depends on: none.
- Commit: `feat(orchestrator): the follow-up launch interface`.
- Reviewer tier: opus, independent review (the interface a launch path is built on).

## Slice W: `waits-on`

### W1: the launchers write the upstream's repo and PR
- Acceptance: `publicationInputs` (`internal/cli/publication_from.go`) fills `Repo` and `PR` from the upstream record it reads (`PR` 0 when it left none); `Starter.pins` (`internal/orchestrator/launch.go`) takes `Repo` from the upstream item and `PR` from the upstream attempt's run report (R1); the explicit copies S0 wrote carry both; the fence's comparison of inputs covers both.
- Files: `internal/cli/publication_from.go`, `internal/cli/publication_from_test.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/launch_test.go`, `internal/cli/orchestrator_launcher.go`.
- Interfaces: consumes S0, S1; produces inputs that W2 and B4 read.
- Tests: `TestPublicationFromRepoPR`, `TestStarterPinsRepoPR`, `TestResidentFenceComparesInputRepoPR`.
- Command: `go test ./internal/cli/ -run 'PublicationFromRepoPR|ResidentFenceComparesInputRepoPR' -count=1 && go test ./internal/orchestrator/ -run 'StarterPinsRepoPR' -count=1`.
- Red step: the stored input has an empty `repo`.
- Depends on: S0, S1 (the fields; S0 also `orchestrator_launcher.go`).
- Commit: `feat(cli,orchestrator): a publication input names its upstream repository and pull request (D4922)`.
- Reviewer tier: standard.

### W2: the record, the footer and the prompt
- Acceptance: the runner writes `waits_on` for every input with a `PR` (R1); `withFixes` appends one `Waits on: owner/name#N (publication <name> <version>)` line per entry after the `Context:` lines; the prompt's input line adds R2's sentence; the outcome is the one `Decide` gives with or without inputs.
- Files: `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/prompts.go`, `internal/runner/waits_on_test.go` (new).
- Interfaces: consumes S0; produces the record field W3, W4a and B6 read.
- Tests: `TestWaitsOnRecord`, `TestWaitsOnFooter`, `TestPublicationPromptForbidsChange`, `TestWaitsOnOutcomeUnchanged`.
- Command: `go test ./internal/runner/ -run 'WaitsOn|PublicationPromptForbidsChange' -count=1`.
- Red step: a run with an input carrying `pr` records no `waits_on`.
- Depends on: S0 (the types).
- Commit: `feat(runner): name the upstream a run waits on, and forbid changing its pin (R1, R2)`.
- Reviewer tier: opus, independent review (the agent's prompt).

### W3: `runs show` and the console's outcome
- Acceptance: `runsShowDoc` carries `waits_on` and `bumped`; `runs show` text prints one `waits on` line per entry; the console's `RUN_SUCCESS_OUTCOMES` lists `release_pending`, so a pending try is not drawn as a failure; `RECORD_KEYS` is unchanged (F11).
- Files: `internal/cli/runs_show.go`, `internal/cli/runs_show_waits_on_test.go` (new), `console/src/renderer/screens/run.ts`, `console/src/renderer/screens/run.test.ts`.
- Interfaces: consumes S0.
- Tests: `TestRunsShowWaitsOn`; the outcome case in `run.test.ts`.
- Command: `go test ./internal/cli/ -run 'RunsShowWaitsOn' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1 && (cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 src/renderer/screens/run.test.ts)`.
- Red step: `runs show --json` of a record with `waits_on` omits it.
- Depends on: S0 (the types).
- Commit: `feat(cli,console): show what a run waits on; a pending release is not a failure`.
- Reviewer tier: standard.

### W4a: the landing skill refuses an open or unbumped upstream
- Acceptance: `plugin/skills/landing/SKILL.md` adds to its stop list: a run whose `runs show --json` has a `waits_on` entry whose pull request is still open (`gh pr view <n> --repo <owner/name> --json state`), or with no `bumped` entry for its publication, is not landed, naming the upstream; the plugin's command check passes.
- Files: `plugin/skills/landing/SKILL.md`.
- Interfaces: reads the fields S0 names; no code dependency.
- Tests: the plugin's skill tests.
- Command: `go test ./plugin/... -count=1`.
- Red step: none (a document); the review checks the rule's wording against R8.
- Depends on: none.
- Commit: `landing skill: do not land while an upstream it waits on is open or unbumped (D4923)`.
- Reviewer tier: opus (a plugin skill).

### W4b: the daemon's landing rules refuse an open or unbumped upstream
- Acceptance: `stalled.PR` and `StalledReading` carry `UpstreamOpen []string` (`owner/name#N`), and the triage and rung-3 inputs the same fact; `stalled.Decide` stops with a new reason when it is non-empty, before `Land`; `triageMergeAsIs` (`internal/orchestrator/triage.go`) and `BeyondSeams.land` refuse the same way; the comment on each field says its reader fills it from the daemon's state and the host, never from the downstream's record (F16); no reader or lander is wired (F7).
- Files: `internal/stalled/decide.go`, `internal/stalled/decide_test.go`, `internal/orchestrator/triage.go`, `internal/orchestrator/escalate_merge.go`, `internal/orchestrator/stalled_tick.go`.
- Interfaces: none beyond the fact; independent of S0.
- Tests: `TestDecideStopsOnOpenUpstream`, `TestTriageMergeRefusesOpenUpstream`, `TestBeyondLandRefusesOpenUpstream`.
- Command: `go test ./internal/stalled/ ./internal/orchestrator/ -run 'OpenUpstream' -count=1`.
- Red step: `Decide` returns `Land` for a verified, shipped pull request with an open upstream.
- Depends on: none.
- Commit: `feat(orchestrator): no landing while an upstream pull request is open or unbumped (D4923)`.
- Reviewer tier: opus (a landing rule).

### W5: the prerelease gate, in the usage doc
- Acceptance: `docs/upstream-handoff/usage.md` gains R4's paragraph; `go test ./internal/cli/ -run Docs` passes.
- Files: `docs/upstream-handoff/usage.md`.
- Interfaces: none.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: none (a document).
- Depends on: none.
- Commit: `docs(upstream-handoff): keep a prerelease gate out of a run (R4)`.
- Reviewer tier: light.

## Slice F: `daemon-followup`

### F1: a production follow-up launcher
- Acceptance: a type in `internal/cli` implements `orchestrator.FollowUpLauncher`: it builds the task from the request's `Spec` alone with exactly R9's fields (the item's brief as the text) under the request's run id, and launches it through the same backend path as `orchestratorLauncher`; a launch error leaves the intent for re-issue; nothing sets `Tick.Stalled`.
- Files: `internal/cli/orchestrator_followup.go` (new), `internal/cli/orchestrator_followup_test.go` (new).
- Interfaces: implements F0; consumed by B5.
- Tests: `TestOrchestratorFollowUpTask` (the R9 fields and no other), `TestOrchestratorFollowUpReissue`.
- Command: `go test ./internal/cli/ -run 'OrchestratorFollowUp' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the launcher does not compile against the interface.
- Depends on: F0 (the interface), S1 (the spec's fields).
- Commit: `feat(cli): the daemon can launch a follow-up on an item's pull request`.
- Reviewer tier: opus (a new production launch path).

### F2: the resident fence admits a follow-up bound to its intent
- Acceptance: `residentRunIsTheItems` admits `Branch`, `PR` and `PreviousRun` when the intent carries all three and the stored task's equal them, and refuses any one that differs or a follow-up whose intent carries none; the refusals of `Rigor`, `Engine`, `VerifyRun`, `ShardEnv`, `ChangeSet` and `CompressionOff` stand (R9).
- Files: `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_followup_test.go` (new).
- Interfaces: consumes S1 (the intent's fields).
- Tests: `TestResidentFenceAdmitsBoundFollowUp`, `TestResidentFenceRefusesOtherBranch`, `TestResidentFenceRefusesOtherPR`, `TestResidentFenceRefusesFollowUpWithoutIntent`.
- Command: `go test ./internal/cli/ -run 'ResidentFence' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a stored task with `PR`, `Branch` and `PreviousRun` equal to the intent's is refused.
- Depends on: S1 (the fields), W1 (`orchestrator_launcher.go`).
- Commit: `feat(cli): the resident fence admits a follow-up the intent names`.
- Reviewer tier: opus, independent review and the owner's word (the resident fence).

## Slice B: `release-bump`

### B1: `released` in the config
- Acceptance: `config.Publication` gains `Released []string` (`released`, optional, non-empty when present); `validatePublications` checks it as `version`; the profile path the same; `schemas/fugaro.schema.json` carries it.
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/config/layer.go`, `schemas/fugaro.schema.json`, `internal/config/released_test.go` (new).
- Interfaces: produces the field B2 reads.
- Tests: `TestPublicationReleased*`.
- Command: `go test ./internal/config/ ./schemas/ -run 'PublicationReleased|FugaroSchema' -count=1`.
- Red step: a `fugaro.yaml` with `released` is refused by the strict decode.
- Depends on: none.
- Commit: `feat(config): a publication may declare how to read its released version (R3)`.
- Reviewer tier: standard.

### B2: the bump try in the runner
- Acceptance: a run whose task carries `release_bump`, after bootstrap and before its first agent stage, reads the upstream's `fugaro.yaml` from the context checkout of the input's `repo`, finds the `released` list (R3), runs it under `childFence` with the catalog `egress`, in R3's allow-listed environment, capped at 2 minutes; a version replaces the input's in the environment and the prompt and is recorded in `bumped` (`By: released`); no list gives the D4926 prompt line and `By: agent`; nothing printed ends the run `release_pending` before any write to the pull request; a failed or invalid command halts naming it.
- Files: `internal/runner/release.go` (new), `internal/runner/release_test.go` (new), `internal/runner/runner.go`, `internal/runner/prompts.go`.
- Interfaces: consumes S0, B1.
- Tests: `TestReleaseBumpVersion`, `TestReleaseBumpPending`, `TestReleaseBumpNoList`, `TestReleaseBumpAmbiguous`, `TestReleaseBumpEnvAllowList` (no `ANTHROPIC_*`, OAuth token, `GIT_CONFIG_*`, gateway variable or workflow secret), `TestReleaseBumpCap`, `TestReleasePendingTouchesNoPR`.
- Command: `go test ./internal/runner/ -run 'ReleaseBump|ReleasePending' -count=1`.
- Red step: a task with `release_bump` and a `released` command that prints a version runs the agent with the prerelease version.
- Depends on: S0 (the types), B1 (the config field), W2 (`runner.go` and `prompts.go`, one file each).
- Commit: `feat(runner): a bump reads the upstream's released version before the agent (R3, R5)`.
- Reviewer tier: opus, independent review and the owner's word (the agent's prompt; another repository's commands in the job).

### B3: `release_pending` changes nothing
- Acceptance: `stalled.attemptsOf` and `stalledRunClasses` skip a run with outcome `release_pending` or a task with `release_bump` (D4925); a test pins that `prVerdict` already ignores `release_pending` (F8); CLAUDE.md's pull-request paragraph and the `working` skill name `release_pending` beside `reviewed`.
- Files: `internal/stalled/decide.go`, `internal/orchestrator/stalled_tick.go`, `internal/cli/runs_prstate_release_test.go` (new), `CLAUDE.md`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes S0.
- Tests: `TestDecideSkipsBumpTries`, `TestStalledRunClassesSkipsBumpTries`, `TestPRStateIgnoresReleasePending`; the plugin's skill tests.
- Command: `go test ./internal/stalled/ ./internal/orchestrator/ -run 'SkipsBumpTries' -count=1 && go test ./internal/cli/ -run 'PRStateIgnoresReleasePending' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1 && go test ./plugin/... -count=1`.
- Red step: `attemptsOf` counts a `release_pending` run as an attempt.
- Depends on: S0 (the outcome), W4b (`decide.go`, `stalled_tick.go`).
- Commit: `feat(stalled): a bump try is not an attempt; release_pending named beside reviewed (R7)`.
- Reviewer tier: opus (CLAUDE.md, a plugin skill).

### B6: a follow-up after a bump pins the released version
- Acceptance: `inputsOf` (`internal/cli/followup.go`) takes, for each input, the `To` of the chain's latest `bumped` entry for its name when there is one (R10); with no `bumped` it is unchanged (D4880).
- Files: `internal/cli/followup.go`, `internal/cli/followup_bumped_test.go` (new).
- Interfaces: consumes S0 (`bumped`).
- Tests: `TestFollowUpTakesBumpedVersion`, `TestFollowUpKeepsInputWithoutBump`.
- Command: `go test ./internal/cli/ -run 'FollowUpTakesBumpedVersion|FollowUpKeepsInputWithoutBump' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a follow-up of a bumped chain carries the prerelease version.
- Depends on: S0 (the field).
- Commit: `feat(cli): a follow-up keeps a bumped version (R10)`.
- Reviewer tier: standard.

### B7: the bump action
- Acceptance: `ActionBump` starts an item in `review` under its standing approval, keeps its phase `review` through `Starter.begin`, commits an intent the patch's attempt check and `normalRunsUnder` do not count against `approval.Attempts` (as a ladder run is not), and is refused for an item with no approval, a digest that moved, or an intent without `PR`, `Branch` and `PreviousRun` (D4920 amended, D4925).
- Files: `internal/orchestrator/intent.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/bump_action_test.go` (new).
- Interfaces: consumes S1; produces the action B4 issues.
- Tests: `TestBumpActionKeepsReview`, `TestBumpActionSpendsNoAttempt`, `TestBumpActionRefusals`.
- Command: `go test ./internal/orchestrator/ -run 'BumpAction' -count=1`.
- Red step: a bump intent on a `review` item is refused by the patch's phase move.
- Depends on: S1 (the fields), W1 (`launch.go`).
- Commit: `feat(orchestrator): a bump is its own action, spending no attempt (D4920, D4925)`.
- Reviewer tier: standard.

### B4: the trigger and the retries
- Acceptance: R6, level-triggered: each cycle, an item in `review` with an open pull request, no run going, an upstream item now `done` and no `bumped` for the name gets `ActionBump` when `bump.next_at` has passed and `Counts.Room` allows, with an intent carrying `PR`, the chain's `Branch` and `PreviousRun` (from the item's latest attempt's run report), the upstream as a bare context entry, the inputs and `release_bump`, launched through `FollowUpLauncher` (a fake in the tests); the run report maps `release_pending`; a `release_pending` end moves `bump.next_at` 15 minutes on and increments `bump.tries`, the eighth blocks the item with a note naming the publication and version, a halt blocks it with its reason, a `ready` or `draft` end clears `bump`; a merged or closed downstream gets nothing.
- Files: `internal/orchestrator/bump.go` (new), `internal/orchestrator/bump_test.go` (new), `internal/orchestrator/tick.go`, `internal/orchestrator/runview.go`.
- Interfaces: consumes S1, B7's action, F0's interface.
- Tests: `TestBumpOnUpstreamDone`, `TestBumpAfterLateLaunch`, `TestBumpAfterRestart`, `TestBumpRetryEvery15m`, `TestBumpBlocksAfterEight`, `TestBumpBlocksOnHalt`, `TestBumpClearsOnEnd`, `TestBumpSkipsMergedDownstream`, `TestBumpRespectsRoom`.
- Command: `go test ./internal/orchestrator/ -run 'Bump' -count=1`.
- Red step: an upstream at `done` launches nothing for its `review` dependent.
- Depends on: S1 (the fields), B7 (the action), F0 (the interface).
- Commit: `feat(orchestrator): bump a downstream once its upstream merges, retrying while the release is pending (R6, D4924)`.
- Reviewer tier: standard.

### B5: wire the bump
- Acceptance: the daemon's tick gives B4's step F1's launcher, and only that step; the resident fence's `release_bump` refusal becomes a comparison with the intent, as its context and inputs are compared; an end-to-end test drives an upstream item's merge to a downstream bump run's task on `gcpfake` and `gitprov/fake`, and settles U3; `Tick.Stalled` and `Tick.Ladder` stay unset.
- Files: `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_bump_e2e_test.go` (new).
- Interfaces: joins F1, F2 and B4.
- Tests: `TestOrchestratorBumpEndToEnd`, `TestResidentFenceComparesReleaseBump`, `TestTickLeavesStalledUnset`.
- Command: `go test ./internal/cli/ -run 'OrchestratorBumpEndToEnd|ResidentFenceComparesReleaseBump|TickLeavesStalledUnset' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the end-to-end test sees no run launched after the upstream merges.
- Depends on: F1 (the launcher), F2 (`orchestrator_launcher.go`), B4 (the step).
- Commit: `feat(cli): the daemon launches a downstream's bump`.
- Reviewer tier: opus, independent review and the owner's word (the resident fence).

### D1: documentation
- Acceptance: `docs/upstream-handoff/usage.md` documents `released`, the bump, the retries and `release_pending`; `SECURITY.md` names F13's reach (another repository's default-branch commands in the downstream's job: no credential in their environment, but the checkout and the gateway's socket on the filesystem, as the downstream's tests already give the upstream's published code), and `go run ./internal/clidoc` regenerates the website page; the README of this folder moves its status; the Docs tests and the website check pass.
- Files: `docs/upstream-handoff/usage.md`, `SECURITY.md`, `website/content/security.md` (generated), `docs/prerelease-wait/README.md`.
- Interfaces: describes B2, B4.
- Tests: the Docs tests; `website/` check.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`.
- Red step: none (documents).
- Depends on: B2, B4 (what it describes), W5 (`usage.md`).
- Commit: `docs: the release bump, and the upstream's commands in a downstream job`.
- Reviewer tier: opus (`SECURITY.md`).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | S0, S1, F0, B1, W4a, W4b, W5 | no dependencies, no shared file |
| L1 | W1, W2, W3, F1, B6 | each needs only L0; no shared file |
| L2 | F2, B2, B3, B7 | F2 follows W1 (`orchestrator_launcher.go`), B2 follows W2, B3 follows W4b, B7 follows W1 (`launch.go`) |
| L3 | B4 | needs B7's action |
| L4 | B5, D1 | B5 joins F1, F2 and B4; D1 describes B2 and B4 |

**Critical path:** S0, W1, B7, B4, B5 (five tasks, as `fugaro plan graph` reads it). `waits-on` is whole at L1 (W4b at L0) and ships alone; `daemon-followup` is whole at L2.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/orchestrator_launcher.go` | S0 (L0), W1 (L1), F2 (L2), B5 (L4) |
| `internal/orchestrator/launch.go` | S1 (L0), W1 (L1), B7 (L2) |
| `internal/runner/runner.go` | W2 (L1), B2 (L2) |
| `internal/runner/prompts.go` | W2 (L1), B2 (L2) |
| `internal/stalled/decide.go` | W4b (L0), B3 (L2) |
| `internal/orchestrator/stalled_tick.go` | W4b (L0), B3 (L2) |
| `internal/orchestrator/tick.go` | B4 (L3) |
| `internal/orchestrator/followup_launch.go` | F0 (L0) only |
| `internal/cli/followup.go` | B6 (L1) |
| `internal/cli/orchestrator_run.go` | B5 (L4) |
| `docs/upstream-handoff/usage.md` | W5 (L0), D1 (L4) |
| `plugin/skills/landing/SKILL.md` | W4a (L0) |
| `plugin/skills/working/SKILL.md` | B3 (L2) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true; rigor `pro`).

- **No edge is broken by a contract.** The first draft broke B4 on F1 with F0 as a contract and B5 as its integration; `fugaro plan graph` read no gain (critical path five tasks before and after, weight 8 to 9), so the break was undone. B4 never needed F1: it needs only the launch interface, which F0 declares as an ordinary task that F1 and B4 both build on, as they build on S0 and S1. `StalledLauncher` could not serve: its request carries no spec (F3).
- **Not broken either:** the edges on S0 and S1. Both are small real code (types, validation, a fence entry, a migration), like upstream-handoff's P0; a contract and an integration around each would add two tasks and stub nothing.

Kept, with the reason:
- Every task on S0 or S1: the types it builds on.
- B2 on B1: the config field; B1 is smaller than a contract for it.
- B4 on B7: the action it issues, behaviour.
- B2 on W2, B3 on W4b, B7 on W1, F2 on W1, W1 on S0, B5 on F2, D1 on W5: one file each; the order is the file.
- F1 and B4 on F0: the interface they implement and call.
- B5 on F1 and B4: it wires them.
- D1 on B2 and B4: it describes them.

## Checks the plan takes

Block reserved: Checks 1600 to 1609.

| Check | What | Who |
| --- | --- | --- |
| 1600 | U2: an upstream whose build tool differs from the downstream's declares `released`; a downstream bump run on its image runs it and reads the version | the owner |
| 1601 | On the live daemon: an upstream item publishes, its downstream starts on the prerelease and ends `ready` with `Waits on:` in its pull request; the landing skill refuses it; the upstream merges before its release publishes; the bump ends `release_pending`, retries, and once the release exists replaces the pin and ends `ready` (U3 on the live daemon) | the owner |

## After-deploy steps

None beyond `fugaro update`. The orchestrator state moves to schema 7 the first time a binary of this release reads it (`Migrate`), and an older binary refuses a schema-7 node, as on every state bump; `update` deploys the daemon of the same release and rebuilds the images on the new base (A6). A team that wants the bump adds `released` to its publications entry; without it the bump asks the agent (D4926). Each slice's release note says so.

## Considered and declined

- Fugaro recognising a prerelease from the version string, or turning a draft ready because a prerelease gate failed (A1, F2).
- A sixth pull-request state, `waiting` (owner's direction, 2026-12-23).
- A new unapproved item for the bump (D4920).
- The bump through `nextAttempt` (F14, D4920 amended).
- `timeouts.release_wait` and a long wait inside one run (D4921).
- The runner looking up the upstream's repo and PR at finalize (D4922).
- `released` run by the daemon itself, or a version pushed by the team's release CI (owner's direction, 2026-12-23).
- Handing `released` the upstream's merge commit (round 1: no reader in the plan gives it; U1 withdrawn).
- Widening `StalledLauncher` instead of a new interface (round 1: the interface would share `stalled_tick.go` with W4b and B3).
- Wiring the stalled step or the ladder as part of this plan (Conventions: ask first).
