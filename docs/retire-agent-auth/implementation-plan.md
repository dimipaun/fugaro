# Retire agent.auth: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: all
decisions answered; tasks not yet approved; nothing is implemented.** Each task needs the owner's
explicit go. The owner answered D3760–D3769 on 2026-12-05: eight as recommended, D3764 and D3768 not.

| Decision | The owner's answer the plan builds | Tasks it shapes |
| --- | --- | --- |
| D3760 | history stays; guard allow-lists it | RA25 |
| D3761 | migration reader stays as one retired-key row and a raw read | RA8, RA20, RA25 |
| D3762 | runner reads with `Resolve`; every ref drops the key and names it; such a run takes the service path | RA11 (and through `runner.ResolveConfig` the CLI's launch reads of a branch file) |
| D3763 | `watch --json` keeps `auth: "-"`; registry and `budget --json` stop writing it; rules leaf stays | RA17, RA26, RA18 |
| D3764 | (c): local exec's authentication is its own spec (O7); until then the exec hold (R8): a local run authenticates as on `main` | RA9, RA10, RA11, RA20, RA25, RA27, RA28 |
| D3769 | `enable_vertex` and the service's Vertex role keep today's answer | RA12 |
| D3765 | dead check scripts deleted, pending ones rewritten, Check 885 kept | RA24 |
| D3766 | settings rows kept as retired rows, their `vertex` default gone | RA15 |
| D3767 | `oauth_account`, `model_basis` keep their names | RA14, RA16 |
| D3768 | (b): the `--context` refusal goes; a shared job is gated on the service's address alone (O6) | RA4 |

## Conventions every task follows

- `CLAUDE.md` and the rules files the touched paths load: `.claude/rules/credentials-service.md`
  (RA13, RA21), `.claude/rules/console.md` (RA18), `.claude/rules/website.md` (RA7, RA21),
  `.claude/rules/terraform.md` (RA12), `.claude/rules/ee.md` (RA19).
- **R1 is the rule of every reader task:** a branch on the auth collapses to the arm `vertex` takes
  today; the other arms and their tests are deleted, not ported. A `vertex` arm that looks wrong is
  reported in the pull request, not fixed. Two exceptions: the exec hold below, and RA4's shared-profile
  arm (D3768).
- **The exec hold (R8, D3764) is a contract every runner and agent task keeps:** a local `fugaro exec`
  authenticates exactly as on `main`. A task changes no arm only a local run reaches (`agent.BuildEnv`'s
  and `GatewayVars`' `api-key` and `oauth` arms, `gatewayUpstream`'s `api-key` and local `vertex` arms,
  `cascadeLocalRefusal`, `checkBudget`'s local Vertex refusal) nor their tests; RA11 moves what feeds
  them from `Config` to the raw read; RA25 allow-lists exactly those lines. Local exec routing is its own
  spec (O7), not this plan's.
- **Shared helpers keep their signature until RA27.** A reader task deletes only an unexported symbol
  whose every caller is in its own Files. A helper another task's file still calls
  (`infra.CredentialsServiceServes`, `CredentialsServiceAddress`, `config.CheckCascadeGateway`,
  `config.ServiceServedAuths`, `runner.GatewayOn`, `ServiceSwitchedAuth`, `RoutingInertReason`,
  `modelAuth`, `servedAuth`, `checkProjectJobAccount`, `checkoutAgentAuth`, `repoServiceAuth`,
  `credentialsServiceLaunchEnv`, `agent.EnvSpec.Auth`, `agent.GatewayVars`, `infra.MixedStageAccounts`) keeps its signature; its body
  may collapse; RA27 deletes what is left, except what carries the exec hold (`modelAuth`, `servedAuth`,
  `agent.EnvSpec.Auth`, `GatewayVars`' auth), and RA20 deletes the field.
  This is the contract that lets level 1 build in any merge order.
- **A `""` arm stays.** Where a reader has an arm for an auth it could not read (`""`, the document was
  unreadable), that arm is kept as it is: it answers a different question from `vertex` (F21).
- The field `config.Agent.Auth` stays until RA20. A reader task removes reads of it, and the tests of
  its own files stop setting it; it does not delete the field, the constants or `AgentAuths`.
- A message that loses the key keeps its fix and stays under 140 characters; its line in
  `internal/cli/testdata/laconic_allowlist.txt` goes with it.
- Docs are tested: a task that changes a pinned sentence changes its test in the same commit and runs
  `go test ./internal/cli/ -run Docs -count=1`; website content also runs `npm run check` in `website/`.
- Always: targeted tests only (`-run`), `go build ./... && gofmt -l . && go vet ./...` before the
  commit, hermetic tests, no secret-shaped literal. Ask first: any change to a wire field beyond
  D3763/D3767, any Terraform change beyond RA12's. Never: a `.github/workflows` edit, a live cloud
  action by an agent, rewriting a history document (D3760), touching `docs/status.md`.
- Runs launch without `--total-timeout`; the gateway enforces the cap.
- **A shared test file in one level** (a test that breaks under two siblings' changes) is edited by the
  task whose source file it is named after (`x_test.go` for `x.go`); a sibling that would break it keeps
  the signature it calls instead. A runner task (RA9, RA10, RA11, RA14, RA17) runs the whole runner
  package once before its commit (`go test -timeout 40m ./internal/runner/`), because a collapse breaks
  tests outside its own pattern.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A branch file that still writes `agent.auth` is dropped and named on every ref, never a strict-decode failure | RA20 `TestRetiredAuthIsDroppedOnEveryRef` |
| An installation and a project layer at any older release converge with `fugaro update` alone | RA20 `TestUpdateConvergesWithTheRetiredAuth` |
| No cloud job's environment gains a credential (the served arm stays the only one) | RA9 `TestCloudRunEnvironmentReadsNoFileAuth` |
| A local `fugaro exec` authenticates as on `main` (D3764) | RA11 `TestLocalExecKeepsItsAuth` |
| A shared job is handed the address wherever the installation carries the service and the profile is served (D3768) | RA4 `TestSharedJobIsGatedOnTheAddressAlone` |
| The credentials-service switch and address keep today's answer | RA12 `TestServiceSwitchIsTheChainArm` |
| A deployed console still decodes `watch --json` | RA17 `TestWatchJSONKeepsTheAuthMark` |
| A run in flight on the previous image still writes its registry entry | RA17's emulator test |
| No new reader or text of the key outside the allow-list | RA25 `TestNoAgentAuthOutsideTheAllowList` |

## Slices

1. **Stop teaching it** (RA1, RA2, RA21–RA23): what a user reads stops naming a refused key.
2. **Readers collapse to vertex** (RA3–RA14, RA17, RA19): every package reads no auth; the field still
   exists.
3. **Formats** (RA15, RA16, RA18, RA26): settings rows, schema wording, the console.
4. **The helpers, the field and the fixtures go** (RA27, RA20, RA28), **scripts** (RA24), **the guard** (RA25).

## Tasks

### RA1: the examples stop teaching the refused key
- Acceptance: `README.md`'s two example files (`auth: oauth`, `auth: api-key`) and its "Spend caps" bullet, `deploy/sandbox/fugaro.yaml` and `internal/config/example.yaml`'s "auth mode" comment name no auth; each `fugaro.yaml` among them resolves on the default branch with no problem (F1).
- Files: `README.md`, `deploy/sandbox/fugaro.yaml`, `internal/config/example.yaml`, `internal/cli/docs_credentials_auth_list_test.go` (`TestDocsCredentialsAuthListNamesCascade` pins README's auth line: it goes), `internal/cli/docs_retire_agent_auth_test.go` (new).
- Interfaces: none.
- Tests: `TestDocsExamplesResolveOnTheDefaultBranch`.
- Command: `go test ./internal/cli/ -run 'Docs' -count=1 && go test ./internal/config/ -run 'Example|Budget' -count=1`
- Red step: the new test fails on `README.md`'s `auth: oauth`.
- Depends on: none.
- Commit: `retire-agent-auth RA1: the examples stop teaching the refused key`
- Reviewer tier: standard.

### RA2: `fugaro lift` proposes no auth
- Acceptance: `lift` writes and asks no `agent.auth`; `authEdit` and `AuthOptions` are gone; `config init --ask`'s help no longer says it asks for one (F2).
- Files: `internal/lift/models.go`, `internal/lift/lift.go`, `internal/lift/models_test.go`, `internal/cli/init.go` (the `--ask` help line only), `website/content/cli-reference.md` (regenerated, `go run ./ee/clidoc`).
- Interfaces: none.
- Tests: `TestPlanModelsProposesNoAuth` (replaces `TestPlanModelsSetsTheAuthTheRepositoriesWrite`).
- Command: `go test ./internal/lift/ -run 'TestPlanModels' -count=1 && go test ./ee/clidoc/ -run 'TestCliReferenceIsCurrent' -count=1`
- Red step: the new test fails: the plan still carries `project: agent.auth -> ...`.
- Depends on: none.
- Commit: `retire-agent-auth RA2: lift proposes no auth`
- Reviewer tier: standard.

### RA3: the mixed-account rule goes
- Acceptance: `config.CheckMixBudget`, `run.go`'s `mixedStageAccount`, `mixedRunAccount` and the default-account check's `api-key` arm are deleted with their tests; a launch behaves as on `main` (F3).
- Files: `internal/config/stage_accounts.go`, `internal/config/stage_accounts_test.go`, `internal/cli/run.go`, `internal/cli/run_stage_account_test.go`, `internal/cli/cascade_stage_accounts_test.go`, `internal/cli/docs_mixed_credentials_test.go`.
- Interfaces: none.
- Tests: `TestRunLaunchesWithRetiredStageAccounts`, `TestRunRefusesAStageAccountNamingNoAccount`, `TestValidateRefusesARepositoryThatNamesItsOwnStageAccount`, `TestRetiredStageAccountsAreSkipped`, the Docs tests; `TestCheckMixBudgetIsTheModeClause` is deleted.
- Command: `go test ./internal/config/ -run 'TestRetiredStageAccountsAreSkipped|TestRunStagesAreTheModelCallingStages' -count=1 && go test ./internal/cli/ -run 'TestRunLaunchesWithRetiredStageAccounts|TestRunRefusesAStageAccountNamingNoAccount|TestValidateRefusesARepositoryThatNamesItsOwnStageAccount|Docs' -count=1`
- Red step: none: a deletion of code no run reaches. The build and the surviving tests prove it.
- Depends on: none.
- Commit: `retire-agent-auth RA3: the mixed-account rule goes`
- Reviewer tier: standard.

### RA4: the launch gates read no auth, and a shared job is gated on the service address alone
- Acceptance: `run.go`'s account gate (`claudeAccountAllowed`, the ref's auth read), `cascadeLaunchRefusal`, `claude_gate.go` and `project_job.go`'s `projectJobAgentAuth` read no auth beyond the `""` arm (kept, F21); the service address on a repository's own job is unchanged for both `vertex` and `""` (F5, F21). D3768 (b): `credentialsServiceLaunchEnv`'s shared-profile arm reads no auth and hands the address wherever the installation carries the service, the profile is declared and `infra.CredentialsServiceServesProfile` answers true, so every shared-job run carries it, as a repository's own job's run does; `contextReposRefusal`'s shared-job refusal then fires only where the job gets no address, and both its refusals name no key and stay under 140 characters with their fix. The pull request states O6's residual for the in-job security review. `checkoutAgentAuth`, `repoServiceAuth` and `credentialsServiceLaunchEnv` keep their signatures (callers in `launch_budget.go`, `launch_batch.go`, `launch_identity.go`).
- Files: `internal/cli/run.go`, `internal/cli/claude_gate.go`, `internal/cli/project_job.go`, and the tests of these three.
- Interfaces: none.
- Laconic: the messages' lines in `internal/cli/testdata/laconic_allowlist.txt` go with them (RA4 at level 2, RA5 at level 1).
- Tests: `TestLaunchGatesReadNoAuth` (new), `TestContextRefusalNamesNoAuth` (new), `TestServiceAddressKeepsTheUnreadArm` (new), `TestSharedJobIsGatedOnTheAddressAlone` (new: a `vertex` repository's launch on a served profile's shared job carries the address, and `--context` passes there; an undeclared or unserved profile still gets none and is refused), `TestALaunchOnABranchFileWritingTheAuthReadsNone` (new: pins the D3762 change on the CLI side), `TestDoctorNamesARepositoryTheGateWillStop`, and the Check 96 docs test (`TestDocsCheck96*`), whose pinned sentence already says a shared job carries the address on the same switch.
- Command: `go test ./internal/cli/ -run 'TestLaunchGatesReadNoAuth|TestContextRefusalNamesNoAuth|TestServiceAddressKeepsTheUnreadArm|TestSharedJobIsGatedOnTheAddressAlone|TestALaunchOnABranchFileWritingTheAuthReadsNone|TestDoctorNamesARepositoryTheGateWillStop|Docs' -count=1`
- Red step: `TestSharedJobIsGatedOnTheAddressAlone` fails: a `vertex` launch on a shared job is handed no address and `--context` is refused.
- Depends on: RA3 (kept: one file, `run.go`).
- Commit: `retire-agent-auth RA4: the launch gates read no auth`
- Reviewer tier: opus, with a mandatory independent review (`fugaro review --pr N`); launched with `--security` (D3768 widens what a shared-job run can read; O6).

### RA5: budget, batch, follow-up and attach read no auth
- Acceptance: `launch_budget.go`'s three `oauth` checks and its oauth-needs-the-service refusal, `launch_batch.go`, `followup.go`, `run_attach.go` and `budget_stops.go` read no auth and name none.
- Files: `internal/cli/launch_budget.go`, `internal/cli/launch_batch.go`, `internal/cli/followup.go`, `internal/cli/run_attach.go`, `internal/cli/budget_stops.go`, `internal/cli/testdata/laconic_allowlist.txt`, and their tests. A branch file that writes `oauth` no longer meets `launch_budget.go`'s oauth refusals (D3762).
- Interfaces: none.
- Tests: `TestLaunchBudgetReadsNoAuth` (new), `TestBudgetStopsReadNoAuth` (new; the file has no test of its own), `TestAnUnservedRepositoryIsRefusedOnBatchWithItsFix`, `TestAttachUploadsBeforeTheTaskSpecIsWritten`.
- Command: `go test ./internal/cli/ -run 'TestLaunchBudgetReadsNoAuth|TestBudgetStopsReadNoAuth|TestAnUnservedRepositoryIsRefusedOnBatchWithItsFix|TestAttachUploadsBeforeTheTaskSpecIsWritten' -count=1`
- Red step: the new test fails on the `c.Agent.Auth == "oauth"` read.
- Depends on: none.
- Commit: `retire-agent-auth RA5: budget, batch, follow-up and attach read no auth`
- Reviewer tier: standard.

### RA6: validate and doctor read no auth
- Acceptance: `fugaro validate` and `fugaro doctor` print no auth line; the cascade `followup.allow_public` rule goes from `internal/config/validate.go`, and the `agent.compression` refusal keeps its `vertex` arm, worded without the key (R1; `BuildEnv` keeps the same refusal); `config.CheckCascadeGateway` keeps its signature (RA4's `cascadeLaunchRefusal` calls it) and RA27 deletes it; `KnownAgentAuth`'s check in `Validate` stays until RA20.
- Files: `internal/cli/validate.go`, `internal/cli/doctor.go`, `internal/cli/doctor_brokering.go`, `internal/cli/doctor_render.go`, `internal/config/validate.go`, and their tests.
- Interfaces: none.
- Tests: `TestValidatePrintsNoAuth` (new), `TestDoctorPrintsNoAuth` (new).
- Command: `go test ./internal/cli/ -run 'TestValidate|TestDoctor' -count=1 && go test ./internal/config/ -run 'TestValidate' -count=1`
- Red step: `TestValidatePrintsNoAuth` fails on the cascade-gateway line.
- Depends on: none.
- Commit: `retire-agent-auth RA6: validate and doctor read no auth`
- Reviewer tier: standard.

### RA7: setup, init and secrets read and say no auth
- Acceptance: `init_credentials.go` (the served-auth switch and the database's auth override), `initsecrets.go`'s oauth entry, `init.go`'s two record calls, and the `setup` and `secrets ls` help name and read no auth; `website/content/cli-reference.md` is regenerated (`go run ./ee/clidoc`).
- Files: `internal/cli/init_credentials.go`, `internal/cli/initsecrets.go`, `internal/cli/init.go`, `internal/cli/setup.go`, `internal/cli/secrets.go`, `website/content/cli-reference.md`, and their tests.
- Interfaces: stops reading `config.ServiceServedAuths` (RA27 deletes it).
- Tests: `TestInitSecretsAskNoAuthEntry` (new), `TestUpdateSetsCredentialsServiceOnEveryInstallation`, `TestCliReferenceIsCurrent`.
- Command: `go test ./internal/cli/ -run 'TestInitSecretsAskNoAuthEntry|TestUpdateSetsCredentialsServiceOnEveryInstallation' -count=1 && go test ./ee/clidoc/ -run 'TestCliReferenceIsCurrent' -count=1`
- Red step: the new test fails: an oauth file still gets its own entry.
- Depends on: RA2 (kept: one file, `init.go`, and the `--ask` help it rewrites).
- Commit: `retire-agent-auth RA7: setup, init and secrets read and say no auth`
- Reviewer tier: opus, with a mandatory independent review (the credentials service switch).

### RA8: update, project and craft read no auth
- Acceptance: `update_repo_records.go`, `upgrade_cloud.go`, `craft.go` and `project_cmd.go` read no `cfg.Agent.Auth`; the routing migration (`models_write.go`'s `readCheckoutConfigs`, `update_routing_migrate.go`, `update_repoauth.go`) keeps `config.ResolveKeepingRetired` for the other retired keys it moves (`agent.oauth_token`, the crafts' and grades' `access`) and reads `agent.auth` from the raw document through one config function, `config.RetiredAuthOf(data []byte) string`, not from `Config` (D3761, F25); an installation at release 1 still converges.
- Files: `internal/cli/update_repo_records.go`, `internal/cli/upgrade_cloud.go`, `internal/cli/craft.go`, `internal/cli/project_cmd.go`, `internal/cli/models_write.go`, `internal/cli/update_routing_migrate.go`, `internal/cli/update_repoauth.go`, `internal/config/retired_auth.go` (new), and their tests. Larger than five files, but each is a read or a comment.
- Interfaces: produces `config.RetiredAuthOf`, which RA20 keeps and `internal/craft/legacy.go` and `internal/routing/migrate.go` read once RA20 lands.
- Tests: `TestRetiredAuthOfReadsTheRawKey` (new), `TestMigrationReadsTheAuthFromTheDocument` (new), `TestUpdateConvergesFromRelease1`, `TestCraftWriteReachesTheNode`.
- Command: `go test ./internal/config/ -run 'TestRetiredAuthOf' -count=1 && go test ./internal/cli/ -run 'TestUpdateConvergesFromRelease1|TestUpdateDropsTheOldMembers|TestMigrationReadsTheAuthFromTheDocument|TestCraftWriteReachesTheNode' -count=1`
- Red step: `TestRetiredAuthOfReadsTheRawKey` fails before the file exists.
- Depends on: none.
- Commit: `retire-agent-auth RA8: update, project and craft read no auth`
- Reviewer tier: opus (migration of installed state).

### RA9: a cloud run's environment reads no file auth; local exec's arms are held
- Acceptance: `runner/agentenv.go` and `runner/directcall.go` read no `cfg.Agent.Auth` directly (`agentenv.go`'s `api-key` check reads `modelAuth()`, the exec hold's one value); a cloud run's environment is the served arm (`ChainServed`) or the Vertex arm, as `vertex` resolves today, and gains no credential (A2, R1). `agent.BuildEnv`'s and `GatewayVars`' `api-key` and `oauth` arms and their tests stay unchanged: only a local run reaches them (R8, D3764); their comments say so.
- Files: `internal/agent/env.go` (comments only), `internal/runner/agentenv.go`, `internal/runner/directcall.go`, and their tests.
- Interfaces: `agent.EnvSpec.Auth` and `GatewayVars`' auth parameter stay for good in this plan (they carry the exec hold); `modelAuth`/`servedAuth` (RA10's file) are still called, unchanged.
- Tests: `TestCloudRunEnvironmentReadsNoFileAuth` (new), `TestNoCredentialInAnyEnvironment`.
- Command: `go test ./internal/agent/ -count=1 && go test -timeout 40m ./internal/runner/ -run 'AgentEnv|DirectCall|TestCloudRunEnvironmentReadsNoFileAuth' -count=1`
- Red step: `TestCloudRunEnvironmentReadsNoFileAuth` fails: `agentenv.go` reads `cfg.Agent.Auth`.
- Depends on: none.
- Commit: `retire-agent-auth RA9: the agent's environment has no auth arm`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA10: the runner's gateway and routing read no auth on a cloud run
- Acceptance: `runner/gateway.go` (`upstream`, the enforce checks), `runner/routing.go` (the cascade switch and the review refusal) and `runner/projectjob.go` read no auth on a cloud run; the review class still takes the service upstream. A local run's arms stay unchanged (R8, D3764): `gatewayUpstream`'s `api-key` and local `vertex` arms, `cascadeLocalRefusal` and `checkBudget`'s local Vertex refusal, with their tests; `internal/e2e/live_gateway_test.go` and its `auth: api-key` fixture are not touched.
- Files: `internal/runner/gateway.go`, `internal/runner/routing.go`, `internal/runner/projectjob.go`, and the runner tests of the three files.
- Interfaces: `GatewayOn`, `ServiceSwitchedAuth`, `RoutingInertReason` (called from RA4's and RA6's files), `modelAuth`, `servedAuth` (RA9's, RA14's files) and `checkProjectJobAccount` (RA11's `runner.go`) keep their signatures; their bodies collapse; RA27 deletes them. `vertexNamedByTheFile` is RA11's.
- Tests: `TestGatewayUpstreamReadsNoAuth` (new: a cloud run), `TestReviewClassTakesTheServiceUpstream` (new), and the existing local-run upstream tests, unchanged.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestGatewayUpstreamReadsNoAuth|TestReviewClassTakesTheServiceUpstream|Routing|ProjectJob|Local' -count=1`
- Red step: the new test fails: a cloud run whose `Config` says `api-key` still takes the `case "api-key"` upstream arm.
- Depends on: none.
- Commit: `retire-agent-auth RA10: the runner's gateway and routing read no auth`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA11: the runner's account walk reads no auth, every ref drops the key, and local exec holds its auth
- Acceptance: `accountchoice.go` and `poolchoice.go` read no auth; `runner.go` resolves the file with `config.Resolve` (D3762), which also drops the other retired keys (`agent.oauth_token`, the crafts' and grades' `access`) on a non-default ref, keys no runner file reads; `config.ResolveKeepingRetired` stays, for the migration alone (RA8, F25); `gateway.go`'s `vertexNamedByTheFile` no longer counts a dropped `agent.auth` as naming Vertex, so a cloud run on a branch whose file writes the key goes the way a file without it goes (the service path), and its record names the dropped key (F4, F22, D3762). The exec hold (R8, D3764): for a local run only, `resolveConfig` keeps `config.RetiredAuthOf(data)` and `modelAuth` returns it (`vertex` when empty), so a local file writing `api-key`, `oauth` or `cascade` meets exactly the arm it meets on `main`; a cloud run never reads it.
- Files: `internal/runner/accountchoice.go`, `internal/runner/poolchoice.go`, `internal/runner/runner.go`, `internal/runner/gateway.go` (`vertexNamedByTheFile` and `modelAuth` only), `internal/runner/layer_test.go`, `internal/runner/noauth_model_path_test.go`, `internal/runner/exec_auth_hold_test.go` (new).
- Interfaces: consumes `config.RetiredAuthOf` (RA8).
- Tests: `TestABranchFileWithTheRetiredAuthRunsAsTheTableSays` (new), `TestLocalExecKeepsItsAuth` (new: a local run whose file writes each of the four values builds the upstream and environment it builds on `main`; a cloud run with the same file does not read it); RA4's `TestALaunchOnABranchFileWritingTheAuthReadsNone` is run too, since `runner.ResolveConfig` is what the CLI's launch reads call.
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestAuto|TestPool|Layer|NoAuth|TestABranchFileWithTheRetiredAuth|TestLocalExecKeepsItsAuth|Local' -count=1`
- Red step: `TestABranchFileWithTheRetiredAuthRunsAsTheTableSays` fails: the oauth account walk runs; `TestLocalExecKeepsItsAuth` fails once `Resolve` drops the key and before the raw read exists.
- Depends on: RA10 (kept: one file, `runner/gateway.go`); RA8 (kept: interface, `config.RetiredAuthOf`; it does not lengthen the path, both are level 1).
- Commit: `retire-agent-auth RA11: the runner's account walk reads no auth, and local exec holds its auth`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA12: the job spec reads no auth
- Acceptance: `infra/spec.go`, `chain_spec.go`, `tfvars.go`, `projectjobs.go` and `retire.go` (its "agent.auth no longer mounts" message) read and say no auth; the repository's switch is `CredentialsServiceServesChains` and its address what `vertex` gets today; `CredentialsServiceServes` (called from `budget_stops.go`, `validate.go`, `init_credentials.go`) and `CredentialsServiceAddress` (also `run.go`) keep their signatures; `mixedStageAccounts`' body goes (F3) and its exported wrapper `infra.MixedStageAccounts` answers nothing, for RA7's `init_credentials.go`, until RA27 deletes it; `reachesVertex` keeps today's answer, true, so `enable_vertex` and `credentials_vertex_on` do not move (D3769); `variables.tf`'s `enable_vertex` description drops the key. No Terraform plan changes.
- Files: `internal/infra/spec.go`, `internal/infra/chain_spec.go`, `internal/infra/tfvars.go`, `internal/infra/projectjobs.go`, `internal/infra/retire.go`, `deploy/terraform/gcp/modules/installation/variables.tf`, and their tests.
- Interfaces: none.
- Tests: `TestServiceSwitchIsTheChainArm` (new), `TestVertexEnablementUnchanged` (new), `TestNoJobAccountHoldsVertex`.
- Command: `go test ./internal/infra/ -run 'TestServiceSwitchIsTheChainArm|TestVertexEnablementUnchanged|TestNoJobAccountHoldsVertex' -count=1 && terraform fmt -check -recursive deploy/terraform`
- Red step: `TestServiceSwitchIsTheChainArm` fails while the switch still reads the auth.
- Depends on: none.
- Commit: `retire-agent-auth RA12: the job spec reads no auth`
- Reviewer tier: opus, with a mandatory independent review; `--security` (IAM).

### RA13: the serving path's comments name no auth
- Acceptance: `internal/credsvc`, `internal/creds`, `internal/projectpolicy` and `internal/gateway` name no auth mode in comments or test names, and no comment names a function that no longer exists (`ValidAuthMode`, `ValidAuthAccount`) (F18).
- Files: `internal/credsvc/pool.go`, `internal/credsvc/provider_wire.go`, `internal/creds/select.go`, `internal/projectpolicy/policy.go`, `internal/projectpolicy/stage_accounts_test.go`, `internal/gateway/gateway.go`, plus `internal/credsvc/access_key_test.go`.
- Interfaces: none.
- Tests: `TestNoReaderOfTheRetiredKeys` (the existing guard), `TestTheRetiredAPIKeyNamesAnEntryTheBundleHolds`.
- Command: `go test ./internal/config/ -run 'TestNoReaderOfTheRetiredKeys' -count=1 && go test ./internal/credsvc/ -run 'TestTheRetiredAPIKeyNamesAnEntryTheBundleHolds' -count=1`
- Red step: none (comments); the commit proves it with `git grep -n -i 'agent\.auth\|auth mode' internal/credsvc internal/creds internal/projectpolicy internal/gateway` printing nothing.
- Depends on: none.
- Commit: `retire-agent-auth RA13: the serving path's comments name no auth`
- Reviewer tier: opus (security path, comment-only change).

### RA14: a run's cost reads no auth
- Acceptance: `runstore.ModelBasis` and `CredentialForAuth` take no auth; a new record writes `model_basis: api_list` (true once RA11 lands too, F10) and readers keep `subscription` for old records (R4); `runner/cost.go`, `stephook.go`, `triage_stage.go` and `creds_wait.go` (a comment) read and name no auth.
- Files: `internal/runstore/cost.go`, `internal/runstore/runstore.go`, `internal/runner/cost.go`, `internal/runner/stephook.go`, `internal/runner/triage_stage.go`, `internal/runner/creds_wait.go`, and their tests.
- Interfaces: none outside the binary; `model_basis` keeps its values (D3767).
- Tests: `TestNewRecordBasisIsAPIList` (new), `TestOldSubscriptionRecordStillReads` (new).
- Command: `go test ./internal/runstore/ -run 'Basis|Cost' -count=1 && go test -timeout 40m ./internal/runner/ -run 'Cost|StepHook|Triage' -count=1`
- Red step: `TestNewRecordBasisIsAPIList` fails while the basis is read from the auth.
- Depends on: none.
- Commit: `retire-agent-auth RA14: a run's cost reads no auth`
- Reviewer tier: standard.

### RA15: the settings rows lose their auth default
- Acceptance: the retired rows `agent.auth` and `layer.defaults.agent.auth` stay (D3766, D3761) and lose their `vertex` default and their read of `config.DefaultAgentAuth` and `config.AgentAuths`, in the registry and in `schemas/settings.schema.json`, whose `version` stays 1.
- Files: `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `internal/settings/defaults_test.go`, `schemas/settings.schema.json`.
- Interfaces: two rows lose a default value; no member of the document's shape changes.
- Tests: `TestRegistryCoversEveryConfigField`, `TestSettingsSchema` (schemas).
- Command: `go test ./internal/settings/ -count=1 && go test ./schemas/ -run 'TestSettingsSchema' -count=1`
- Red step: a registry test asserting the retired rows carry no default fails.
- Depends on: none.
- Commit: `retire-agent-auth RA15: the settings rows lose their auth default`
- Reviewer tier: standard.

### RA16: the wire descriptions name no auth
- Acceptance: `oauth_account`'s descriptions in `result.schema.json`, `run-summary.schema.json` and `task.schema.json`, the `pending-steps.schema.json` example and the Go doc comments of `runstore.Record.OAuthAccount`, `task.Spec`'s account field, `runindex` and `runview` say "the Claude account the credentials service served"; no field is renamed or retyped (D3767).
- Files: `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `schemas/task.schema.json`, `schemas/pending-steps.schema.json`, `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json` (their sensitivity-floor text), `internal/runstore/runstore.go`, `internal/task/task.go`, `internal/runview/runview.go`, `internal/runindex/contract.go`. Comments and descriptions only.
- Interfaces: none (descriptions only).
- Tests: `go test ./schemas/` (schema validity).
- Command: `go test ./schemas/ -count=1 && go test ./internal/runstore/ ./internal/task/ -count=1`
- Red step: none (descriptions); the grep of the six files prints nothing.
- Depends on: RA14 (kept: one file, `runstore.go`).
- Commit: `retire-agent-auth RA16: the wire descriptions name no auth`
- Reviewer tier: standard.

### RA17: the run feed stops carrying an auth
- Acceptance: the registry entry (`budget.AgentEntry.Auth`, written in `runner/budget_session.go`) and `fugaro budget --json` stop writing `auth`; the rules leaf stays, and an older image's entry with `auth` is still accepted (F8, F9, D3763).
- Files: `internal/runner/budget_session.go`, `internal/budget/model.go`, `internal/budget/registry.go`, `internal/cli/budget.go`, and their tests.
- Interfaces: `budget --json`'s `auth` (omitempty) is absent; `AgentEntry.Auth` stays decodable for RA26's reader of older entries.
- Tests: `TestRegistryEntryCarriesNoAuth` (new, in `internal/runner`, where the entry is written), `TestAllowedPaths` (firebase emulator; an entry with `auth` is still accepted).
- Command: `go test -timeout 40m ./internal/runner/ -run 'TestRegistryEntryCarriesNoAuth' -count=1 && go test ./internal/cli/ -run 'TestBudget' -count=1 && go test -tags firebase ./internal/budget/rules/ -run 'TestAllowedPaths' -count=1` (the last where the emulator is installed)
- Red step: `TestRegistryEntryCarriesNoAuth` fails: the entry still names the auth.
- Depends on: none.
- Commit: `retire-agent-auth RA17: the run feed stops carrying an auth`
- Reviewer tier: standard.

### RA26: `watch --json` writes the auth mark only
- Rules: `.claude/rules/console.md` (it edits `console/docs/json-contract.md`).
- Acceptance: `runs[].auth` is `-` for every run, queued and finished included; `notional` is no longer derived from an `oauth` entry for a new run, and an older entry that still says `oauth` keeps its `notional` (F8, D3763); `console/docs/json-contract.md` says so.
- Files: `internal/watch/build.go`, `internal/watch/json.go`, `internal/watch/finished.go`, `internal/watch/queued.go`, `console/docs/json-contract.md`, and their tests.
- Interfaces: `watch --json`'s `runs[].auth` keeps its D3070 meaning and stays required.
- Tests: `TestWatchJSONKeepsTheAuthMark` (new), `TestOlderOAuthEntryStaysNotional` (new).
- Command: `go test ./internal/watch/ -run 'TestWatchJSONKeepsTheAuthMark|TestOlderOAuthEntryStaysNotional' -count=1`
- Red step: `TestWatchJSONKeepsTheAuthMark` fails: an entry naming `cascade` is written as `cascade`.
- Depends on: none.
- Commit: `retire-agent-auth RA26: watch --json writes the auth mark only`
- Reviewer tier: standard.

### RA18: the console draws no auth mode
- Acceptance: the Live screen draws no auth cell; `runs[].auth` decodes when absent or `-`; `authModeOf`, `NO_AUTH_MODE` and their tests go; `console/README.md` names no `agent.auth`; the credentials-service screen's problem texts name no key (D3763).
- Files: `console/src/shared/schema.ts`, `console/src/renderer/screens/live.ts`, `console/src/source/redact.ts`, `console/test/unit/run-source.test.ts`, `console/test/unit/credentialsservice.test.ts`, `console/README.md`.
- Interfaces: consumes RA26's contract (the key stays `-`), which is already today's document: no edge.
- Tests: the two unit files.
- Command: `cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 run-source credentialsservice`
- Red step: a decoder test with `auth` absent fails: the key is required.
- Depends on: none.
- Commit: `retire-agent-auth RA18: the console draws no auth mode`
- Reviewer tier: standard. Ships in the next console release.

### RA19: ee reads no auth
- Acceptance: `ee/ab/launch.go` and `ee/ab/admit.go` read no auth; their tests set none.
- Files: `ee/ab/launch.go`, `ee/ab/admit.go`, `ee/ab/admit_test.go`, `ee/ab/judge_test.go`.
- Interfaces: none.
- Tests: the two test files.
- Command: `go test ./ee/ab/ -count=1`
- Red step: a test asserting an arm's agent carries no auth fails.
- Depends on: none.
- Commit: `retire-agent-auth RA19: ee reads no auth`
- Reviewer tier: standard.

### RA27: the shared helpers go
- Acceptance: the helpers the conventions list are deleted or lose their auth parameter, and their callers with them: `infra.CredentialsServiceServes`, `CredentialsServiceAddress`'s auth, `config.CheckCascadeGateway`, `config.ServiceServedAuths`, `runner.GatewayOn`'s, `ServiceSwitchedAuth`'s and `RoutingInertReason`'s auth, `checkProjectJobAccount`'s auth, `checkoutAgentAuth`, `repoServiceAuth`, `credentialsServiceLaunchEnv`'s auth, `poolVertexAuth`; `modelAuth`, `servedAuth`, `agent.EnvSpec.Auth` and `GatewayVars`' auth stay, reduced to the exec hold (R8, D3764): a cloud run passes `vertex` or the served arm, a local run its raw value; no non-test file outside `internal/config` reads `Agent.Auth` after it.
- Files: `internal/infra/spec.go`, `internal/config/validate.go`, `internal/config/providers.go`, `internal/runner/gateway.go`, `internal/runner/routing.go`, `internal/runner/projectjob.go`, `internal/runner/poolchoice.go`, `internal/runner/agentenv.go`, `internal/runner/directcall.go`, `internal/runner/cost.go`, `internal/runner/stephook.go`, `internal/runner/triage_stage.go`, `internal/runner/runner.go`, `internal/agent/env.go`, `internal/cli/run.go`, `internal/cli/validate.go`, `internal/cli/claude_gate.go`, `internal/cli/launch_batch.go`, `internal/cli/launch_identity.go`, `internal/cli/launch_budget.go`, `internal/cli/budget_stops.go`, `internal/cli/init_credentials.go`, `internal/config/no_auth_reader_test.go` (new, the guard below), and the tests that call them. A compile-driven deletion: many files, a line or two each. If it passes the run's cap it splits by package (runner and agent, cli, infra and config), each needing the last.
- Interfaces: none left.
- Tests: `TestNoReaderOfTheAuthOutsideConfig` (new: a `go/parser` sweep of every non-test file outside `internal/config`), RA11's `TestLocalExecKeepsItsAuth`.
- Command: `go build ./... && go vet ./... && go test ./internal/config/ -run 'TestNoReaderOfTheAuthOutsideConfig' -count=1`, then the targeted tests the build names.
- Red step: `TestNoReaderOfTheAuthOutsideConfig` fails on the helpers.
- Depends on: RA2–RA12, RA14, RA17, RA19, RA26 (kept, behaviour: a helper goes only once every task that collapsed its callers has landed).
- Commit: `retire-agent-auth RA27: the shared helpers go`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA20: the field goes
- Acceptance: `config.Agent.Auth`, `LayerAgent.Auth`, `AgentAuths`, `KnownAgentAuth`, `DefaultAgentAuth`, `AuthCascade`, `AuthAPIKey`, `AuthOAuth`, every remaining accessor is deleted (`authVertex` in `infra/spec.go`, `cli/update_repoauth.go` and `routing/migrate.go` goes with RA27 and RA20's migration edits); the comments in `config/lifted.go`, `config/providers.go`, `craft/access.go` and `localcfg/localcfg.go` name no auth; the retired-key table keeps `agent.auth` (D3761); the key is dropped from the tree before every strict decode (`decodeBytes`, and `decodeTree` in resolve's layer arm, its keep-retired arm and `AgentOf`), so every caller (`resolve`, `AgentOf`, `RepoOf`, `SecurityOf`, which the credentials service's workflow secrets and `cli/security.go` read) gets it and a branch file that writes it is dropped and named and a default-branch one is refused with the fix (F12); `craft/legacy.go`'s and `routing/migrate.go`'s string field (`LegacyInput.Auth`, `routing.Repo.Auth`, filled from `config.RetiredAuthOf` by RA8), and the exec hold's arms (`agent/env.go`, `runner/gateway.go`, R8), compare against local literals instead of the deleted constants, with no change of behaviour; `fugaro update` at the previous release converges. The field's deletion is not ordered after the exec spec (O7): the hold reads bytes, not `Config`.
- Files: `internal/agent/env.go` and `internal/runner/gateway.go` (constants to literals only), `internal/config/config.go`, `internal/config/layer.go`, `internal/config/defaults.go`, `internal/config/resolve.go`, `internal/config/lifted_drop.go`, `internal/config/validate.go` (the `KnownAgentAuth` check), `internal/config/providers.go`, `internal/config/routing.go`, `internal/config/access_names.go`, `internal/config/lifted.go`, `internal/craft/legacy.go`, `internal/craft/access.go`, `internal/routing/migrate.go`, `internal/cli/update_repoauth.go`, `internal/localcfg/localcfg.go`, `internal/cli/docs_credentials_auth_list_test.go` (it parses `AgentAuths`), the new update test's file, and the test files that use the deleted constants (about 40, compile-driven). If it passes the run's cap it splits: config and migration first, test files after.
- Interfaces: consumes `config.RetiredAuthOf` (RA8).
- Tests: `TestRetiredAuthIsDroppedOnEveryRef` (new), `TestUpdateConvergesWithTheRetiredAuth` (new), `TestRetiredKeysAreRejectedWithTheFix`, RA11's `TestLocalExecKeepsItsAuth`.
- Command: `go build ./... && go vet ./... && go test ./internal/config/ ./internal/routing/ ./internal/craft/ -count=1 && go test ./internal/cli/ -run 'TestUpdateConvergesWithTheRetiredAuth|TestUpdateRewritesThePublishedLayer|TestUpdateConvergesFromRelease1' -count=1`
- Red step: `TestRetiredAuthIsDroppedOnEveryRef` fails once the field is deleted and the drop still follows the strict decode.
- Depends on: RA27 (kept, behaviour: no reader outside config is left; a stub cannot stand in for a deleted field); RA8 (kept: `RetiredAuthOf` must exist); RA15 (kept: the settings rows read `DefaultAgentAuth` and `AgentAuths`).
- Commit: `retire-agent-auth RA20: the field goes`
- Reviewer tier: opus, with a mandatory independent review; `--security` (the refusal and the resolve).

### RA21: the security documents describe no auth mode
- Acceptance: `SECURITY.md`, `website/content/security.md` and `.claude/rules/credentials-service.md` describe the jobs' mounts and the service by the routing table, not by auth mode; their pinned tests change with them.
- Files: `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md`, and the docs tests that pin those sentences.
- Interfaces: none.
- Tests: `go test ./internal/cli/ -run Docs`; `website/` `npm run check`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: none (docs).
- Depends on: none (they describe what release 2 already shipped).
- Commit: `retire-agent-auth RA21: the security documents describe no auth mode`
- Reviewer tier: opus (security-reviewer by path).

### RA22: the user guides describe no auth mode
- Acceptance: `docs/multi-model.md`, `docs/dogfooding.md`, `docs/project-layer.md`, `docs/git-providers.md` and `docs/project-claude-accounts.md` name no auth mode.
- Files: those five, and the docs tests that pin them.
- Interfaces: none.
- Tests, Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: none.
- Commit: `retire-agent-auth RA22: the user guides describe no auth mode`
- Reviewer tier: standard.

### RA23: the design and operator documents describe no auth mode
- Acceptance: `docs/design/v1.md`, `docs/recipes.md`, `docs/release.md`, `docs/credentials-service/runbook.md`, `docs/credentials-service/README.md` and `docs/credentials-service/default-on.md` name no auth mode.
- Files: those six, and the docs tests that pin them.
- Interfaces: none.
- Tests, Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: none.
- Commit: `retire-agent-auth RA23: the design and operator documents describe no auth mode`
- Reviewer tier: standard.

### RA24: the live-check scripts set no auth
- Acceptance: each of the 20 files (13 checks' scripts and their `_test.sh`) is classed against `docs/gcp-live-checklist.md`: a passed or withdrawn check's script that exists only for an old mode is deleted with its test and its checklist row says so; a pending check's script sets no key; `check-885-retired-keys.sh` stays (D3765). The class of each is listed in the pull request.
- Files: `scripts/live-checks/check{139,191,193,330,50,521,591,610,611,810,811,920}*.sh` as classed, `docs/gcp-live-checklist.md` (the classed rows only), `docs/secrets-brokering/check191-steps.md`, `docs/secrets-brokering/image-secrets/check920-steps.md`, `scripts/live_checks_test.go` (its pairs table), and the docs tests that pin a deleted script's path (`docs_project_centric_test.go`, `docs_checks_520_521_test.go`, `docs_secrets_brokering_test.go`, `doctor_brokering_test.go`, as the class requires).
- Interfaces: none.
- Tests: each kept script's `_test.sh`.
- Command: `bash` each touched `_test.sh`, then `go test ./scripts/ -count=1 && go test ./internal/cli/ -run 'Docs|TestDoctorBrokering' -count=1`
- Red step: none.
- Depends on: none.
- Commit: `retire-agent-auth RA24: the live-check scripts set no auth`
- Reviewer tier: standard. Owner-run: none; the owner reads the class list before merge.

### RA25: the guard
- Acceptance: a test fails on any line matching `agent\.auth|agent_auth|auth: oauth|auth mode` (case-insensitive) or, case-sensitive and as whole identifiers, the Go names of A1, outside an allow-list of paths, each with its reason. The allow-list: every `docs/<folder>/` (specs, plans and audits are history, D3760) except the current-state files RA21–RA24 clean; `docs/releases/`; `docs/status.md` (the merger's, CLAUDE.md) and `docs/gcp-live-checklist.md` (records); `internal/config/scope.go`'s retired row, `retired*.go` and their tests (`retired_refuse_test.go`, `retired_readers_guard_test.go`); `config.RetiredAuthOf`, `ResolveKeepingRetired` and the migration readers (`models_write.go`, `update_routing_migrate.go`, `update_repoauth.go`, `update_layer_routing.go`, `craft/legacy.go`, `routing/migrate.go`); the migration fixtures (`internal/routing/testdata/migrate/`, `internal/cli/testdata/craft_model_checkout.yaml`, `writer_gaps.golden`); any test whose fixture writes the key to exercise its refusal or its drop, each named; `docs/project-layer.md`'s scope-table row (`TestScopeTableMatchesDocs` pins it, D3761); RA20's update test; `check-885-retired-keys*.sh`; the rules leaf and the watch mark (D3763) and `schemas/schemas_test.go`'s retirement check; the exec hold (R8, D3764), by line and not by file, each entry's reason "local exec routing: its own spec (owner 2026-12-05)": the raw read in `runner.go` and `modelAuth`'s local arm, `cascadeLocalRefusal`, `gatewayUpstream`'s local arms and `checkBudget`'s local refusal in `runner/gateway.go`, `agent/env.go`'s `api-key` and `oauth` arms and their messages, the tests of those arms, and `internal/e2e/live_gateway_test.go`'s fixture; and the guard itself. An allow-listed path or line that no longer matches fails too, so the exec spec's plan removes the exec entries with the hold. It follows `retired_readers_guard_test.go`'s pattern (R6).
- Files: `internal/config/retired_auth_guard_test.go` (new).
- Interfaces: none.
- Tests: `TestNoAgentAuthOutsideTheAllowList`.
- Command: `go test ./internal/config/ -run 'TestNoAgentAuthOutsideTheAllowList' -count=1`
- Red step: the test, written first, fails on every file the other tasks have not yet cleaned; it is committed once it passes.
- Depends on: RA1, RA13, RA15, RA16, RA18, RA20, RA21, RA22, RA23, RA24, RA26, RA28 (kept, behaviour: it asserts their result).
- Commit: `retire-agent-auth RA25: the guard`
- Reviewer tier: standard.

### RA28: test fixtures name no auth
- Acceptance: no test or testdata file names the auth except those RA25 allow-lists by name: fixtures that write `auth: oauth` and similar only to set an old mode (for example `internal/e2e/budget_test.go`, `projectsecrets_test.go`, `update_test.go`, `internal/runner/golden_test.go`, `internal/infra/tf/project_golden_test.go`, `internal/cli/accounts_rm_test.go`, `internal/cli/update_*_test.go`) drop the line, and goldens are regenerated. The exec hold's tests and the live gateway fixture keep theirs (R8, D3764).
- Files: the test and testdata files the guard's first run names (about 100, one line each). If it passes the run's cap it splits by package.
- Interfaces: none.
- Tests: the touched packages' targeted tests; RA25's guard run with an empty allow-list for test files as the checklist.
- Command: `go test ./internal/e2e/ ./internal/infra/... ./internal/projectpolicy/ -count=1`, then `go test -timeout 40m ./internal/runner/ ./internal/cli/ -run '<the touched tests>' -count=1`
- Red step: none: a fixture sweep.
- Depends on: RA20 (kept, behaviour: a fixture may lose the key only once nothing reads it).
- Commit: `retire-agent-auth RA28: test fixtures name no auth`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks | Why it waits |
| --- | --- | --- |
| 1 | RA1, RA2, RA3, RA5, RA6, RA8, RA9, RA10, RA12, RA13, RA14, RA15, RA17, RA18, RA19, RA21, RA22, RA23, RA24, RA26 (20) | nothing |
| 2 | RA4 (RA3), RA7 (RA2), RA11 (RA10, RA8), RA16 (RA14) | one shared file each; RA11 also `config.RetiredAuthOf` |
| 3 | RA27 | every caller collapsed |
| 4 | RA20 | no reader outside config |
| 5 | RA28 | the field is gone |
| 6 | RA25 | asserts the whole |

Critical path, as `fugaro plan graph` reads it: RA10 → RA11 → RA27 → RA20 → RA28 → RA25 (six
tasks; RA8 → RA11, RA2 → RA7, RA3 → RA4 and RA14 → RA16 tie its first two steps). With no edge at all the path
would still be RA27 → RA20 → RA28 → RA25: the helpers, the field and the fixtures cannot go before
their readers.

## Dependencies broken and kept

The contract-first pass is on for this repository (`planning.decoupling`: true, read 2026-12-05).
**No edge is broken.** Every kept edge is one of two kinds:

- **One file** (RA3→RA4 `run.go`, RA2→RA7 `init.go` and `cli-reference.md`, RA10→RA11
  `runner/gateway.go`, RA14→RA16 `runstore.go`): two
  writers of one file in one level is a conflict, and the pairs are small.
- **Symbols across files** are not edges: the conventions' shared-helper rule keeps every signature
  another task calls until RA27, so levels 1 and 2 build in any merge order. That rule is this plan's one
  contract; it needs no task of its own because it adds no code.
- **Behaviour** (readers → RA27 → RA20, all → RA25): deleting a helper needs every caller collapsed,
  deleting the field needs every reader gone, and the guard asserts the result. A contract cannot stand in for either (R5).

RA8 produces `config.RetiredAuthOf`, the one new interface; RA11 (the exec hold, D3764) and RA20
consume it and wait on RA8. The edge RA8 → RA11 is kept rather than broken: a Go stub of the function
would collide with RA8's definition when both merge, and the edge adds no level.

## Shared files

| File | Writers | Level |
| --- | --- | --- |
| `internal/cli/run.go` | RA3, RA4 | 1, 2 |
| `internal/cli/init.go` | RA2, RA7 | 1, 2 |
| `internal/cli/models_write.go` | RA8 | 1 |
| `internal/cli/run.go`, `validate.go`, `launch_budget.go`, `budget_stops.go`, `init_credentials.go`, `claude_gate.go`, `launch_batch.go` | their level-1 or level-2 task, then RA27 | 1–2, 3 |
| `internal/runner/routing.go`, `projectjob.go`, `agentenv.go`, `directcall.go`, `cost.go`, `stephook.go`, `triage_stage.go`, `runner.go` | their level-1 or level-2 task, then RA27 | 1–2, 3 |
| `internal/infra/spec.go`, `internal/agent/env.go` | RA12, RA9, then RA27 (and RA20 for `env.go`'s constants) | 1, 3, 4 |
| `internal/runstore/runstore.go` | RA14, RA16 | 1, 2 |
| `internal/config/validate.go` | RA6, RA27 | 1, 3 |
| `internal/config/resolve.go` | RA20 | 4 |
| `internal/runner/gateway.go` | RA10, RA11, RA27, RA20 | 1, 2, 3, 4 |
| `website/content/cli-reference.md` | RA2, RA7 | 1, 2 |
| `internal/runner/poolchoice.go` | RA11, RA27 | 2, 3 |
| `docs/gcp-live-checklist.md` | RA24 | 1 |
| `internal/cli/testdata/laconic_allowlist.txt` | RA5, RA4 | 1, 2 |
| `internal/cli/docs_credentials_auth_list_test.go` | RA1, RA20 | 1, 4 |
| `website/content/security.md` | RA21 | 1 |

No level holds two writers of one file. Test files: each task edits the tests of its own source files;
a test file that exercises two tasks' files is edited by the earlier task only, and the later one
rebases on it.

## The estimate

`fugaro plan graph` (0.34.1) printed **no estimate line** for this plan. It read the graph with no
refusal: 28 tasks, 36 edges, six levels, critical path RA10 → RA11 → RA27 → RA20 → RA28 → RA25, no edge broken. Any
estimate is informational and reserves no budget.

## Checks the plan takes

None. No check number is reserved. U1 stays open: narrowing the Vertex enablement is not in this plan
(D3769).

## After deploy

None beyond `fugaro update`: X5 already strips the layer key, and no task adds a migration step. The
notes of the release that carries RA11 say that a cloud run on a branch whose file still writes
`agent.auth` now takes the credentials service's path (D3762), and that a local `fugaro exec` is
unchanged (D3764); the release that carries RA4 says a shared project job's runs now carry the
service's address and `--context` works there (D3768); the release that carries RA17 and the console
release that carries RA18 note the feed change.
