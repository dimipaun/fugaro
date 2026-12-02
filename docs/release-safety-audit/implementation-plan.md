# Release safety audit: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved: each needs the owner's explicit go.** The answers that shaped it: D3640 (the modules, item 6 declined), D3641 as amended (a post-tag canary only), D3642 (`--skip-rehearsal` kept and recorded), D3643 (`dimipaun/fugaro-rehearsal`), D3644 as amended (a held repository keeps its last published entry), D3645 (affected tests after a batch), D3646 as amended (pin `true` for a release, then delete), D3647 (all four `ee/` roots), D3648 (`runs show` gains status, not the recommendation), D3649 (a counts script).

## Conventions

- `CLAUDE.md` and the rules it loads: `.claude/rules/terraform.md` (TF1), `.claude/rules/credentials-service.md` (RF1–RF3), `.claude/rules/ee.md` (TF1). Targeted tests only: name them with `-run`.
- **Always:** tests before the commit; `gofmt -l .` prints nothing; `go vet` on the touched packages; `go test ./internal/cli/ -run Docs` when a document under `docs/`, `README.md`, `SECURITY.md`, `CONTRIBUTING.md` or `.claude/skills/` changes; `git add <paths>`, never `-A`; `perl -pi -e`, never `sed -i -E`.
- **Ask first:** any new dependency; any change of a wire shape's meaning (RS1's fields are additive: no version bump; UR1 adds no enum member); any change of what `fugaro update` asks.
- **Never:** edit `.github/workflows/` (TF2 stages under `docs/pending-workflows/`); a secret-shaped literal in a test or fixture; a live cloud action from a run (every test is hermetic: `internal/gcpfake`, fake `fugaro`, fake `gh`, `t.TempDir()`); pass `--total-timeout`; a confirmation prompt (the no-prompt policy); a wait with no bound.
- `internal/cli/init.go` is 8,136 lines: UR2, SP1 and RF2 each write it, so they sit in different levels.

## Global constraints and review focus

- The canary never touches the owner's installations: `scripts/belong.sh` refuses them before anything runs (CN1).
- A canary run that dies at bootstrap ends the wait as red within its bound; it never hangs (RS1 reads through `runview`, CN1 bounds the wait).
- An update with one refused repository still exits non-zero and names it; the published installation keeps that repository's last entry (UR3).
- A member on the previous CLI keeps its credentials-service address through release N (RF1 writes `true`), and a local config with the key still loads in release N+1 (RF2).
- `fugaro update` stays the whole upgrade: RF2's fold is inside it.
- **Trust boundary.** `scripts/release-canary.sh` refuses no session and launches a real, billable run in whatever `FUGARO_LIVE_GCP_PROJECT` names, guarded only by `belong.sh`'s names. That is accepted for a sandbox; CN1's test pins the guard.

## Slices and tasks

### Slice A: a released runner is proved on a sandbox (`release-canary`, `run-status`, `check50-by-id`)

#### SB0: the sandbox installation (owner-run)
- Acceptance: `fugaro-sandbox` holds a managed installation, this machine has its project config, and `dimipaun/fugaro-rehearsal` (the canary's) and `dimipaun/fugaro` (the pre-tag `go` build's) are enrolled with a model credential.
- Files: none. `docs/gcp-live-checklist.md` records Check 990 when it runs.
- Interfaces: produces the sandbox CN1 runs on.
- Tests: Check 990.
- Command: see Owner-run.
- Red step: none.
- Depends on: none.
- Commit: none.
- Reviewer tier: none.
- Owner-run, in the owner's terminal, with the released `fugaro`:
  ```sh
  fugaro setup --gcp-project fugaro-sandbox --name sandbox --location US --rigor startup --budget 20
  ```
  then, in a clone of `dimipaun/fugaro-rehearsal` with a `go.mod`, one Go file and its test, `/fugaro:setup` to write its `fugaro.yaml` (`timeouts.total: 20m`), and `fugaro project repos add --project sandbox` in that clone and in a clone of `dimipaun/fugaro`.

