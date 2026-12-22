# Implementation plan: more fixes after 0.45.1

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; 19 tasks approved by the owner on 2026-12-22 and RM1 added the same day, not yet approved; none launched; in the 0.46.0 list, not its gate.** Answers that shaped the plan:
- D4820: `pro`'s note in the rigor question becomes `(standard)` (L1).
- D4821: setup removes the default accounts' primitive roles on a project it is creating, and only then (S1).
- D4822: `repos add`'s count and progress lines go to stderr; stdout and `--json` stay unchanged (R1).
- D4823: the context is read with bounded parallel reads, plus one progress line; the digest stays as it is (K1, K2).
- D4824, D4828: `--draft` ends with outcome `draft`, the reason "kept a draft on request" and `draft_on_request`; an older runner fails loudly, with no gate (F1, D1, D2, I-draft).
- D4825 (amended after review, not the recommendation), D4827 (not the recommendation): the launcher computes the slugged branch into the task's `run_branch` and always writes it. The credentials service mints the identity's branch from it, and the fences keep exact comparison (F1, B2, B3, B4, B5, B6, B7).
- D4826: `apply` and `apply --status` name unpublished config documents (A1).
- D4829: the label route checks the head branch's run ID (B2).
- D4830 (not the recommendation): the follow-ups join the plan (B2, B3, B8).
- D4831: the daemon leaves a draft kept on request alone (D3).
- D4832: `repos rm` removes a repository's local entry, image mapping and jobs even when the allow-list does not admit it (RM1).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/credentials-service.md` (B2, B6), `.claude/rules/terraform.md` (S1 touches `internal/infra`), `.claude/rules/website.md` (B6), `.claude/rules/ee.md` (B3). `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name below that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a confirmation prompt, an authoritative IAM binding.
- Wire formats only gain fields (`task.draft`, `task.run_branch`, the record's `draft_on_request`, `apply-status`'s `unpublished` and `unpublished_unread`). No version bump. An older runner or service refuses a task carrying a new field, loudly (D4827, D4828); the release notes' `### For operators` says runs fail until `fugaro update`.
- Launch by the plan's edges: every pair of tasks that writes one file has an edge.
- Cross-plan: main's `docs/fixes-after-0-45-1/` plan also edits `internal/cli/init_project.go` (its S1, S3), `internal/cli/setup.go` (its S3), `internal/cli/run.go` (its C2) and `docs/gcp-live-checklist.md` (its D1). L1, S1, D1, B5, K2 and B7 here start after those tasks land, or rebase on them.
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- A run owns exactly one ref: the identity's branch is the task's `run_branch` (or bare), and every fence compares it exactly (B2's `TestLaunchStartMintsTheTasksRunBranch`, `TestLabelRouteRefusesAnotherRunsSluggedBranch`).
- No title makes an invalid or unsafe ref (F1's `TestRunBranchSlugIsAlwaysAValidRef`, fuzzed).
- No reader takes a branch from the job-written record where a launcher-written value exists (B3's `TestFollowupsIgnoresARecordedBranchTheTaskDoesNotName`).
- Main never produces a branch main refuses: the launcher writes `run_branch` only in B5, after B2, B3 and B4.
- Setup never removes anything from a project it is not creating, and never uses an authoritative binding (S1's `TestSetupRerunLeavesARestoredGrantAlone`, `TestSetupLeavesAnAdoptedProjectsDefaultAccountAlone`, `TestRemoveDefaultAccountRolesIsAnEtagdMemberEdit`).
- Parallel tree reads never fetch past the byte ceiling (K1's `TestBitbucketTreeParallelKeepsTheByteCeiling`).
- A `--draft` run never requests reviewers, and never turns a failed run into a success (D2's `TestDraftRunRequestsNoReviewers`, `TestDraftRunThatFailsKeepsItsEnding`).
- `repos add --json`'s stdout is byte for byte what it is today (R1's `TestBulkEnrolJSONUnchangedByProgress`).

## Slices and tasks

### Slice 1: four small CLI fixes (#6109, #6111, #6122, #6162)

#### L1: the rigor question labels pro (standard)
- Acceptance: setup's rigor question lists `pro` with `(standard)`; no line of that list says `(default)`. The review screen's `rigor mode: pro (default)` line, which names what a project with no mode runs, is unchanged. The comment above `rigorChoices` no longer calls `pro` "the recommended answer".
- Files: `internal/cli/setup.go`, `internal/cli/setup_rigor_test.go`.
- Interfaces: none.
- Tests: `TestSetupAsksTheRigorModeWithNoSilentDefault` (changed).
- Command: `go test ./internal/cli/ -run 'TestSetupAsksTheRigorMode|TestSetupRigor|Docs' -count=1`
- Red step: change the test's expected note first; it fails on `(default)`.
- Depends on: none in this plan. Cross-plan: main's `docs/fixes-after-0-45-1/` S3 (`setup.go`).
- Commit: `fix(setup): the rigor list labels pro (standard), not (default) (#6109)`
- Reviewer tier: standard.

#### P1: troubleshoot takes --project and --config
- Acceptance: `fugaro troubleshoot <id> --project <name>` uses that project's config for the evidence, runs doctor with the same `--project` (and `--config`), and opens the same project for the cloud tier. Without the flags, behaviour is unchanged.
- Files: `internal/cli/troubleshoot.go`, `internal/cli/troubleshoot_launch.go`, `internal/cli/troubleshoot_test.go`.
- Interfaces: `readTroubleshootResolution`, `troubleshootDoctor` and the cloud tier's `openCloud` take the command's `cloudOptions`.
- Tests: `TestTroubleshootProjectFlagSelectsTheConfig`, `TestTroubleshootPassesProjectToDoctor`, `TestTroubleshootCloudTierOpensTheNamedProject`.
- Command: `go test ./internal/cli/ -run 'TestTroubleshoot' -count=1`
- Red step: the flag test fails with `unknown flag: --project`.
- Depends on: none.
- Commit: `feat(troubleshoot): accept --project and --config (#6111)`
- Reviewer tier: standard.

#### R1: repos add prints the count and one line per repository
- Acceptance: after listing, one stderr line `listed <N> repositories in <patterns>: <E> excluded, <S> skipped, <R> to read` (zero parts left out). Then one stderr line per repository as it is read and judged, `[<i>/<R>] <owner/name>  <detail>`, flushed at once. The final stdout list, the plan and `--json` are unchanged. Reading one repository at a time opens the reader once, not once per repository.
- Files: `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_bulk_test.go`.
- Interfaces: `bulkReadPlans` reads and judges one repository at a time (`repofiles.Read` with one repository per call over one opener), and reads the layer and allow list before the loop.
- Tests: `TestBulkEnrolPrintsTheListedCount`, `TestBulkEnrolStreamsOneLinePerRepository` (a fake opener that blocks the second read finds the first line already written), `TestBulkEnrolJSONUnchangedByProgress`.
- Command: `go test ./internal/cli/ -run 'TestBulkEnrol' -count=1`
- Red step: the streaming test sees no line before the last read.
- Depends on: none.
- Commit: `feat(repos): repos add prints the listed count and a line per repository (#6122)`
- Reviewer tier: standard.

#### A1: apply names unpublished config
- Acceptance: when the layer or the project file has unpublished changes, `apply` and `apply --status` print `The <layer|project file> has unpublished changes: fugaro config publish[ --executable-changes]` (the flag only when the diff touches `config.ExecutableKeys`), after "Nothing to apply." or after the pending table. `--json` carries `unpublished` (document names) and, on a failed read, `unpublished_unread` (its cause). A failed read prints one line with its cause. `apply` publishes nothing.
- Files: `internal/cli/apply.go`, `internal/cli/config_status.go`, `schemas/apply-status.schema.json`, `internal/cli/apply_unpublished_test.go` (new).
- Interfaces: a function in `config_status.go` that returns the unpublished document names and whether the diff is executable, reused by `config status`.
- Tests: `TestApplyNamesAnUnpublishedLayer`, `TestApplyStatusJSONCarriesUnpublished`, `TestApplyExecutableDiffNamesTheFlag`, `TestApplyUnpublishedReadFailureSaysItsCause`.
- Command: `go test ./internal/cli/ -run 'TestApply|TestConfigStatus' -count=1 && go test ./schemas/ -count=1`
- Red step: the layer test sees only "Nothing to apply."
- Depends on: none. First, check that the console's reader of the apply-status JSON ignores an unknown field (`console/src`). If it is strict, stop and raise it.
- Commit: `feat(apply): say when config has unpublished changes and name config publish (#6162)`
- Reviewer tier: standard.

#### RM1: repos rm removes what it finds for a repository the allow-list does not admit
- Acceptance: `fugaro project repos rm <repo>` over a repository that is not on the published allow-list no longer stops at "nothing to remove" when this machine's config still holds its `repos:` entry, its `repo_images` mapping or its jobs: it removes each of those, leaves the allow-list alone and says in one line that the repository was not on it. With none of the four it says "nothing to remove", as today. The order, the idempotence and the "keeps the Terraform state" lines are unchanged.
- Files: `internal/cli/project_repos_rm.go`, `internal/cli/project_repos_rm_test.go`.
- Interfaces: none.
- Tests: `TestReposRmRemovesALocalEntryTheAllowListNeverHeld`, `TestReposRmUnlistedWithNothingLeftSaysNothingToRemove`, `TestReposRmUnlistedLeavesTheAllowListAlone`.
- Command: `go test ./internal/cli/ -run 'TestReposRm' -count=1`
- Red step: the first test fails at "is not on the allow-list ...: nothing to remove" before the task.
- Depends on: none.
- Commit: `fix(repos): repos rm removes a local entry the allow-list never held (D4832)`
- Reviewer tier: standard.

### Slice 2: setup cleans the default accounts (#6113)

#### S1: setup removes the default accounts' primitive roles on a project it is creating
- Acceptance: only when this run created the project (`r.res.Created == id`), or this machine's config records an unfinished setup and the label says created (`e.lc != nil && e.lc.SetupPending != "" && r.resumedCreation == infra.CreatedLabelValue`, F29), after setup's last step that enables an API, setup removes `roles/editor` and `roles/owner` from every `defaultAccountRE` member. It does this with an etag'd read-modify-write of those members only, at IAM policy version 3 on read and write (the project has conditional bindings), retrying on an etag conflict. A later `setup` on the same project, an adopted project and an unlabelled one are untouched. A failed removal is a one-line warning naming doctor's `gcloud` line, and setup goes on. `update` never does it. A row for Check 1550 goes in `docs/gcp-live-checklist.md`.
- Files: `internal/infra/defaultaccounts.go` (new), `internal/infra/defaultaccounts_test.go` (new), `internal/cli/init_project.go`, `internal/cli/init_default_accounts_test.go` (new), `docs/gcp-live-checklist.md`.
- Interfaces: `infra.RemoveDefaultAccountRoles(ctx, c *Clients, project string) (removed []string, err error)`, built on `DefaultAccountRisks`'s matcher.
- Tests: `TestRemoveDefaultAccountRolesIsAnEtagdMemberEdit`, `TestRemoveDefaultAccountRolesKeepsOtherMembers`, `TestSetupRemovesDefaultAccountRolesOnACreatedProject`, `TestSetupRerunLeavesARestoredGrantAlone`, `TestSetupWithoutConfigOverALabelledProjectLeavesTheGrant`, `TestRemoveDefaultAccountRolesKeepsAConditionalBinding`, `TestSetupLeavesAnAdoptedProjectsDefaultAccountAlone`, `TestUpdateNeverRemovesDefaultAccountRoles`.
- Command: `go test ./internal/infra/ -run TestRemoveDefaultAccountRoles -count=1 && go test ./internal/cli/ -run 'DefaultAccount|RestoredGrant|LeavesTheGrant' -count=1`
- Red step: the created-project test finds the editor binding still on the fake's policy.
- Depends on: none in this plan. Cross-plan: main's `docs/fixes-after-0-45-1/` S1 and S3 (`init_project.go` and the resume they redefine).
- Commit: `feat(setup): remove the default accounts' primitive roles on a project setup creates (#6113)`
- Reviewer tier: opus, independent review (IAM).
- Owner-run: Check 1550 (below).

### Slice 3: a faster context read (#6126)

#### K1: both providers read a tree with bounded parallel reads
- Acceptance: the Bitbucket and GitHub `Tree` read file contents eight at a time. Each read reserves its listed size against a shared byte budget before it starts and is capped at the budget left, so reads in flight together never fetch past `MaxBytes` (F14). The result, its order after `contextDigest`'s sort, the file ceiling and the error naming the failing file are unchanged, and the first error or overrun cancels the rest. `gitprov.TreeLimit` gains an optional `Progress func(done, total int)` that both call after each file.
- Files: `internal/gitprov/gitprov.go`, `internal/gitprov/bitbucket/commits.go`, `internal/gitprov/github/commits.go`, `internal/gitprov/bitbucket/tree_parallel_test.go` (new), `internal/gitprov/github/tree_parallel_test.go` (new).
- Interfaces: produces `TreeLimit.Progress`.
- Tests: `TestBitbucketTreeReadsInParallel` (a fake that counts concurrent requests sees more than one and at most eight), `TestBitbucketTreeParallelKeepsTheByteCeiling` (a listing that understates sizes), `TestBitbucketTreeParallelNamesTheFailingFile`, `TestGithubTreeReadsInParallel`, `TestTreeCallsProgress`.
- Command: `go test ./internal/gitprov/... -run 'Tree' -count=1 -race`
- Red step: the concurrency counter never sees more than one.
- Depends on: none.
- Commit: `perf(gitprov): read a tree's files eight at a time (#6126)`
- Reviewer tier: standard.

#### K2: image build prints the context progress line
- Acceptance: Check 1551's row goes in `docs/gcp-live-checklist.md`. `fugaro image build <entry>` prints `reading context <repo>@<short commit>: <done>/<total> files` on stderr while the context is read: rewritten in place on a terminal, every 25 files otherwise. The update paths (`update_catalog_head.go`, `update_catalog_guard.go`) and the nightly check print nothing.
- Files: `internal/catalog/fetch.go`, `internal/cli/catalog_copy.go`, `internal/cli/image_build_catalog.go`, `internal/cli/update_catalog_head.go`, `internal/cli/catalog_copy_progress_test.go` (new), `docs/gcp-live-checklist.md`.
- Interfaces: consumes `TreeLimit.Progress` (K1). `catalog.Resolve` keeps its signature (its direct callers in `update_catalog_guard.go` are untouched) and calls a new `catalog.ResolveWithProgress` with nil. `writeCatalogDockerfile` takes an optional progress function, nil on the update path.
- Tests: `TestImageBuildPrintsContextProgress`, `TestUpdateCatalogHeadPrintsNoProgress`.
- Command: `go test ./internal/catalog/ -count=1 && go test ./internal/cli/ -run 'ContextProgress|CatalogHead|CatalogGuard' -count=1`
- Red step: no progress line is printed.
- Depends on: K1, which adds the `Progress` field and makes the providers call it (a contract for one field costs more than the wait); S1, for one file (`docs/gcp-live-checklist.md`). Cross-plan: main's `docs/fixes-after-0-45-1/` D1 (the checklist).
- Commit: `feat(image): print one progress line while the context is read (#6126)`
- Reviewer tier: standard. Six files, one over the guide, because the checklist row belongs with the line it checks.

### Slice 4: the task fields (#6140, #6148)

#### F1: the draft and run-branch fields, and the branch form
- Acceptance:
  - `task.Spec` gains `Draft bool` (`json:"draft,omitempty"`) and `RunBranch string` (`json:"run_branch,omitempty"`). `task.Validate` refuses `run_branch` on a follow-up (`branch` set) and on a review, artifact or evaluate task, and otherwise requires it to match the widened `BranchRE` with `BranchRunID(run_branch) == run_id`.
  - `runstore.Record` gains `DraftOnRequest bool` (`json:"draft_on_request,omitempty"`).
  - The new fields are documented in `schemas/task.schema.json` and `schemas/result.schema.json`.
  - `internal/task/branch.go` (new) holds `RunBranch(runID, title string) string`: R6's slug, a `--` separator, and the bare branch when the slug is empty.
  - `task.BranchRE` and `BranchRunID` widen in place, keeping their names, so both accept `fugaro/<run-id>--<slug>` and return the 20-character ID. Their callers need no edit.
  - The strict decode in `task.Parse` gets the comment CLAUDE.md asks for: the task's writer can be newer than an older runner, and D4827 and D4828 accept the loud refusal.
  - Nothing writes or reads the new fields yet. That is safe on `main`: until B5, every task carries a bare branch.
- Files: `internal/task/task.go`, `internal/task/branch.go` (new), `internal/task/branch_test.go` (new), `internal/runstore/runstore.go`, `schemas/task.schema.json`, `schemas/result.schema.json`.
- Interfaces: produces the three fields, `RunBranch`, and the widened `BranchRE` and `BranchRunID`.
- Tests: `TestRunBranchSlugRules`, `TestRunBranchSlugIsAlwaysAValidRef` (fuzz), `TestBranchRunIDReadsBothForms`, `TestBranchRERefusesADoubleSlugOrAShortID`, `TestValidateAcceptsASluggedFollowUpBranch`, `TestValidateRefusesARunBranchOfAnotherRun`, `TestValidateRefusesARunBranchOnAFollowUp`, `TestValidateRefusesARunBranchOnAReview`, and the schema round-trip.
- Command: `go test ./internal/task/ -count=1 && go test ./schemas/ ./internal/runstore/ -count=1 && go test ./internal/credsvc/ -run 'Identity|Auth' -count=1`
- Red step: the package does not build until `branch.go` exists; the validate test refuses the slugged follow-up branch.
- Depends on: none.
- Commit: `feat(task): draft and run_branch fields, and the slugged branch form (#6140, #6148)`
- Reviewer tier: opus, independent review (the identity's validation reads it). Six files, one over the guide, because a field and its schema line belong together.

### Slice 5: run --draft (#6140)

#### D1: run --draft writes the task field
- Acceptance: `fugaro run --draft` stores `draft: true`. A follow-up (`--pr N`) stores it only when `--draft` is given again. `--help` says what it does in one line.
- Files: `internal/cli/run.go`, `internal/cli/run_draft_test.go` (new).
- Interfaces: consumes `task.Spec.Draft` (F1).
- Tests: `TestRunDraftStoresTheField`, `TestFollowUpDoesNotInheritDraft`.
- Command: `go test ./internal/cli/ -run 'TestRunDraft|TestFollowUpDoesNotInheritDraft' -count=1`
- Red step: `unknown flag: --draft`.
- Depends on: F1, for the field. Cross-plan: main's `docs/fixes-after-0-45-1/` C2 (`run.go`).
- Commit: `feat(run): --draft keeps the pull request a draft (#6140)`
- Reviewer tier: standard.

#### D2: the runner keeps a draft on request
- Acceptance: a run whose task has `draft: true` runs every stage as usual.
  - When it would have ended ready, it takes the `held` ending instead: `StatusSucceeded`, `OutcomeDraft`, the reason "kept a draft on request". It sets `draft_on_request`, skips `applyReady` (no reviewers, no labels, never marked ready) and writes "Kept a draft on request (`--draft`)." in the pull request's status section.
  - A run that fails, halts or goes unreviewed keeps its own ending (F31).
  - On Bitbucket the `[DRAFT] ` title applies as for any draft.
- Files: `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/draft_request_test.go` (new).
- Interfaces: consumes `task.Spec.Draft` and writes `Record.DraftOnRequest` (F1).
- Tests: `TestDraftRunEndsDraftWithItsReason`, `TestDraftRunRequestsNoReviewers`, `TestDraftRunThatFailsKeepsItsEnding`, `TestDraftRunOnBitbucketMarksTheTitle`.
- Command: `go test ./internal/runner/ -run 'TestDraftRun' -count=1`
- Red step: the run ends `ready`.
- Depends on: F1, for both fields; B4, because both edit `internal/runner/runner.go`.
- Commit: `feat(runner): a --draft run leaves its pull request a draft (#6140)`
- Reviewer tier: standard.

#### D3: the daemon leaves a draft kept on request alone
- Acceptance: `stalled.Decide` (`internal/stalled/decide.go`) reads a run's `draft_on_request` and answers a stop with no follow-up and no landing, with the one line "kept a draft on request (`--draft`); a person decides". The stalled tick (`internal/orchestrator/stalled_tick.go`) carries the field from the record into `stalled.Run`. Every other stalled pull request is decided as today.
- Files: `internal/stalled/decide.go`, `internal/stalled/decide_test.go`, `internal/orchestrator/stalled_tick.go`, `internal/orchestrator/stalled_tick_test.go`.
- Interfaces: consumes `Record.DraftOnRequest` (F1).
- Tests: `TestDecideStopsOnADraftKeptOnRequest`, `TestStalledTickNeitherFollowsNorLandsAKeptDraft`, `TestDecideUnchangedWithoutDraftOnRequest`.
- Command: `go test ./internal/stalled/ ./internal/orchestrator/ -run 'KeptDraft|DraftKeptOnRequest|WithoutDraftOnRequest' -count=1`
- Red step: the tick launches a follow-up on the kept draft.
- Depends on: F1, for the field.
- Commit: `fix(orchestrator): leave a draft kept on request alone (#6140)`
- Reviewer tier: standard.

#### I-draft: the words name a draft kept on request
- Acceptance: the `working` skill documents `--draft`. `landing` and the pull-request words in `CLAUDE.md` say a stalled pull request whose run was kept a draft on request needs no follow-up, only a person's word. An end-to-end runner test reads a task the CLI's own spec builder wrote with `Draft` and checks the record.
- Files: `plugin/skills/working/SKILL.md`, `plugin/skills/landing/SKILL.md`, `CLAUDE.md`, `internal/runner/draft_request_test.go`.
- Interfaces: consumes D1 and D2.
- Tests: `go test ./plugin/... -count=1` (flag lint), `TestDraftRunEndToEndFromALaunchedTask`.
- Command: `go test ./plugin/... -count=1 && go test ./internal/runner/ -run TestDraftRunEndToEnd -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the end-to-end test fails before D2 is merged in.
- Depends on: D1 (the flag it documents), D2 (the ending its end-to-end test runs, and one file).
- Commit: `docs(skills): run --draft and what a kept draft means (#6140)`
- Reviewer tier: opus, independent review (skills and `CLAUDE.md`).

### Slice 6: a subject slug on run branches (#6148)

#### B2: the credentials service pins the identity to the task's run branch
- Acceptance:
  - `credsvc/launch_start.go` mints a first run's identity branch from the task's `run_branch` only when `branch` is empty, the mode is a coding run (not review, artifact or evaluate), `BranchRE` matches and `BranchRunID(run_branch)` equals the task's `run_id`, which `launch.go` already holds to the request's run. Any other `run_branch` is refused at launch. With none, it mints the bare branch. This is the rule that holds against a rewritten queued `task.json` (F27).
  - `labelCorroborate` accepts a head branch that matches the widened `BranchRE` with `BranchRunID(head) == runID`, in place of the exact bare comparison. It reads no `task.json`, because a run can rewrite its own. The fixed-length ID before the separator keeps every other run's branch out (F21).
  - The claims-size refusal in `credsvc/identity_ticket.go` accounts for an `fb` up to 42 bytes longer, so a launch that fits today still fits with a slug (D4830).
  - The git proxy keeps its exact comparisons with the identity's branch, unchanged. A test pins that a slugged identity passes them and another run's branch does not.
- Files: `internal/credsvc/launch_start.go`, `internal/credsvc/labelroute.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/run_branch_test.go` (new), `internal/gitproxy/rules_run_branch_test.go` (new).
- Interfaces: consumes `task.Spec.RunBranch` (F1).
- Tests: `TestLaunchStartMintsTheTasksRunBranch`, `TestLaunchStartMintsTheBareBranchWithoutOne`, `TestLabelRouteAcceptsTheRunsOwnSluggedBranch`, `TestLabelRouteRefusesAnotherRunsSluggedBranch`, `TestLaunchStartRefusesARunBranchOfAnotherRun`, `TestLaunchStartRefusesARunBranchOnAFollowUp`, `TestLabelRouteAcceptsTheBareBranch`, `TestRunBranchLongestSlugFitsTheClaims`, `TestGitproxyRunBranchPinsASluggedIdentityExactly`. Mutation check: build the label route's branch from the run ID again, and `TestLabelRouteAcceptsTheRunsOwnSluggedBranch` must fail.
- Command: `go test ./internal/credsvc/ -run 'RunBranch|BareBranch|LabelRoute' -count=1 && go test ./internal/gitproxy/ -run 'RunBranch' -count=1`
- Red step: the identity's branch is the bare one.
- Depends on: F1, for the field.
- Commit: `feat(credsvc): pin a run's identity to its task's run branch (#6148)`
- Reviewer tier: opus, independent review (security path; lands only on the owner's word).

#### B3: readers take the launcher-written branch
- Acceptance: `diagnose`, `followups` and the coordinator's declare take a first run's branch from its task's `run_branch`, and the bare form when it has none. They never take it from the job-written record (F23a, F30). `resumeTask` clears `run_branch` on the follow-up it builds, and takes the branch from the launcher-written task alone, `cmp.Or(ts.Branch, ts.RunBranch, "fugaro/"+pausedID)`, never from the job-written `rec.Branch` (F23, F23a, D4830).
- Files: `internal/cli/diagnose.go`, `internal/cli/followups.go`, `internal/cli/resume_task.go`, `ee/coordinator/cli/declare.go`, `internal/cli/branch_readers_test.go` (new).
- Interfaces: consumes `task.Spec.RunBranch` (F1).
- Tests: `TestDiagnoseUsesTheTasksRunBranch`, `TestFollowupsFindsASluggedBranchsPR`, `TestFollowupsIgnoresARecordedBranchTheTaskDoesNotName`, `TestDeclareUsesTheTasksRunBranch`, `TestResumeOfASluggedRunContinuesItsBranch`, `TestResumeIgnoresARecordedBranchTheTaskDoesNotName`.
- Command: `go test ./internal/cli/ -run 'TasksRunBranch|SluggedBranch|RecordedBranch|SluggedRun' -count=1 && go test ./ee/coordinator/... -run TasksRunBranch -count=1 && go test ./internal/eeboundary/ -count=1`
- Red step: the PR lookup asks for the bare branch.
- Depends on: F1, for the field.
- Commit: `fix(cli): read a run's branch from its task (#6148)`
- Reviewer tier: standard.

#### B4: the runner pushes the task's run branch
- Acceptance: a first run creates and pushes its task's `run_branch` (the bare branch when it has none) and records it in `rec.Branch`. A follow-up keeps pushing its task's `branch`. A test pins that the `gitops` push guard accepts the slugged form.
- Files: `internal/runner/runner.go`, `internal/runner/branch_slug_test.go` (new), `internal/gitops/gitops_test.go`.
- Interfaces: consumes `task.Spec.RunBranch` (F1).
- Tests: `TestFirstRunPushesTheTasksRunBranch`, `TestFirstRunWithoutRunBranchPushesTheBareBranch`, `TestFollowUpKeepsItsBranch`, `TestPushGuardAcceptsASluggedRunBranch`.
- Command: `go test ./internal/runner/ -run 'TasksRunBranch|WithoutRunBranch|FollowUpKeepsItsBranch' -count=1 && go test ./internal/gitops/ -run TestPushGuard -count=1`
- Red step: the branch pushed is the bare one.
- Depends on: F1, for the field.
- Commit: `feat(runner): push the task's run branch (#6148)`
- Reviewer tier: standard.

#### B5: the launcher writes the run branch
- Acceptance: `createTask` (`run.go`), the one writer every first-run launch reaches (the `run` paths, the orchestrator daemon's launcher and the troubleshoot cloud tier), sets `run_branch = task.RunBranch(runID, title)` on a first coding run when the slug is not empty, and leaves it unset otherwise. U5 is settled first: `update` deploys the credentials service before it rebuilds the images. If it does not, stop and raise it. `budgetBranch` (`launch_budget.go`) returns `spec.RunBranch` rather than recomputing it, so the ticket path and `launch_start` agree. The printed branch (`launchResult.Branch`) is that value too. An end-to-end test launches a titled run through the fakes, then a follow-up on its pull request, and both pass identity, validation and the fences. A test asserts that a first-run task stored by `run` and one stored by the orchestrator's launcher both carry `run_branch`. Its pull-request body carries the `### For operators` line, which goes into the release's notes at the cut: a run on an un-updated installation fails until `fugaro update` (D4827).
- Files: `internal/cli/run.go`, `internal/cli/launch_budget.go`, `internal/cli/run_branch_launch_test.go` (new).
- Interfaces: consumes F1, B2, B3, B4.
- Tests: `TestLaunchWritesTheRunBranch`, `TestOrchestratorLaunchWritesTheRunBranch`, `TestBudgetBranchReturnsTheTasksRunBranch`, `TestLaunchPrintsTheRunBranch`, `TestFollowUpOfASluggedBranchLaunches`.
- Command: `go test ./internal/cli/ -run 'RunBranch|SluggedBranch' -count=1`
- Red step: the stored task has no `run_branch`.
- Depends on: B2, B3 and B4 (the readers it starts feeding: main must never write a branch main refuses, F28); D1, because both edit `internal/cli/run.go`. Cross-plan: main's `docs/fixes-after-0-45-1/` C2 (`run.go`).
- Commit: `feat(run): run branches carry a subject slug (#6148)`
- Reviewer tier: opus, independent review (it switches the identity's branch on).
- Owner-run: Check 1552 (below).

#### B6: the security documents name the run branch
- Acceptance: `SECURITY.md`, `website/content/security.md` (regenerated with `go run ./internal/clidoc`) and `docs/git-providers.md` say a run's one branch is `fugaro/<run id>` or, with a title, `fugaro/<run id>--<slug>`, minted by the launcher and pinned in the identity. "Exactly one ref" stays true. The pinned sentences change together with `internal/cli/docs_forge_labels_test.go`. `docs/design/v1.md` says the same.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/git-providers.md`, `internal/cli/docs_forge_labels_test.go`, `docs/design/v1.md`.
- Interfaces: describes B2 and B5.
- Tests: `go test ./internal/cli/ -run Docs`, `npm run check` in `website/`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: the forge-labels doc test fails on the old sentence once the test's pin changes.
- Depends on: B5 (it documents what B5 switches on).
- Commit: `docs(security): a run's one branch may carry a subject slug (#6148)`
- Reviewer tier: opus, independent review (`SECURITY.md`).

#### B7: the skills and the checklist name the run branch
- Acceptance: the `working` skill's references (`followup.md`, `launch.md`, `diagnose.md`) say a run's branch may carry `--<slug>`. Check 1552's row goes in `docs/gcp-live-checklist.md`.
- Files: `plugin/skills/working/reference/followup.md`, `plugin/skills/working/reference/launch.md`, `plugin/skills/working/reference/diagnose.md`, `docs/gcp-live-checklist.md`.
- Interfaces: describes B5.
- Tests: `go test ./plugin/... -count=1`, `go test ./internal/cli/ -run Docs`.
- Command: `go test ./plugin/... -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: none; a documents task. The plugin lint must still pass.
- Depends on: B5 (what it documents); K2, because both edit `docs/gcp-live-checklist.md` (K2 already follows S1).
- Commit: `docs(skills): name the slugged run branch (#6148)`
- Reviewer tier: opus, independent review (plugin skills).

#### B8: the live-check scripts name the run branch
- Acceptance: `check-750-review-against-task.sh`, `check211.sh` and `check136.sh` find a run's branch from its task's `run_branch` (or the bare form when it has none) wherever they spell `fugaro/<run-id>` today. Their hermetic tests pass with a slugged branch. No agent runs a live check.
- Files: `scripts/live-checks/check-750-review-against-task.sh`, `scripts/live-checks/check211.sh`, `scripts/live-checks/check136.sh`, `scripts/live-checks/check-750-review-against-task_test.sh`, `scripts/live-checks/check211_test.sh`.
- Interfaces: describes B5.
- Tests: the scripts' own `_test.sh`, run by `go test ./scripts`.
- Command: `go test ./scripts/ -count=1`
- Red step: a test given a slugged branch fails on the bare spelling.
- Depends on: B5, which makes the slugged branch real.
- Commit: `chore(live-checks): read a run's branch from its task (#6148)`
- Reviewer tier: standard. `check136_test.sh` is changed too if it pins the branch; that would make six files.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | L1, P1, R1, A1, RM1, S1, K1, F1 |
| 1 | K2, D1, D3, B2, B3, B4 |
| 2 | D2, B5 |
| 3 | I-draft, B6, B7, B8 |

Critical path: F1 → B4 → D2 → I-draft, and F1 → B2 → B5 → B6, four tasks each.

### Edges kept

- K2 needs K1: K2 consumes the `Progress` field K1 adds and the calls the providers make.
- D1, D3, B2, B3 and B4 need F1: they read or write its fields.
- D2 needs F1 (its fields) and B4 (one file, `internal/runner/runner.go`).
- I-draft needs D1 (the flag it documents) and D2 (the ending it tests, and one file).
- B5 needs B2, B3 and B4: behaviour. The launcher may write `run_branch` only once the service, the readers and the runner accept it (F28). B5 also needs D1, for one file (`internal/cli/run.go`).
- K2 needs S1, and B7 needs K2: one file, `docs/gcp-live-checklist.md`.
- B6, B7 and B8 need B5: they document or check what it switches on.

### Edges broken

None. The decoupling pass found no edge that needs only an interface and would shorten the path:
- D1, D2, B2, B3 and B4 take their interface from F1. F1 is the real data change, not a stand-in.
- B5's wait on B2, B3 and B4 is behaviour, not interface: it is the rollout order.

`fugaro plan graph` reads the graph with no refusal: 4 levels, critical path 4.

### Shared files

| File | Tasks (level), with the edge between them |
| --- | --- |
| `internal/runner/runner.go` | B4 (1) → D2 (2) |
| `internal/runner/draft_request_test.go` | D2 (2) → I-draft (3) |
| `internal/cli/run.go` | D1 (1) → B5 (2) |
| `docs/gcp-live-checklist.md` | S1 (0) → K2 (1) → B7 (3) |

No level holds two writers of one file, and each pair has an edge.

### Contract changes anticipated

None: the plan holds no contract.

## Checks the plan takes

Checks 1550–1559 are reserved; 1550–1552 are used. The owner runs each. No agent runs any step.

- **Check 1550 (S1, U1):** in a scratch project of your own, never `belong`, run `fugaro setup --create-project <new-project-id>` with your usual flags, then `fugaro doctor --project <name>`.
  - PASS: `default-service-accounts` is OK, and `gcloud projects get-iam-policy <new-project-id>` shows no `roles/editor` on `<number>-compute@developer.gserviceaccount.com`.
  - An account that is absent when setup ends records U1's answer: it appears with the Batch root, and doctor stays the backstop.
- **Check 1551 (K1, U2):** on the sandbox Bitbucket repository whose catalog entry has `context: .`, run `fugaro image build <entry>`. PASS: the progress line moves, the build succeeds, the context read takes under a fifth of the old time, and the credentials service log shows no 429.
- **Check 1552 (B5, U3):** after `fugaro update`, run `fugaro run --repo <sandbox bitbucket repo> --title "Slug check" <brief>`, then `fugaro run --pr <N> <brief>` on its pull request, then the same on a GitHub sandbox repository. PASS:
  - the branch is `fugaro/<run-id>--slug-check`;
  - the pull request opens and takes its status labels;
  - the follow-up pushes to the same branch.

## After-deploy steps

B5's pull request carries the `### For operators` line: until `fugaro update` deploys the credentials service and rebuilds the job images, a run launched from this CLI fails at bootstrap naming the unknown task field (D4827, D4828). `fugaro update` is the whole step.
