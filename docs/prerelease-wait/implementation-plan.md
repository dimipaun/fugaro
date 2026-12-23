# Waiting on an upstream release: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's own explicit go. Answers that shaped it: D4940 (the bump is the downstream item's own follow-up under its approval; amended after review to its own action, F14), D4941 (one short check, the daemon retries; not the recommendation), D4942 (the launcher writes the upstream's repo and PR), D4943 (the landing skill and a shared daemon predicate), D4944 (every 15 minutes, 8 tries), D4945 (bump tries spend no attempts), D4946 (no `released`: the agent looks the version up), D4947 (a hand bump records `bumped`, through `--release-bump`), D4948 (several upstreams: one bump, once all are done), D4949 (the stalled step waits on an upstream), D4950 (a busy refusal is retried), D4951 (a re-approval keeps the item in `review` and bumps again), D4952 (a bump ended `draft` asks a person), D4954 (a busy bump is blocked after 24h; a waiting one holds no `max_running` slot).

## Conventions

- Rules files: `.claude/rules/tests.md` (a new test file in `internal/cli` carries `//fugaro:labels`; every task that adds one also runs `go test ./internal/testlabels/ -run OptedIn -count=1`), `.claude/rules/console.md` (W3), `.claude/rules/credentials-service.md` (D1 edits `SECURITY.md` only and regenerates the website page with `go run ./internal/clidoc`), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic** (as upstream-handoff): no code, test, doc or skill names a build tool or a registry; fixtures use neutral names and `echo` commands.
- Always: targeted tests only; hermetic fakes (`internal/gcpfake`, `internal/testutil`, `gitprov/fake`); no secret-shaped literal; a skill that names a field or an outcome changes with it.
- Ask first: anything that would activate the stalled step or the ladder (setting `Tick.Stalled` or `Tick.Ladder`): this plan wires a follow-up launcher for the bump only.
- Never: a confirmation prompt; a change to an outcome a run already decides (F2); a launcher gate on the runner's release (an older runner refuses a task with the new fields at bootstrap, loudly, F10); an edit under `.github/workflows/`; a live registry or cloud action by an agent.
- **A field never changes meaning**: `waits_on`, `bumped` (record), `release_bump` (task), `repo` and `pr` (publication input), `released` (config), `bump` and the intent's `pr` (state), outcome `release_pending` are new names.
- Release notes are written at the cut; `### For operators` is "run `fugaro update`" (it migrates the orchestrator state to schema 7 and rebuilds the images on the new base, A6). No task writes one.
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: S0, F2 and B5 (the resident fence), F0 (the interface a launch path is built on), B7 (it loosens `commitIntent`'s phase and allowance guards), W2 and B2 (the agent's prompt; B2 also runs another repository's commands), W4a, B9 and B10 (plugin skills, `CLAUDE.md`), D1 (`SECURITY.md`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| Nothing reads a version string or a build file for meaning; `waits_on` is built from the inputs alone | W2, B2 |
| A run's outcome is never changed by an input or a bump | W2, B2 |
| The resident fence refuses `release_bump` from the first task on, then admits a follow-up only when its `PR` is the intent's and its `Branch` and `PreviousRun` are what `resolvePR` gives for it, and compares context, inputs and `release_bump` | S0, F2, B5 |
| A daemon follow-up keeps every refusal of a person's `fugaro run --pr` (a run going, a pause standing, a foreign branch, a held lock) | F1 |
| An orchestrator state at schema 6 migrates to 7 with no approval revoked | S1 |
| A `release_pending` try writes nothing to the pull request, leaves its five-state word as it was, and keeps the item in `review` | B2, B3, B8 |
| A bump's halt, failure or permanently refused launch blocks the item, and no bump intent is read as the item's newest attempt, so `nextAttempt` never retries it as a fresh one | B7, B8 |
| A bump intent is re-issued only through `FollowUpLauncher`; the item launcher refuses a spec with `PR` | B7, B5 |
| A downstream whose approval is spent is still bumped, as a ladder run is | B7 |
| `released` runs with no secret, no git or model credential, a fresh `HOME`, under `childFence` without the image's services, in the upstream's default-branch checkout, for at most 2 minutes | B2 |
| A bump spends none of the approval's attempts and starts only with room in the cycle | B7, B4 |
| A downstream launched after its upstream merged is still bumped; a bumped one is not bumped again | B4 |
| The eighth `release_pending` try blocks the item with a note naming the release | B8 |
| Nothing lands unless every upstream is merged and bumped; the daemon computes that from its own state, never from the downstream's record or an unwired reader | W4a, W4b, W4c |
| A follow-up after a bump neither pins the prerelease nor records `waits_on` for it | B6 |
| Nothing sets `Tick.Stalled` or `Tick.Ladder` | B5 |
| An item with several upstreams is bumped once, when all are done, and is `bumped` only when every one is replaced | B4, B2, B8 |
| The stalled step on an open or unbumped upstream asks nothing, keeps the approval and retries | W4b |
| A hand bump records `bumped` only through `release_bump`, with the upstream in context under the usual gates | B10 |

## Slice 0: the shapes

### S0: task shapes, fenced from the start
- Acceptance: `task.PublicationInput` gains `Repo` (`repo`, canonical `owner/name`, optional) and `PR` (`pr`, optional, positive); `task.Spec.ReleaseBump []ReleaseBump{Name}` (`release_bump`), names as publication names, each naming an input; the task schema carries the fields; the two direct conversions `task.PublicationInput(in)` in `orchestrator_launcher.go` become explicit field copies; the resident fence's presence list refuses a stored task with `release_bump` (F10), until B5 replaces the entry with a comparison.
- Files: `internal/task/task.go`, `schemas/task.schema.json`, `internal/task/task_release_bump_test.go` (new), `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_release_test.go` (new).
- Interfaces: produces the task types and the fence entry; consumed by W1, W2, F1, B2, B6.
- Tests: `TestTaskReleaseBump*`, `TestPublicationInputRepoPR`, `TestResidentFenceRefusesReleaseBump`.
- Command: `go test ./internal/task/ ./schemas/ -run 'ReleaseBump|PublicationInputRepoPR|TaskSchema' -count=1 && go test ./internal/cli/ -run 'ResidentFenceRefusesReleaseBump' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a task with `release_bump` is refused as an unknown field by `task.Parse`'s strict decode.
- Depends on: none.
- Commit: `feat(task): publication inputs name their upstream; release_bump; the resident fence refuses it (D4942)`.
- Reviewer tier: opus, independent review and the owner's word (a wire format, and the resident fence).

### S2: record shapes
- Acceptance: `runstore.Record` gains `WaitsOn []WaitsOn{Repo, PR, Publication, Version, Run}` (`waits_on,omitempty`) and `Bumped []Bump{Name, From, To, By}` (`bumped,omitempty`, `By` in `released`, `agent`; `To` empty for `agent`); `runstore.OutcomeReleasePending = "release_pending"`; the result schema carries them.
- Files: `internal/runstore/runstore.go`, `schemas/result.schema.json`, `internal/runstore/waits_on_test.go` (new).
- Interfaces: produces the record types and the outcome; consumed by W2, W3, B2, B3, B6, B8.
- Tests: `TestRecordWaitsOn`, `TestRecordBumped`, `TestResultSchemaWaitsOn`.
- Command: `go test ./internal/runstore/ ./schemas/ -run 'WaitsOn|Bumped|ResultSchema' -count=1`.
- Red step: a record with `waits_on` fails the result schema.
- Depends on: none.
- Commit: `feat(runstore): waits_on, bumped and release_pending`.
- Reviewer tier: standard.

### S1: orchestrator state, schema 7
- Acceptance: `orchestrator.PublicationInput` gains `Repo` and `PR`; `Intent` gains `PR` and `ReleaseBump` (`omitempty` each); `Spec` and `attemptSpec` carry them from the intent; `WorkItem` gains bookkeeping `Bump *BumpState{Tries int, NextAt int64, Done bool, Bumped bool}` (`bump,omitempty`), left out of `SpecDigest`; `SchemaVersion` is 7 and `Migrate` raises 6 with no re-digest, so an approved item stays approved; the state schema carries the fields.
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/validate.go`, `internal/orchestrator/launch.go`, `schemas/orchestrator-state.schema.json`, `internal/orchestrator/state_v7_test.go` (new).
- Interfaces: produces the fields; consumed by W1, F1, F2, B7, B4, B8.
- Tests: `TestMigrateV6KeepsApprovals`, `TestBumpStateNotDigested`, `TestIntentBumpFields`, `TestAttemptSpecCarriesBump`.
- Command: `go test ./internal/orchestrator/ ./schemas/ -run 'MigrateV6|BumpStateNotDigested|IntentBumpFields|AttemptSpecCarriesBump|OrchestratorState' -count=1`.
- Red step: a state carrying `bump` is refused by `decodeStrict`.
- Depends on: none.
- Commit: `feat(orchestrator): publication inputs name their upstream; bump intents and bookkeeping (schema 7)`.
- Reviewer tier: standard.

### F0: the follow-up launch interface
- Acceptance: a new file declares `FollowUpRequest{Item WorkItem, RunID string, Spec Spec}` and `FollowUpLauncher` with `LaunchFollowUp(ctx, FollowUpRequest) error`, with its doc comment: the launcher starts exactly the run the request names for the pull request `Spec.PR`, builds its task from `Spec` and the chain it resolves (R9), and an error leaves the committed intent for re-issue (D1231), except `ErrFollowUpRefused`, the typed refusal R12 abandons it on; `ErrFollowUpBusy` is re-issued without failing the cycle (D4950). B4 tests against a fake, F1 implements it, B5 wires it. `StalledLauncher` is untouched.
- Files: `internal/orchestrator/followup_launch.go` (new).
- Interfaces: produces the interface F1 implements and B4 calls.
- Tests: `go build` and `go vet` of the package (an interface, a type and an error).
- Command: `go build ./internal/orchestrator/ && go vet ./internal/orchestrator/`.
- Red step: none (a declaration); the review checks it against R6 and R9.
- Depends on: none.
- Commit: `feat(orchestrator): the follow-up launch interface`.
- Reviewer tier: opus, independent review (the interface a launch path is built on).

## Slice W: `waits-on`

### W1: the launchers write the upstream's repo and PR
- Acceptance: `publicationInputs` (`internal/cli/publication_from.go`) fills `Repo` and `PR` from the upstream record it reads (`PR` 0 when it left none); `Starter.pins` (`internal/orchestrator/launch.go`) takes `Repo` from the upstream item and `PR` from the upstream attempt's run report (R1); the explicit copies S0 wrote carry both; the fence's comparison of inputs covers both.
- Files: `internal/cli/publication_from.go`, `internal/cli/publication_from_test.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/launch_test.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_inputs_test.go` (new).
- Interfaces: consumes S0, S1; produces inputs that W2 and B4 read.
- Tests: `TestPublicationFromRepoPR`, `TestStarterPinsRepoPR`, `TestResidentFenceComparesInputRepoPR`.
- Command: `go test ./internal/cli/ -run 'PublicationFromRepoPR|ResidentFenceComparesInputRepoPR' -count=1 && go test ./internal/orchestrator/ -run 'StarterPinsRepoPR' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the stored input has an empty `repo`.
- Depends on: S0, S1 (the fields; S0 also `orchestrator_launcher.go`).
- Commit: `feat(cli,orchestrator): a publication input names its upstream repository and pull request (D4942)`.
- Reviewer tier: standard.

### W2: the record, the footer and the prompt
- Acceptance: the runner writes `waits_on` for every input with a `PR` (R1); `withFixes` appends one `Waits on: owner/name#N (publication <name> <version>)` line per entry after the `Context:` lines; the prompt's input line adds R2's sentence; the outcome is the one `Decide` gives with or without inputs.
- Files: `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/prompts.go`, `internal/runner/waits_on_test.go` (new).
- Interfaces: consumes S0, S2; produces the record field W3 and W4a read.
- Tests: `TestWaitsOnRecord`, `TestWaitsOnFooter`, `TestPublicationPromptForbidsChange`, `TestWaitsOnOutcomeUnchanged`.
- Command: `go test ./internal/runner/ -run 'WaitsOn|PublicationPromptForbidsChange' -count=1`.
- Red step: a run with an input carrying `pr` records no `waits_on`.
- Depends on: S0 (the input's `pr`), S2 (the record field).
- Commit: `feat(runner): name the upstream a run waits on, and forbid changing its pin (R1, R2)`.
- Reviewer tier: opus, independent review (the agent's prompt).

### W3: `runs show`
- Acceptance: `runsShowDoc` carries `waits_on` and `bumped`; `runs show` text prints one `waits on` line per entry; the console is unchanged (F11).
- Files: `internal/cli/runs_show.go`, `internal/cli/runs_show_waits_on_test.go` (new).
- Interfaces: consumes S2.
- Tests: `TestRunsShowWaitsOn`.
- Command: `go test ./internal/cli/ -run 'RunsShowWaitsOn' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: `runs show --json` of a record with `waits_on` omits it.
- Depends on: S2 (the types).
- Commit: `feat(cli): show what a run waits on`.
- Reviewer tier: standard.

### W4a: the landing skill refuses an open or unbumped upstream
- Acceptance: `plugin/skills/landing/SKILL.md` adds R8's stop: for each upstream in the latest run's `waits_on`, the landing goes on only when it is merged (`gh pr view <n> --repo <owner/name> --json state`) and some run of the pull request recorded `bumped` for that publication, and stops on anything else, naming the upstream (an upstream closed unmerged included); for a downstream launched by hand it gives the `fugaro run --pr <N>` line that bumps it; the plugin's command check passes.
- Files: `plugin/skills/landing/SKILL.md`.
- Interfaces: reads the fields S2 names; no code dependency.
- Tests: the plugin's skill tests.
- Command: `go test ./plugin/... -count=1`.
- Red step: none (a document); the review checks the rule's wording against R8.
- Depends on: none.
- Commit: `landing skill: do not land while an upstream it waits on is open or unbumped (D4943)`.
- Reviewer tier: opus (a plugin skill).

### W4b: the stalled rule refuses an open or unbumped upstream
- Acceptance: `stalled.PR` carries `UpstreamOpen []string` and `Unbumped []string` (`owner/name#N`); the stalled step fills them from `c.state` itself (the item's `publications_from` upstreams, their phase and `bump.bumped`, R8), never from the downstream's record or a reader (F16); `stalled.Decide` stops with a new reason when either is non-empty, before `Land`; the stalled step treats that reason as a wait (D4949): no question, the approval kept, the pull request looked at again on a later tick (PR #6508).
- Files: `internal/stalled/decide.go`, `internal/stalled/decide_test.go`, `internal/orchestrator/stalled_tick.go`.
- Interfaces: consumes S1 (`bump.bumped`).
- Tests: `TestDecideStopsOnOpenUpstream`, `TestDecideStopsOnUnbumped`, `TestStalledFactsFromState`, and one that the step waits: no question, the approval kept, the same item decided again once the facts are empty.
- Command: `go test ./internal/stalled/ ./internal/orchestrator/ -run 'OpenUpstream|Unbumped|StalledFactsFromState' -count=1`.
- Red step: `Decide` returns `Land` for a verified, shipped pull request with an open upstream.
- Depends on: S1 (`bump.bumped`).
- Commit: `feat(stalled): no landing while an upstream is open or unbumped (D4943)`.
- Reviewer tier: opus (a landing rule).

### W4c: the triage and rung-3 gates refuse an open or unbumped upstream
- Acceptance: `triageMergeAsIs` (`internal/orchestrator/triage.go`) and `BeyondSeams.land` compute W4b's two facts from the state they hold and refuse when either is non-empty, so the triage input already built in production cannot admit on an empty field (R8); tests drive them from a state.
- Files: `internal/orchestrator/triage.go`, `internal/orchestrator/triage_test.go`, `internal/orchestrator/escalate_merge.go`, `internal/orchestrator/escalate_merge_test.go`.
- Interfaces: consumes S1 (`bump.bumped`).
- Tests: `TestTriageMergeRefusesOpenUpstream`, `TestBeyondLandRefusesOpenUpstream`, `TestTriageMergeRefusesUnbumped`.
- Command: `go test ./internal/orchestrator/ -run 'OpenUpstream|Unbumped' -count=1`.
- Red step: `triageMergeAsIs` allows a merge with an open upstream.
- Depends on: S1 (`bump.bumped`).
- Commit: `feat(orchestrator): the triage and rung-3 gates refuse an open or unbumped upstream (D4943)`.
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
- Acceptance: a type in `internal/cli` implements `orchestrator.FollowUpLauncher`: it resolves the pull request's chain with `resolvePR`, unchanged, with the request's run id as `exclude` and `ruled` false, and returns its refusals as `ErrFollowUpRefused` (a run going, a pause standing, a branch that is not Fugaro's, a held lock); it builds the task with exactly R9's fields (the item's brief as the text, `Branch` and `PreviousRun` from the chain) under the request's run id, and launches it through the same backend path as `orchestratorLauncher`; nothing sets `Tick.Stalled`.
- Files: `internal/cli/orchestrator_followup.go` (new), `internal/cli/orchestrator_followup_test.go` (new).
- Interfaces: implements F0; consumed by B5.
- Tests: `TestOrchestratorFollowUpTask` (the R9 fields and no other), `TestOrchestratorFollowUpRefusesRunning`, `TestOrchestratorFollowUpRefusesPaused`, `TestOrchestratorFollowUpRefusesForeignBranch`, `TestOrchestratorFollowUpRefusesHeldLock`, `TestOrchestratorFollowUpReissue`.
- Command: `go test ./internal/cli/ -run 'OrchestratorFollowUp' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the launcher does not compile against the interface.
- Depends on: F0 (the interface), S0 (`release_bump`), S1 (the spec's fields).
- Commit: `feat(cli): the daemon can launch a follow-up on an item's pull request`.
- Reviewer tier: opus (a new production launch path).

### F2: the resident fence admits a follow-up bound to its intent
- Acceptance: `residentRunIsTheItems` admits `PR` when it equals the intent's, and `Branch` and `PreviousRun` when they equal what `resolvePR` returns for that pull request, with the stored run's own id as `exclude`; it refuses any that differ and any follow-up whose intent has no `PR`; the refusals of `Rigor`, `Engine`, `VerifyRun`, `ShardEnv`, `ChangeSet` and `CompressionOff` stand (R9).
- Files: `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_followup_test.go` (new).
- Interfaces: consumes S1 (the intent's `PR`).
- Tests: `TestResidentFenceAdmitsBoundFollowUp`, `TestResidentFenceRefusesOtherBranch`, `TestResidentFenceRefusesOtherPR`, `TestResidentFenceRefusesFollowUpWithoutIntent`.
- Command: `go test ./internal/cli/ -run 'ResidentFence' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a stored task whose `PR` is the intent's and whose branch is the chain's is refused.
- Depends on: S1 (the field), W1 (`orchestrator_launcher.go`).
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
- Acceptance: R5. A run whose task carries `release_bump`, after bootstrap and before its first agent stage, reads the upstream's `fugaro.yaml` from the context checkout of the input's `repo`, finds the `released` list (R3), runs it under `childFence` with the catalog `egress`, in R3's allow-listed environment with a fresh `HOME`, capped at 2 minutes; a version replaces the input's in the environment and the prompt, with R5's scoping line; the line of an input `release_bump` names leaves out R2's sentence, with a `released` list or without (R5); nothing printed ends the run with status `succeeded`, outcome `release_pending` and no write to the pull request; a failed or invalid command halts naming it; no list gives the D4946 prompt line; with several names, any one with nothing printed ends the whole run `release_pending` (D4948); `bumped` is recorded only on a `ready` end (`by: released` with `to`, or `by: agent` with no `to`).
- Files: `internal/runner/release.go` (new), `internal/runner/release_test.go` (new), `internal/runner/runner.go`, `internal/runner/prompts.go`.
- Interfaces: consumes S0, S2, B1.
- Tests: `TestReleaseBumpVersion`, `TestReleaseBumpPending`, `TestReleaseBumpNoList`, `TestReleaseBumpAmbiguous`, `TestReleaseBumpEnvAllowList` (no `ANTHROPIC_*`, OAuth token, `GIT_CONFIG_*`, gateway variable or workflow secret; `HOME` empty and fresh), `TestReleaseBumpCap`, `TestReleasePendingTouchesNoPR`, `TestReleaseBumpedOnlyWhenReady`, `TestReleaseBumpPromptAllowsChange`, `TestReleaseBumpOneOfTwoPending`.
- Command: `go test ./internal/runner/ -run 'ReleaseBump|ReleasePending' -count=1`.
- Red step: a task with `release_bump` and a `released` command that prints a version runs the agent with the prerelease version.
- Depends on: S0 (the task type), S2 (the record types), B1 (the config field), W2 (`runner.go` and `prompts.go`, one file each).
- Commit: `feat(runner): a bump reads the upstream's released version before the agent (R3, R5)`.
- Reviewer tier: opus, independent review and the owner's word (the agent's prompt; another repository's commands in the job).

### B3: `release_pending` changes nothing
- Acceptance: `stalled.attemptsOf` and `stalledRunClasses` skip a run with outcome `release_pending` or a task with `release_bump` (D4945); a test pins that `prVerdict` already ignores `release_pending` (F8).
- Files: `internal/stalled/decide.go`, `internal/stalled/decide_test.go`, `internal/orchestrator/stalled_tick.go`, `internal/cli/runs_prstate_release_test.go` (new).
- Interfaces: consumes S2.
- Tests: `TestDecideSkipsBumpTries`, `TestStalledRunClassesSkipsBumpTries`, `TestPRStateIgnoresReleasePending`.
- Command: `go test ./internal/stalled/ ./internal/orchestrator/ -run 'SkipsBumpTries' -count=1 && go test ./internal/cli/ -run 'PRStateIgnoresReleasePending' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: `attemptsOf` counts a `release_pending` run as an attempt.
- Depends on: S2 (the outcome), W4b (`decide.go`, `decide_test.go`, `stalled_tick.go`).
- Commit: `feat(stalled): a bump try is not an attempt (R7)`.
- Reviewer tier: standard.

### B9: `release_pending` in the pull-request vocabulary
- Acceptance: CLAUDE.md's pull-request paragraph and its pinned copies in the `working` and `parallelism` skills name `release_pending` beside `reviewed` as an outcome that changes nothing (R7); the vocabulary test and the plugin's skill tests pass.
- Files: `CLAUDE.md`, `plugin/skills/working/SKILL.md`, `plugin/skills/parallelism/SKILL.md`.
- Interfaces: none.
- Tests: `internal/cli/docs_pr_vocabulary_test.go`; the plugin's skill tests.
- Command: `go test ./internal/cli/ -run 'Docs|PRVocabulary' -count=1 && go test ./plugin/... -count=1`.
- Red step: none (documents); the vocabulary test fails if the three copies drift.
- Depends on: none.
- Commit: `docs: release_pending changes no pull request's word (R7)`.
- Reviewer tier: opus (CLAUDE.md, plugin skills).

### B6: a follow-up after a bump
- Acceptance: `inputsOf` (`internal/cli/followup.go`), for an input some run of the chain recorded `bumped` for, matched by name and `from`, takes `to` as its version and drops its `pr`, and with no valid `to` leaves the input out (R10, D4953); with no matching `bumped` it is unchanged (D4880).
- Files: `internal/cli/followup.go`, `internal/cli/followup_bumped_test.go` (new).
- Interfaces: consumes S0, S2.
- Tests: `TestFollowUpTakesBumpedVersion`, `TestFollowUpDropsBumpedPR`, `TestFollowUpKeepsInputWithoutBump`.
- Command: `go test ./internal/cli/ -run 'FollowUpTakesBumpedVersion|FollowUpDropsBumpedPR|FollowUpKeepsInputWithoutBump' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a follow-up of a bumped chain carries the prerelease version.
- Depends on: S0 (the input's `pr`), S2 (`bumped`).
- Commit: `feat(cli): a follow-up keeps a bumped version (R10)`.
- Reviewer tier: standard.

### B7: the bump action
- Acceptance: `ActionBump` starts an item in `review` under its standing approval or, once spent, under `ladderCoveredAt` (R12), keeps its phase `review` through `Starter.begin`, commits an intent the patch's attempt check and `normalRunsUnder` do not count against `approval.Attempts` and `newestUnder` and `failedUnder` never read (F18), and is refused for an item with no approval ever, a digest that moved, or an intent without `PR` (D4940 amended, D4945); `Start` re-issues an intent with `PR` through `FollowUpLauncher` (R12); `ErrFollowUpBusy` keeps the intent and the item in `review`, asked once a cycle (D4950); recovery abandons an unstarted bump of a re-approved item without blocking it (D4951).
- Files: `internal/orchestrator/intent.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/bump_action_test.go` (new).
- Interfaces: consumes S1, F0; produces the action B4 issues and B8 folds.
- Tests: `TestBumpActionKeepsReview`, `TestBumpActionSpendsNoAttempt`, `TestBumpActionUnderSpentApproval`, `TestBumpIntentNotNewestAttempt`, `TestBumpReissueUsesFollowUpLauncher`, `TestBumpActionRefusals`.
- Command: `go test ./internal/orchestrator/ -run 'BumpAction' -count=1`.
- Red step: a bump intent on a `review` item is refused by the patch's phase move.
- Depends on: S1 (the fields), F0 (the launcher it re-issues through), W1 (`launch.go`).
- Commit: `feat(orchestrator): a bump is its own action, spending no attempt (D4940, D4945)`.
- Reviewer tier: opus, independent review and the owner's word (it loosens `commitIntent`'s guards).

### B4: the trigger
- Acceptance: R6, level-triggered: each cycle, an item in `review` with a pull request, every upstream item in its `publications_from` now `done` (D4948), no intent going and no `bump.done` gets `ActionBump` when `bump.next_at` has passed and `Counts.Room` allows, with an intent carrying `PR`, the upstream as a bare context entry, the inputs and `release_bump` naming every input that waits on an upstream, launched through `FollowUpLauncher` (a fake in the tests); a launch error leaves the intent for re-issue (a busy one, D4950, without failing the cycle), and an item whose bump was abandoned by a re-approval is bumped again under the new approval (D4951); a held item gets none; a bump busy for 24h blocks the item with the last reason, a waiting one does not count against `max_running`, and the decision agent does not read it as stuck (D4954).
- Files: `internal/orchestrator/bump.go` (new), `internal/orchestrator/bump_test.go` (new), `internal/orchestrator/tick.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/stalled_bump_test.go`.
- Interfaces: consumes S1, B7's action, F0's interface.
- Tests: `TestBumpOnUpstreamDone`, `TestBumpWaitsForEveryUpstream` (two upstreams, one `done`: nothing; both: one bump naming both), `TestBumpAfterLateLaunch`, `TestBumpAfterRestart`, `TestBumpWaitsForNextAt`, `TestBumpNotAgainWhenDone`, `TestBumpRespectsRoom`, `TestBumpReissuesOnError`, `TestBumpSkips`, `TestBumpContextCap`, `TestBumpBusyBlocksAfter24h`, `TestBumpWaitingIsNotRunning`, `TestStuckAttemptSkipsABump`.
- Command: `go test ./internal/orchestrator/ -run 'Bump' -count=1`.
- Red step: an upstream at `done` launches nothing for its `review` dependent.
- Depends on: S1 (the fields), B7 (the action), F0 (the interface).
- Commit: `feat(orchestrator): bump a downstream once its upstream merges (R6)`.
- Reviewer tier: standard.

### B8: folding a bump's end
- Acceptance: R11. `orchestratorOutcome` (`internal/cli/orchestrator_run.go`) maps a record with outcome `release_pending` to a new orchestrator outcome; the fold (`foldOps`, `internal/orchestrator/runview.go`) of an `ActionBump` intent keeps the item in `review` and: on `release_pending` moves `bump.next_at` 15 minutes on and increments `bump.tries`, blocking the item at the eighth with a note naming the publication and version; on a halt, a failure or an abandoned intent (a refused launch, R12; not one closed by a re-approval, D4951) blocks it with the reason; on `ready` sets `bump.done` and `bump.bumped`, which covers every upstream since B4 bumps only once all are done (D4948), on `draft` `bump.done`, a stop and one question for a person, since every upstream is done and nothing bumps it again (D4952); the new outcome joins `Outcomes` and the state schema's enum.
- Files: `internal/orchestrator/runview.go`, `internal/orchestrator/state.go`, `schemas/orchestrator-state.schema.json`, `internal/orchestrator/bump_fold_test.go` (new), `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_outcome_release_test.go` (new).
- Interfaces: consumes S1, S2, B7.
- Tests: `TestFoldBumpPendingKeepsReview`, `TestFoldBumpBlocksAfterEight`, `TestFoldBumpHaltBlocks`, `TestFoldBumpFailureStartsNoRetry`, `TestFoldBumpRefusalBlocks`, `TestFoldBumpReadySetsBumped` (with two upstreams, neither is unbumped after it), `TestFoldBumpDraftNotBumped`, `TestOrchestratorOutcomeReleasePending`.
- Command: `go test ./internal/orchestrator/ -run 'FoldBump' -count=1 && go test ./internal/cli/ -run 'OrchestratorOutcomeReleasePending' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a bump intent whose run ends `release_pending` folds the item to `done`.
- Depends on: S1 (the bump state), S2 (the outcome), B7 (the action kind).
- Commit: `feat(orchestrator): a bump's end keeps the item in review and counts the tries (R11, D4944)`.
- Reviewer tier: standard.

### B5: wire the bump
- Acceptance: the daemon's tick gives B4's step and `Start`'s re-issue F1's launcher, and only those; the item launcher refuses a spec with `PR` (R12); the resident fence's `release_bump` refusal becomes a comparison with the intent, as its context and inputs are compared; an end-to-end test drives an upstream item's merge to a downstream bump run's task on `gcpfake` and `gitprov/fake`, folds a `release_pending` end and a later `ready` one, and settles U3; `Tick.Stalled` and `Tick.Ladder` stay unset.
- Files: `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_bump_e2e_test.go` (new).
- Interfaces: joins F1, F2, B4 and B8.
- Tests: `TestOrchestratorBumpEndToEnd`, `TestResidentFenceComparesReleaseBump`, `TestItemLauncherRefusesPR`, `TestTickLeavesStalledUnset`.
- Command: `go test ./internal/cli/ -run 'OrchestratorBumpEndToEnd|ResidentFenceComparesReleaseBump|ItemLauncherRefusesPR|TickLeavesStalledUnset' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: the end-to-end test sees no run launched after the upstream merges.
- Depends on: F1 (the launcher), F2 (`orchestrator_launcher.go`), B4 (the step), B8 (`orchestrator_run.go`, and the fold the test drives).
- Commit: `feat(cli): the daemon launches a downstream's bump`.
- Reviewer tier: opus, independent review and the owner's word (the resident fence).

### B10: a hand bump records `bumped`
- Acceptance: R13. `fugaro run --pr <N> --release-bump <publication>` (repeatable) writes `release_bump` and adds each named input's `repo` to `--context`'s list before the context gates run, so pinning, `allow_repos` and the credentials service's refusal apply unchanged; R13's refusals, each one line with the fix, before anything is written; a brief with `--release-bump` is refused; `--context` naming the upstream bare counts once, and an `@ref` on it or an addition past the 5-repository cap is refused; the flag joins `taskFlags` (`--retry` refuses it) and a repeated `--run-id` reuses the stored task when it names the same publications; the title is the chain's; an agent's session launches it as any follow-up (no new fence, no prompt). The landing skill's line becomes `fugaro run --pr N --repo <owner/name> --release-bump <publication>`.
- Files: `internal/cli/run.go`, `internal/cli/followup.go`, `internal/cli/release_bump_flag_test.go` (new), `plugin/skills/landing/SKILL.md`, `website/content/cli-reference.md` (generated).
- Interfaces: consumes S0, W1, B2.
- Tests: `TestReleaseBumpFlagTask` (`release_bump`, the context entry once, the chain's inputs and title), `TestReleaseBumpFlagRefusals`, `TestReleaseBumpFlagRepeat`; the plugin's skill tests.
- Command: `go run ./ee/clidoc && go test ./internal/clidoc ./ee/clidoc -count=1 && go test ./internal/cli/ -run 'ReleaseBumpFlag|Docs' -count=1 && go test ./plugin/... -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: `--release-bump` is an unknown flag.
- Depends on: S0 (the task field), W1 (the input's `repo` and `pr`), B2 (the runner that does the try; without it the field is ignored), B6 (`followup.go`, and a bumped input drops its `pr`).
- Commit: `feat(cli): run --pr --release-bump records a hand bump (D4947)`.
- Reviewer tier: opus, independent review (a new way to run another repository's commands; a plugin skill).

### D1: documentation
- Acceptance: `docs/upstream-handoff/usage.md` documents `released`, the bump, the retries, `release_pending` and `--release-bump`; `SECURITY.md` names F13's reach (another repository's default-branch commands in the downstream's job: no credential and a fresh `HOME`, but the checkout and the gateway's socket on the filesystem, as the downstream's tests already give the upstream's published code; on a Vertex run that socket serves model calls with no token, priced and capped by the run's ledger, U4), and `go run ./internal/clidoc` regenerates the website page; the README of this folder moves its status; the Docs tests and the website check pass.
- Files: `docs/upstream-handoff/usage.md`, `SECURITY.md`, `website/content/security.md` (generated), `docs/prerelease-wait/README.md`.
- Interfaces: describes B2, B4, B8, B10.
- Tests: the Docs tests; `website/` check.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`.
- Red step: none (documents).
- Depends on: B2, B4, B8, B10 (what it describes), W5 (`usage.md`).
- Commit: `docs: the release bump, and the upstream's commands in a downstream job`.
- Reviewer tier: opus (`SECURITY.md`).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | S0, S1, S2, F0, B1, B9, W4a, W5 | no dependencies, no shared file |
| L1 | W1, W2, W3, W4b, W4c, F1, B6 | each needs only L0; no shared file |
| L2 | F2, B2, B3, B7 | F2 and B7 follow W1's files, B2 follows W2's, B3 follows W4b's |
| L3 | B4, B8, B10 | B4 and B8 need B7's action, B10 needs B2; no shared file |
| L4 | B5, D1 | B5 joins F1, F2, B4 and B8; D1 describes B2, B4, B8 and B10 |

**Critical path:** S0, W1, B7, B4, B5 (five tasks, as `fugaro plan graph` reads it). `waits-on` is whole at L1 and ships alone; `daemon-followup` is whole at L2.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/orchestrator_launcher.go` | S0 (L0), W1 (L1), F2 (L2), B5 (L4) |
| `internal/orchestrator/launch.go` | S1 (L0), W1 (L1), B7 (L2) |
| `internal/runner/runner.go` | W2 (L1), B2 (L2) |
| `internal/runner/prompts.go` | W2 (L1), B2 (L2) |
| `internal/stalled/decide.go` | W4b (L1), B3 (L2) |
| `internal/stalled/decide_test.go` | W4b (L1), B3 (L2) |
| `internal/orchestrator/stalled_tick.go` | W4b (L1), B3 (L2) |
| `internal/orchestrator/state.go` | S1 (L0), B8 (L3) |
| `schemas/orchestrator-state.schema.json` | S1 (L0), B8 (L3) |
| `internal/cli/orchestrator_run.go` | B8 (L3), B5 (L4) |
| `internal/orchestrator/tick.go` | B4 (L3) |
| `internal/orchestrator/runview.go` | B8 (L3) |
| `internal/orchestrator/followup_launch.go` | F0 (L0) |
| `internal/cli/followup.go` | B6 (L1), B10 (L3) |
| `internal/cli/run.go` | B10 (L3) |
| `website/content/cli-reference.md` | B10 (L3) |
| `docs/upstream-handoff/usage.md` | W5 (L0), D1 (L4) |
| `plugin/skills/landing/SKILL.md` | W4a (L0), B10 (L3) |
| `plugin/skills/working/SKILL.md` | B9 (L0) |
| `plugin/skills/parallelism/SKILL.md` | B9 (L0) |
| `CLAUDE.md` | B9 (L0) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true; rigor `pro`).

- **No edge is broken by a contract.** The first draft broke B4 on F1 with F0 as a contract and B5 as its integration; `fugaro plan graph` read no gain (critical path five tasks before and after, weight 8 to 9), so the break was undone. B4 never needed F1: it needs only the launch interface, which F0 declares as an ordinary task that F1 and B4 both build on, as they build on S0 and S1. `StalledLauncher` could not serve: its request carries no spec (F3).
- **Not broken either:** the edges on S0, S1 and S2. Each is small real code (types, validation, a fence entry, a migration), like upstream-handoff's P0; a contract and an integration around each would add two tasks and stub nothing.

Kept, with the reason:
- Every task on S0, S1 or S2: the types it builds on.
- F1 and B4 on F0: the interface they implement and call.
- B2 on B1: the config field; B1 is smaller than a contract for it.
- B4 and B8 on B7: the action they issue and fold, behaviour.
- B7 on F0: the launcher a re-issue goes through.
- W4b and W4c on S1: the bump state their facts read.
- B2 on W2, B3 on W4b, B7 on W1, F2 on W1, W1 on S0, B8 on S1, B5 on F2 and B8, D1 on W5: one file each; the order is the file.
- B5 on F1, B4 and B8: it wires them.
- B10 on S0, W1, B2 and B6: the field, the input's repo and PR, the runner's try, and `followup.go`.
- D1 on B2, B4, B8 and B10: it describes them.

## Checks the plan takes

Block reserved: Checks 1610 to 1619.

| Check | What | Who |
| --- | --- | --- |
| 1610 | U2: an upstream whose build tool differs from the downstream's declares `released`; a downstream bump run on its image runs it and reads the version | the owner |
| 1611 | On the live daemon: an upstream item publishes, its downstream starts on the prerelease and ends `ready` with `Waits on:` in its pull request; the landing skill refuses it; the upstream merges before its release publishes; the bump ends `release_pending`, retries, and once the release exists replaces the pin and ends `ready` (U3 on the live daemon) | the owner |

## After-deploy steps

None beyond `fugaro update`. The orchestrator state moves to schema 7 the first time a binary of this release reads it (`Migrate`), and an older binary refuses a schema-7 node, as on every state bump; `update` deploys the daemon of the same release and rebuilds the images on the new base (A6). A team that wants the bump adds `released` to its publications entry; without it the bump asks the agent (D4946). Each slice's release note says so.

## Considered and declined

- Fugaro recognising a prerelease from the version string, or turning a draft ready because a prerelease gate failed (A1, F2).
- A sixth pull-request state, `waiting` (owner's direction, 2026-12-23).
- A new unapproved item for the bump (D4940).
- The bump through `nextAttempt` (F14, D4940 amended).
- `timeouts.release_wait` and a long wait inside one run (D4941).
- The runner looking up the upstream's repo and PR at finalize (D4942).
- `released` run by the daemon itself, or a version pushed by the team's release CI (owner's direction, 2026-12-23).
- Handing `released` the upstream's merge commit (round 1: no reader in the plan gives it; U1 withdrawn).
- Widening `StalledLauncher` instead of a new interface (round 1: the interface would share `stalled_tick.go` with W4b and B3).
- Recording a branch and previous run on the intent (round 2: they would come from the downstream's own record; F2 checks them against `resolvePR` instead, F19).
- Reading the agent's bumped version from a build file (round 2: A1; `bumped` records `by: agent` with no `to`).
- A new trigger for an upstream closed unmerged (round 2: upstream-handoff D4872 already sends the downstream to a person, F20).
- Drawing `release_pending` in the console's success or failure tone (round 3: an unknown outcome already gets none).
- Counting a bump that ended `draft` as bumped (round 3: only `ready` sets `bump.bumped`).
- Wiring the stalled step or the ladder as part of this plan (Conventions: ask first).