#### RS1: `runs show` prints the run's status and outcome
- Acceptance: `fugaro runs show RUN --json` carries `status` (as `runs ls` judges it, through `internal/runview`, so a run whose execution ended without a final record reads `infra_error`) and `outcome` (`ready`, `draft` and the rest; absent while the run is going); `schemas/runs-show.schema.json` declares both (additive); the human output prints one line with both; `scripts/testdata/runs-show-ready.json` is a sample the script fakes print, and a test checks its keys and types against the real output.
- Files: `schemas/runs-show.schema.json`, `scripts/testdata/runs-show-ready.json` (new), `internal/cli/runs_show.go`, `internal/cli/runs_show_test.go`, `website/content/cli-reference.md` (regenerated with `go run ./ee/clidoc`: the `--json` field list in the help changes).
- Interfaces: produces the fields CK1 and CN1 read.
- Tests: `TestRunsShowPrintsStatusAndOutcome` (new: running, halted, `ready`, and an execution that ended with no record), `TestRunsShowMatchesTheScriptFixture` (new).
- Command: `go test ./internal/cli/ -run 'TestRunsShow' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: the new tests fail on the missing fields.
- Depends on: none.
- Commit: `runs show: the run's status and outcome (D3648)`
- Reviewer tier: standard.

#### CK1: Check 50 waits on its run by id
- Acceptance: `scripts/live-checks/check50.sh` reads `fugaro runs show "$RUN_ID" --json` until `outcome` is set or `status` is terminal, within `CHECK50_RUN_TIMEOUT_SECONDS`; the listing is no longer read for the wait; its three `fugaro watch ${RUN_ID}` hints name `fugaro runs show <id>` and `fugaro logs <id>`.
- Files: `scripts/live-checks/check50.sh`, `scripts/live-checks/check50_test.sh`.
- Interfaces: consumes RS1's fields through `scripts/testdata/runs-show-ready.json`.
- Tests: `check50_test.sh` cases: a run the listing omits but `runs show` reports ended; an `infra_error` run; the hints.
- Command: `sh scripts/live-checks/check50_test.sh`
- Red step: the omitted-from-listing case times out on today's script.
- Depends on: RS1 (the fields it reads; a contract was weighed and gains nothing, see Parallel execution).
- Commit: `check 50: wait on the run by id, not the listing (D3648, R6)`
- Reviewer tier: standard.

#### CN1: the release canary
- Acceptance: `scripts/release-canary.sh vX.Y.Z` refuses an unset `FUGARO_LIVE_GCP_PROJECT` or one `belong.sh` names; downloads the tag's CLI archive for this machine with `gh release download`; runs that CLI's `fugaro update --gcp-project "$FUGARO_LIVE_GCP_PROJECT"`; writes a brief whose first line is `# Task: release canary vX.Y.Z` and launches `fugaro run --repo dimipaun/fugaro-rehearsal` with it (no `--total-timeout`); waits on `fugaro runs show <id> --json` for at most `CANARY_TIMEOUT_MINUTES` (default 45); exits 0 only on outcome `ready`, and otherwise prints one line naming the run and its status; closes the run's pull request and deletes its branch either way; refuses no session.
- Files: `scripts/release-canary.sh` (new), `scripts/release_canary_test.go` (new).
- Interfaces: consumes RS1's fields; produces the exit status CN2 reads.
- Tests: `TestCanaryRefusesTheOwnersInstallations`, `TestCanaryIsGreenOnlyOnAReadyRun`, `TestCanaryEndsOnABootstrapDeath`, `TestCanaryTimesOut`, `TestCanaryPassesNoTotalTimeout`, `TestCanaryClosesItsPullRequest` (new; fake `gh` and fake `fugaro`).
- Command: `go test ./scripts/ -run TestCanary -count=1`
- Red step: the tests fail before the script exists.
- Depends on: RS1 (the fields it reads).
- Commit: `release: a canary run of the released CLI on the sandbox (D3641, D3643)`
- Reviewer tier: standard.

