# Waiting on an upstream release: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's own explicit go. Answers that shaped it: D4920 (the bump is the downstream item's own next attempt), D4921 (one short check, the daemon retries; not the recommendation), D4922 (the launcher writes the upstream's repo and PR), D4923 (the landing skill and a shared daemon predicate), D4924 (every 15 minutes, 8 tries), D4925 (bump tries spend no attempts), D4926 (no `released`: the agent looks the version up).

## Conventions

- Rules files: `.claude/rules/tests.md` (a new test file in `internal/cli` carries `//fugaro:labels`), `.claude/rules/console.md` (W3), `.claude/rules/credentials-service.md` (D1 edits `SECURITY.md` and `website/content/security.md`), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic** (as upstream-handoff): no code, test, doc or skill names a build tool or a registry; fixtures use neutral names and `echo` commands.
- Always: targeted tests only; hermetic fakes (`internal/gcpfake`, `internal/testutil`, `gitprov/fake`); no secret-shaped literal; a skill that names a field or an outcome changes with it.
- Ask first: anything that would activate the stalled step or the ladder (setting `Tick.Stalled` or `Tick.Ladder`): this plan wires a follow-up launcher for the bump only.
- Never: a confirmation prompt; a change to an outcome a run already decides (F2); a launcher gate on the runner's release (an older runner refuses a task with the new fields at bootstrap, loudly, F10); an edit under `.github/workflows/`; a live registry or cloud action by an agent.
- **A field never changes meaning**: `waits_on`, `bumped` (record), `release_bump` (task), `repo` and `pr` (publication input), `released` (config), `bump` and the intent's `pr` (state), outcome `release_pending` are new names.
- Release notes are written at the cut; `### For operators` is "run `fugaro update`" (it migrates the orchestrator state to schema 7). No task writes one.
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: S0 and F2 and B5 (the resident fence), W2 and B2 (the agent's prompt; B2 also runs another repository's commands), W4a and B3 (plugin skills, `CLAUDE.md`), D1 (`SECURITY.md`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| Nothing reads a version string for meaning; `waits_on` is built from the inputs alone | W2 |
| A run's outcome is never changed by an input or a bump | W2, B2 |
| The resident fence refuses `release_bump` from the first task on, then compares it, the follow-up's pull request and its pins with the intent | S0, F2, B5 |
| An orchestrator state at schema 6 migrates to 7 with no approval revoked | S1 |
| A `release_pending` try writes nothing to the pull request and leaves its five-state word as it was | B2, B3 |
| `released` runs with no secret, under `childFence`, in the upstream's default-branch checkout, for at most 2 minutes | B2 |
| A downstream whose pull request merged or closed gets no bump | B4 |
| The eighth `release_pending` try blocks the item with a note naming the release; no try is counted by `stalled.Decide` | B4, B3 |
| Nothing lands while a `waits_on` pull request is open | W4a, W4b |
| Nothing sets `Tick.Stalled` or `Tick.Ladder` | B5 |

## Slice 0: the shapes

### S0: task and record shapes, fenced from the start
- Acceptance: `task.PublicationInput` gains `Repo` (`repo`, canonical `owner/name`, optional) and `PR` (`pr`, optional, positive); `task.Spec.ReleaseBump []ReleaseBump{Name, Commit}` (`release_bump`), names as publication names, `Commit` empty or 40 hex; `runstore.Record` gains `WaitsOn []WaitsOn{Repo, PR, Publication, Version, Run}` (`waits_on,omitempty`) and `Bumped []Bump{Name, From, To, By}` (`bumped,omitempty`, `By` in `released`, `agent`); `runstore.OutcomeReleasePending = "release_pending"`; both schemas carry the fields; the resident fence's presence list refuses a stored task with `release_bump` (F10), until B5 replaces the entry with a comparison.
- Files: `internal/task/task.go`, `internal/runstore/runstore.go`, `schemas/task.schema.json`, `schemas/result.schema.json`, `internal/cli/orchestrator_launcher.go`.
- Interfaces: produces the types, the outcome and the fence entry; consumed by every W, B and F2 task.
- Tests: `TestTaskReleaseBump*`, `TestPublicationInputRepoPR`, `TestResultSchemaWaitsOn`, `TestResidentFenceRefusesReleaseBump`.
- Command: `go test ./internal/task/ ./internal/runstore/ ./schemas/ -run 'ReleaseBump|PublicationInputRepoPR|WaitsOn' -count=1 && go test ./internal/cli/ -run 'ResidentFenceRefusesReleaseBump' -count=1`.
- Red step: a task with `release_bump` is refused as an unknown field by `task.Parse`'s strict decode.
- Depends on: none.
- Commit: `feat(task,runstore): waits_on, release_bump and release_pending shapes; the resident fence refuses release_bump (D4922)`.
- Reviewer tier: opus, independent review and the owner's word (a wire format, and the resident fence).

### S1: orchestrator state, schema 7
- Acceptance: `orchestrator.PublicationInput` gains `Repo` and `PR`; `Intent` gains `PR` (`pr,omitempty`, the pull request a follow-up pushes forward); `WorkItem` gains bookkeeping `Bump *BumpState{Tries int, NextAt int64}` (`bump,omitempty`), left out of `SpecDigest`; `SchemaVersion` is 7 and `Migrate` raises 6 with no re-digest, so an approved item stays approved; the state schema carries the fields.
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/validate.go`, `schemas/orchestrator-state.schema.json`, `internal/orchestrator/state_v7_test.go` (new).
- Interfaces: produces the fields; consumed by W1, F2, B4.
- Tests: `TestMigrateV6KeepsApprovals`, `TestBumpStateNotDigested`, `TestIntentPR`.
- Command: `go test ./internal/orchestrator/ ./schemas/ -run 'MigrateV6|BumpStateNotDigested|IntentPR|OrchestratorState' -count=1`.
- Red step: a state carrying `bump` is refused by `decodeStrict`.
- Depends on: none.
- Commit: `feat(orchestrator): publication inputs name their upstream; bump bookkeeping (schema 7)`.
- Reviewer tier: standard.

## Slice W: `waits-on`

### W1: the launchers write the upstream's repo and PR
- Acceptance: `publicationInputs` (`internal/cli/publication_from.go`) and `Starter.pins` (`internal/orchestrator/launch.go`) fill `Repo` and `PR` from the upstream record they already read (`PR` 0 when it left none); the fence's comparison of `PublicationInputs` covers both.
- Files: `internal/cli/publication_from.go`, `internal/cli/publication_from_test.go`, `internal/orchestrator/launch.go`, `internal/orchestrator/launch_test.go`.
- Interfaces: consumes S0, S1; produces inputs that W2 and B4 read.
- Tests: `TestPublicationFromRepoPR`, `TestStarterPinsRepoPR`.
- Command: `go test ./internal/cli/ -run 'PublicationFromRepoPR' -count=1 && go test ./internal/orchestrator/ -run 'StarterPinsRepoPR' -count=1`.
- Red step: the stored input has an empty `repo`.
- Depends on: S0, S1 (the fields).
- Commit: `feat(cli,orchestrator): a publication input names its upstream repository and pull request (D4922)`.
- Reviewer tier: standard.

### W2: the record, the footer and the prompt
- Acceptance: the runner writes `waits_on` for every input with a `PR` (R1); `withFixes` appends one `Waits on: owner/name#N (publication <name> <version>)` line per entry after the `Context:` lines; the prompt's input line adds R2's sentence; the outcome is the one `Decide` gives with or without inputs.
- Files: `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/prompts.go`, `internal/runner/waits_on_test.go` (new).
- Interfaces: consumes S0; produces the record field W3 and W4 read.
- Tests: `TestWaitsOnRecord`, `TestWaitsOnFooter`, `TestPublicationPromptForbidsChange`, `TestWaitsOnOutcomeUnchanged`.
- Command: `go test ./internal/runner/ -run 'WaitsOn|PublicationPromptForbidsChange' -count=1`.
- Red step: a run with an input carrying `pr` records no `waits_on`.
- Depends on: S0 (the types).
- Commit: `feat(runner): name the upstream a run waits on, and forbid changing its pin (R1, R2)`.
- Reviewer tier: opus, independent review (the agent's prompt).

### W3: `runs show --json` and the console
- Acceptance: `runsShowDoc` carries `waits_on` and `bumped`; the console's `RECORD_KEYS` lists both and `schema.test.ts`'s pin passes; `runs show` text prints one `waits on` line per entry.
- Files: `internal/cli/runs_show.go`, `internal/cli/runs_show_waits_on_test.go` (new), `console/src/shared/schema.ts`, `console/src/shared/schema.test.ts`.
- Interfaces: consumes S0.
- Tests: `TestRunsShowWaitsOn`; `schema.test.ts`.
- Command: `go test ./internal/cli/ -run 'RunsShowWaitsOn' -count=1 && (cd console && npm run test:unit -- --maxWorkers=2 src/shared/schema.test.ts)`.
- Red step: `runs show --json` of a record with `waits_on` omits it.
- Depends on: S0 (the types).
- Commit: `feat(cli,console): show what a run waits on`.
- Reviewer tier: standard.

### W4a: the landing skill refuses an open upstream
- Acceptance: `plugin/skills/landing/SKILL.md` adds to its stop list: a run whose `runs show --json` has `waits_on` with a pull request still open (`gh pr view <n> --repo <owner/name> --json state`) is not landed, naming the upstream; the plugin's command check passes.
- Files: `plugin/skills/landing/SKILL.md`.
- Interfaces: reads the field S0 names; no code dependency.
- Tests: the plugin's skill tests.
- Command: `go test ./plugin/... -count=1`.
- Red step: none (a document); the review checks the rule's wording against R8.
- Depends on: none.
- Commit: `landing skill: do not land while an upstream it waits on is open (D4923)`.
- Reviewer tier: opus (a plugin skill).

### W4b: the daemon's landing rules refuse an open upstream
- Acceptance: `stalled.PR` carries `UpstreamOpen []string` (`owner/name#N`), filled by the reader; `stalled.Decide` stops with a new reason when it is non-empty, before `Land`; `triageMergeAsIs` (`internal/orchestrator/triage.go`) and `BeyondSeams.land` refuse the same way; nothing wires any lander (F7).
- Files: `internal/stalled/decide.go`, `internal/stalled/decide_test.go`, `internal/orchestrator/triage.go`, `internal/orchestrator/escalate_merge.go`, `internal/orchestrator/stalled_tick.go`.
- Interfaces: consumes S0 (`waits_on`).
- Tests: `TestDecideStopsOnOpenUpstream`, `TestTriageMergeRefusesOpenUpstream`, `TestBeyondLandRefusesOpenUpstream`.
- Command: `go test ./internal/stalled/ ./internal/orchestrator/ -run 'OpenUpstream' -count=1`.
- Red step: `Decide` returns `Land` for a verified, shipped pull request with an open upstream.
- Depends on: S0 (the field).
- Commit: `feat(orchestrator): no landing while an upstream pull request is open (D4923)`.
- Reviewer tier: standard.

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
- Acceptance: a type in `internal/cli` implements `orchestrator.StalledLauncher`: from the item's pull request's chain it builds the follow-up task as `newFollowUpSpec` does (branch, PR, previous run, the chain's `publish` and inputs, D4880) under the request's run id, with the item's title, and launches it through the same backend path as `orchestratorLauncher`; a launch error leaves the intent for re-issue (D1231). Nothing sets `Tick.Stalled`.
- Files: `internal/cli/orchestrator_followup.go` (new), `internal/cli/orchestrator_followup_test.go` (new), `internal/cli/followup.go`.
- Interfaces: implements the `StalledLauncher` interface main already has; consumed by B5.
- Tests: `TestOrchestratorFollowUpTask` (branch, PR, previous run, inputs, title), `TestOrchestratorFollowUpReissue`.
- Command: `go test ./internal/cli/ -run 'OrchestratorFollowUp' -count=1`.
- Red step: the launcher does not compile against the interface.
- Depends on: none.
- Commit: `feat(cli): the daemon can launch a follow-up on an item's pull request`.
- Reviewer tier: standard.

### F2: the resident fence admits a follow-up bound to its intent
- Acceptance: `residentRunIsTheItems` admits `Branch`, `PR` and `PreviousRun` when the intent carries `PR` and the stored task's `PR` equals it and its branch and previous run are the pull request's chain as the daemon read it; every other refusal stands.
- Files: `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_followup_test.go` (new).
- Interfaces: consumes S1 (`Intent.PR`).
- Tests: `TestResidentFenceAdmitsBoundFollowUp`, `TestResidentFenceRefusesOtherPR`, `TestResidentFenceRefusesFollowUpWithoutIntentPR`.
- Command: `go test ./internal/cli/ -run 'ResidentFence' -count=1`.
- Red step: a stored task with `PR` equal to the intent's is refused.
- Depends on: S0 (same file), S1 (the field).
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
- Acceptance: a run whose task carries `release_bump`, after bootstrap and before its first agent stage, reads the upstream's `fugaro.yaml` from the context checkout of the input's `repo`, finds the `released` list (R3), runs it under `childFence` with the catalog `egress`, no secret, `FUGARO_PUBLICATION_<NAME>_VERSION` and (when given) `_COMMIT`, capped at 2 minutes; a version replaces the input's in the environment and the prompt and is recorded in `bumped` (`By: released`); no list gives the D4926 prompt line (`By: agent` once the agent's commit changes the pin); nothing printed ends the run `release_pending` before any write to the pull request; a failed or invalid command halts naming it.
- Files: `internal/runner/release.go` (new), `internal/runner/release_test.go` (new), `internal/runner/runner.go`, `internal/runner/prompts.go`.
- Interfaces: consumes S0, B1.
- Tests: `TestReleaseBumpVersion`, `TestReleaseBumpPending`, `TestReleaseBumpNoList`, `TestReleaseBumpAmbiguous`, `TestReleaseBumpNoSecret`, `TestReleaseBumpCap`, `TestReleasePendingTouchesNoPR`.
- Command: `go test ./internal/runner/ -run 'ReleaseBump|ReleasePending' -count=1`.
- Red step: a task with `release_bump` and a `released` command that prints a version runs the agent with the prerelease version.
- Depends on: S0 (the types), B1 (the config field), W2 (`runner.go` and `prompts.go`, one file each).
- Commit: `feat(runner): a bump reads the upstream's released version before the agent (R3, R5)`.
- Reviewer tier: opus, independent review and the owner's word (the agent's prompt; another repository's commands in the job).

### B3: `release_pending` changes nothing
- Acceptance: `markPRStates` and `prVerdict` (`internal/cli/runs_prstate.go`) skip a run with outcome `release_pending`, as they skip `reviewed`; `stalled.Decide` counts neither it nor a run with `release_bump` against `MaxAttempts` (D4925); CLAUDE.md's pull-request paragraph and the `working` skill name `release_pending` beside `reviewed`.
- Files: `internal/cli/runs_prstate.go`, `internal/cli/runs_prstate_release_test.go` (new), `internal/stalled/decide.go`, `CLAUDE.md`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes S0.
- Tests: `TestPRStateSkipsReleasePending`, `TestDecideSkipsBumpTries`; the plugin's skill tests.
- Command: `go test ./internal/cli/ -run 'PRStateSkipsReleasePending' -count=1 && go test ./internal/stalled/ -run 'SkipsBumpTries' -count=1 && go test ./plugin/... -count=1`.
- Red step: a `ready` pull request whose last run ended `release_pending` lists `stalled`.
- Depends on: S0 (the outcome), W4b (`decide.go`).
- Commit: `feat(cli,stalled): a release_pending try leaves the pull request's word as it was (R7)`.
- Reviewer tier: opus (CLAUDE.md, a plugin skill).

### B4: the trigger and the retries
- Acceptance: on the cycle a merge read moves an item to `done`, each item whose `publications_from` names it, in `review` with an open pull request and no run going, gets an intent with `PR`, the upstream as a bare context entry, its inputs and `release_bump`, and a launch through a `StalledLauncher` seam (a fake in the tests); a `release_pending` end sets `bump.next_at` 15 minutes on and increments `bump.tries`; the eighth blocks the item with a note naming the publication and version; a merged or closed downstream gets nothing; the merge commit goes into `release_bump` when `gitprov` reports one (U1), else stays empty.
- Files: `internal/orchestrator/bump.go` (new), `internal/orchestrator/bump_test.go` (new), `internal/orchestrator/tick.go`, `internal/orchestrator/launch.go`.
- Interfaces: consumes S0, S1, W1's inputs; calls the `StalledLauncher` interface main already has.
- Tests: `TestBumpOnUpstreamMerge`, `TestBumpRetryEvery15m`, `TestBumpBlocksAfterEight`, `TestBumpSkipsMergedDownstream`, `TestBumpIntentPins`.
- Command: `go test ./internal/orchestrator/ -run 'Bump' -count=1`.
- Red step: an upstream moved to `done` launches nothing for its `review` dependent.
- Depends on: S0, S1 (the fields), W1 (`launch.go`, and the inputs' `repo` and `pr`).
- Commit: `feat(orchestrator): bump a downstream once its upstream merges, retrying while the release is pending (R6, D4920, D4924)`.
- Reviewer tier: standard.

### B5: wire the bump (integration)
- Acceptance: the daemon's tick gives B4's step F1's launcher, and only that step; the resident fence's `release_bump` refusal becomes a comparison with the intent, as its context and inputs are compared; an end-to-end test drives an upstream item's merge to a downstream bump run's task on `gcpfake` and `gitprov/fake`; `Tick.Stalled` and `Tick.Ladder` stay unset.
- Files: `internal/cli/orchestrator_run.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_bump_e2e_test.go` (new).
- Interfaces: joins F1, F2 and B4.
- Tests: `TestOrchestratorBumpEndToEnd`, `TestResidentFenceComparesReleaseBump`, `TestTickLeavesStalledUnset`.
- Command: `go test ./internal/cli/ -run 'OrchestratorBumpEndToEnd|ResidentFenceComparesReleaseBump|TickLeavesStalledUnset' -count=1`.
- Red step: the end-to-end test sees no run launched after the upstream merges.
- Depends on: F1 (the launcher), F2 (`orchestrator_launcher.go`), B4 (the step).
- Commit: `feat(cli): the daemon launches a downstream's bump`.
- Reviewer tier: opus, independent review and the owner's word (the resident fence).

### D1: documentation
- Acceptance: `docs/upstream-handoff/usage.md` documents `released`, the bump, the retries and `release_pending`; `SECURITY.md` and `website/content/security.md` name F13's reach (another repository's default-branch commands in the downstream's job, fenced, no secret); the README of this folder moves its status; the Docs tests and the website check pass.
- Files: `docs/upstream-handoff/usage.md`, `SECURITY.md`, `website/content/security.md`, `docs/prerelease-wait/README.md`.
- Interfaces: describes B2, B4.
- Tests: the Docs tests; `website/` check.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`.
- Red step: none (documents).
- Depends on: B2, B4 (what it describes), W5 (`usage.md`).
- Commit: `docs: the release bump, and the upstream's commands in a downstream job`.
- Reviewer tier: opus (`SECURITY.md`).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | S0, S1, B1, F1, W4a, W5 | no dependencies, no shared file |
| L1 | W1, W2, W3, W4b, F2 | each needs only L0; no shared file |
| L2 | B2, B3, B4 | B2 follows W2's files, B3 follows W4b's, B4 follows W1's |
| L3 | B5, D1 | B5 joins F1, F2 and B4; D1 describes B2 and B4 |

**Critical path:** S0, W1, B4, B5 (four tasks, as `fugaro plan graph` reads it; S0 is the bottleneck, eight tasks wait on it), equal in length to S0, W2, B2, D1; then the owner's Checks 1600 and 1601. `waits-on` is whole at L1 and ships alone.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/orchestrator_launcher.go` | S0 (L0), F2 (L1), B5 (L3) |
| `internal/orchestrator/launch.go` | W1 (L1), B4 (L2) |
| `internal/runner/runner.go` | W2 (L1), B2 (L2) |
| `internal/runner/prompts.go` | W2 (L1), B2 (L2) |
| `internal/stalled/decide.go` | W4b (L1), B3 (L2) |
| `internal/orchestrator/stalled_tick.go` | W4b (L1) |
| `internal/orchestrator/tick.go` | B4 (L2) |
| `internal/cli/orchestrator_run.go` | B5 (L3) |
| `docs/upstream-handoff/usage.md` | W5 (L0), D1 (L3) |
| `plugin/skills/landing/SKILL.md` | W4a (L0) |
| `plugin/skills/working/SKILL.md` | B3 (L2) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true; rigor `pro`). No contract task is added.

- **Never drawn:** B4 on F1. B4 needs only the launch interface, and `StalledLauncher` is already on main (`internal/orchestrator/stalled_tick.go`), so B4 tests against a fake and runs a level before F1's launcher is wired; B5 is the integration that joins them. A contract task would restate an interface that exists.
- **Not broken:** the edges on S0 and S1. Both are small real code (types, validation, a fence entry, a migration), like upstream-handoff's P0; a contract and an integration around each would add two tasks and stub nothing.

Kept, with the reason:
- Every task on S0 or S1: the types it builds on.
- B2 on B1: the config field; B1 is smaller than a contract for it.
- B2 on W2, B3 on W4b, B4 on W1, F2 on S0, B5 on F2, D1 on W5: one file each; the order is the file. B4 on W1 is also behaviour (the inputs' `repo` and `pr`).
- B5 on F1 and B4: it wires them (integration).
- D1 on B2 and B4: it describes them.

## Checks the plan takes

Block reserved: Checks 1600 to 1609.

| Check | What | Who |
| --- | --- | --- |
| 1600 | U2: an upstream whose build tool differs from the downstream's declares `released`; a downstream bump run on its image runs it and reads the version | the owner |
| 1601 | On the live daemon: an upstream item publishes, its downstream starts on the prerelease and ends `ready` with `Waits on:` in its pull request; the landing skill refuses it; the upstream merges before its release publishes; the bump ends `release_pending`, retries, and once the release exists replaces the pin and ends `ready` | the owner |

## After-deploy steps

None beyond `fugaro update`. The orchestrator state moves to schema 7 the first time a binary of this release reads it (`Migrate`), and an older binary refuses a schema-7 node, as on every state bump; `update` deploys the daemon of the same release. A team that wants the bump adds `released` to its publications entry; without it the bump asks the agent (D4926). Each slice's release note says so.

## Considered and declined

- Fugaro recognising a prerelease from the version string, or turning a draft ready because a prerelease gate failed (A1, F2).
- A sixth pull-request state, `waiting` (owner's direction, 2026-12-23).
- A new unapproved item for the bump (D4920).
- `timeouts.release_wait` and a long wait inside one run (D4921).
- The runner looking up the upstream's repo and PR at finalize (D4922).
- `released` run by the daemon itself, or a version pushed by the team's release CI (owner's direction, 2026-12-23).
- Wiring the stalled step or the ladder as part of this plan (Conventions: ask first).
