# Implementation plan: fixes after 0.45.1

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4780: `pro`'s note becomes `(standard)` (L1).
- D4781: setup removes the default accounts' primitive roles on a project it created, and only setup does (S1).
- D4782: `repos add`'s count and progress lines go to stderr; stdout and `--json` stay unchanged (R1).
- D4783: the context is read with bounded parallel reads, plus one progress line; the digest stays as it is (K1, K2).
- D4784: `--draft` ends with outcome `draft`, the reason "kept a draft on request" and `draft_on_request` (F-draft, D1, D2, I-draft).
- D4785: the runner picks the slug; the identity keeps `fugaro/<run-id>`; the fences accept `<id>--<slug>` through one function (B1, B2, B3, B4).
- D4786: `apply` and `apply --status` name unpublished config documents (A1).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/credentials-service.md` (B2), `.claude/rules/terraform.md` (S1 touches `internal/infra`). `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name below that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a confirmation prompt, an authoritative IAM binding.
- Wire formats only gain fields (`task.draft`, the record's `draft_on_request`, `apply-status`'s `unpublished` and `unpublished_unread`). No version bump.
- B1 does not reach a release without B2 and B4: the runner may push a slugged branch only once the fences accept it and a follow-up can continue it. Land them in the same release.
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- No fence accepts a branch the run does not own: `fugaro/<idA>--x` never passes for run B, and `fugaro/<id>-x` or `fugaro/<id>--` never passes at all (B1's `TestOwnsBranchRefusesAnotherRunsSlug`, `TestOwnsBranchRefusesAMalformedSuffix`; B2's `TestGitproxyRefusesAPRFromAnotherRunsSluggedBranch`, `TestLabelRouteRefusesAnotherRunsSluggedBranch`).
- No title makes an invalid or unsafe ref (B1's `TestRunBranchSlugIsAlwaysAValidRef`, fuzzed).
- A run from an older image that pushes the bare branch still passes every fence (B2's `TestGitproxyAcceptsTheBareBranch`).
- Setup never removes anything from a project it did not create, and never uses an authoritative binding (S1's `TestSetupLeavesAnAdoptedProjectsDefaultAccountAlone`, `TestRemoveDefaultAccountRolesIsAnEtagdMemberEdit`).
- The parallel tree read keeps the byte ceiling exact (K1's `TestBitbucketTreeParallelKeepsTheByteCeiling`).
- A `--draft` run never requests reviewers (D2's `TestDraftRunRequestsNoReviewers`).
- `repos add --json`'s stdout is byte for byte what it is today (R1's `TestBulkEnrolJSONUnchangedByProgress`).

## Slices and tasks

### Slice 1: four small CLI fixes (#6109, #6111, #6122, #6162)

#### L1: the rigor label says `(standard)`
- Acceptance: setup's rigor list prints `pro` with `(standard)` and no line says `(default)`. The comment above `rigorChoices` no longer calls `pro` "the recommended answer".
- Files: `internal/cli/setup.go`, `internal/cli/setup_rigor_test.go`.
- Interfaces: none.
- Tests: `TestSetupAsksTheRigorModeWithNoSilentDefault` (changed).
- Command: `go test ./internal/cli/ -run 'TestSetupAsksTheRigorMode|Docs' -count=1`
- Red step: change the test's expected note first; it fails on `(default)`.
- Depends on: none.
- Commit: `fix(setup): the rigor list labels pro (standard), not (default) (#6109)`
- Reviewer tier: standard.

#### P1: troubleshoot takes --project and --config
- Acceptance: `fugaro troubleshoot <id> --project <name>` resolves that project's config for the evidence and runs doctor with the same `--project` (and `--config`). Without the flags, behaviour is unchanged.
- Files: `internal/cli/troubleshoot.go`, `internal/cli/troubleshoot_test.go`.
- Interfaces: `readTroubleshootResolution` takes the `cloudOptions`; `troubleshootDoctor` takes the args it passes to doctor.
- Tests: `TestTroubleshootProjectFlagSelectsTheConfig`, `TestTroubleshootPassesProjectToDoctor`.
- Command: `go test ./internal/cli/ -run 'TestTroubleshoot' -count=1`
- Red step: the flag test fails with `unknown flag: --project`.
- Depends on: none.
- Commit: `feat(troubleshoot): accept --project and --config (#6111)`
- Reviewer tier: standard.

#### R1: repos add prints the count and one line per repository
- Acceptance: after listing, one stderr line `listed <N> repositories in <patterns>: <E> excluded, <S> skipped, <R> to read` (zero parts left out). Then one stderr line per repository as it is read and judged, `[<i>/<R>] <owner/name>  <detail>`, flushed at once. The final stdout list, the plan and `--json` are unchanged.
- Files: `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll_bulk_test.go`.
- Interfaces: `bulkReadPlans` reads and judges one repository at a time (`repofiles.Read` with one repository per call), reading the layer and allow list before the loop.
- Tests: `TestBulkEnrolPrintsTheListedCount`, `TestBulkEnrolStreamsOneLinePerRepository` (a fake opener that blocks the second read asserts the first line is already written), `TestBulkEnrolJSONUnchangedByProgress`.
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
- Depends on: none.
- Commit: `feat(apply): say when config has unpublished changes and name config publish (#6162)`
- Reviewer tier: standard.

### Slice 2: setup cleans the default accounts (#6113)

#### S1: setup removes the default accounts' primitive roles on a created project
- Acceptance: on a project labelled `fugaro_created=true`, setup, after the last step that enables an API, removes `roles/editor` and `roles/owner` from every `defaultAccountRE` member with an etag'd read-modify-write of those members only (retry on etag conflict). An adopted or unlabelled project is untouched. A failed removal is a one-line warning naming doctor's `gcloud` line, and setup goes on. `update` never does it. A row for Check 1530 goes in `docs/gcp-live-checklist.md`.
- Files: `internal/infra/defaultaccounts.go` (new), `internal/infra/defaultaccounts_test.go` (new), `internal/cli/init.go`, `internal/cli/init_default_accounts_test.go` (new), `docs/gcp-live-checklist.md`.
- Interfaces: `infra.RemoveDefaultAccountRoles(ctx, c *Clients, project string) (removed []string, err error)`, built on `DefaultAccountRisks`'s matcher.
- Tests: `TestRemoveDefaultAccountRolesIsAnEtagdMemberEdit`, `TestRemoveDefaultAccountRolesKeepsOtherMembers`, `TestSetupRemovesDefaultAccountRolesOnACreatedProject`, `TestSetupLeavesAnAdoptedProjectsDefaultAccountAlone`, `TestUpdateNeverRemovesDefaultAccountRoles`.
- Command: `go test ./internal/infra/ -run TestRemoveDefaultAccountRoles -count=1 && go test ./internal/cli/ -run 'DefaultAccount' -count=1`
- Red step: the created-project test finds the editor binding still on the fake's policy.
- Depends on: none.
- Commit: `feat(setup): remove the default accounts' primitive roles on a project setup created (#6113)`
- Reviewer tier: opus, independent review (IAM).
- Owner-run: Check 1530 (below).

### Slice 3: a faster context read (#6126)

#### K1: both providers read a tree with bounded parallel reads
- Acceptance: the Bitbucket and GitHub `Tree` read file contents eight at a time. The result, its order after `contextDigest`'s sort, the byte and file ceilings and the error naming the failing file are unchanged. The first error or overrun cancels the rest. `gitprov.TreeLimit` gains an optional `Progress func(done, total int)` that both call after each file.
- Files: `internal/gitprov/gitprov.go`, `internal/gitprov/bitbucket/commits.go`, `internal/gitprov/github/commits.go`, `internal/gitprov/bitbucket/tree_parallel_test.go` (new), `internal/gitprov/github/tree_parallel_test.go` (new).
- Interfaces: produces `TreeLimit.Progress`.
- Tests: `TestBitbucketTreeReadsInParallel` (a fake that counts concurrent requests sees more than one and at most eight), `TestBitbucketTreeParallelKeepsTheByteCeiling`, `TestBitbucketTreeParallelNamesTheFailingFile`, `TestGithubTreeReadsInParallel`, `TestTreeCallsProgress`.
- Command: `go test ./internal/gitprov/... -run 'Tree' -count=1 -race`
- Red step: the concurrency counter never sees more than one.
- Depends on: none.
- Commit: `perf(gitprov): read a tree's files eight at a time (#6126)`
- Reviewer tier: standard.

#### K2: image build prints the context progress line
- Acceptance: `fugaro image build <entry>` prints `reading context <repo>@<short commit>: <done>/<total> files` while the context is read: rewritten in place on a terminal, every 25 files otherwise, on stderr. The update guard and the nightly path print nothing.
- Files: `internal/catalog/fetch.go`, `internal/cli/catalog_copy.go`, `internal/cli/catalog_copy_progress_test.go` (new).
- Interfaces: consumes `TreeLimit.Progress` (K1); `catalog.Resolve` takes an optional progress function.
- Tests: `TestImageBuildPrintsContextProgress`, `TestUpdateCatalogGuardPrintsNoProgress`.
- Command: `go test ./internal/catalog/ ./internal/cli/ -run 'ContextProgress|CatalogGuard' -count=1`
- Red step: no progress line is printed.
- Depends on: K1, which adds the `Progress` field and makes the providers call it. A contract for one field costs more than the wait.
- Commit: `feat(image): print one progress line while the context is read (#6126)`
- Reviewer tier: standard.

### Slice 4: run --draft (#6140)

#### F-draft: the draft fields
- Acceptance: `task.Spec.Draft bool` (`json:"draft,omitempty"`) and `runstore.Record.DraftOnRequest bool` (`json:"draft_on_request,omitempty"`) exist, documented in `schemas/task.schema.json` and `schemas/result.schema.json`. Nothing sets or reads them yet.
- Files: `internal/task/task.go`, `internal/runstore/runstore.go`, `schemas/task.schema.json`, `schemas/result.schema.json`.
- Interfaces: produces the two fields.
- Tests: the schema round-trip in `schemas/`.
- Command: `go test ./schemas/ ./internal/task/ ./internal/runstore/ -count=1`
- Red step: the schema test refuses the unknown field before the schema line is added.
- Depends on: none.
- Commit: `feat(task): the draft and draft_on_request fields (#6140)`
- Reviewer tier: standard (a wire format: the fields only add).

#### D1: run --draft writes the task field
- Acceptance: `fugaro run --draft` stores `draft: true`. A follow-up (`--pr N`) stores it only when `--draft` is given again. `--help` says what it does in one line.
- Files: `internal/cli/run.go`, `internal/cli/run_draft_test.go` (new).
- Interfaces: consumes `task.Spec.Draft` (F-draft).
- Tests: `TestRunDraftStoresTheField`, `TestFollowUpDoesNotInheritDraft`.
- Command: `go test ./internal/cli/ -run 'TestRunDraft|TestFollowUpDoesNotInheritDraft' -count=1`
- Red step: `unknown flag: --draft`.
- Depends on: F-draft, for the field.
- Commit: `feat(run): --draft keeps the pull request a draft (#6140)`
- Reviewer tier: standard.

#### D2: the runner keeps a draft on request
- Acceptance: a run whose task has `draft: true` runs every stage as usual. At finalize it takes the `held` ending: `StatusSucceeded`, `OutcomeDraft`, reason "kept a draft on request". It sets `draft_on_request`, skips `applyReady` (no reviewers, no labels, never marked ready) and writes "Kept a draft on request (`--draft`)." in the pull request's status section. On Bitbucket the `[DRAFT] ` title applies as for any draft.
- Files: `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/draft_request_test.go` (new).
- Interfaces: consumes `task.Spec.Draft` and writes `Record.DraftOnRequest` (F-draft).
- Tests: `TestDraftRunEndsDraftWithItsReason`, `TestDraftRunRequestsNoReviewers`, `TestDraftRunOnBitbucketMarksTheTitle`.
- Command: `go test ./internal/runner/ -run 'TestDraftRun' -count=1`
- Red step: the run ends `ready`.
- Depends on: F-draft, for both fields.
- Commit: `feat(runner): a --draft run leaves its pull request a draft (#6140)`
- Reviewer tier: standard.

#### I-draft: the words name a draft kept on request
- Acceptance: the `working` skill documents `--draft`. `landing` and the pull-request words in `CLAUDE.md` say a stalled pull request whose run was kept a draft on request needs no follow-up, only a person's word. An end-to-end runner test reads a task the CLI's own spec builder wrote with `Draft` and checks the record.
- Files: `plugin/skills/working/SKILL.md`, `plugin/skills/landing/SKILL.md`, `CLAUDE.md`, `internal/runner/draft_request_test.go`.
- Interfaces: consumes D1 and D2.
- Tests: `go test ./plugin/... -count=1` (flag lint), `TestDraftRunEndToEndFromALaunchedTask`.
- Command: `go test ./plugin/... -count=1 && go test ./internal/runner/ -run TestDraftRunEndToEnd -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the plugin lint has no `--draft` to check until the skill names it; the end-to-end test fails before D2.
- Depends on: D1 (the flag it documents), D2 (the ending its end-to-end test runs).
- Commit: `docs(skills): run --draft and what a kept draft means (#6140)`
- Reviewer tier: opus, independent review (skills and `CLAUDE.md`).

### Slice 5: a subject slug on run branches (#6148)

#### B1: the runner pushes the slugged branch
- Acceptance: `internal/task/branch.go` (new) holds `RunBranch(runID, title string) string` (R6's slug, `--` separator, empty slug gives the bare branch), `RunBranchRE` (the bare or `--<slug>` form), `RunIDOfBranch(branch string) (string, bool)` (the first 20 characters after `fugaro/`) and `OwnsBranch(authority, branch string) bool` (true for `authority` itself and for `authority + "--" + slug` with a valid slug, nothing else). A first run creates and pushes `task.RunBranch(runID, title)` and records it in `rec.Branch`. A follow-up keeps pushing its task's branch. The token's branch stays `fugaro/<run-id>` (D4785). The `gitops` push guard already accepts the form, and a test pins it.
- Files: `internal/task/branch.go` (new), `internal/task/branch_test.go` (new), `internal/runner/runner.go`, `internal/runner/branch_slug_test.go` (new), `internal/gitops/gitops_test.go`.
- Interfaces: produces `RunBranch`, `RunBranchRE`, `RunIDOfBranch`, `OwnsBranch`.
- Tests: `TestRunBranchSlugRules`, `TestRunBranchSlugIsAlwaysAValidRef` (fuzz), `TestOwnsBranchRefusesAnotherRunsSlug`, `TestOwnsBranchRefusesAMalformedSuffix`, `TestRunIDOfBranchReadsBothForms`, `TestFirstRunPushesTheSluggedBranch`, `TestFollowUpKeepsItsBranch`, `TestUntitledSlugPushesTheBareBranch`, `TestPushGuardAcceptsASluggedRunBranch`.
- Command: `go test ./internal/task/ -run Branch -count=1 && go test ./internal/runner/ -run 'SluggedBranch|FollowUpKeepsItsBranch|UntitledSlug' -count=1 && go test ./internal/gitops/ -run TestPushGuard -count=1`
- Red step: the package does not build until `branch.go` exists; then the branch pushed is the bare one.
- Depends on: none.
- Commit: `feat(runner): run branches carry a subject slug (#6148)`
- Reviewer tier: opus, independent review (`OwnsBranch` is what the fences trust).

#### B2: the fences accept an owned slugged branch
- Acceptance: the git proxy's push, PR-source and PR-destination checks, the label route and the orchestrator's label plan match with `task.OwnsBranch(identityBranch, branch)` in place of exact equality. Bare branches keep passing. Another run's slug, a malformed suffix and a different prefix are refused.
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_slug_test.go` (new), `internal/credsvc/labelroute.go`, `internal/credsvc/labelroute_slug_test.go` (new), `internal/orchestrator/labelplan.go`.
- Interfaces: consumes `OwnsBranch` (B1).
- Tests: `TestGitproxyAcceptsAnOwnedSluggedBranch`, `TestGitproxyAcceptsTheBareBranch`, `TestGitproxyRefusesAPRFromAnotherRunsSluggedBranch`, `TestLabelRouteAcceptsAnOwnedSluggedBranch`, `TestLabelRouteRefusesAnotherRunsSluggedBranch`, plus a mutation check (exact equality restored makes the accept tests fail).
- Command: `go test ./internal/gitproxy/ ./internal/credsvc/ ./internal/orchestrator/ -run 'Slug|LabelRoute|LabelPlan' -count=1`
- Red step: the accept tests are refused.
- Depends on: B1, for `OwnsBranch`.
- Commit: `feat(credsvc): fences accept a run's own slugged branch (#6148)`
- Reviewer tier: opus, independent review (security path; lands only on the owner's word).

#### B3: readers take the recorded branch
- Acceptance: `diagnose`, `followups` and the coordinator's declare read `rec.Branch` and fall back to `fugaro/<run-id>` only when the record has none. `resume_task.go` already prefers `rec.Branch` and stays as it is.
- Files: `internal/cli/diagnose.go`, `internal/cli/followups.go`, `ee/coordinator/cli/declare.go`, `internal/cli/branch_readers_test.go` (new).
- Interfaces: consumes `RunIDOfBranch` (B1).
- Tests: `TestDiagnoseUsesTheRecordedBranch`, `TestFollowupsFindsASluggedBranchsPR`, `TestDeclareUsesTheRecordedBranch`.
- Command: `go test ./internal/cli/ -run 'RecordedBranch|SluggedBranch' -count=1 && go test ./ee/coordinator/... -run RecordedBranch -count=1`
- Red step: the PR lookup asks for the bare branch.
- Depends on: B1, for `RunIDOfBranch`.
- Commit: `fix(cli): read a run's branch from its record (#6148)`
- Reviewer tier: standard.

#### B4: the slugged form is a run branch everywhere
- Acceptance: `task.BranchRE` and `BranchRunID` become `RunBranchRE` and `RunIDOfBranch`, so `task.Validate`, `credsvc/auth.go` and `credsvc/identity_ticket.go` accept a follow-up of a slugged branch. The launcher's printed branch (`run.go` `launchResult.Branch`) is `task.RunBranch`. Docs that spell `fugaro/<run-id>` as the only form say it may carry `--<slug>`. An end-to-end test launches a follow-up on a slugged branch through the fake host and gets past identity and validation. Check 1532's row goes in `docs/gcp-live-checklist.md`.
- Files: `internal/task/task.go`, `internal/cli/run.go`, `internal/cli/followup_slug_test.go` (new), `docs/design/v1.md`, `docs/gcp-live-checklist.md`.
- Interfaces: consumes B1, B2, B3.
- Tests: `TestFollowUpOfASluggedBranchLaunches`, `TestValidateAcceptsASluggedFollowUpBranch`, `TestLaunchPrintsTheSluggedBranch`.
- Command: `go test ./internal/task/ ./internal/cli/ -run 'Slugged' -count=1 && go test ./internal/credsvc/ -run 'Identity|Auth' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `task.Validate` refuses the slugged follow-up branch.
- Depends on: B1 (the functions), B2 (the fences its end-to-end test crosses), B3 (the follow-up lookup it runs).
- Commit: `feat(task): a slugged branch is a run branch everywhere (#6148)`
- Reviewer tier: opus, independent review (identity validation).
- Owner-run: Check 1532 (below).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | L1, P1, R1, A1, S1, K1, F-draft, B1 |
| 1 | K2, D1, D2, B2, B3 |
| 2 | I-draft, B4 |

Critical path: B1 → B2 → B4, three tasks; F-draft → D2 → I-draft is as long. Nothing is longer.

### Edges kept

- K2 needs K1: K2 consumes the `Progress` field K1 adds and the calls the providers make.
- D1 and D2 need F-draft: they read and write its fields.
- D2 needs B1: one file, `internal/runner/runner.go`.
- I-draft needs D1 and D2: it documents D1's flag, and its end-to-end test runs D2's ending.
- B2 and B3 need B1: they call the functions B1 adds.
- B4 needs B1, B2 and B3: its end-to-end test crosses all three.

### Edges broken

None. The decoupling pass looked at two:
- D2 on D1 (the runner reads the field the CLI writes): it never forms. Both take the fields from F-draft, which is the feature's real data change, not a stand-in.
- B2 and B3 on B1 (they need only the functions' shape): a contract would add two tasks and shorten nothing. B1 is at level 0, so B2 and B3 already start at level 1. A first graph with a `C-branch` contract read back with no gain, and was undone.

`fugaro plan graph` reads the graph with no refusal: 3 levels, critical path 3.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/runner/runner.go` | B1 (0), D2 (1) |
| `internal/runner/draft_request_test.go` | D2 (1), I-draft (2) |
| `internal/task/task.go` | F-draft (0), B4 (2) |
| `internal/cli/run.go` | D1 (1), B4 (2) |
| `docs/gcp-live-checklist.md` | S1 (0), B4 (2) |

No level holds two writers of one file.

### Contract changes anticipated

None: the plan holds no contract.

## Checks the plan takes

Checks 1530–1539 are reserved; 1530–1532 are used. The owner runs each. No agent runs any step.

- **Check 1530 (S1, U1):** in a scratch project of your own, never `belong`: `fugaro setup --create-project <new-project-id>` with your usual flags, then `fugaro doctor --project <name>`. PASS: `default-service-accounts` is OK and `gcloud projects get-iam-policy <new-project-id>` shows no `roles/editor` on `<number>-compute@developer.gserviceaccount.com`. A FAIL with the account absent at setup's end but present later records U1's answer, and the removal moves to that step.
- **Check 1531 (K1, U2):** on the sandbox Bitbucket repository whose catalog entry has `context: .`: `fugaro image build <entry>`. PASS: the progress line moves, the build succeeds, the context read takes under a fifth of the old time, and the credentials service log shows no 429.
- **Check 1532 (B4, U3):** `fugaro run --repo <sandbox bitbucket repo> --title "Slug check" <brief>`, then `fugaro run --pr <N> <brief>` on its pull request. PASS: the branch is `fugaro/<run-id>--slug-check`, the pull request opens with its labels, and the follow-up pushes to the same branch.

## After-deploy steps

None. `fugaro update` deploys the credentials service and the runner image together, so the fences (B2) and the runner (B1) arrive in one update. An older runner still in flight pushes the bare branch, which the new fences accept.