#### CN2: every release runs the canary, and a skipped rehearsal says so
- Acceptance: `scripts/verify-release.sh vX.Y.Z` runs the canary after its image checks whenever `FUGARO_LIVE_GCP_PROJECT` is set, on the ordinary, `--at` and `--hotfix` paths alike, and a red canary makes it exit non-zero with one line: the run, and that a hotfix is due before `belong` upgrades; `release.sh --skip-rehearsal` appends "Unrehearsed: no pre-tag build." to the GitHub release's notes (`gh release edit`).
- Files: `scripts/verify-release.sh`, `scripts/release.sh`, `scripts/verify_release_test.go`, `scripts/release_test.go`, `scripts/release_hotfix_test.go`.
- Interfaces: calls CN1.
- Tests: `TestVerifyRunsTheCanary`, `TestVerifyFailsOnARedCanary`, `TestHotfixRunsTheCanary`, `TestSkipRehearsalMarksTheRelease` (new).
- Command: `go test ./scripts/ -run 'TestVerify|TestRelease|TestHotfix|TestSkipRehearsal' -count=1`
- Red step: the fake `fugaro` sees no `run` call from `verify-release.sh` today.
- Depends on: CN1 (the script it calls).
- Commit: `release: verify runs the canary, hotfixes included; a skipped rehearsal is on the release (D3641, D3642)`
- Reviewer tier: standard.

#### CN3: the release documents follow
- Acceptance: `docs/release.md` and `.claude/skills/new-release/SKILL.md` describe the canary, its red line and the "Unrehearsed" note; `scripts/agent-session.sh`'s header no longer claims the release refuses agents (R7).
- Files: `docs/release.md`, `.claude/skills/new-release/SKILL.md`, `scripts/agent-session.sh`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: CN2 (the documents describe it).
- Commit: `docs: the release canary (D3641)`
- Reviewer tier: opus (`.claude/**`).

### Slice B: one refused repository holds only itself (`update-per-repo`)

#### UR1: the loop holds a repository, not the project
- Acceptance: `internal/initflow` gains a held set on a stage's result and one helper `Hold(slug, reason string)`; a held repository's line shows the existing `needs you` state with its reason (no new `RepoState`, so `schemas/setup-events.schema.json` is unchanged); `blocker()` treats a result whose failures are all held repositories as no stop; every later stage receives the held set; the summary prints one line per held repository; the exit status stays non-zero; `stage.go`'s `pastStops` comment states the held-repository exception (D3644 as amended).
- Files: `internal/initflow/repos.go`, `internal/initflow/loop.go`, `internal/initflow/stage.go`, `internal/initflow/repos_loop_test.go`, `internal/initflow/loop_test.go`.
- Interfaces: produces `Hold` and the held set UR2 writes and UR4 reads.
- Tests: `TestHoldShowsNeedsYouWithTheReason`, `TestAHeldRepositoryDoesNotBlockLaterStages`, `TestAHeldRepositoryStillFailsTheUpdate` (new).
- Command: `go test ./internal/initflow/ -count=1`
- Red step: today `blocker()` blocks every later stage.
- Depends on: none.
- Commit: `initflow: a held repository blocks only itself (D3644)`
- Reviewer tier: standard.

