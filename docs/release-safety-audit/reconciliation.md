# Release safety audit: reconciliation

Checked against `origin/main` at `19a991aff` on 2026-12-01, and re-checked at `8beac5ca5` after review rounds 1, 2 and 3 (same day). **Where this document disagrees with [spec.md](spec.md), it wins.**

## Capability map (D3640)

The spec bundles ten independent fixes. Nine were approved as modules (D3640), item 6 is already on `main` (F9), and D3648 added `run-status`: ten rows.

| Module | Spec item | Responsibility | Depends on |
| --- | --- | --- | --- |
| `release-canary` | 1 | After each tag, the released CLI updates `fugaro-sandbox` and one run there must end `ready` (D3641 as amended) | `run-status` |
| `run-status` | 8 | `runs show RUN --json` says the run's status and outcome | none |
| `update-per-repo` | 2 | One repository's refusal holds that repository, never the project | none |
| `errortext-nil` | 3 | `ErrorText(nil)` returns `""` | none |
| `ee-terraform-ci` | 4 | CI validates the four `ee/` Terraform roots | none |
| `batch-landing` | 5 | A landed batch's affected tests run before the next batch | none |
| `drop-ready-flag` | 7 | `credentials_service_ready` is gone | none |
| `check50-by-id` | 8 | Check 50 waits on its run by id | `run-status` |
| `init-split` | 9 | `internal/cli/init.go` split by engine | `update-per-repo`, `drop-ready-flag` (same file) |
| `status-counts` | 10 | A script prints each graphed plan's merged/total against `docs/status.md` | none |

## Assumptions

- A1. "Ready" in item 1 is the run outcome `ready` (CLAUDE.md, Pull-request words), not a pull request merely opened.
- A2. "A tiny run" is a real model call on a real repository; there is no fake-model mode for a cloud run (F3).
- A3. Item 5's "CI shards" means the tests CI would run, run locally: the owner's ruling of 2026-11-23 is not to wait on a CI dispatch.
- A4. The runs "queued" for items 7 and 8 are superseded by this plan's tasks; one that lands first marks its task done (R4).

## Findings

### release-canary (spec item 1)

