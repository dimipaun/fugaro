# Release safety audit: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved: each needs the owner's explicit go.** The answers that shaped it: D3640 (the modules, item 6 declined), D3641 as amended (a post-tag canary only), D3642 (`--skip-rehearsal` kept and recorded), D3643 (`dimipaun/fugaro-rehearsal`), D3644 as amended (a held repository keeps its last published entry), D3645 (affected tests after a batch), D3646 as amended (pin `true` for a release, then delete), D3647 (all four `ee/` roots), D3648 (`runs show` gains status, not the recommendation), D3649 (a counts script).

## Conventions

- `CLAUDE.md` and the rules it loads: `.claude/rules/terraform.md` (TF1, TF2), `.claude/rules/credentials-service.md` (RF1, RF1d, RF2, RF3), `.claude/rules/ee.md` (TF1: a new file under `ee/` carries the licence notice, and `go test ./internal/eeboundary/` runs). Targeted tests only: name them with `-run`.
- **Always:** tests before the commit; `gofmt -l .` prints nothing; `go vet` on the touched packages; `go test ./internal/cli/ -run Docs` when a document under `docs/`, `README.md`, `SECURITY.md`, `CONTRIBUTING.md` or `.claude/` changes; `git add <paths>`, never `-A`; `perl -pi -e`, never `sed -i -E`.
- **Ask first:** any new dependency; any change of a wire shape's meaning (RS1's fields are additive: no version bump; UR1 adds no enum member); any change of what `fugaro update` asks.
- **Never:** edit `.github/workflows/` (TF2 stages under `docs/pending-workflows/`); a secret-shaped literal in a test or fixture; a live cloud action from a run (every test is hermetic: `internal/gcpfake`, fake `fugaro`, fake `gh`, `t.TempDir()`); pass `--total-timeout`; a confirmation prompt (the no-prompt policy); a wait with no bound.
- `internal/cli/init.go` is 8,137 lines: UR2, SP1 and RF2 each write it, so they sit in different levels.
- update-overhaul's UP3 (the stage graph, reverted in #4589) rewrites the gating UR1 changes and touches `init.go` like SP1: whichever lands second rebases on the other (F14).

## Global constraints and review focus

- The canary acts on the sandbox and nothing else: it names `--project` on every call, runs from a temporary directory (so no checkout selects a project or a branch), and refuses any project config whose `gcp_project` is not `fugaro-sandbox` (an allow-list, not `belong.sh`'s names) (CN1).
- The canary's `fugaro update` runs with no terminal (stdin closed, no `--json`: `--json` turns the managed gate's stand-in off, `internal/initflow` `NobodyIsAtTheSession`); the unit stage refuses a binary under the temporary directory (`unitMayNameThisBinary`). The plugin stage leaves the machine's plugin alone for a binary outside the stable install path (PL1, O3 as answered).
- A canary is green only if its update exited 0 and the sandbox's version stamp reads `vX.Y.Z` afterwards, so it can never pass on the previous release's runner (CN1).
- A canary run that dies at bootstrap ends the wait as red within its bound; it never hangs (RS1 reads through `runview`, CN1 bounds the wait).
- A release that is not canaried says so, on the release and in `verify-release.sh`'s output (CN2).
- An update with one refused repository still exits non-zero and names it; the published installation keeps that repository's last entry; holds exist only once every stage that must honour them does (UR2 is the last of the slice before its test).
- A member on the previous CLI keeps its credentials-service address through release N (RF1 writes `true`), and a local config with the key still loads in release N+1 (RF2).
- `fugaro update` stays the whole upgrade: RF2's fold is inside it.
- **Trust boundary.** `scripts/release-canary.sh` refuses no session and launches a real, billable run on the sandbox only. It checks the downloaded archive against the release's `checksums.txt`, which proves integrity, not provenance (O5). A forged green record in `$XDG_STATE_HOME/fugaro/release-canary/` skips a rerun; whoever can write it can edit the script, so that is accepted.

## Slices and tasks

### Slice A: a released runner is proved on a sandbox (`release-canary`, `run-status`, `check50-by-id`)

#### SB0: the sandbox installation (owner-run)
- Acceptance: `fugaro-sandbox` holds a managed installation, this machine has its project config `sandbox`, and `dimipaun/fugaro-rehearsal` is enrolled with a model credential.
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
  then, in a clone of `dimipaun/fugaro-rehearsal` (a `go.mod`, one Go file and its test), `/fugaro:setup` to write its `fugaro.yaml` with `project: sandbox` and `timeouts.total: 20m`, and `fugaro project repos add dimipaun/fugaro-rehearsal --project sandbox`; install the project's GitHub App on `dimipaun/fugaro-rehearsal` and give it a model credential as `/fugaro:setup` directs, then `fugaro doctor --project sandbox` must report nothing to fix. The pre-tag `go` build needs no enrolment of `dimipaun/fugaro`.