#### UR2: the repository stage and the retirement walk hold, not fail
- Acceptance: a refusal in `planRepo` and `retireEnrolledRoots` (a wrong branch; a 403 listing jobs or executions) holds that repository with `Hold` and the walk goes on; the later per-repository stages (`checkout`, `unit`, `lift`, `layer`) skip a held repository; `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile` is rewritten so the held repository is still not built and another is (F13).
- Files: `internal/cli/init_repo_stage.go`, `internal/cli/init_retire.go`, `internal/cli/init.go`, `internal/cli/update_repo_blocked_test.go`, `internal/cli/init_retire_test.go`.
- Interfaces: consumes UR1's `Hold`.
- Tests: `TestRetireWalkGoesOnPastOneRepositorysError` (new), the rewritten `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile`, `TestWalkCoversACheckoutOnAnotherBranchButNotAnInvalidOne`.
- Command: `go test ./internal/cli/ -run 'TestRetireWalk|TestUpdateDoesNotBuildPast|TestWalkCovers|TestAnUpdateThatCouldNotLook' -count=1`
- Red step: the walk test stops at the first repository today.
- Depends on: UR1 (it records in the type UR1 adds, which only UR1's loop honours; the read refused a contract its provider waits on, and one holding the type would be most of UR1).
- Commit: `update: a refused repository is held, the others converge (D3644, R5)`
- Reviewer tier: standard.

#### UR4: the publishing stages carry a held repository's last entry
- Acceptance: the stages before `checkout` that publish what runs are admitted by (policy, rules, credentials service, version stamp) run past a held repository and write its last published entry unchanged; `accounts_add_converge_test.go`'s rule is amended for a held repository only, and a repository left for the user for any other reason still stops the publish.
- Files: `internal/cli/init_stages.go`, `internal/cli/init_policy_publish.go`, `internal/cli/accounts_add_converge_test.go`, `internal/cli/update_held_publish_test.go` (new).
- Interfaces: consumes UR1's held set.
- Tests: `TestAHeldRepositoryKeepsItsPublishedEntry` (new), `accounts_add_converge_test.go`.
- Command: `go test ./internal/cli/ -run 'TestAHeldRepositoryKeeps|TestAccountsAdd' -count=1`
- Red step: today the publishing stages are blocked behind the repository stage.
- Depends on: UR1 (the held set).
- Commit: `update: a held repository keeps its published entry (D3644)`
- Reviewer tier: opus (the policy a run is admitted by).

#### UR3: one refused, the others converge
- Acceptance: an update over three repositories, one whose job listing answers 403 (`internal/gcpfake`), brings the other two through every stage including the checkout rebuild, keeps the third's published entry, prints its line and exits non-zero.
- Files: `internal/cli/update_one_repo_refused_test.go` (new).
- Interfaces: the end-to-end test of UR1, UR2 and UR4.
- Tests: `TestUpdateConvergesTheOthersPastOneRefusedRepository`.
- Command: `go test ./internal/cli/ -run TestUpdateConvergesTheOthersPastOneRefusedRepository -count=1`
- Red step: on today's `main` the two good repositories are never rebuilt.
- Depends on: UR1, UR2, UR4 (it tests them together).
- Commit: `update: one refused repository, the others converge (D3644)`
- Reviewer tier: standard.

### Slice C: test hygiene (`errortext-nil`)

#### ET1: `ErrorText(nil)` is `""`
- Acceptance: `ErrorText(nil)` returns `""`; nothing else changes.
- Files: `internal/cli/safetext.go`, `internal/cli/safetext_test.go`.
- Tests: `TestErrorTextOfNilIsEmpty` (new).
- Command: `go test ./internal/cli/ -run TestErrorText -count=1`
- Red step: the new test panics today.
- Depends on: none.
- Commit: `cli: ErrorText(nil) is empty, so a test that wanted a refusal fails instead of panicking (R1)`
- Reviewer tier: standard.

### Slice D: the `ee/` Terraform roots in CI (`ee-terraform-ci`)

#### TF1: the four `ee/` roots validate
- Acceptance: `terraform fmt -check -recursive ee` passes; `terraform init -backend=false -lockfile=readonly && terraform validate` passes in each of `ee/identitysvc/terraform`, `ee/identitysvc/rootkey/terraform` (which gains its `.terraform.lock.hcl`), `ee/keyservice/terraform/keyring` and `ee/keyservice/terraform/services` (U5); `go test -tags terraform ./ee/keyservice/...` passes.
- Files: `ee/identitysvc/rootkey/terraform/.terraform.lock.hcl` (new), the `*.tf` files a failure names in those roots, `ee/keyservice/terraform/infra_test.go`.
- Tests: the four validates, and the tagged suite.
- Command: `for r in ee/identitysvc/terraform ee/identitysvc/rootkey/terraform ee/keyservice/terraform/keyring ee/keyservice/terraform/services; do (cd $r && terraform init -backend=false -input=false -lockfile=readonly >/dev/null && terraform validate) || exit 1; done && go test -tags terraform ./ee/keyservice/... -count=1`
- Red step: the command fails on the rootkey root's missing lock file.
- Depends on: none.
- Commit: `ee terraform: every root validates (D3647)`
- Reviewer tier: opus (IAM).

#### TF2: the staged `ci.yml` change validates the `ee/` roots
- Acceptance: `docs/pending-workflows/README.md`'s `ci.yml` section replaces the S3.5 draft with the change for all four roots (`terraform fmt -check -recursive ee`, the init and validate loop with `-lockfile=readonly`, `./ee/keyservice/...` on the tagged `go test`), as text in the section like the draft it replaces, not a staged whole file (F29); `docs_keyservice_terraform_ci_test.go` pins it; `CONTRIBUTING.md`'s line about a staged `docs/pending-workflows/ci.yml` is corrected (R7).
- Files: `docs/pending-workflows/README.md`, `internal/cli/docs_keyservice_terraform_ci_test.go`, `CONTRIBUTING.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: the pinning test fails once the section names four roots.
- Depends on: none.
- Commit: `ci: stage the ee Terraform roots' validation (D3647)`
- Reviewer tier: opus (a CI change).
- Owner-run, after TF1 and TF2 merge: apply the section's change to `.github/workflows/ci.yml`, commit, push, then `gh workflow run ci --ref main -f full=true`.

### Slice E: a landed batch is tested before the next (`batch-landing`)

#### LB1: the batch check
- Acceptance: `scripts/batch-check.sh --base <sha>` runs `scripts/docs-census.sh`, then `go test -timeout 40m` over `go run ./scripts/ci-affected --base <sha>`'s packages (the whole tree when it prints nothing) in a worktree of `origin/main`, and exits non-zero naming the failing tests; it refuses no session, so an agent's batch can run it; `land-prs.sh` records the base before its first merge and calls it after the last; `CONTRIBUTING.md` says to run it after any batch, `land-prs.sh` or not.
- Files: `scripts/batch-check.sh` (new), `scripts/batch_check_test.go` (new), `scripts/land-prs.sh`, `scripts/land_prs_test.go`, `CONTRIBUTING.md`.
- Tests: `TestBatchCheckRunsTheAffectedPackages`, `TestBatchCheckFailsOnARedPackage`, `TestBatchCheckRunsEverythingWhenNothingIsSelected`, `TestLandPRsRunsTheBatchCheck` (new).
- Command: `go test ./scripts/ -run 'TestBatchCheck|TestLandPRs' -count=1`
- Red step: `land-prs.sh` calls only the census today.
- Depends on: TF2 (one file: `CONTRIBUTING.md`).
- Commit: `scripts: batch-check tests a batch's affected packages before the next batch (D3645)`
- Reviewer tier: standard.
- After merge: the owner's `nightmode` skill (outside the repository) runs `scripts/batch-check.sh` after each batch.

### Slice F: `credentials_service_ready` goes in two releases (`drop-ready-flag`)

#### RF1: release N, nothing reads the record and every writer writes `true`
- Acceptance: `infra.CredentialsServiceServes` and `CredentialsServiceAddress` ignore `ready` (signatures kept for now): a cascade, api-key or oauth repository is served whenever the service is installed, vertex unchanged; `recordCredentialsServiceReady` and `backfillCredentialsServiceReady` write `true` and keep writing `ProviderKeysServed` and `StageAccountServed` as today; the settings row says the record is pinned; before writing code the run confirms O1 and stops to report if an installation still mounts a model key for a `cascade` repository.
- Files: `internal/infra/spec.go`, `internal/infra/spec_test.go`, `internal/cli/init_credentials.go`, `internal/cli/init_credentials_test.go`, `internal/settings/registry.go`.
- Tests: `TestCredentialsServiceServesWhenInstalled` (new), `TestTheReadyRecordIsAlwaysWrittenTrue` (new), the existing serve and address tests updated.
- Command: `go test ./internal/infra/ -run TestCredentialsService -count=1 && go test ./internal/cli/ -run 'CredentialsService|ReadyRecord' -count=1`
- Red step: the new tests fail while a false record still turns the service off.
- Depends on: none.
- Commit: `credentials service: served whenever installed; the ready record is pinned true (D3646)`
- Reviewer tier: opus (IAM and credentials).
- Release notes, `### For operators`: run `fugaro update`.

#### RF2: release N+1, the field and the key are gone
- Acceptance: launched only after the release carrying RF1 is tagged. The `ready` parameter, the field `localcfg.Repo.CredentialsServiceReady`, `Repo.CredentialsServiceOn()` and the settings row are deleted with every caller (`budget_stops.go`, `launch_identity.go`, `run.go`, `validate.go`, `image.go`, `doctor_brokering.go`, `project_status.go`, `projectjobs.go` and the rest a `git grep` finds); the strict decode folds `credentials_service_ready` out first and `MergeShared` ignores it; a config with the key loads and `fugaro update` rewrites it without it; `schemas/settings.schema.json`, `writer_gaps.golden` and `check96.sh` follow. A signature change compiles only whole, so this task is over the five-file guideline.
- Files: `internal/infra/spec.go`, `internal/infra/projectjobs.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/localcfg_test.go`, `internal/settings/registry.go`, `internal/cli/init.go`, `internal/cli/init_credentials.go`, `internal/cli/init_firebase.go`, `internal/cli/budget_stops.go`, `internal/cli/launch_identity.go`, `internal/cli/run.go`, `internal/cli/validate.go`, `internal/cli/image.go`, `internal/cli/doctor_brokering.go`, `internal/cli/project_status.go`, their tests, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`, `scripts/live-checks/check96.sh`, `scripts/live-checks/check96_test.sh`.
- Tests: `TestALegacyReadyKeyIsFoldedOut` (new), `TestWriterConformance`, `check96_test.sh`.
- Command: `go build ./... && go test ./internal/localcfg/ ./internal/infra/ -count=1 && go test ./internal/cli/ -run 'TestWriterConformance|CredentialsService|TestALegacyReadyKey' -count=1 && sh scripts/live-checks/check96_test.sh`
- Red step: loading the legacy config fails on `KnownFields` once the field is gone.
- Depends on: RF1 (and the release that carries it, so members have the pinned writer); SP1 (one file: `internal/cli/init.go`).
- Commit: `local config: credentials_service_ready is gone; an old file's key is folded out (D3646)`
- Reviewer tier: opus (credentials).
- Release notes, `### For operators`: run `fugaro update`.

#### RF3: the documents follow
- Acceptance: every document that states the record's current behaviour no longer does (history in reconciliations stays); the Docs tests pass.
- Files: the current-behaviour documents among those `git grep -l credentials_service_ready -- '*.md'` lists, `SECURITY.md` and `docs/credentials-service/` expected among them.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: RF2 (the documents describe the result).
- Commit: `docs: the credentials service has no ready record (D3646)`
- Reviewer tier: opus (`SECURITY.md`).

### Slice G: `init.go` by engine (`init-split`)

#### SP1: split `init.go`
- Acceptance: `internal/cli/init.go` keeps the command and its options; the run harness (`runStages`, `runInit`, the locks) moves to `init_run.go`, the installation engine (`prepare`, `install`, `installRoot` and their helpers) to `init_install.go`, the repository engine (`runInitRepo`, `repoEngine`, the `gate*` checks, `planRepo`) to `init_repo_engine.go`; every moved function is byte-identical (`git diff --color-moved=dimmed-zebra` shows only moves).
- Files: `internal/cli/init.go`, `internal/cli/init_run.go` (new), `internal/cli/init_install.go` (new), `internal/cli/init_repo_engine.go` (new).
- Tests: build and vet; the moved code keeps its tests.
- Command: `go build ./... && go vet ./internal/cli/ && go test ./internal/cli/ -run 'TestInit|TestUpdateConverges' -count=1`
- Red step: none (a move).
- Depends on: UR3 (one file: `internal/cli/init.go`, after the per-repository stop). Launch it only while no open pull request touches `init.go` (R3).
- Commit: `cli: init.go split by engine, moves only (R3)`
- Reviewer tier: standard.

### Slice H: status counts (`status-counts`)

#### ST1: the counts script
- Acceptance: `scripts/status-counts.sh` runs `fugaro plan status --json` and prints `<folder> merged/total` for each graphed plan, the merged count marked a lower bound (F30); `--diff docs/status.md` prints each row whose total differs or whose Merged cell is below that bound (R9); it writes nothing.
- Files: `scripts/status-counts.sh` (new), `scripts/status_counts_test.go` (new).
- Tests: `TestStatusCountsPrintsEachGraphedPlan`, `TestStatusCountsDiffNamesADriftedRow`, `TestStatusCountsDoesNotFlagAHigherMergedCount` (new; fake `fugaro`).
- Command: `go test ./scripts/ -run TestStatusCounts -count=1`
- Red step: the tests fail before the script exists.
- Depends on: none.
- Commit: `scripts: status-counts prints each graphed plan's merged/total (D3649)`
- Reviewer tier: standard.
- After merge: the status sweep runs it; `docs/status.md`'s rules comment names it at the next sweep.

## Considered and declined

- Spec item 6 (unset `CLAUDECODE` once): `TestMain` already does it (F9, R2).
- A pre-tag run of the commit: needs signed sandbox images and a version-stamped CLI (F24); D3641 as amended.
- A hermetic runner-bootstrap e2e in CI: offered twice with D3641, not chosen.
- Fixed shards after a batch (spec item 5's minimum): D3645 runs the affected packages instead.
- Polling `result.json` for Check 50: D3648 chose `runs show`.
- A new `failed` repository state: D3644 as amended reuses `needs you`.
- Changing the plugin's `landing` skill for LB1: it never merges, so it has no batch to check.

## Parallel execution

### The dependencies broken and kept

The contract-first pass is on (`planning.decoupling` true; rigor `pro`). Three edges carry only an interface and were weighed:

- CK1 → RS1 and CN1 → RS1: both need only the document's shape. A contract C-RS was drafted; the graph read reported no gain (the critical path is the update chain), so it was undone and RS1 carries the schema and the scripts' fixture.
- UR2 → UR1: UR2 needs only `Hold`. The read refused a contract its provider waits on, and one that holds the type and the helper would be most of UR1, so the edge stays. UR4 → UR1 likewise.

Kept for behaviour or one file:

- CN2 → CN1, CN3 → CN2: it calls the script; the documents describe it.
- UR3 → UR1, UR2, UR4: the end-to-end test of all three.
- RF2 → RF1: the release carrying the pinned writer must ship first. RF3 → RF2: the documents describe the result.
- LB1 → TF2, SP1 → UR3, RF2 → SP1: one file each (`CONTRIBUTING.md`, `internal/cli/init.go`).

### Levels

| Level | Tasks |
| --- | --- |
| 0 | SB0 (owner), RS1, UR1, ET1, TF1, TF2, RF1, ST1 |
| 1 | CK1, CN1, UR2, UR4, LB1 |
| 2 | CN2, UR3 |
| 3 | CN3, SP1 |
| 4 | RF2 (after the release carrying RF1) |
| 5 | RF3 |

Critical path, as the read reports it: UR1 → UR2 → UR3 → SP1 → RF2 → RF3. It is sequential because `init.go` takes one writer per level, and RF2 also waits on a release.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/initflow/stage.go`, `internal/initflow/repos.go` | UR1 (0) |
| `internal/cli/init.go` | UR2 (1), SP1 (3), RF2 (4) |
| `internal/cli/init_credentials.go`, `internal/infra/spec.go`, `internal/settings/registry.go` | RF1 (0), RF2 (4) |
| `CONTRIBUTING.md` | TF2 (0), LB1 (1) |
| `scripts/release_test.go`, `scripts/verify_release_test.go` | CN2 (2) |
| `docs/release.md` | CN3 (3) |
| `schemas/runs-show.schema.json`, `scripts/testdata/runs-show-ready.json` | RS1 (0) |

No level holds two writers of one file. No contract is planned, so no contract change is anticipated.

## Estimate

`fugaro plan graph --plan docs/release-safety-audit/implementation-plan.md` (fugaro 0.32.1) reads the graph with no refusal and prints no estimate line. Any estimate is informational and reserves no budget.

## Checks

- **Check 990** (owner-run): after SB0, RS1 and CN1 merge, `FUGARO_LIVE_GCP_PROJECT=fugaro-sandbox scripts/release-canary.sh v0.32.1` from a clean checkout of `main` exits 0, its run ended `ready`, and its pull request on `dimipaun/fugaro-rehearsal` is closed. Checks 991–999 are reserved.
- Check 50 is rerun by the owner once CK1 merges; it keeps its number.

## After-deploy steps

- RF1's and RF2's releases: `### For operators` is "run `fugaro update`".
- TF2: the owner's copy-in (above).
