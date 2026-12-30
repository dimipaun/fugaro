# Early publish: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: all 10 tasks merged 2026-12-29.** Answers that shaped it: D5500 (`on_request` and `ready` only), D5501 (secrets as variables, never files), D5502 (a superseded downstream keeps its pin and shows a note), D5503 (a request file on the checkpoint poll, first runs only).

## Conventions

- Rules files: `.claude/rules/tests.md` (a new test file in `internal/cli` carries `//fugaro:labels`), `.claude/rules/credentials-service.md` (D1 edits `SECURITY.md` and regenerates its website page), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic**: no code, test, doc or skill names a build tool or a registry; fixtures use neutral names and `echo` commands.
- Always: targeted tests; hermetic fakes; no secret-shaped literal.
- Ask first: a new `timeouts` key, an automatic follow-up for a superseded downstream, early publish in a follow-up run.
- Never: a confirmation prompt; an outcome changed by a publish; a gate on the runner's release (F12); an edit under `.github/workflows/`; a live registry or cloud action by an agent.
- **A field never changes meaning**: `publish_at` (config), `publish.json` (state directory) and `superseded` (`runs show --json`) are new. The run record's shape does not change.
- Release notes are written at the cut; `### For operators` is "run `fugaro update`".
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: R2 (a secret beside a live agent), R3 (the agent's prompt), O1 (what starts a run), D1 (`SECURITY.md`, a plugin skill).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A publication without `publish_at` behaves exactly as today | P1, R1 |
| No publish, early or late, changes a run's outcome | R1, R2 |
| `on_request` with a `file: true` secret is refused | P1 |
| A publication's secret is registered for redaction before the first agent stage starts | R2 |
| Nothing is published early without a pull request, or from a commit the checkpoint guards refuse | R2 |
| A build goroutine reads and writes no mutable field of the run | R2 |
| Every ending of a run stops and collects a build before the last save | R2 |
| An early build survives its stage's end, and stops on a halt, a cancel, a pause or 15 minutes | R2 |
| One record entry per name; a failed end publish never removes a good early one | R1 |
| A failed early publish makes a downstream item wait, never go to a person, while the upstream runs | O1 |
| A running upstream unlocks nothing without a positive key, and never through an earlier attempt's record | O1 |
| An `@item:` edge never unlocks before `review`, and never pins a running run's commit | O1 |
| The superseded note replaces only its own earlier text | O2 |

## Slice 1: the key and the runner

### P1: `publish_at`
- Acceptance: `config.Publication.PublishAt` (`publish_at,omitempty`) takes `on_request` or `ready`, absent meaning `ready` (`Publication.OnRequest() bool`); validation refuses another value, and `on_request` with a `file: true` secret, naming both keys, in a workflow and in a profile (R1).
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/settings/registry.go`, `schemas/fugaro.schema.json`, `schemas/project-repos.schema.json`, `schemas/settings.schema.json`, `internal/cli/writers_labels.go`, `internal/cli/testdata/writer_gaps.golden` (regenerated), `internal/cli/docs_config_management_test.go`, `docs/config-management/README.md`, `docs/config-management/reconciliation.md`, `internal/config/publish_at_test.go` (new). Past five: a registry row forces the schema, label and pinned-count edits, as it did for `released` (#6501, and #6541 for the golden).
- Reuses: the `released` key's path through the same files.
- Interfaces: produces `PublishAt` and `OnRequest()`; consumed by R2.
- Tests: `TestPublishAt`, `TestPublishAtRefused`, `TestPublishAtFileSecretRefused`, and the docs count test.
- Command: `go test ./internal/config/ ./internal/settings/ ./schemas/ -run 'PublishAt|Publication|Registry|Schema' -count=1 && go test ./internal/cli/ -run 'DocsConfigManagement|Writer' -count=1`; the golden is rewritten with `go test ./internal/cli -run 'TestWriterConformanceTheOwnerWritesTheKey' -update-writers`.
- Red step: a config with `publish_at` is refused as an unknown key.
- Depends on: none.
- Commit: `feat(config): a publication may say when it is published (D5500, D5501)`.
- Reviewer tier: standard.

### R1: publish takes a directory and a commit, and records one entry per name
- Acceptance: the `version` and `build` steps take the directory, commit, environment and limit wording they run with, read and write no mutable field of the run, and return entries (and whether a secret was built with) instead of appending to `r.rec`; a recorder replaces a name's entry in place; at the end, a recorded `published` or `reused` entry with the version just computed is left as it is, and a failed publish keeps an earlier `published` or `reused` entry and adds its `reason`, which `PublicationLines` prints for a `published` or `reused` entry (R6). A run with no early entry records what it does today.
- Files: `internal/runner/publish.go`, `internal/runner/report.go`, `internal/runner/report_publications_test.go`, `internal/runner/publish_record_internal_test.go` (new).
- Reuses: `publishEntry`, `publicationVersion`, `buildPublication`, `publishedBefore`.
- Interfaces: produces the entry build (directory, commit, environment, limit wording, publication in; entries out) and the recorder; consumed by R2.
- Tests: `TestPublishKeepsEarlySameVersion`, `TestPublishReplacesEarlyEntry`, `TestPublishFailedKeepsEarlyEntry`, `TestReportPublicationKeptReason`, and the existing `TestPublish*`.
- Command: `go test ./internal/runner/ -run 'TestPublish|TestReportPublication' -count=1`.
- Red step: a second publish of a name leaves two entries, which `FindPublication` refuses.
- Depends on: none.
- Commit: `refactor(runner): publish records one entry per name, for a given commit (R6)`.
- Reviewer tier: standard.

### G1: a worktree of a local commit
- Acceptance: `Repo.LocalWorktree(ctx, sha, dir)` adds a detached worktree of a full commit ID with no fetch, LFS filters off and `--no-replace-objects`, replacing a leftover `dir`; `Repo.RemoveWorktree(ctx, dir)` removes it and its administration; neither moves the checkout's branch, index or working tree.
- Files: `internal/gitops/gitops.go`, `internal/gitops/local_worktree_test.go` (new).
- Reuses: `Repo.Worktree`, whose steps after the fetch it shares.
- Interfaces: produces the two methods; consumed by R2.
- Tests: `TestLocalWorktree`, `TestLocalWorktreeReplacesLeftover`, `TestLocalWorktreeLeavesCheckoutAlone`, `TestLocalWorktreeIgnoresReplaceRefs`.
- Command: `go test ./internal/gitops/ -run 'LocalWorktree' -count=1`.
- Red step: `Worktree` of an unpushed commit fails at its fetch.
- Depends on: none.
- Commit: `feat(gitops): a worktree of a local commit`.
- Reviewer tier: standard.

### R2: take a request and publish while the agent works
- Acceptance: R2 to R6 of the reconciliation. `publish.json` is read at each poll and at the boundary of an `implement` or `fix` stage; a valid request pushes its commit through `checkpointPush`, waits for the pull request, then builds in a `LocalWorktree` on a goroutine under the run's context, capped by the constant `earlyPublishLimit` (15 minutes); the poll of any stage, the boundary (in `afterStage`, after every branch) or finalize records and saves the result, before any check of whether a checkpoint may be pushed; one step on every ending of the run stops and collects a build before the last save; `clearStateDir` removes the file; secrets are fetched and registered before the first agent stage; an unfenced run takes no request.
- Files: `internal/runner/publish_early.go` (new), `internal/runner/checkpoint.go`, `internal/runner/publish.go`, `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/publish_early_test.go` (new), `internal/runner/publish_early_internal_test.go` (new). Past five: the hooks sit in the poll, the boundary and finalize, and none works alone.
- Reuses: `checkpointPush`, `checkpointAhead`, `openNoFollow` and the strict read of `readDiscovered`, `publicationSecret`, `publishUnfenced`, `DriveCheckpoints` in tests.
- Interfaces: consumes `OnRequest()` (P1), the entry build and recorder (R1), `LocalWorktree` and `RemoveWorktree` (G1); produces `publishRequestFile` and `earlyPublishNames() []string` (the names R3's prompt lists, none when no request could be taken), and a running record with a publication, consumed by E1.
- Tests: `TestEarlyPublishMidStage`, `TestEarlyPublishWaitsForPR`, `TestEarlyPublishSurvivesStageEnd`, `TestEarlyPublishStopsOnHaltCancelAndPause`, `TestEarlyPublishCollectedOnEveryEnding`, `TestEarlyPublishAtTheBoundaryThatOpensTheDraft`, `TestEarlyPublishDuringCredentialRefresh` (under `-race`), `TestEarlyPublishTimesOut`, `TestEarlyPublishBadRequestIgnored`, `TestEarlyPublishRefusedCommitNotPublished`, `TestEarlyPublishSecretRedactedInTranscript`, `TestEarlyPublishUnfencedTakesNone`, `TestEarlyPublishFollowUpAtEnd`, `TestEarlyPublishNewRequestReplaces`, `TestEarlyPublishFinalCommitDiffers`, `TestEarlyPublishDraftKeepsEntry`, `TestClearStateDirRemovesPublishRequest`.
- Command: `go test -race ./internal/runner/ -run 'EarlyPublish|ClearStateDir|TestPublish|TestStageEnd|Checkpoint' -count=1`.
- Red step: a run whose agent writes `publish.json` mid-stage records no publication until it ends.
- Depends on: P1 (the key), R1 (the entry build and `publish.go`), G1 (the worktree).
- Commit: `feat(runner): publish on the agent's request, while it works (D5500, D5501, D5503)`.
- Reviewer tier: opus, independent review and the owner's word (a secret beside a live agent).

### R3: tell the agent
- Acceptance: the first run's coding prompt carries R9's line, with the names, only when `earlyPublishNames` is not empty; every other prompt is byte for byte unchanged.
- Files: `internal/runner/prompts.go`, `internal/runner/runner.go`, `internal/runner/publish_prompt_test.go` (new).
- Reuses: the `discovered.json` line in the same function.
- Interfaces: consumes `publishRequestFile` and `earlyPublishNames` (R2).
- Tests: `TestEarlyPublishPrompt`, `TestEarlyPublishPromptAbsent`.
- Command: `go test ./internal/runner/ -run 'EarlyPublishPrompt|Prompt' -count=1`.
- Red step: the prompt of a run that publishes `on_request` does not name the file.
- Depends on: R2 (the file, the names and `runner.go`).
- Commit: `feat(runner): tell the agent how to publish early (R9)`.
- Reviewer tier: opus, independent review (the agent's prompt).

## Slice 2: the consumers

### O1: `publications_from` unlocks on a running upstream
- Acceptance: R7. `upstreamRecord` falls back to the running record, with a pull request, of the item's newest run or a later run on its pull request, never an earlier attempt's; the cycle sets a positive key for an item its running upstreams satisfy, and a missing key or a nil map means wait; `dependenciesMet`, `upstreamState` and `Starter.pins` take an upstream in `running` for an item's `publications_from` entries when every name is usable, wait when one is missing or `failed`, and refuse it for an `@item:` entry; the escalation ladder's resume (rung 1) still waits for `review`, since nothing starts one yet and its pins are not settled; outside `running`, a record that is not ready is read as none, by the bump too.
- Files: `internal/orchestrator/upstream.go`, `internal/orchestrator/intent.go`, `internal/orchestrator/launch.go`, `internal/cli/orchestrator_run.go`, `internal/orchestrator/upstream_running_test.go` (new), `internal/cli/orchestrator_upstream_running_test.go` (new). One past five: the two test files are in two packages.
- Reuses: the `upstreamWait` key of `crossPhases`; `Record.FindPublication`.
- Interfaces: consumes the record shape as it is today; produces the unlock E1 tests, and `upstream.go` for O2.
- Tests: `TestRunningUpstreamUnlocksPublication`, `TestRunningUpstreamFailedPublicationWaits`, `TestRunningUpstreamNeverUnlocksItemContext`, `TestRunningUpstreamWithoutPRWaits`, `TestRunningUpstreamNilMapWaits`, `TestUpstreamRecordIgnoresAnEarlierAttempt`, `TestReviewUpstreamIgnoresRunningRecord`, `TestUpstreamRecordFallsBackToRunning`, and the existing upstream tests.
- Command: `go test ./internal/orchestrator/ -run 'Upstream|ReadyUnlock|PlainDepends|Bump' -count=1 && go test ./internal/cli/ -run 'UpstreamRecord|RunningUpstream' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a downstream of a running upstream whose record shows the name `published` is not launched.
- Depends on: none (the record shape exists).
- Commit: `feat(orchestrator): start on a publication its upstream already made (R7)`.
- Reviewer tier: opus, independent review and the owner's word (what starts a run).

### O2: the superseded note
- Acceptance: R8's daemon half: a launched item whose intent pinned a version its upstream's record no longer holds gets the note once, and a newer version replaces that note; an item with another note, in a final phase or already bumped gets none.
- Files: `internal/orchestrator/upstream.go`, `internal/orchestrator/superseded_test.go` (new).
- Reuses: the note op of `cycle.upstream`; `Intent.PublicationInputs`.
- Interfaces: none produced.
- Tests: `TestSupersededNoteOnce`, `TestSupersededNoteFollowsAThirdVersion`, `TestSupersededKeepsAnotherNote`, `TestSupersededNotAfterBump`.
- Command: `go test ./internal/orchestrator/ -run 'Superseded|Upstream' -count=1`.
- Red step: the item's note stays empty after the upstream publishes a second version.
- Depends on: O1 (`upstream.go`, and the record of a running upstream).
- Commit: `feat(orchestrator): note a downstream whose version is superseded (D5502)`.
- Reviewer tier: standard.

### V1: `runs show` says superseded
- Acceptance: R8's display half: for each `waits_on` entry, `runs show` reads the upstream through `upstreamRecord` and prints one line when it holds another version of the name; `--json` carries `superseded: [{publication, version, by}]`, redacted as `waits_on` is; an unreadable record adds nothing and fails nothing.
- Files: `internal/cli/runs_show.go`, `schemas/runs-show.schema.json`, `internal/cli/runs_show_superseded_test.go` (new).
- Reuses: `orchestratorRunView.upstreamRecord`, `waitsOnOf`.
- Interfaces: produces the JSON field.
- Tests: `TestRunsShowSuperseded`, `TestRunsShowSupersededByAFollowUp`, `TestRunsShowSupersededUnreadable`.
- Command: `go test ./internal/cli/ ./schemas/ -run 'RunsShow' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: a downstream of a republished upstream shows no line.
- Depends on: O1 (`upstreamRecord` answering for a running upstream).
- Commit: `feat(cli): runs show says when a version is superseded (D5502)`.
- Reviewer tier: standard.

## Slice 3: proof and documents

### E1: end to end
- Acceptance: on the fakes, an upstream run publishes on request mid-stage; `--publication-from` takes the version while the run is going; a daemon cycle over that record launches the dependent item; the upstream ends on another commit and its record holds one entry with the new version.
- Files: `internal/cli/publication_early_e2e_test.go` (new).
- Reuses: `internal/cli/publication_e2e_test.go`.
- Interfaces: consumes R2 and O1.
- Tests: `TestPublicationEarlyE2E`.
- Command: `go test ./internal/cli/ -run 'PublicationEarlyE2E' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1`.
- Red step: none of its own; it proves R2 and O1 meet.
- Depends on: R2 (behaviour), O1 (behaviour).
- Commit: `test(cli): early publish end to end`.
- Reviewer tier: standard.

### D1: documents
- Acceptance: the usage doc covers `publish_at`, how to write the brief, the clean checkout and LFS (F10), adding the key after `fugaro update` (F12), first runs only, the superseded note and a `released` that answers for a superseded version (U2); `SECURITY.md` says a live agent shares files and `egress` with an early `build`, so the secret must be a prerelease-only deploy user's (D5501); the orchestrator and working skills say a `publications_from` item may start while its upstream runs.
- Files: `docs/upstream-handoff/usage.md`, `SECURITY.md`, `website/content/security.md` (regenerated), `plugin/skills/orchestrator/SKILL.md`, `plugin/skills/working/SKILL.md`.
- Reuses: none; a documents task.
- Interfaces: none.
- Tests: the docs and plugin tests.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Red step: none (documents); the review checks them against R1 to R9.
- Depends on: R3 (the wording the agent gets), O2 and V1 (the note they describe).
- Commit: `docs: publish early on the agent's request`.
- Reviewer tier: opus, independent review (`SECURITY.md`, plugin skills).

## Parallel execution

| Level | Tasks, side by side |
| --- | --- |
| L0 | P1, R1, G1, O1 |
| L1 | R2, O2, V1 |
| L2 | R3, E1 |
| L3 | D1 |

Critical path: P1 → R2 → R3 → D1 (R1 and G1 tie with P1).

| Shared file | Writers |
| --- | --- |
| `internal/runner/publish.go` | R1 (L0), R2 (L1) |
| `internal/runner/runner.go` | R2 (L1), R3 (L2) |
| `internal/orchestrator/upstream.go` | O1 (L0), O2 (L1) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on. **No edge is broken by a contract.** The edge that would have joined the two slices, O1 on R2, is not there: the run record's `publications` already is the contract, and its shape does not change.

Kept, with the reason:
- R2 on P1, R1 and G1: small real code it calls; a contract and an integration around each would add tasks and shorten nothing.
- R3 on R2, O2 on O1: one file each, and what the first one computes.
- V1 on O1: the read it calls answers for a running upstream only then.
- E1 on R2 and O1: it tests their behaviour.
- D1 on R3, O2 and V1: it describes them.

No contract change is anticipated.

## The estimate

`fugaro plan graph` read the graph with no refusal: 10 tasks, 4 levels, critical path 4. In an agent session it prints JSON, which carries no estimate line, so none is quoted; the owner's terminal prints it. It is informational and reserves no budget.

## Checks the plan takes

Block reserved: Checks 1830 to 1839.

| Check | What | Who |
| --- | --- | --- |
| 1830 | In a sandbox repository, a run launched with `--publish` on an `on_request` entry with a registry secret publishes while its agent works; a second run launched with `--publication-from` starts before the first ends; neither the first run's transcript nor its log holds the secret; the job does not run out of memory (U1) | the owner |
| 1831 | On the live daemon: item B with `publications_from` starts while A runs; A's fix round publishes a new version and B shows the superseded note; after A merges, the bump replaces B's pin through `released` (U2) | the owner |

## After-deploy steps

None beyond `fugaro update`. A team adds `publish_at` after it: an older version refuses the key (F12).

## Considered and declined

- `implemented` and `verified` (D5500).
- `on_request` only for entries without secrets, or a private filesystem for `build` (D5501).
- An automatic follow-up, or a question, for a superseded downstream (D5502).
- A commit trailer as the request, or a watcher of its own so follow-ups publish early (D5503).
- A `timeouts` key for the early build: a fixed 15 minutes until someone needs another figure.
- A history of superseded versions in the record: a second entry of a name is one nobody can take (F8).
- An answer file telling the agent how its request went: it carries on either way, and the end publish retries.
- A second read seam for running records (F14).
