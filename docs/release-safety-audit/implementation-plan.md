# Release safety audit: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved: each needs the owner's explicit go.** The answers that shaped it: D3640 (nine modules, item 6 declined), D3641 (a full rehearsal: base, update, `go`, run), D3642 (`--skip-rehearsal` kept and recorded), D3643 (`dimipaun/fugaro-rehearsal`), D3644 (per-repository stop), D3645 (affected tests after a batch), D3646 (delete the flag, fold the key), D3647 (all four `ee/` roots), D3648 (`runs show` gains status, not the recommendation), D3649 (a counts script).

## Conventions

- `CLAUDE.md` and the rules it loads: `.claude/rules/terraform.md` (TF1), `.claude/rules/credentials-service.md` (RF1–RF3), `.claude/rules/ee.md` (TF1). Targeted tests only: name them with `-run`.
- **Always:** tests before the commit; `gofmt -l .` prints nothing; `go vet` on the touched packages; `go test ./internal/cli/ -run Docs` when a document under `docs/`, `README.md`, `SECURITY.md` or `CONTRIBUTING.md` changes; `git add <paths>`, never `-A`; `perl -pi -e`, never `sed -i -E`.
- **Ask first:** any new dependency; any change of a `--json` field's meaning (D3648's fields are additive: no version bump); any change of what `fugaro update` asks.
- **Never:** edit `.github/workflows/` (TF2 stages under `docs/pending-workflows/`); a secret-shaped literal in a test or fixture; a live cloud action from a run (every test is hermetic: `internal/gcpfake`, fake `fugaro`, `t.TempDir()`); pass `--total-timeout`; a confirmation prompt (the no-prompt policy).
- `internal/cli/init.go` is 8,136 lines: UR2, RF1 and SP1 each write it, so they sit in different levels.

## Global constraints and review focus

- A rehearsal that is green must mean a run of **this commit's** runner ended `ready` in `fugaro-sandbox`: RR1's test asserts the base built from the checkout is the one `update --base-image` records, and RR2's asserts green needs outcome `ready`.
- The rehearsal never touches the owner's installations: `scripts/belong.sh` stays the guard (RR1 keeps its tests).
- An update with one refused repository still exits non-zero and names it; it is not silent (UR3).
- A local config written by the previous release, with `credentials_service_ready: false` in it, loads and converges, and the invoker grant comes back (RF2).
- `fugaro update` stays the whole upgrade: RF2's migration is inside it.

## Slices and tasks

### Slice A: the rehearsal runs the commit (`rehearsal-run`, `run-status`, `check50-by-id`)

#### SB0: the sandbox installation (owner-run)
- Acceptance: `fugaro-sandbox` has an installation, this machine has its project config, and `dimipaun/fugaro-rehearsal` is onboarded with a model credential.
- Files: none (`docs/gcp-live-checklist.md` records Check 990 when it runs).
- Interfaces: produces the sandbox RR1 and RR2 run against.
- Tests: Check 990, step 1.
- Command: see Owner-run.
- Red step: none.
- Depends on: none.
- Commit: none.
- Reviewer tier: none.
- Owner-run, in the owner's terminal:
  ```sh
  fugaro setup --gcp-project fugaro-sandbox --name sandbox --location US --rigor startup --budget 20
  ```
  then, in a clone of `dimipaun/fugaro-rehearsal`, the `setup` skill (`/fugaro:setup`) to write its `fugaro.yaml` with `timeouts.total` at 20m, and `fugaro repos add` for it.