- **F1 (Exists).** `scripts/release-rehearsal.sh` `run <sha>` builds the `go` catalog entry with `fugaro image build go --gcp-project "$FUGARO_LIVE_GCP_PROJECT"` and writes a local record; `check <sha>` gates the tag on it. Its header says "no run, no model call". Confirmed: it launches no run.
- **F2 (Wrong).** The spec's fix ("after the image builds, launch one tiny run") would not have caught 0.32.0. The runner is compiled into the **base** image (`images/base/Dockerfile`, the `fugaro` stage's `go build`, copied to `/usr/local/bin/fugaro`), and the catalog build starts `FROM ${FUGARO_BASE}`, which `image_build_catalog.go` takes from `lc.BaseImage(kind)` or `image.BaseRef(Version)`: the **published** base. A run after today's build would run the previous release's runner. A rehearsal that tests the commit must build the base from it (`images/build-base.sh`), bring the sandbox installation to the commit (`fugaro update --base-image base=<ref>` with the commit's CLI), build `go` on that base, and only then run. That is not "one extra job", and F24 shows a commit-built CLI cannot do the update either: D3641 moved the run after the tag.
- **F3 (Gap).** No fake-model cloud run exists: `internal/agent/fakeclaude` and `fugaro exec --provider fake` are hermetic test seams. The only real sandbox run is `internal/e2e/live_gcp_test.go` `TestLiveSandboxRun` (`live` tag), which needs `FUGARO_LIVE_GCP_PROJECT`, `FUGARO_LIVE_REPO`, a git token and a model credential. It passes `--total-timeout 15m`; the rehearsal must not (CLAUDE.md): the sandbox repository's own `timeouts.total` bounds it.
- **F4 (Wrong).** `docs/status.md` says `fugaro-sandbox` needs "its billing link". Read on 2026-12-01: the project is `ACTIVE` and billing is linked. It has no installation and this machine has no `projects/` config for it.
- **F5 (Rule).** `--skip-rehearsal` (`scripts/release.sh`, the owner's word of 2026-11-21) has been used for 0.27.0, the 0.29.x line, 0.29.5 and 0.31.0 (`docs/status.md`, Released). A check that runs nowhere protects nothing: the sandbox setup is the plan's first step (D3642).
- **F6 (Gap).** `scripts/release-rehearsal.sh` refuses no session (owner's ruling of 2026-11-19). The run it will launch is a live cloud action in the sandbox only; `scripts/belong.sh` refuses `belong`, `edge-devel-dimi` and `edgeappinc` only: the owner's `fugaro` installation (`fugaro-dev`) passes it, so the canary refuses that id itself (CN1). `scripts/agent-session.sh`'s header still claims the release refuses agents: stale.

### run-status, check50-by-id

- **F7 (Gap).** No command prints one run's status by id. `runs show RUN --json` prints `{version, repo, run, chain, run_count, enforced, limits_read, limits[], halt}` plus `messages` (`internal/cli/runs_show.go`, `schemas/runs-show.schema.json`); `fugaro watch` takes no RUN argument.
- **F8 (Exists, partly).** `scripts/live-checks/check50.sh` polls `runs ls --repo … --json --limit 10` every 15 s up to `CHECK50_RUN_TIMEOUT_SECONDS` (3600), then reads `runs/<ref>/result.json` with `gcloud storage cat`. Its fixes #4470 and #4472 are on `main`; none reads the run by id. Its timeout hint says `fugaro watch ${RUN_ID}`, which `watch` does not take: a bug.

### update-per-repo

- **F10 (Wrong, count).** On the update path 14 stages follow `repository` (15 with `compute`; `initStages`, `internal/cli/init_stages.go`), not 17. The `images` stage runs **before** `repository`; the rebuild that is held is the `checkout` stage's refresh.
- **F11 (Exists, partly).** Gating is linear and project-wide: `blocker()` in `internal/initflow/loop.go` blocks every later stage on any non-`yours` stop, and only `Checkout` tolerates a `Repository` stop, and only a NeedsYou one (`pastStops`, `internal/initflow/stage.go`). Per-repository reporting exists (`RepoLine`, `RepoState` in `internal/initflow/repos.go`) but gates nothing. The wrong-branch fix (#4609, `af6ff0645`, in 0.32.1) is an exemption in `covers()` (`internal/cli/init_repo_stage.go`), not per-repository gating.
- **F12 (Gap).** The 403 fix, now on `main` (#4625, `2cd473005`, and #4627), covers `readRetirements` only. `retireEnrolledRoots` (`internal/cli/init_retire.go`) returns on the first repository's error, and with `act` set a listing that cannot answer (`rootRetireHolds` → `infra.InFlightJobs`) is an error: a 403 there still stops the whole update.
- **F13 (Rule).** `TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile` (`internal/cli/update_repo_blocked_test.go`) pins the project-wide hold: a build from a repository the update did not onboard fails at the job's third step. D3644 keeps that for the refused repository only.
- **F14 (Rule).** update-overhaul's UP3 (stage graph, #4541) was reverted (#4589) and stays planned (`docs/update-overhaul/implementation-plan.md`). It rewrites the same gating; whichever lands second rebases on the other.

### errortext-nil

- **F15 (Exists, confirmed).** `ErrorText` (`internal/cli/safetext.go`) is `return multiLine(err.Error())`. About 27 test calls in `internal/cli` pass an unchecked error, about 7 of them checking `err == nil` on the next line, after the panic (e.g. `managed_flag_gone_test.go`, `update_mounts_gate_test.go`). Production callers check nil first.

### test env (spec item 6)

- **F9 (Exists).** `internal/cli/main_test.go` `TestMain` already unsets every `agentMarkers` entry once ("a test that means to be in one sets a marker itself"), and `noAgentSession(t)` covers the rest. Considered and declined (R2).

### ee-terraform-ci

- **F16 (Exists, confirmed).** The `terraform` job in `.github/workflows/ci.yml` validates `installation firebase repo compute workspace` under `deploy/terraform/gcp/roots/` only. Four `ee/` roots have backends and are never validated: `ee/identitysvc/terraform`, `ee/identitysvc/rootkey/terraform`, `ee/keyservice/terraform/keyring`, `ee/keyservice/terraform/services`. `ee/keyservice/terraform/infra_test.go` (`terraform` tag) is only vetted in CI.
- **F17 (Exists, partly).** `docs/pending-workflows/README.md`'s `ci.yml` section drafts the keyservice half (S3.5, 2026-11-09); `internal/cli/docs_keyservice_terraform_ci_test.go` pins the current state in both directions and changes with it. `CONTRIBUTING.md` names a staged `docs/pending-workflows/ci.yml` that does not exist.

### batch-landing

- **F18 (Exists, partly).** `scripts/land-prs.sh` merges a batch, then runs `scripts/docs-census.sh` (Docs and plugin tests only). It refuses an agent's session; the census refuses none. `go run ./scripts/ci-affected --base <sha>` prints the reachable packages. `scripts/cli-shard-check.sh` runs `internal/cli` shards only. Nothing runs the affected tests of a batch's range.

### drop-ready-flag

- **F19 (Count; mechanism confirmed).** The literal `credentials_service_ready` is in 33 files; with the identifier `CredentialsServiceReady` about 68; no Terraform file. `infra.CredentialsServiceServes(installed, ready, auth)` and `CredentialsServiceAddress` (`internal/infra/spec.go`) turn a false record into a null `credentials_service`, and the workflow module's `google_cloud_run_v2_service_iam_member "credentials"` (`deploy/terraform/gcp/modules/workflow/sa.tf`, `count = var.credentials_service == null ? 0 : 1`) then drops `roles/run.invoker`. The spec's incident story holds.
- **F20 (Gap).** The local config decodes with `KnownFields(true)` (`internal/localcfg/localcfg.go`). Deleting the field makes a config that still carries the key fail to load unless it is folded out first, the way `foldLegacyMemberAccounts` folds. `MergeShared` (`internal/localcfg/shared.go`) reads it from the published shared config too.
- **F21 (Rule).** `docs/update-from-anywhere/spec.md` (RC39) recommended moving the record to installation state. D3646 supersedes it.

### init-split

- **F22 (Wrong, partly).** `internal/cli/init.go` is 8,136 lines, but it holds the run harness (`runStages`, `runInit`, the locks), the installation-root engine (`prepare`, `install`, `installRoot`) and the repository engine (`runInitRepo`, `repoEngine`, the `gate*` checks, `planRepo`), not the stages: those live in about 70 other `init*.go` and `update_*.go` files. No plan to split it exists.

### status-counts

- **F23 (Exists, partly).** `docs/status.md`'s Merged column is hand-written (its rule 1). 39 of 141 plans have an `implementation-plan.graph.json`; `fugaro plan status --json` (`internal/cli/plan_status.go`) joins a graph's tasks to merged pull requests and prints `plans` and `totals`. Nothing writes or checks the column.

### Found in review round 1 (re-checked at `8beac5ca5`)

- **F24 (Wrong; amends D3641).** A CLI built from the commit cannot run `fugaro update`: `resolveCredentialsImage` (`internal/cli/init_credentials.go`) refuses a development build ("there is no released credentials service image to pin"), and the images stage skips one. `--base-image` is refused in a coding agent's session (`internal/cli/update_ground_rules_test.go`, "--allow-delete and --base-image are refused"). A pre-tag run of the commit would need its base and credentials images built and signed into the sandbox and a version-stamped CLI. U3 is settled by this.
- **F25 (Gap; amends D3646).** The record is not "installed": `credentialsBundleServes` judges that the bundle holds the repository's credential, and a `cascade` repository keeps its model mounts until a root is applied with the record true. `MergeShared`'s comment (`internal/localcfg/shared.go`) says a member with no record "is handed no address either and halts at the service's door": an older CLI reading a published config without the key does the wrong thing silently. `recordCredentialsServiceReady` also writes `ProviderKeysServed` and `StageAccountServed`. Readers missed in F19: `internal/cli/budget_stops.go`, `internal/cli/launch_identity.go`, `internal/settings/registry.go` (the `repos.*.credentials_service_ready` row) and the callers of `Repo.CredentialsServiceOn()`.
- **F26 (Rule; amends D3644).** `internal/initflow/stage.go`'s `pastStops` comment: the stages before `Checkout` "publish the installation every run of the project is admitted by … a run with a stage left for the user does not write that (accounts_add_converge_test.go is the door that says so)". The repository state is a closed enum in `schemas/setup-events.schema.json` (`done`, `needs you`, `unread`, `skipped`), which the console reads.
- **F27 (Gap).** `runs ls` derives `infra_error` from the backend's execution when no final record exists (`internal/runview/runview.go`); a runner that dies at bootstrap, as on 0.32.0, leaves the record `running` with no outcome. A wait on the record alone never ends: RS1 reads through `runview`, and every wait has a bound.
- **F28 (Gap).** The hotfix path never rehearses (`scripts/release.sh`: "The hotfix path above does not run it"). 0.32.1 was such a release.
- **F29 (Gap).** Staging a whole `ci.yml` moves the pending-workflow count the website pins (`website/test/readme.mjs`) and `images/cloudbuild_test.go`'s guard, and the README avoids whole-file staging because the snapshot drifts. `ee/identitysvc/rootkey/terraform` has no `.terraform.lock.hcl`, so CI's `-lockfile=readonly` would fail there.
- **F30 (Gap).** `fugaro plan status` counts a task done only when a run launched with `--plan-task` has a merged pull request (`internal/cli/plan_status.go`), so tasks landed locally or without a run are not counted; and past `planMaxLookups` (32) per read, or without `gh`, a merge reads "unknown". Only the known merges are a lower bound, and only `--all` lists closed tasks.
- **F31 (Gap).** `scripts/land-prs.sh` refuses an agent's session, while batch landings are often an agent's (`gh pr merge` directly). The batch check must stand alone and refuse no session. `internal/runner` needs `-timeout 40m` (CLAUDE.md).
- **F33 (Gap).** Project selection is `--project`, then the checkout's `fugaro.yaml`, then `$FUGARO_PROJECT` (`internal/localcfg/select.go`): run from a checkout of this repository, a canary would act on project `fugaro`. And `update`'s unit stage writes the machine's one login unit for the running binary (`internal/cli/orchestrator_install.go`), so a downloaded CLI's update at a terminal would repoint the owner's daemon. The canary names `--project`, runs in a temporary directory and updates with `--json` and no terminal.
- **F34 (Gap).** The per-repository loops after `repository` are the checkout refresh (`init_checkout_upgrade.go`) and the lift (`update_lift.go`); `unit` is the machine's and `layer` publishes the project layer. The publishing stages are policy (`init_policy_migrate.go`), rules (`init_rules_stage.go`), the credentials service (`init_stages.go`) and the version stamp (`update_version_stamp.go`). A hold produced before they honour it would let them rewrite a held repository's entry, so the producer lands last.
- **F35 (Gap; round 3).** `update --json` turns off the managed gate's stand-in for a session nobody is at (`NobodyIsAtTheSession`, `internal/initflow/stage.go`), so a no-terminal update must not pass it; and the plugin stage is not self-confirming: with no terminal and no `--yes` it stops the run (`internal/initflow/loop.go`, `NoTerminalError`), which is the normal state right after a tag (O3). `CredentialsServiceServesChains` (`internal/infra/chain_spec.go`) and `Repo.CredentialsServiceOn()`'s callers read the record too; `update_switch_test.go` and `readiness_switch_test.go` pin the old switch. The rules stage and the version stamp are project-wide; the per-repository writers of the policy node are the policy stage and the image-map retirement (`repo_images_retire.go`).
- **F32 (Exists).** `scripts/release-rehearsal.sh` writes `verdict=pass`/`fail`, not green/red; `check50.sh` has three `fugaro watch ${RUN_ID}` hints, not one; the enrol command is `fugaro project repos add <owner/name>`.

## Decisions

| # | Question | Recommendation | Answer (2026-12-01) |
| --- | --- | --- | --- |
| D3640 | Approve the capability map; who owns the spec? | Nine modules, item 6 declined; owner Dimi Paun | As recommended. |
| D3641 | How does a release prove a run works? | Hermetic CI e2e of the runner's bootstrap, plus a post-tag canary in `fugaro-sandbox` | **Amended after review, not the recommendation:** a **post-tag canary only**. After each tag (hotfixes included), the released CLI runs `fugaro update` on `fugaro-sandbox` and launches one tiny run on `dimipaun/fugaro-rehearsal`, which must end `ready`; red means a hotfix before `belong` upgrades. History: the first answer (a run after today's build) fell to F2; the second (a full pre-tag rehearsal) fell to F24. The pre-tag `go` build stays as it is. |
| D3642 | What happens to `--skip-rehearsal`? | Keep it; a skipped release is recorded loudly (GitHub release body and `verify-release.sh` warn "unrehearsed"); the sandbox setup comes first | As recommended. Under the amended D3641 the canary runs after a skipped rehearsal too, whenever the sandbox is named. |
| D3643 | Which repository does the sandbox run on? | A new tiny private GitHub repository with one Go file | As recommended: `dimipaun/fugaro-rehearsal`, which the owner creates (private; `go.mod`, one Go file and its test). |
| D3644 | How does update stop on one repository? | Per-repository stop: the failure is recorded on that repository's line; later stages run for the others and hold only it; the pinning test (F13) is rewritten so the refused repository is still not built | As recommended. **Amended after review (F26), as recommended:** the publishing stages run past a held repository and carry its **last published entry unchanged**; a held repository shows the existing `needs you` state with its reason (no schema change); `accounts_add_converge_test.go`'s rule is amended for a held repository only. |
| D3645 | What runs after each landed batch? | The affected packages' tests for the batch's range, locally, after the census; red stops the next batch | As recommended. |
| D3646 | How is `credentials_service_ready` removed? | Delete it with its writers and readers; the service serves whenever installed (vertex unchanged); the legacy key is folded out before the strict decode and ignored by `MergeShared` | As recommended. **Amended after review (F25), as recommended: pin true for a release.** Release N: the service serves a repository whenever installed (vertex unchanged), nothing reads the record, and every writer writes `true`, so members on the previous CLI keep their address. Release N+1: the field is deleted and the key folded out. **Superseded 2026-12-02 by #4645** (`0bd526bc7`, merged after this was checked at `8beac5ca5`): the record was deleted in one step, the service serves whenever installed, and an old file's key is folded out (`retired_repo_switch.go`). RF1, RF1d, RF2, RF3 and Check 991 are dropped. |
| D3647 | Which `ee/` roots does the staged `ci.yml` validate? | All four | As recommended. |
| D3648 | How does Check 50 wait on its run? | Poll the run's `result.json` object | **Not the recommendation:** `runs show RUN --json` gains the run's status and outcome (additive fields), and the check reads that. The rehearsal (D3641) reads it too. |
| D3649 | What fixes status.md's counts? | `scripts/status-counts.sh` for graphed plans, diffed against the Merged column | As recommended. |

## Resolutions

- **R1.** `ErrorText(nil)` returns `""` (one defensible answer; the test that wanted a refusal then fails on its own assertion instead of panicking).
- **R2.** Spec item 6 is declined: F9.
- **R3.** `init-split` is pure moves into three files by engine, no rename, landed when no open pull request touches `init.go`.
- **R4.** The queued runs for items 7 and 8 (spec) are superseded by this plan's tasks; if one lands first, its task is marked done.
- **R5.** The 403 fix for `readRetirements` is on `main` (#4625); UR2 builds on it.
- **R6.** Check 50's `fugaro watch ${RUN_ID}` hint is fixed in its task.
- **R7.** Stale lines found here are fixed by the task that touches their file: `CONTRIBUTING.md` (F17) by TF2, `scripts/agent-session.sh`'s header (F6) by CN3.
- **R8.** A canary that ends `draft` on a reviewer's finding is red: it runs after the tag and gates nothing, so the owner reads the run rather than a retry policy deciding.
- **R9.** `status-counts` reads `plan status --all`, counts only known merges, names the unknown ones, and flags a row only where `docs/status.md` claims fewer merged tasks than the known count or a different total (F30).
- **R10.** A release that runs no canary (no sandbox config) says so on the release and in `verify-release.sh`'s output, which also warns "unrehearsed" (D3642). `docs/status.md`'s "billing link" (F4) is the next sweep's.

## Open tensions and open items

Open items, for the owner to confirm: the amended texts of D3641 and D3644 (D3646 is superseded by #4645) (each recorded from the owner's answer of 2026-12-01 after review round 1).

D3641 (amended) and D3648 depart from the recommendation and are followed through: `run-status` is a module both `release-canary` and `check50-by-id` consume.

- **O1 (moot, 2026-12-02).** "Served whenever installed" hands the address and drops the mounts of any cascade, api-key or oauth repository whose bundle lacks its credential. #4645 shipped that rule without Check 991's look at `belong` and `fugaro` first; a repository whose bundle lacks its credential shows at its next run, and `fugaro creds set` fills it.
- **O3 (answered 2026-12-02).** The canary's unattended `fugaro update` was stopped by the plugin stage whenever the plugin is a release behind (F35). The owner's answer, as recommended: `update` leaves the machine's plugin alone for a binary outside the stable install path, as the unit stage does (`unitMayNameThisBinary`); task PL1.
- **O4 (answered 2026-12-02).** A held repository keeps its last policy entry (D3644 as amended), so a release that tightens policy does not reach it while it stays held. The owner's answer, as recommended: the held line says this release's policy has not reached it; the exit stays non-zero (UR4).
- **O5.** The canary checks the archive against `checksums.txt`, which comes from the same release: integrity, not provenance. Verifying `checksums.txt.sigstore.json` needs cosign, a new dependency (ask first).
- **O2.** A member that skips release N (from N-1 straight to N+1), or an N-1 member that publishes a `false` record during release N, still halts at the service's door (F25) until it upgrades. Accepted under D3646 as amended unless the owner says otherwise: the members are the owner's own machines. Since #4645 removed the record in one release, there is no release N: a member on a CLI from before it halts at the service's door until it upgrades.

## UNVERIFIED

- **U1.** Whether 0.32.0 itself was cut with `--skip-rehearsal`; `docs/status.md` does not say. Settled by the owner's memory or the release run's log. It does not change the plan: F2 holds either way.
- **U2.** That a reindex makes `runs ls` omit new runs (spec item 8). `runindex.ResetReindex` makes the summary `complete: false`, and the listing says so; no code says new runs are left out. D3648's by-id read removes the dependence either way.
- **U3.** Settled by F24.
- **U4.** The spec's counts for item 5 (twenty merges, 36 red tests). `docs/status.md` records an evening batch of 29 merges. The plan does not depend on either number.
- **U6 (settled 2026-12-03: not reported).** `fugaro doctor --json` reports the running binary's build tag (`release.tag`), not the project's `config/policy/required_cli` node, so CN1 cannot read the installation's stamp back; it holds the downloaded binary to the tag instead, and reads no stamp. Reading the stamp (the node directly, or a `doctor` field added by a later task) is deferred — CN1's Deferred line — and CN2 must not rely on the canary for it.
- **U5.** That `ee/identitysvc/terraform` and `ee/identitysvc/rootkey/terraform` pass `terraform validate` today. TF1 runs it first and fixes what fails.