#### RS1: `runs show` prints the run's status, outcome and pull request
- Acceptance: `fugaro runs show RUN --json` carries `status` (as `runs ls` judges it, through `runview.Join` and the backend's execution, so a run whose execution ended without a final record reads `infra_error`), `outcome` (the record's `outcome`: `ready`, `draft`, `none`, `reviewed`, `artifacts`; absent while the run is going) and `pr` (the pull request number, when there is one); `schemas/runs-show.schema.json` declares them (additive); the human output prints one line with them; `scripts/testdata/runs-show-ready.json` is a sample the script fakes print, and a test checks its keys and types against the real output.
- Files: `schemas/runs-show.schema.json`, `scripts/testdata/runs-show-ready.json` (new), `internal/cli/runs_show.go`, `internal/cli/runs_show_test.go`, `website/content/cli-reference.md` (regenerated with `go run ./ee/clidoc`: the help's `--json` field list changes).
- Interfaces: produces the fields CK1 and CN1 read.
- Tests: `TestRunsShowPrintsStatusOutcomeAndPR` (new: running, halted, `ready`, and an execution that ended with no record), `TestRunsShowMatchesTheScriptFixture` (new).
- Command: `go test ./internal/cli/ -run 'TestRunsShow' -count=1 && go test ./ee/clidoc/ -count=1 && (cd website && npm run check)`
- Red step: the new tests fail on the missing fields.
- Depends on: none.
- Commit: `runs show: the run's status, outcome and pull request (D3648)`
- Reviewer tier: standard.

#### CK1: Check 50 waits on its run by id
- Acceptance: `scripts/live-checks/check50.sh` reads `fugaro runs show "$RUN_ID" --json` until `outcome` is set or `status` is terminal, within `CHECK50_RUN_TIMEOUT_SECONDS`; the listing is no longer read for the wait; its three `fugaro watch ${RUN_ID}` hints name `fugaro runs show <id>` and `fugaro logs <id>`.
- Files: `scripts/live-checks/check50.sh`, `scripts/live-checks/check50_test.sh`.
- Interfaces: consumes RS1's fields through `scripts/testdata/runs-show-ready.json`.
- Tests: `check50_test.sh` cases: a run the listing omits but `runs show` reports ended; an `infra_error` run; the hints.
- Command: `bash scripts/live-checks/check50_test.sh`
- Red step: the omitted-from-listing case times out on today's script.
- Depends on: RS1 (the fields it reads; a contract was weighed and gains nothing, see Parallel execution).
- Commit: `check 50: wait on the run by id, not the listing (D3648, R6)`
- Reviewer tier: standard.

#### PL1: `update` leaves the plugin alone for a binary outside the stable install path
- Acceptance: when the running binary is not one `unitMayNameThisBinary` admits (a downloaded copy under a temporary directory), the plugin stage skips with one line saying why and stops no run; for the installed binary it behaves as today (O3, the owner's answer of 2026-12-02).
- Files: `internal/cli/init_plugin_stage.go`, `internal/cli/init_plugin_stage_test.go`.
- Interfaces: produces the unattended update CN1 runs.
- Tests: `TestPluginStageSkipsForABinaryOutsideTheInstallPath`, `TestPluginStageStillRunsForTheInstalledBinary` (new).
- Command: `go test ./internal/cli/ -run 'TestPluginStage' -count=1`
- Red step: today a no-terminal update with a plugin a release behind stops at the plugin stage.
- Depends on: none.
- Commit: `update: the plugin stage leaves the machine's plugin alone for a binary outside the install path (O3)`
- Reviewer tier: opus (the plugin is an agent's instructions).

#### CN1: the release canary
- Acceptance: `scripts/release-canary.sh vX.Y.Z` refuses unless `FUGARO_CANARY_PROJECT` (default `sandbox`) names a project config whose `gcp_project` is `fugaro-sandbox`; works in a fresh temporary directory; downloads `fugaro_<ver>_<os>_<arch>.tar.gz` and `checksums.txt` with `gh release download vX.Y.Z -R dimipaun/fugaro` and refuses an archive whose sha256 is not listed; runs that CLI's `fugaro update --project "$FUGARO_CANARY_PROJECT" </dev/null` and is red unless it exits 0 and `fugaro doctor --project … --json` then reads the installation at `vX.Y.Z`; writes a brief whose first line is `# Task: release canary vX.Y.Z` and launches `fugaro run --project … --repo dimipaun/fugaro-rehearsal` with it (no `--total-timeout`); waits on `fugaro runs show <id> --project … --repo dimipaun/fugaro-rehearsal --json` for at most `CANARY_TIMEOUT_MINUTES` (default 45), and `fugaro cancel`s the run when the bound passes; exits 0 only on outcome `ready`, and otherwise prints one line naming the run and its status; closes the run's pull request (`pr` from `runs show`) with `gh pr close -R dimipaun/fugaro-rehearsal --delete-branch` either way; writes a per-tag record (`$XDG_STATE_HOME/fugaro/release-canary/vX.Y.Z`) that a later call reuses when green; refuses no session.
- Files: `scripts/release-canary.sh` (new), `scripts/release_canary_test.go` (new).
- Interfaces: consumes RS1's fields; produces the exit status and record CN2 reads.
- Tests: `TestCanaryRefusesAnyProjectButTheSandbox`, `TestCanaryNamesTheProjectOnEveryCall`, `TestCanaryUpdatesWithNoTerminalAndNoJSON`, `TestCanaryIsRedWhenTheUpdateFailsOrTheStampIsOld`, `TestCanaryCancelsATimedOutRun`, `TestCanaryRefusesAnArchiveNotInTheChecksums`, `TestCanaryIsGreenOnlyOnAReadyRun`, `TestCanaryEndsOnABootstrapDeath`, `TestCanaryTimesOut`, `TestCanaryPassesNoTotalTimeout`, `TestCanaryClosesItsPullRequest`, `TestCanaryReusesAGreenRecord` (new; fake `gh` and fake `fugaro`).
- Command: `go test ./scripts/ -run TestCanary -count=1`
- Red step: the tests fail before the script exists.
- Depends on: RS1 (the fields it reads); PL1 (without it every unattended update stops at the plugin stage).
- Commit: `release: a canary run of the released CLI on the sandbox (D3641, D3643)`
- Reviewer tier: standard.

#### CN2: every release runs the canary, and one that does not says so
- Acceptance: `scripts/verify-release.sh vX.Y.Z` runs the canary after its image checks on the ordinary, `--at` and `--hotfix` paths alike; a red canary makes it exit non-zero with one line: the run, and that a hotfix is due before `belong` upgrades; where no sandbox project config exists it prints one warning line and, once the tag's workflows are green and the GitHub release exists, appends "Uncanaried: no sandbox run." with `gh release edit`; where this machine holds no green rehearsal record for the tag's commit (a `--skip-rehearsal` or hotfix release) it warns "unrehearsed" in one line and appends "Unrehearsed: no pre-tag build." the same way; its header no longer calls it read-only.
- Files: `scripts/verify-release.sh`, `scripts/release.sh`, `scripts/verify_release_test.go`, `scripts/release_test.go`, `scripts/release_hotfix_test.go`.
- Interfaces: calls CN1.
- Tests: `TestVerifyRunsTheCanary`, `TestVerifyFailsOnARedCanary`, `TestVerifyMarksAnUncanariedRelease`, `TestHotfixRunsTheCanary`, `TestSkipRehearsalMarksTheRelease`, `TestVerifyWarnsUnrehearsed` (new).
- Command: `go test ./scripts/ -run 'TestVerify|TestRelease|TestHotfix|TestSkipRehearsal' -count=1`
- Red step: the fake `fugaro` sees no `run` call from `verify-release.sh` today.
- Depends on: CN1 (the script it calls); SB0 (until the sandbox exists every release would be marked uncanaried).
- Commit: `release: verify runs the canary, hotfixes included; an uncanaried or unrehearsed release says so (D3641, D3642)`
- Reviewer tier: standard.

#### CN3: the release documents follow
- Acceptance: `docs/release.md` and `.claude/skills/new-release/SKILL.md` describe the canary, its red line, the "Uncanaried" and "Unrehearsed" notes, and that verify is no longer read-only (a rerun reuses a green canary); `scripts/agent-session.sh`'s header no longer claims the release refuses agents (R7).
- Files: `docs/release.md`, `.claude/skills/new-release/SKILL.md`, `scripts/agent-session.sh`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: CN2 (the documents describe it).
- Commit: `docs: the release canary (D3641)`
- Reviewer tier: opus (`.claude/**`).

### Slice B: one refused repository holds only itself (`update-per-repo`)

Holds exist only once UR2 lands, and UR2 lands only after every stage that must honour a hold (UR4, UR5, UR6) is on `main`.

#### UR1: the loop holds a repository, not the project
- Acceptance: `internal/initflow` gains a held set on a stage's result and one helper `Hold(slug, reason string)`; a held repository's line shows the existing `needs you` state with its reason (no new `RepoState`, so `schemas/setup-events.schema.json` is unchanged); `blocker()` treats a result whose failures are all held repositories as no stop; every later stage reads the held set from its stage context (`Held()`, beside today's `PastStops`), so no stage adds a field to `initEngine`; the summary prints one line per held repository; the exit status stays non-zero; `stage.go`'s `pastStops` comment states the held-repository exception (D3644 as amended). Nothing produces a hold yet.
- Files: `internal/initflow/repos.go`, `internal/initflow/loop.go`, `internal/initflow/stage.go`, `internal/initflow/repos_loop_test.go`, `internal/initflow/loop_test.go`.
- Interfaces: produces `Hold` and the held set.
- Tests: `TestHoldShowsNeedsYouWithTheReason`, `TestAHeldRepositoryDoesNotBlockLaterStages`, `TestAHeldRepositoryStillFailsTheUpdate` (new).
- Command: `go test ./internal/initflow/ -count=1`
- Red step: today `blocker()` blocks every later stage.
- Depends on: none.
- Commit: `initflow: a held repository blocks only itself (D3644)`
- Reviewer tier: standard.

#### UR4: the policy node carries a held repository's last entry
- Acceptance: the policy stage (`init_policy_migrate.go`) and the image-map retirement (`repo_images_retire.go`), the two writers of per-repository entries in the policy node, run past a held repository and leave its entry and its image map unchanged; `accounts_add_converge_test.go`'s rule is amended for a held repository only, and a repository left for the user for any other reason still stops the publish; the held repository's line says this release's policy has not reached it (O4, the owner's answer of 2026-12-02). The rules stage and the version stamp are project-wide and hold no per-repository entry, and the credentials route is derived from the node, so they need no change.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/repo_images_retire.go`, `internal/cli/accounts_add_converge_test.go`, `internal/cli/update_held_publish_test.go` (new).
- Interfaces: consumes UR1's held set.
- Tests: `TestAHeldRepositoryKeepsItsPolicyEntry`, `TestAHeldRepositoryKeepsItsImageMap` (new), `accounts_add_converge_test.go`.
- Command: `go test ./internal/cli/ -run 'TestAHeldRepositoryKeeps|TestAccountsAdd' -count=1`
- Red step: a fabricated held set makes today's stages rewrite or drop the entry.
- Depends on: UR1 (the held set).
- Commit: `update: the policy node keeps a held repository's entry (D3644)`
- Reviewer tier: opus (the policy a run is admitted by).

#### UR6: the credentials service stage leaves a held repository as it was
- Acceptance: the credentials-service stage (`init_stages.go`) runs past a held repository and leaves its jobs' service records (`ProjectJobs`) as they were.
- Files: `internal/cli/init_stages.go`, `internal/cli/update_held_service_test.go` (new).
- Interfaces: consumes UR1's held set.
- Tests: `TestAHeldRepositoryKeepsItsServiceRecords` (new).
- Command: `go test ./internal/cli/ -run TestAHeldRepositoryKeepsItsServiceRecords -count=1`
- Red step: a fabricated held set makes today's stage rewrite the held repository's records.
- Depends on: UR1 (the held set).
- Commit: `update: the credentials service leaves a held repository as it was (D3644)`
- Reviewer tier: opus (the credentials service).

#### UR5: checkout and lift skip a held repository
- Acceptance: the per-repository loops of the checkout refresh (`init_checkout_upgrade.go`) and the lift (`update_lift.go`) skip a held repository and name it in their line; the others proceed.
- Files: `internal/cli/init_checkout_upgrade.go`, `internal/cli/update_lift.go`, `internal/cli/update_held_skip_test.go` (new).
- Interfaces: consumes UR1's held set.
- Tests: `TestCheckoutSkipsAHeldRepository`, `TestLiftSkipsAHeldRepository` (new).
- Command: `go test ./internal/cli/ -run 'TestCheckoutSkipsAHeld|TestLiftSkipsAHeld' -count=1`
- Red step: a fabricated held set is built and lifted today.
- Depends on: UR1 (the held set).
- Commit: `update: checkout and lift skip a held repository (D3644)`
- Reviewer tier: standard.

#### UR2: the repository stage and the retirement walk hold, not fail
- Acceptance: a refusal in `planRepo` and `retireEnrolledRoots` (a wrong branch; a 403 listing jobs or executions) holds that repository with `Hold` and the walk goes on; `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile` is rewritten so the held repository is still not built and another is (F13).
- Files: `internal/cli/init_repo_stage.go`, `internal/cli/init_retire.go`, `internal/cli/init.go`, `internal/cli/update_repo_blocked_test.go`, `internal/cli/init_retire_test.go`.
- Interfaces: consumes UR1's `Hold`; produces the first holds.
- Tests: `TestRetireWalkGoesOnPastOneRepositorysError` (new), the rewritten `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile`, `TestWalkCoversACheckoutOnAnotherBranchButNotAnInvalidOne`.
- Command: `go test ./internal/cli/ -run 'TestRetireWalk|TestUpdateDoesNotBuildPast|TestWalkCovers|TestAnUpdateThatCouldNotLook' -count=1`
- Red step: the walk test stops at the first repository today.
- Depends on: UR1 (the type; a contract holding it would be most of UR1); UR4, UR5, UR6 (a hold must not exist before every stage honours it).
- Commit: `update: a refused repository is held, the others converge (D3644, R5)`
- Reviewer tier: standard.

#### UR3: one refused, the others converge
- Acceptance: an update over three repositories, one whose job listing answers 403 (`internal/gcpfake`), brings the other two through every stage including the checkout rebuild, keeps the third's published entry, prints its line and exits non-zero.
- Files: `internal/cli/update_one_repo_refused_test.go` (new).
- Interfaces: the end-to-end test of the slice.
- Tests: `TestUpdateConvergesTheOthersPastOneRefusedRepository`.
- Command: `go test ./internal/cli/ -run TestUpdateConvergesTheOthersPastOneRefusedRepository -count=1`
- Red step: on today's `main` the two good repositories are never rebuilt.
- Depends on: UR2 (and through it the rest of the slice).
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
- Acceptance: `terraform fmt -check -recursive ee` passes; `terraform init -backend=false -lockfile=readonly && terraform validate` passes in each of `ee/identitysvc/terraform`, `ee/identitysvc/rootkey/terraform` (which gains `.terraform.lock.hcl` and its `.terraform.lock.hcl.license` sibling), `ee/keyservice/terraform/keyring` and `ee/keyservice/terraform/services` (U5); `go test -tags terraform ./ee/keyservice/...` and `go test ./internal/eeboundary/` pass.
- Files: `ee/identitysvc/rootkey/terraform/.terraform.lock.hcl` (new), `ee/identitysvc/rootkey/terraform/.terraform.lock.hcl.license` (new), the `*.tf` files a failure names in those roots, `ee/keyservice/terraform/infra_test.go`.
- Tests: the four validates, the tagged suite, and the boundary tests (`TestEEFilesCarryTheNotice` among them).
- Command: `for r in ee/identitysvc/terraform ee/identitysvc/rootkey/terraform ee/keyservice/terraform/keyring ee/keyservice/terraform/services; do (cd $r && terraform init -backend=false -input=false -lockfile=readonly >/dev/null && terraform validate) || exit 1; done && go test -tags terraform ./ee/keyservice/... -count=1 && go test ./internal/eeboundary/ -count=1 && go test ./internal/cli/ -run TestDocsEELicensed -count=1`
- Red step: the command fails on the rootkey root's missing lock file.
- Depends on: none.
- Commit: `ee terraform: every root validates (D3647)`
- Reviewer tier: opus (IAM).

#### TF2: the staged `ci.yml` change validates the `ee/` roots
- Acceptance: `docs/pending-workflows/README.md`'s `ci.yml` section replaces the S3.5 draft with the change for all four roots (`terraform fmt -check -recursive ee`, the init and validate loop with `-lockfile=readonly`, `./ee/keyservice/...` on the tagged `go test`), as text in the section like the draft it replaces, not a staged whole file (F29); `docs_keyservice_terraform_ci_test.go` pins it; the stale lines about a staged `docs/pending-workflows/ci.yml` and the four-root loop in `CONTRIBUTING.md` and `.claude/rules/terraform.md` name the five roots CI runs today (R7).
- Files: `docs/pending-workflows/README.md`, `internal/cli/docs_keyservice_terraform_ci_test.go`, `CONTRIBUTING.md`, `.claude/rules/terraform.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: the pinning test fails once the section names four roots.
- Depends on: none.
- Commit: `ci: stage the ee Terraform roots' validation (D3647)`
- Reviewer tier: opus (a CI change, `.claude/**`).
- Owner-run, after TF1 and TF2 merge: apply the section's change to `.github/workflows/ci.yml`, commit, push, then `gh workflow run ci --ref main -f full=true`.

### Slice E: a landed batch is tested before the next (`batch-landing`)

#### LB1: the batch check
- Acceptance: `scripts/batch-check.sh --base <sha>` runs `scripts/docs-census.sh`, then `go test -timeout 40m` over `go run ./scripts/ci-affected --base <sha>`'s packages (the whole tree when it prints nothing) in a worktree of `origin/main`, and exits non-zero naming the failing tests; it refuses no session, so an agent's batch can run it; `land-prs.sh` passes it the base it already records and calls it after the census; `CONTRIBUTING.md` says to run it after any batch, `land-prs.sh` or not.
- Files: `scripts/batch-check.sh` (new), `scripts/batch_check_test.go` (new), `scripts/land-prs.sh`, `scripts/land_prs_test.go`, `CONTRIBUTING.md`.
- Tests: `TestBatchCheckRunsTheAffectedPackages`, `TestBatchCheckFailsOnARedPackage`, `TestBatchCheckRunsEverythingWhenNothingIsSelected`, `TestLandPRsRunsTheBatchCheck` (new).
- Command: `go test ./scripts/ -run 'TestBatchCheck|TestLandPRs' -count=1`
- Red step: `land-prs.sh` calls only the census today.
- Depends on: TF2 (one file: `CONTRIBUTING.md`).
- Commit: `scripts: batch-check tests a batch's affected packages before the next batch (D3645)`
- Reviewer tier: standard.
- After merge: the owner's `nightmode` skill (outside the repository) runs `scripts/batch-check.sh` after each batch.

### Slice F: `credentials_service_ready` goes in two releases (`drop-ready-flag`)

#### Check 991 (owner-run, gates RF1)
- Every repository of `belong` and `fugaro` already records `credentials_service_ready: true`: `fugaro settings 'repos.*.credentials_service_ready' --project belong --json`, then the same with `--project fugaro`. Where every one does, pinning `true` changes nothing for them (O1). Any `false` or absent one is named, and its bundle is filled (`fugaro update`) before RF1 launches.

#### RF1: release N, nothing reads the record and every writer writes `true`
- Acceptance: `infra.CredentialsServiceServes`, `CredentialsServiceAddress` and `CredentialsServiceServesChains` ignore `ready`, and `localcfg.Repo.CredentialsServiceOn()` returns true (signatures kept for now), so every reader, the profile and chain paths included, sees the service served wherever it is installed: cascade, api-key and oauth, vertex unchanged; `recordCredentialsServiceReady` and `backfillCredentialsServiceReady` write `true`; `ProviderKeysServed` and `StageAccountServed` are still judged by the bundle read (`credentialsBundleServes`), not by the pinned record; the settings row says the record is pinned; the tests that pin the old switch (`internal/cli/update_switch_test.go`, `internal/infra/readiness_switch_test.go`) are rewritten to the new rule. A switch every reader shares changes only whole, so this task is over the five-file guideline.
- Files: `internal/infra/spec.go`, `internal/infra/chain_spec.go`, `internal/infra/readiness_switch_test.go`, `internal/localcfg/localcfg.go`, `internal/cli/init_credentials.go`, `internal/cli/init_credentials_test.go`, `internal/cli/update_switch_test.go`, `internal/settings/registry.go`.
- Tests: `TestCredentialsServiceServesWhenInstalled`, `TestTheReadyRecordIsAlwaysWrittenTrue`, `TestProviderKeysServedStillReadsTheBundle` (new), and the rewritten switch tests.
- Command: `go test ./internal/infra/ ./internal/localcfg/ -count=1 && go test ./internal/cli/ -run 'Switch|CredentialsService|ReadyRecord|ProviderKeysServed|AStaleTrue' -count=1`
- Red step: the new tests fail while a false record still turns the service off.
- Depends on: Check 991 (owner-run).
- Commit: `credentials service: served whenever installed; the ready record is pinned true (D3646)`
- Reviewer tier: opus (IAM and credentials).
- Release notes, `### For operators`: run `fugaro update`.

#### RF1d: the switch's documents follow, in the same release
- Acceptance: `.claude/rules/credentials-service.md` and `SECURITY.md` state the switch as "installed" (the bundle condition gone), in RF1's release.
- Files: `.claude/rules/credentials-service.md`, `SECURITY.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: RF1 (the documents describe it).
- Commit: `docs: the credentials service serves whenever installed (D3646)`
- Reviewer tier: opus (`SECURITY.md`, `.claude/**`).

#### RF2: release N+1, the field and the key are gone
- Acceptance: launched only after the release carrying RF1 is tagged. The `ready` parameter, the field `localcfg.Repo.CredentialsServiceReady`, `Repo.CredentialsServiceOn()` and the settings row are deleted with every caller (`git grep -n 'CredentialsServiceReady\|CredentialsServiceOn\|credentials_service_ready'` empty outside history documents); the strict decode folds `credentials_service_ready` out first and `MergeShared` ignores it; a config with the key loads and `fugaro update` rewrites it without it; `schemas/settings.schema.json`, `writer_gaps.golden` and `check96.sh` follow. A signature change compiles only whole, so this task is over the five-file guideline.
- Files: `internal/infra/spec.go`, `internal/infra/chain_spec.go`, `internal/infra/projectjobs.go`, `internal/infra/repo.go`, `internal/config/access_names.go`, `internal/config/provider_served.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/shared.go`, `internal/localcfg/localcfg_test.go`, `internal/settings/registry.go`, `internal/cli/init.go`, `internal/cli/init_install.go` and `internal/cli/init_repo_engine.go` (SP1 moves the record's writers there), `internal/cli/init_credentials.go`, `internal/cli/init_firebase.go`, `internal/cli/budget_stops.go`, `internal/cli/launch_identity.go`, `internal/cli/launch_budget.go`, `internal/cli/project_enroll_converge.go`, `internal/cli/settings_set.go`, `internal/cli/update_in_flight.go`, `internal/cli/run.go`, `internal/cli/validate.go`, `internal/cli/image.go`, `internal/cli/doctor_brokering.go`, `internal/cli/project_status.go`, their tests, `schemas/settings.schema.json`, `internal/cli/testdata/writer_gaps.golden`, `scripts/live-checks/check96.sh`, `scripts/live-checks/check96_test.sh`.
- Tests: `TestALegacyReadyKeyIsFoldedOut` (new), `TestWriterConformance`, `check96_test.sh`.
- Command: `go build ./... && go test ./internal/localcfg/ ./internal/infra/ ./internal/config/ -count=1 && go test ./internal/cli/ -run 'TestWriterConformance|CredentialsService|TestALegacyReadyKey' -count=1 && bash scripts/live-checks/check96_test.sh`
- Red step: loading the legacy config fails on `KnownFields` once the field is gone.
- Depends on: RF1 (and the release that carries it, so members have the pinned writer); SP1 (one file: `internal/cli/init.go`).
- Commit: `local config: credentials_service_ready is gone; an old file's key is folded out (D3646)`
- Reviewer tier: opus (credentials).
- Release notes, `### For operators`: run `fugaro update`.

#### RF3: the remaining documents follow
- Acceptance: each current-behaviour document that names the record no longer does: a hand-picked list from `git grep -l 'credentials_service_ready\|CredentialsServiceReady' -- '*.md'`, history in reconciliations and specs left as written; the Docs tests pass.
- Files: the documents that list picks (16 files in 12 folders name it; `docs/credentials-service/default-on.md` among them).
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents).
- Depends on: RF2 (the documents describe the result).
- Commit: `docs: the credentials service has no ready record (D3646)`
- Reviewer tier: standard.

### Slice G: `init.go` by engine (`init-split`)

#### SP1: split `init.go`
- Acceptance: `internal/cli/init.go` keeps the command and its options; the run harness (`runStages`, `runInit`, the locks) moves to `init_run.go`, the installation engine (`prepare`, `install`, `installRoot` and their helpers) to `init_install.go`, the repository engine (`runInitRepo`, `repoEngine`, the `gate*` checks, `planRepo`) to `init_repo_engine.go`; every moved function is byte-identical (`git diff --color-moved=dimmed-zebra` shows only moves).
- Files: `internal/cli/init.go`, `internal/cli/init_run.go` (new), `internal/cli/init_install.go` (new), `internal/cli/init_repo_engine.go` (new).
- Tests: build and vet; the moved code keeps its tests.
- Command: `go build ./... && go vet ./internal/cli/ && go test ./internal/cli/ -run 'TestInit|TestUpdateConverges' -count=1`
- Red step: none (a move).
- Depends on: UR3 (after the per-repository slice, whose `init.go` writer is UR2). Launch it only while no open pull request touches `init.go` (R3); UP3 rebases on it or it on UP3 (F14).
- Commit: `cli: init.go split by engine, moves only (R3)`
- Reviewer tier: standard.

### Slice H: status counts (`status-counts`)

#### ST1: the counts script
- Acceptance: `scripts/status-counts.sh` runs `fugaro plan status --all --json` (which looks up at most 32 pull requests per read, so many merges read unknown: the script is a drift hint, not a gate) and prints `<folder> merged/total` for each graphed plan, counting a task merged only where its merge is known, and naming the tasks whose merge is unknown; `--diff docs/status.md` prints each row whose total differs or whose Merged cell is below the known count (R9); it writes nothing.
- Files: `scripts/status-counts.sh` (new), `scripts/status_counts_test.go` (new).
- Tests: `TestStatusCountsPrintsEachGraphedPlan`, `TestStatusCountsLeavesAnUnknownMergeOut`, `TestStatusCountsDiffNamesADriftedRow`, `TestStatusCountsDoesNotFlagAHigherMergedCount` (new; fake `fugaro`).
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
- Extending `scripts/belong.sh` to `fugaro-dev`: the owner's live checks run on project `fugaro`, so the canary refuses `fugaro-dev` itself.
- update-from-anywhere's RC39 (move the record to installation state): superseded by D3646; its spec stays as written.

## Parallel execution

### The dependencies broken and kept

The contract-first pass is on (`planning.decoupling` true; rigor `pro`). Edges that carry only an interface were weighed:

- CK1 → RS1 and CN1 → RS1: both need only the document's shape. A contract C-RS was drafted; the graph read reported no gain (the critical path is the update chain), so it was undone and RS1 carries the schema and the scripts' fixture.
- UR2, UR4, UR5, UR6 → UR1: each needs only `Hold` and the held set. The read refused a contract its provider waits on, and one that holds the type and the helper would be most of UR1, so the edges stay.

Kept for behaviour or one file:

- UR2 → UR4, UR5, UR6: a hold must not exist before every stage honours it. UR3 → UR2: the end-to-end test.
- CN1 → PL1: the update it runs needs PL1's behaviour.
- CN2 → CN1, CN2 → SB0, CN3 → CN2: it calls the script; it needs the sandbox; the documents describe it.
- RF1 → Check 991 (owner-run, not a graph node): no repository may lose a mount it still needs. RF1d → RF1: the documents describe it.
- RF2 → RF1: the release carrying the pinned writer must ship first. RF3 → RF2: the documents describe the result.
- LB1 → TF2, SP1 → UR3, RF2 → SP1: one file each (`CONTRIBUTING.md`, `internal/cli/init.go`).

### Levels

| Level | Tasks |
| --- | --- |
| 0 | SB0 (owner), RS1, PL1, UR1, ET1, TF1, TF2, RF1 (after Check 991), ST1 |
| 1 | CK1, CN1, UR4, UR5, UR6, LB1, RF1d |
| 2 | CN2, UR2 |
| 3 | CN3, UR3 |
| 4 | SP1 |
| 5 | RF2 (after the release carrying RF1) |
| 6 | RF3 |

Critical path, as the read reports it: UR1 → UR4 → UR2 → UR3 → SP1 → RF2 → RF3. It is sequential because a hold must wait for the stages that honour it, `init.go` takes one writer per level, and RF2 also waits on a release.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/initflow/stage.go`, `internal/initflow/repos.go` | UR1 (0) |
| `internal/cli/init_stages.go` | UR6 (1) |
| `internal/cli/init.go` | UR2 (2), SP1 (4), RF2 (5) |
| `internal/cli/init_credentials.go`, `internal/infra/spec.go`, `internal/settings/registry.go` | RF1 (0), RF2 (5) |
| `SECURITY.md`, `.claude/rules/credentials-service.md` | RF1d (1) |
| `internal/localcfg/localcfg.go` | RF1 (0), RF2 (5) |
| `CONTRIBUTING.md` | TF2 (0), LB1 (1) |
| `.claude/rules/terraform.md` | TF2 (0) |
| `scripts/release_test.go`, `scripts/verify_release_test.go` | CN2 (2) |
| `docs/release.md` | CN3 (3) |
| `schemas/runs-show.schema.json`, `scripts/testdata/runs-show-ready.json` | RS1 (0) |

No level holds two writers of one file. No contract is planned, so no contract change is anticipated.

## Estimate

`fugaro plan graph --plan docs/release-safety-audit/implementation-plan.md` (fugaro 0.32.1) reads the graph with no refusal and prints no estimate line. Any estimate is informational and reserves no budget.

## Checks

- **Check 990** (owner-run): after SB0, RS1, CN1 and CN2 merge and the first release carrying them is tagged, that release's `scripts/verify-release.sh vX.Y.Z` runs the canary green: its run on `dimipaun/fugaro-rehearsal` ended `ready` and its pull request is closed.
- **Check 991** (owner-run, gates RF1): above, in Slice F.
- Checks 992–999 are reserved. Check 50 is rerun by the owner once CK1 merges and a release carries RS1; it keeps its number.

## After-deploy steps

- RF1's and RF2's releases: `### For operators` is "run `fugaro update`".
- TF2: the owner's copy-in (above).