#### RS1: `runs show` prints the run's status and outcome
- Acceptance: `fugaro runs show RUN --json` carries two new fields read from the run record, `status` (the run's status word, as `runs ls` prints it) and `outcome` (what the runner wrote, e.g. `ready`, `draft`; absent while the run is going), for a running, a halted and a finished run; `schemas/runs-show.schema.json` declares them (additive: no version bump); the human output prints one line with both; `scripts/testdata/runs-show-ready.json` is a sample document the script fakes print, and a test checks it against the real output so the fakes cannot drift.
- Files: `schemas/runs-show.schema.json`, `scripts/testdata/runs-show-ready.json` (new), `internal/cli/runs_show.go`, `internal/cli/runs_show_test.go`, `website/content/cli-reference.md` (regenerated with `go run ./ee/clidoc`).
- Interfaces: produces the fields CK1 and RR2 read.
- Tests: `TestRunsShowPrintsStatusAndOutcome` (new) over a running, a halted and a `ready` run; `TestRunsShowMatchesTheScriptFixture` (new).
- Command: `go test ./internal/cli/ -run 'TestRunsShow|TestWebsiteCLIReference' -count=1`
- Red step: the new tests fail on the missing fields.
- Depends on: none.
- Commit: `runs show: the run's status and outcome (D3648)`
- Reviewer tier: standard.

#### CK1: Check 50 waits on its run by id
- Acceptance: `scripts/live-checks/check50.sh` reads `fugaro runs show "$RUN_ID" --json` until `outcome` is set (the listing is no longer read for the wait); its timeout hint names `fugaro runs show <id>` and `fugaro logs <id>`, never `fugaro watch <id>`.
- Files: `scripts/live-checks/check50.sh`, `scripts/live-checks/check50_test.sh`.
- Interfaces: consumes RS1's fields through `scripts/testdata/runs-show-ready.json`.
- Tests: `check50_test.sh` cases: a run the listing omits but `runs show` reports ended; the hint text.
- Command: `sh scripts/live-checks/check50_test.sh`
- Red step: the omitted-from-listing case times out on today's script.
- Depends on: RS1 (the fields it reads).
- Commit: `check 50: wait on the run by id, not the listing (D3648, R6)`
- Reviewer tier: standard.

#### RR1: the rehearsal builds the base from the commit and brings the sandbox to it
- Acceptance: `scripts/release-rehearsal.sh run <sha>` builds the base image from the checkout (`images/build-base.sh base`), pushes it to the sandbox's registry, runs the commit's CLI `fugaro update --gcp-project "$FUGARO_LIVE_GCP_PROJECT" --base-image base=<that ref>`, then builds `go` on that base as today; the record names the base digest; `belong.sh` still refuses the owner's installations before anything is built.
- Files: `scripts/release-rehearsal.sh`, `scripts/release_rehearsal_test.go`, `docs/release.md`.
- Interfaces: produces the record fields RR2 extends.
- Tests: `TestRehearsalBuildsTheBaseFromTheCommit`, `TestRehearsalUpdatesTheSandboxToThatBase` (new, fake `docker` and fake `fugaro`), the existing guard tests.
- Command: `go test ./scripts/ -run 'TestRehearsal|TestRelease' -count=1`
- Red step: the new tests fail: today's script calls neither `build-base.sh` nor `update`.
- Depends on: none.
- Commit: `release rehearsal: build the base from the commit and update the sandbox to it (D3641)`
- Reviewer tier: standard.

#### RR2: the rehearsal launches one tiny run and requires `ready`
- Acceptance: after RR1's build, `run` launches `fugaro run --repo dimipaun/fugaro-rehearsal` with `scripts/rehearsal/brief.md` (no `--total-timeout`), waits on `fugaro runs show <id> --json`, and writes `verdict=green` only for outcome `ready`; the record names the run id; `check` refuses a record without a run.
- Files: `scripts/release-rehearsal.sh`, `scripts/release_rehearsal_test.go`, `scripts/rehearsal/brief.md` (new), `docs/release.md`.
- Interfaces: consumes RS1's fields (through `scripts/testdata/runs-show-ready.json`) and RR1's record.
- Tests: `TestRehearsalIsGreenOnlyOnAReadyRun`, `TestRehearsalRefusesARecordWithoutARun`, `TestRehearsalPassesNoTotalTimeout` (new).
- Command: `go test ./scripts/ -run 'TestRehearsal|TestRelease' -count=1`
- Red step: a fake run that ends `draft` still gives green on RR1's script.
- Depends on: RR1 (one change split in two: the same script and record), RS1 (the fields it reads).
- Commit: `release rehearsal: one run of the commit must end ready (D3641, D3643)`
- Reviewer tier: standard.

#### RR3: a skipped rehearsal is recorded loudly
- Acceptance: `release.sh --skip-rehearsal` appends "Unrehearsed: no sandbox run before this tag." to the GitHub release's notes (`gh release edit`) once the release exists; `scripts/verify-release.sh vX.Y.Z` warns in one line when the tag's commit has no green rehearsal record on this machine; `scripts/agent-session.sh`'s stale header is corrected (R7).
- Files: `scripts/release.sh`, `scripts/verify-release.sh`, `scripts/release_test.go`, `scripts/verify_release_test.go`, `scripts/agent-session.sh`.
- Interfaces: reads RR2's record.
- Tests: `TestSkipRehearsalMarksTheRelease`, `TestVerifyWarnsOnAnUnrehearsedTag` (new).
- Command: `go test ./scripts/ -run 'TestRelease|TestVerify|TestSkipRehearsal' -count=1`
- Red step: the fake `gh` sees no `release edit` call today.
- Depends on: RR2 (the record must say whether a run was rehearsed).
- Commit: `release: a skipped rehearsal says so on the release (D3642)`
- Reviewer tier: standard.

### Slice B: one refused repository holds only itself (`update-per-repo`)

#### UR1: the loop holds a repository, not the project
- Acceptance: `internal/initflow/repos.go` gains `RepoFailed` (a `RepoState`) and a held set on a stage's result, with one helper `Hold(slug, reason string)`; `blocker()` treats a result whose failures are all held repositories as no stop; every later stage receives the held set; the summary prints one line per held repository with its reason; the exit status stays non-zero.
- Files: `internal/initflow/repos.go`, `internal/initflow/repos_test.go`, `internal/initflow/loop.go`, `internal/initflow/stage.go`, `internal/initflow/loop_test.go`.
- Interfaces: produces `Hold` and the held set UR2 writes.
- Tests: `TestHoldRecordsAFailedRepository`, `TestAHeldRepositoryDoesNotBlockLaterStages`, `TestAHeldRepositoryStillFailsTheUpdate` (new).
- Command: `go test ./internal/initflow/ -count=1`
- Red step: today `blocker()` blocks every later stage.
- Depends on: none.
- Commit: `initflow: a held repository blocks only itself (D3644)`
- Reviewer tier: standard.

#### UR2: the repository stage and the retirement walk hold, not fail
- Acceptance: a refusal in `planRepo`, `readRetirements` and `retireEnrolledRoots` (a wrong branch, a 403 listing jobs or executions) holds that repository with `Hold` and the walk goes on to the next; the later per-repository stages (`checkout`, `unit`, `lift`, `layer`) skip a held repository; `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile` is rewritten so the held repository is still not built and another is (F13).
- Files: `internal/cli/init_repo_stage.go`, `internal/cli/init_retire.go`, `internal/cli/init.go`, `internal/cli/update_repo_blocked_test.go`, `internal/cli/init_retire_test.go`.
- Interfaces: consumes UR1's `Hold`.
- Tests: `TestRetireWalkGoesOnPastOneRepositorysError` (new), the rewritten `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile`, `TestAnUpdateThatCouldNotLookDoesNotRecordNothing`.
- Command: `go test ./internal/cli/ -run 'TestRetireWalk|TestUpdateDoesNotBuildPast|TestAnUpdateThatCouldNotLook|TestWalkCovers' -count=1`
- Red step: the walk test stops at the first repository today.
- Depends on: UR1 (it records in the type UR1 adds, which the loop UR1 changes honours).
- Commit: `update: a refused repository is held, the others converge (D3644, R5)`
- Reviewer tier: standard.

#### UR3: one refused, the others converge
- Acceptance: an update over three repositories, one whose job listing answers 403 (`internal/gcpfake`), brings the other two through every stage including the checkout rebuild, holds the third, prints its line and exits non-zero.
- Files: `internal/cli/update_one_repo_refused_test.go` (new).
- Interfaces: the end-to-end test of UR1 and UR2.
- Tests: `TestUpdateConvergesTheOthersPastOneRefusedRepository`.
- Command: `go test ./internal/cli/ -run TestUpdateConvergesTheOthersPastOneRefusedRepository -count=1`
- Red step: on today's `main` the two good repositories are never rebuilt.
- Depends on: UR1, UR2 (it tests both).
- Commit: `update: one refused repository, the others converge (D3644)`
- Reviewer tier: standard.

### Slice C: test hygiene (`errortext-nil`)

#### ET1: `ErrorText(nil)` is `""`
- Acceptance: `ErrorText(nil)` returns `""`; no other behaviour changes.
- Files: `internal/cli/safetext.go`, `internal/cli/safetext_test.go`.
- Tests: `TestErrorTextOfNilIsEmpty` (new).
- Command: `go test ./internal/cli/ -run TestErrorText -count=1`
- Red step: the new test panics today.
- Depends on: none.
- Commit: `cli: ErrorText(nil) is empty, so a test that wanted a refusal fails instead of panicking (R1)`
- Reviewer tier: standard.

### Slice D: the `ee/` Terraform roots in CI (`ee-terraform-ci`)

#### TF1: the four `ee/` roots validate
- Acceptance: `terraform fmt -check -recursive` and `terraform init -backend=false && terraform validate` pass in each of `ee/identitysvc/terraform`, `ee/identitysvc/rootkey/terraform`, `ee/keyservice/terraform/keyring` and `ee/keyservice/terraform/services` (U5); `go test -tags terraform ./ee/keyservice/...` passes.
- Files: the `*.tf` files a failure names in those four roots, and `ee/keyservice/terraform/infra_test.go`.
- Tests: the four validates, and the tagged suite.
- Command: `for r in ee/identitysvc/terraform ee/identitysvc/rootkey/terraform ee/keyservice/terraform/keyring ee/keyservice/terraform/services; do (cd $r && terraform init -backend=false -input=false >/dev/null && terraform validate) || exit 1; done && go test -tags terraform ./ee/keyservice/... -count=1`
- Red step: the command, run before the fix; if it already passes, the task is that command recorded in the pull request.
- Depends on: none.
- Commit: `ee terraform: every root validates (D3647)`
- Reviewer tier: opus (IAM).

#### TF2: the staged `ci.yml` validates the `ee/` roots
- Acceptance: `docs/pending-workflows/ci.yml` (new) is `.github/workflows/ci.yml` plus `terraform fmt -check -recursive ee`, a loop of init and validate over the four roots, and `./ee/keyservice/...` on the tagged `go test`; the README's `ci.yml` section says it is pending and replaces the S3.5 draft; `docs_keyservice_terraform_ci_test.go` pins the staged state; `CONTRIBUTING.md`'s stale line is corrected (R7).
- Files: `docs/pending-workflows/ci.yml` (new), `docs/pending-workflows/README.md`, `internal/cli/docs_keyservice_terraform_ci_test.go`, `CONTRIBUTING.md`.
- Tests: `go test ./internal/cli/ -run 'Docs' -count=1`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: the pinning test fails once the README names the staged file.
- Depends on: none.
- Commit: `ci: stage the ee Terraform roots' validation (D3647)`
- Reviewer tier: opus (a CI file).
- Owner-run, after TF1 and TF2 merge: `cp docs/pending-workflows/ci.yml .github/workflows/ci.yml && git rm docs/pending-workflows/ci.yml`, commit, push, then `gh workflow run ci --ref main -f full=true`.

### Slice E: a landed batch is tested before the next (`batch-landing`)

#### LB1: the batch check
- Acceptance: `scripts/batch-check.sh --base <sha>` runs the census, then `go test` over `go run ./scripts/ci-affected --base <sha>`'s packages (the whole tree when it prints nothing) in a worktree of `origin/main`, and exits non-zero naming the failing tests; it refuses no session; `land-prs.sh` records the base before its first merge and calls it after the last.
- Files: `scripts/batch-check.sh` (new), `scripts/batch_check_test.go` (new), `scripts/land-prs.sh`, `scripts/land_prs_test.go`, `CONTRIBUTING.md`.
- Tests: `TestBatchCheckRunsTheAffectedPackages`, `TestBatchCheckFailsOnARedPackage`, `TestLandPRsRunsTheBatchCheck` (new).
- Command: `go test ./scripts/ -run 'TestBatchCheck|TestLandPRs' -count=1`
- Red step: `land-prs.sh` calls only the census today.
- Depends on: TF2 (one file: `CONTRIBUTING.md`).
- Commit: `land-prs: test the batch's affected packages before the next batch (D3645)`
- Reviewer tier: standard.
- After merge: the owner's `nightmode` skill (outside the repository) names `scripts/batch-check.sh` after each batch.

### Slice F: `credentials_service_ready` is gone (`drop-ready-flag`)

#### RF1: nothing reads or writes the record
- Acceptance: `infra.CredentialsServiceServes` and `CredentialsServiceAddress` take no `ready`; the service serves a cascade, api-key or oauth repository whenever installed (vertex unchanged); `recordCredentialsServiceReady` and `backfillCredentialsServiceReady` are deleted, and so are their callers; the struct field stays, unread, for RF2.
- Files: `internal/infra/spec.go`, `internal/infra/projectjobs.go`, `internal/cli/init_credentials.go`, `internal/cli/init.go`, `internal/cli/init_firebase.go`, and the reader call sites (`run.go`, `validate.go`, `image.go`, `doctor_brokering.go`, `project_status.go`, `update_in_flight.go`) with their tests. A signature change compiles only whole, so it is one task over the five-file guideline.
- Tests: `TestCredentialsServiceServesWhenInstalled` (new, `internal/infra`), the existing serve and address tests updated.
- Command: `go build ./... && go test ./internal/infra/ -run 'TestCredentialsService' -count=1 && go test ./internal/cli/ -run 'CredentialsService' -count=1`
- Red step: the new test fails while a false record still turns the service off.
- Depends on: UR2 (one file: `internal/cli/init.go`).
- Commit: `credentials service: served whenever installed; the ready record is read nowhere (D3646)`
- Reviewer tier: opus (IAM and credentials).

#### RF2: the field and the key are gone
- Acceptance: `localcfg.Repo.CredentialsServiceReady` is deleted; the strict decode folds `credentials_service_ready` out first, and `MergeShared` ignores it; a config the previous release wrote with the key `false` loads, and `fugaro update` rewrites it without the key and the plan restores the invoker grant; `schemas/settings.schema.json`, `writer_gaps.golden` and `check96.sh` follow; the release notes' `### For operators` stays "run `fugaro update`".
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/localcfg_test.go`, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`, `scripts/live-checks/check96.sh`, `scripts/live-checks/check96_test.sh`.
- Tests: `TestALegacyReadyKeyIsFoldedOut`, `TestAnUpdateFromAFalseReadyRecordRestoresTheGrant` (new).
- Command: `go test ./internal/localcfg/ -count=1 && go test ./internal/cli/ -run 'TestAnUpdateFromAFalseReadyRecord|WriterGaps' -count=1 && sh scripts/live-checks/check96_test.sh`
- Red step: loading the legacy config fails on `KnownFields` once the field is gone.
- Depends on: RF1 (the readers must be gone before the field is).
- Commit: `local config: credentials_service_ready is gone; an old file's key is folded out (D3646)`
- Reviewer tier: opus (credentials).

#### RF3: the documents follow
- Acceptance: every document that states the record's current behaviour no longer does (history in reconciliations stays); the Docs tests pass.
- Files: the current-behaviour documents among the 17 that name it (`git grep -l credentials_service_ready -- '*.md'`), expected `SECURITY.md`, `docs/credentials-service/` and `docs/update-from-anywhere/` among them.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: RF2 (the documents describe the code as it then is).
- Commit: `docs: the credentials service has no ready record (D3646)`
- Reviewer tier: opus (`SECURITY.md`).

### Slice G: `init.go` by engine (`init-split`)

#### SP1: split `init.go`
- Acceptance: `internal/cli/init.go` keeps the command and its options; the run harness (`runStages`, `runInit`, the locks) moves to `init_run.go`, the installation engine (`prepare`, `install`, `installRoot` and their helpers) to `init_install.go`, the repository engine (`runInitRepo`, `repoEngine`, the `gate*` checks, `planRepo`) to `init_repo_engine.go`; every moved function is byte-identical (`git diff --color-moved=dimmed-zebra` shows only moves).
- Files: `internal/cli/init.go`, `internal/cli/init_run.go` (new), `internal/cli/init_install.go` (new), `internal/cli/init_repo_engine.go` (new).
- Tests: build and vet; the moved code is covered by its existing tests.
- Command: `go build ./... && go vet ./internal/cli/ && go test ./internal/cli/ -run 'TestInit|TestUpdateConverges' -count=1`
- Red step: none (a move).
- Depends on: UR3 and RF1 (one file: `internal/cli/init.go`). Launch it only while no open pull request touches `init.go` (R3).
- Commit: `cli: init.go split by engine, moves only (R3)`
- Reviewer tier: standard.

### Slice H: status counts (`status-counts`)

#### ST1: the counts script
- Acceptance: `scripts/status-counts.sh` runs `fugaro plan status --json`, prints `<folder> merged/total` for each graphed plan, and with `--diff docs/status.md` prints each row whose Merged cell disagrees; it writes nothing.
- Files: `scripts/status-counts.sh` (new), `scripts/status_counts_test.go` (new).
- Tests: `TestStatusCountsPrintsEachGraphedPlan`, `TestStatusCountsDiffNamesADriftedRow` (new, fake `fugaro`).
- Command: `go test ./scripts/ -run TestStatusCounts -count=1`
- Red step: the tests fail before the script exists.
- Depends on: none.
- Commit: `scripts: status-counts prints each graphed plan's merged/total (D3649)`
- Reviewer tier: standard.
- After merge: the status sweep runs it; `docs/status.md`'s rules comment names it at the next sweep.

## Considered and declined

- Spec item 6 (unset `CLAUDECODE` once): `TestMain` already does it (F9, R2).
- A hermetic runner-bootstrap e2e in CI: offered with D3641, not chosen.
- Fixed shards after a batch (spec item 5's minimum): D3645 runs the affected packages instead.
- Polling `result.json` for Check 50: D3648 chose `runs show`.

## Parallel execution

### The dependencies broken and kept

The contract-first pass is on (`planning.decoupling` true; rigor `pro`). Two edges were weighed and kept:

- CK1 → RS1 and RR2 → RS1: they need only the document's shape, and a contract C-RS was drafted for them; the graph read reported no gain (the critical path is the update and ready-flag chain, 5 tasks, weight 11, before and after), so the break was undone and RS1 carries the schema and the scripts' fixture itself.
- UR2 → UR1: UR2 needs only the type a held repository is recorded in. The read refused a contract its provider waits on, and a contract that holds the type and the helper would be most of UR1, so the edge stays.

Kept for behaviour or one file:

- RR2 → RR1: one change split in two (the same script and record).
- RR3 → RR2: it reads the record RR2 defines.
- UR3 → UR1, UR2: the end-to-end test of both.
- RF2 → RF1, RF3 → RF2: the field goes only after its readers, and the documents describe the result.
- LB1 → TF2, RF1 → UR2, SP1 → UR3, SP1 → RF1: one file each (`CONTRIBUTING.md`, `internal/cli/init.go`).

### Levels

| Level | Tasks |
| --- | --- |
| 0 | SB0 (owner), RS1, RR1, UR1, ET1, TF1, TF2, ST1 |
| 1 | CK1, RR2, UR2, LB1 |
| 2 | RR3, UR3, RF1 |
| 3 | RF2, SP1 |
| 4 | RF3 |

Critical path, as the read reports it: UR1 → UR2 → RF1 → RF2 → RF3 (5 tasks). It is sequential because `init.go` takes one writer per level and the field goes after its readers.

### Shared files

| File | Writers, by level |
| --- | --- |
| `scripts/release-rehearsal.sh`, `scripts/release_rehearsal_test.go`, `docs/release.md` | RR1 (0), RR2 (1) |
| `CONTRIBUTING.md` | TF2 (0), LB1 (1) |
| `internal/cli/init.go` | UR2 (1), RF1 (2), SP1 (3) |
| `internal/initflow/repos.go` | UR1 (0) |
| `scripts/testdata/runs-show-ready.json`, `schemas/runs-show.schema.json` | RS1 (0) |

No level holds two writers of one file. No contract is planned, so no contract change is anticipated.

## Estimate

`fugaro plan graph --plan docs/release-safety-audit/implementation-plan.md` (fugaro 0.32.1) reads the graph with no refusal and prints no estimate line: levels 5, critical path UR1 → UR2 → RF1 → RF2 → RF3. Any estimate is informational and reserves no budget.

## Checks

- **Check 990** (owner-run): after SB0, RR1, RR2 and RR3 merge, `FUGARO_LIVE_GCP_PROJECT=fugaro-sandbox scripts/release-rehearsal.sh run $(git rev-parse origin/main)` from a clean checkout of `main` ends green, the record names a run that ended `ready`, and `scripts/release-rehearsal.sh check $(git rev-parse origin/main)` passes. Checks 991–999 are reserved.
- Check 50 is rerun by the owner once CK1 merges; it keeps its number.

## After-deploy steps

- RF2's release: `### For operators` is "run `fugaro update`" (the fold and the grant are inside it).
- TF2: the owner's copy-in (above).
