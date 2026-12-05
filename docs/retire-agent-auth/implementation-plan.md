# Retire agent.auth: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only;
nothing is implemented; no task is approved.** Each task needs the owner's explicit go. Decisions
D3760–D3768 are open: the tasks below are written to the recommendations, and a different answer
reshapes the tasks named beside it.

| Decision | Recommendation the plan assumes | Tasks it shapes |
| --- | --- | --- |
| D3760 | history stays; guard allow-lists it | RA25 |
| D3761 | migration reader stays as one retired-key row and a raw read | RA8, RA20, RA25 |
| D3762 | runner reads with `Resolve`; `ResolveKeepingRetired` goes | RA11 |
| D3763 | `watch --json` keeps `auth: "-"`; registry and `budget --json` stop writing it; rules leaf stays | RA17, RA18 |
| D3764 | local exec is Vertex, as today | RA10 |
| D3765 | dead check scripts deleted, pending ones rewritten, Check 885 kept | RA24 |
| D3766 | settings rows removed, no version bump | RA15 |
| D3767 | `oauth_account`, `model_basis` keep their names | RA14, RA16 |
| D3768 | `--context` refusal stays, reworded | RA4 |

## Conventions every task follows

- `CLAUDE.md` and the rules files the touched paths load: `.claude/rules/credentials-service.md`
  (RA13, RA21), `.claude/rules/console.md` (RA18), `.claude/rules/website.md` (RA7, RA21),
  `.claude/rules/terraform.md` (RA12), `.claude/rules/ee.md` (RA19).
- **R1 is the rule of every reader task:** a branch on the auth collapses to the arm `vertex` takes
  today; the other arms and their tests are deleted, not ported. A `vertex` arm that looks wrong is
  reported in the pull request, not fixed.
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

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A branch file that still writes `agent.auth` is dropped and named on every ref, never a strict-decode failure | RA20 `TestRetiredAuthIsDroppedOnEveryRef` |
| An installation and a project layer at any older release converge with `fugaro update` alone | RA20 `TestUpdateConvergesWithTheRetiredAuth` |
| No job environment gains a credential (the served arm stays the only one) | RA9 `TestBuildEnvHasNoAuthArm` |
| The credentials-service switch and address keep today's answer | RA12 `TestServiceSwitchIsTheChainArm` |
| A deployed console still decodes `watch --json` | RA17 `TestWatchJSONKeepsTheAuthMark` |
| A run in flight on the previous image still writes its registry entry | RA17's emulator test |
| No new reader or text of the key outside the allow-list | RA25 `TestNoAgentAuthOutsideTheAllowList` |

## Slices

1. **Stop teaching it** (RA1, RA2, RA21–RA23): what a user reads stops naming a refused key.
2. **Readers collapse to vertex** (RA3–RA14, RA17, RA19): every package reads no auth; the field still
   exists.
3. **Formats** (RA15, RA16, RA18): settings rows, schema wording, the console.
4. **The field goes** (RA20), **scripts** (RA24), **the guard** (RA25).

## Tasks

### RA1: the examples stop teaching the refused key
- Acceptance: `README.md`'s example `fugaro.yaml` and "Spend caps" bullet, `deploy/sandbox/fugaro.yaml` and `internal/config/example.yaml` name no `agent.auth`; each `fugaro.yaml` among them resolves on the default branch with no problem (F1).
- Files: `README.md`, `deploy/sandbox/fugaro.yaml`, `internal/config/example.yaml`, `internal/cli/docs_retire_agent_auth_test.go` (new).
- Interfaces: none.
- Tests: `TestDocsExamplesResolveOnTheDefaultBranch`.
- Command: `go test ./internal/cli/ -run 'Docs' -count=1 && go test ./internal/config/ -run 'Example|Budget' -count=1`
- Red step: the new test fails on `README.md`'s `auth: oauth`.
- Depends on: none.
- Commit: `retire-agent-auth RA1: the examples stop teaching the refused key`
- Reviewer tier: standard.

### RA2: `fugaro lift` proposes no auth
- Acceptance: `lift` writes and asks no `agent.auth`; `authEdit` and `AuthOptions` are gone; `init --ask`'s help no longer says it asks for one (F2).
- Files: `internal/lift/models.go`, `internal/lift/lift.go`, `internal/lift/models_test.go`, `internal/cli/init.go` (the `--ask` help line only).
- Interfaces: none.
- Tests: `TestPlanModelsProposesNoAuth` (replaces `TestPlanModelsSetsTheAuthTheRepositoriesWrite`).
- Command: `go test ./internal/lift/ -run 'TestPlanModels' -count=1`
- Red step: the new test fails: the plan still carries `project: agent.auth -> ...`.
- Depends on: none.
- Commit: `retire-agent-auth RA2: lift proposes no auth`
- Reviewer tier: standard.

### RA3: the mixed-account rule goes
- Acceptance: `config.CheckMixBudget`, `run.go`'s `mixedStageAccount`, `mixedRunAccount` and the default-account check's `api-key` arm are deleted with their tests; a launch behaves as on `main` (F3).
- Files: `internal/config/stage_accounts.go`, `internal/config/stage_accounts_test.go`, `internal/cli/run.go`, `internal/cli/run_stage_account_test.go`, `internal/cli/docs_mixed_credentials_test.go`.
- Interfaces: none.
- Tests: `TestRunStageAccount` (the surviving cases), `TestDocsMixedCredentials`.
- Command: `go test ./internal/config/ -run 'StageAccount' -count=1 && go test ./internal/cli/ -run 'TestRunStageAccount|TestDocsMixedCredentials|TestCascadeStageAccounts' -count=1`
- Red step: a test asserting `CheckMixBudget` is gone (`go doc` via `go/parser` of the package) fails.
- Depends on: none.
- Commit: `retire-agent-auth RA3: the mixed-account rule goes`
- Reviewer tier: standard.

### RA4: the launch gates read no auth
- Acceptance: `run.go`'s account gate (`claudeAccountAllowed`, `checkoutAgentAuth`, the ref's auth read), `cascadeLaunchRefusal`, `claude_gate.go` and `project_job.go`'s `projectJobAgentAuth` read no auth; the `--context` refusal keeps its behaviour and drops the key from its words (D3768); the service address on an execution is unchanged (F5).
- Files: `internal/cli/run.go`, `internal/cli/claude_gate.go`, `internal/cli/project_job.go`, and the tests of these three.
- Interfaces: none.
- Tests: `TestLaunchGatesReadNoAuth` (new), `TestContextRefusalNamesNoAuth` (new).
- Command: `go test ./internal/cli/ -run 'TestLaunchGatesReadNoAuth|TestContextRefusalNamesNoAuth|TestClaudeAccount|TestProjectJob' -count=1`
- Red step: `TestContextRefusalNamesNoAuth` fails: the message says "agent.auth: cascade".
- Depends on: RA3 (kept: one file, `run.go`).
- Commit: `retire-agent-auth RA4: the launch gates read no auth`
- Reviewer tier: opus, with a mandatory independent review (`fugaro review --pr N`); launched with `--security`.

### RA5: budget, batch, follow-up and attach read no auth
- Acceptance: `launch_budget.go`'s three `oauth` checks and its oauth-needs-the-service refusal, `launch_batch.go`, `followup.go`, `run_attach.go` and `budget_stops.go` read no auth and name none.
- Files: `internal/cli/launch_budget.go`, `internal/cli/launch_batch.go`, `internal/cli/followup.go`, `internal/cli/run_attach.go`, `internal/cli/budget_stops.go`, and their tests.
- Interfaces: none.
- Tests: `TestLaunchBudgetReadsNoAuth` (new), the existing tests of the five files.
- Command: `go test ./internal/cli/ -run 'TestLaunchBudget|TestLaunchBatch|TestFollowup|TestRunAttach|TestBudgetStops' -count=1`
- Red step: the new test fails on the `c.Agent.Auth == "oauth"` read.
- Depends on: none.
- Commit: `retire-agent-auth RA5: budget, batch, follow-up and attach read no auth`
- Reviewer tier: standard.

### RA6: validate and doctor read no auth
- Acceptance: `fugaro validate` and `fugaro doctor` print no auth line; `config.CheckCascadeGateway`, the `agent.compression` auth combination and the cascade `followup.allow_public` rule go from `internal/config/validate.go`; `KnownAgentAuth`'s check in `Validate` stays until RA20.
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
- Interfaces: none.
- Tests: `TestInitSecretsAskNoAuthEntry` (new), `TestCliRef` (ee/clidoc).
- Command: `go test ./internal/cli/ -run 'TestInitSecrets|TestInitCredentials' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: the new test fails: an oauth file still gets its own entry.
- Depends on: RA2 (kept: one file, `init.go`, and the `--ask` help it rewrites).
- Commit: `retire-agent-auth RA7: setup, init and secrets read and say no auth`
- Reviewer tier: opus, with a mandatory independent review (the credentials service switch).

### RA8: update, project and craft read no auth
- Acceptance: `update_repo_records.go`, `upgrade_cloud.go`, `craft.go`, `project_cmd.go` and `models_write.go` read no `cfg.Agent.Auth`; `models_write.go` resolves with `config.Resolve` (D3762); the routing migration (`update_routing_migrate.go`, `update_repoauth.go`) reads the old value from the raw document through one config function, `config.RetiredAuthOf(data []byte) string`, not from `Config` (D3761).
- Files: `internal/cli/update_repo_records.go`, `internal/cli/upgrade_cloud.go`, `internal/cli/craft.go`, `internal/cli/models_write.go`, `internal/cli/update_routing_migrate.go`, `internal/cli/update_repoauth.go`, `internal/config/retired_auth.go` (new), and their tests.
- Interfaces: produces `config.RetiredAuthOf`, which RA20 keeps and `internal/craft/legacy.go` and `internal/routing/migrate.go` read once RA20 lands.
- Tests: `TestRetiredAuthOfReadsTheRawKey` (new), `TestUpdateConvergesFromRelease1`.
- Command: `go test ./internal/config/ -run 'TestRetiredAuthOf' -count=1 && go test ./internal/cli/ -run 'TestUpdateConvergesFromRelease1|TestUpdateDropsTheOldMembers|TestModelsWrite|TestCraft' -count=1`
- Red step: `TestRetiredAuthOfReadsTheRawKey` fails before the file exists.
- Depends on: none.
- Commit: `retire-agent-auth RA8: update, project and craft read no auth`
- Reviewer tier: opus (migration of installed state).

### RA9: the agent's environment has no auth arm
- Acceptance: `agent.BuildEnv` takes no auth: the served arm (`ChainServed`) and the Vertex arm are what remain, as `vertex` resolves today; `runner/agentenv.go` and `runner/directcall.go` read no auth; no environment gains a credential (A2, R1).
- Files: `internal/agent/env.go`, `internal/agent/env_test.go` (and the other `internal/agent` tests that set it), `internal/runner/agentenv.go`, `internal/runner/directcall.go`.
- Interfaces: `agent.Spec.Auth` is removed; the runner's one caller passes nothing.
- Tests: `TestBuildEnvHasNoAuthArm` (new), `TestNoCredentialInAnyEnvironment`.
- Command: `go test ./internal/agent/ -count=1 && go test -timeout 40m ./internal/runner/ -run 'AgentEnv|DirectCall' -count=1`
- Red step: `TestBuildEnvHasNoAuthArm` fails: the oauth arm still mounts a token.
- Depends on: none.
- Commit: `retire-agent-auth RA9: the agent's environment has no auth arm`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA10: the runner's gateway and routing read no auth
- Acceptance: `runner/gateway.go` (`upstream`, the enforce checks, `cascadeLocalRefusal`), `runner/routing.go` (the cascade switch and the review refusal) and `runner/projectjob.go` read no auth; a local run is Vertex on ADC through the gateway (D3764); the review class still takes the service upstream.
- Files: `internal/runner/gateway.go`, `internal/runner/routing.go`, `internal/runner/projectjob.go`, `internal/e2e/live_gateway_test.go` (the fixture's `auth: api-key` goes), and the runner tests of the three files.
- Interfaces: `modelAuth` becomes the review-class question it really asks, renamed `serviceUpstreamClass` or folded; no other package sees it.
- Tests: `TestGatewayUpstreamReadsNoAuth` (new), `TestReviewClassTakesTheService`.
- Command: `go test -timeout 40m ./internal/runner/ -run 'Gateway|Routing|ProjectJob|ReviewClass' -count=1 && go vet -tags live ./internal/e2e/`
- Red step: the new test fails on the `case "api-key"` upstream arm.
- Depends on: none.
- Commit: `retire-agent-auth RA10: the runner's gateway and routing read no auth`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA11: the runner's account walk reads no auth, and every ref drops the key
- Acceptance: `accountchoice.go` and `poolchoice.go` read no auth; `runner.go` resolves the file with `config.Resolve` (D3762); `config.ResolveKeepingRetired` and its tests are deleted; a run on a branch whose file writes `agent.auth: oauth` runs as `vertex` and its record names the dropped key (F4).
- Files: `internal/runner/accountchoice.go`, `internal/runner/poolchoice.go`, `internal/runner/runner.go`, `internal/config/resolve.go`, `internal/config/retired_refuse_test.go`, and the runner tests that call `ResolveKeepingRetired` (`layer_test.go`, `noauth_model_path_test.go`).
- Interfaces: none.
- Tests: `TestABranchFileWithTheRetiredAuthRunsAsTheTableSays` (new).
- Command: `go test ./internal/config/ -run 'TestRetired|TestResolve' -count=1 && go test -timeout 40m ./internal/runner/ -run 'AccountChoice|PoolChoice|Layer|NoAuth|ABranchFile' -count=1`
- Red step: the new test fails: the oauth account walk runs.
- Depends on: RA8 (kept: `models_write.go` is the other caller of the function it deletes).
- Commit: `retire-agent-auth RA11: the runner's account walk reads no auth`
- Reviewer tier: opus, with a mandatory independent review; `--security`.

### RA12: the job spec reads no auth
- Acceptance: `infra/spec.go`, `chain_spec.go`, `tfvars.go`, `projectjobs.go` and `retire.go` read no auth; `CredentialsServiceServes(installed, auth)` goes and the switch is `CredentialsServiceServesChains`; the address stays what `vertex` gets today; `mixedStageAccounts` goes (F3); `reachesVertex` is the chain's answer, with a test settling U1 (a repository whose table names no Vertex chain resolves no Vertex source); `variables.tf`'s `enable_vertex` description drops the key.
- Files: `internal/infra/spec.go`, `internal/infra/chain_spec.go`, `internal/infra/tfvars.go`, `internal/infra/projectjobs.go`, `deploy/terraform/gcp/modules/installation/variables.tf`, and their tests.
- Interfaces: none.
- Tests: `TestServiceSwitchIsTheChainArm` (new), `TestNoVertexWithoutAVertexChain` (new), `TestNoJobAccountHoldsVertex`.
- Command: `go test ./internal/infra/ -run 'TestServiceSwitch|TestNoVertex|TestNoJobAccountHoldsVertex|TestSpec' -count=1 && terraform fmt -check -recursive deploy/terraform`
- Red step: `TestNoVertexWithoutAVertexChain` fails: `enable_vertex` is planned true for every repository.
- Depends on: none.
- Owner-run: if `TestNoVertexWithoutAVertexChain` shows a call does reach Vertex with no chain (U1), the task stops and reports; no live check is added by this plan.
- Commit: `retire-agent-auth RA12: the job spec reads no auth`
- Reviewer tier: opus, with a mandatory independent review; `--security` (IAM).

### RA13: the serving path's comments name no auth
- Acceptance: `internal/credsvc`, `internal/creds`, `internal/projectpolicy` and `internal/gateway` name no auth mode in comments or test names, and no comment names a function that no longer exists (`ValidAuthMode`, `ValidAuthAccount`) (F18).
- Files: `internal/credsvc/pool.go`, `internal/credsvc/provider_wire.go`, `internal/creds/select.go`, `internal/projectpolicy/policy.go`, `internal/gateway/gateway.go`, plus `internal/credsvc/access_key_test.go`.
- Interfaces: none.
- Tests: `TestServingPathReadsNoRetiredKey` (the existing guard), the credsvc tests touched.
- Command: `go test ./internal/config/ -run 'TestServingPath' -count=1 && go test ./internal/credsvc/ -run 'AccessKey' -count=1`
- Red step: none (comments); the commit proves it with `git grep -n -i 'agent\.auth\|auth mode' internal/credsvc internal/creds internal/projectpolicy internal/gateway` printing nothing.
- Depends on: none.
- Commit: `retire-agent-auth RA13: the serving path's comments name no auth`
- Reviewer tier: opus (security path, comment-only change).

### RA14: a run's cost reads no auth
- Acceptance: `runstore.ModelBasis` and `CredentialForAuth` take no auth; a new record writes `model_basis: api_list` and readers keep `subscription` for old records (R4); `runner/cost.go`, `stephook.go` and `triage_stage.go` read no auth.
- Files: `internal/runstore/cost.go`, `internal/runstore/runstore.go`, `internal/runner/cost.go`, `internal/runner/stephook.go`, `internal/runner/triage_stage.go`, and their tests.
- Interfaces: none outside the binary; `model_basis` keeps its values (D3767).
- Tests: `TestNewRecordBasisIsAPIList` (new), `TestOldSubscriptionRecordStillReads` (new).
- Command: `go test ./internal/runstore/ -run 'Basis|Cost' -count=1 && go test -timeout 40m ./internal/runner/ -run 'Cost|StepHook|Triage' -count=1`
- Red step: `TestNewRecordBasisIsAPIList` fails while the basis is read from the auth.
- Depends on: none.
- Commit: `retire-agent-auth RA14: a run's cost reads no auth`
- Reviewer tier: standard.

### RA15: the settings registry has no auth row
- Acceptance: `agent.auth` and `layer.defaults.agent.auth` are gone from the registry and `schemas/settings.schema.json`, whose `version` stays 1 (D3766).
- Files: `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `internal/settings/defaults_test.go`, `schemas/settings.schema.json`.
- Interfaces: `fugaro settings --json` loses two rows; no member of the document's shape changes.
- Tests: `TestRegistryMatchesTheSchema`, `TestDefaults`.
- Command: `go test ./internal/settings/ -count=1 && go test ./schemas/ -count=1`
- Red step: a registry test asserting no row named `agent.auth` fails.
- Depends on: none.
- Commit: `retire-agent-auth RA15: the settings registry has no auth row`
- Reviewer tier: standard.

### RA16: the wire descriptions name no auth
- Acceptance: `oauth_account`'s descriptions in `result.schema.json`, `run-summary.schema.json` and `task.schema.json`, the `pending-steps.schema.json` example and the Go doc comments of `runstore.Record.OAuthAccount`, `task.Spec`'s account field, `runindex` and `runview` say "the Claude account the credentials service served"; no field is renamed or retyped (D3767).
- Files: `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `schemas/task.schema.json`, `schemas/pending-steps.schema.json`, `internal/runstore/runstore.go`, `internal/task/task.go`.
- Interfaces: none (descriptions only).
- Tests: `go test ./schemas/` (schema validity).
- Command: `go test ./schemas/ -count=1 && go test ./internal/runstore/ ./internal/task/ -count=1`
- Red step: none (descriptions); the grep of the six files prints nothing.
- Depends on: RA14 (kept: one file, `runstore.go`).
- Commit: `retire-agent-auth RA16: the wire descriptions name no auth`
- Reviewer tier: standard.

### RA17: the run feed stops carrying an auth
- Acceptance: the registry entry (`budget.AgentEntry.Auth`, written in `runner/budget_session.go`) and `fugaro budget --json` stop writing `auth`; `watch --json` writes `runs[].auth` as `-` always; the rules leaf stays, and an older image's entry with `auth` is still accepted (F8, F9, D3763); `console/docs/json-contract.md` says so.
- Files: `internal/runner/budget_session.go`, `internal/budget/model.go`, `internal/watch/json.go`, `internal/cli/budget.go`, `console/docs/json-contract.md`, and their tests.
- Interfaces: `watch --json`'s `runs[].auth` keeps its D3070 meaning; `budget --json`'s `auth` (omitempty) is absent.
- Tests: `TestWatchJSONKeepsTheAuthMark` (new), `TestRegistryEntryCarriesNoAuth` (new), the rules emulator test that writes an entry with `auth` (kept, proves the in-flight case).
- Command: `go test ./internal/watch/ ./internal/budget/ -run 'Auth|JSON|Entry' -count=1 && go test ./internal/cli/ -run 'TestBudget' -count=1`
- Red step: `TestRegistryEntryCarriesNoAuth` fails: the entry still names the auth.
- Depends on: none.
- Commit: `retire-agent-auth RA17: the run feed stops carrying an auth`
- Reviewer tier: standard.

### RA18: the console draws no auth mode
- Acceptance: the Live screen draws no auth cell; `runs[].auth` decodes when absent or `-`; `authModeOf`, `NO_AUTH_MODE` and their tests go; `console/README.md` names no `agent.auth`; the credentials-service screen's problem texts name no key (D3763).
- Files: `console/src/shared/schema.ts`, `console/src/renderer/screens/live.ts`, `console/test/unit/run-source.test.ts`, `console/test/unit/credentialsservice.test.ts`, `console/README.md`.
- Interfaces: consumes RA17's contract (the key stays `-`), which is already today's document: no edge.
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

### RA20: the field goes
- Acceptance: `config.Agent.Auth`, `LayerAgent.Auth`, `AgentAuths`, `KnownAgentAuth`, `DefaultAgentAuth`, `AuthCascade`, `AuthAPIKey`, `AuthOAuth`, `authVertex`, `poolVertexAuth` and every remaining accessor are deleted; the retired-key table keeps `agent.auth` (D3761); the drop runs on the tree before the strict decode, so a branch file that writes it is dropped and named and a default-branch one is refused with the fix (F12); `craft/legacy.go` and `routing/migrate.go` read the old value through `config.RetiredAuthOf`; `fugaro update` at the previous release converges.
- Files: `internal/config/config.go`, `internal/config/layer.go`, `internal/config/defaults.go`, `internal/config/resolve.go`, `internal/config/validate.go`, `internal/config/routing.go`, `internal/config/access_names.go`, `internal/craft/legacy.go`, `internal/routing/migrate.go`, and any test the build names (compile-driven deletion).
- Interfaces: consumes `config.RetiredAuthOf` (RA8).
- Tests: `TestRetiredAuthIsDroppedOnEveryRef` (new), `TestUpdateConvergesWithTheRetiredAuth` (new), `TestRetiredKeysAreRejectedWithTheFix`.
- Command: `go build ./... && go vet ./... && go test ./internal/config/ ./internal/routing/ ./internal/craft/ -count=1 && go test ./internal/cli/ -run 'TestUpdateConvergesWithTheRetiredAuth|TestUpdateRewritesThePublishedLayer' -count=1`
- Red step: `TestRetiredAuthIsDroppedOnEveryRef` fails once the field is deleted and the drop still follows the strict decode.
- Depends on: RA2–RA12, RA14, RA17, RA19 (kept, behaviour: the field can go only once no reader of it is left; a stub cannot stand in for a deleted field).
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
- Acceptance: `docs/design/v1.md`, `docs/recipes.md`, `docs/release.md` and `docs/credentials-service/runbook.md` name no auth mode.
- Files: those four, and the docs tests that pin them.
- Interfaces: none.
- Tests, Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: none.
- Commit: `retire-agent-auth RA23: the design and operator documents describe no auth mode`
- Reviewer tier: standard.

### RA24: the live-check scripts set no auth
- Acceptance: each of the 20 scripts is classed against `docs/gcp-live-checklist.md`: a passed or withdrawn check's script that exists only for an old mode is deleted with its test and its checklist row says so; a pending check's script sets no key; `check-885-retired-keys.sh` stays (D3765). The class of each is listed in the pull request.
- Files: `scripts/live-checks/check{139,191,193,330,50,521,591,610,611,810,811,920}*.sh` as classed, `docs/gcp-live-checklist.md` (the classed rows only).
- Interfaces: none.
- Tests: each kept script's `_test.sh`.
- Command: `for t in scripts/live-checks/*_test.sh; do bash "$t" || exit 1; done` over the touched ones, and `go test ./internal/cli/ -run Docs -count=1`
- Red step: none.
- Depends on: none.
- Commit: `retire-agent-auth RA24: the live-check scripts set no auth`
- Reviewer tier: standard. Owner-run: none; the owner reads the class list before merge.

### RA25: the guard
- Acceptance: a test fails on any line matching `agent\.auth|agent_auth|auth: oauth|auth mode` (case-insensitive) or the Go names of A1 outside an allow-list of paths, each with its reason: `docs/releases/`, the history folders of D3760, `docs/retire-agent-auth/`, `internal/config/scope.go`'s retired row and `retired*.go`, `config.RetiredAuthOf`, `update_layer_routing.go`, `check-885-retired-keys*.sh`, the rules leaf and `watch/json.go`'s mark (D3763), and the guard itself; an allow-listed path that no longer matches fails too.
- Files: `internal/config/retired_auth_guard_test.go` (new).
- Interfaces: none.
- Tests: `TestNoAgentAuthOutsideTheAllowList`.
- Command: `go test ./internal/config/ -run 'TestNoAgentAuthOutsideTheAllowList' -count=1`
- Red step: the test, written first, fails on every file the other tasks have not yet cleaned; it is committed once it passes.
- Depends on: RA1, RA15, RA16, RA18, RA20, RA21, RA22, RA23, RA24 (kept, behaviour: it asserts their result).
- Commit: `retire-agent-auth RA25: the guard`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks | Why it waits |
| --- | --- | --- |
| 1 | RA1, RA2, RA3, RA5, RA6, RA8, RA9, RA10, RA12, RA13, RA14, RA15, RA17, RA18, RA19, RA21, RA22, RA23, RA24 (19) | nothing |
| 2 | RA4 (RA3), RA7 (RA2), RA11 (RA8), RA16 (RA14) | one shared file each |
| 3 | RA20 | every reader gone |
| 4 | RA25 | asserts the whole |

Critical path, as `fugaro plan graph` reads it: RA2 → RA7 → RA20 → RA25 (four tasks; RA3 → RA4,
RA8 → RA11 and RA14 → RA16 tie it). With no edge at all the path would still be
RA20 → RA25: the field cannot go before its readers.

## Dependencies broken and kept

The contract-first pass is on for this repository (`planning.decoupling`: true, read 2026-12-05).
**No edge is broken.** Every kept edge is one of two kinds:

- **One file** (RA3→RA4 `run.go`, RA2→RA7 `init.go`, RA8→RA11 `models_write.go`'s caller of the
  function RA11 deletes, RA14→RA16 `runstore.go`): two writers of one file in one level is a conflict,
  and the pairs are small.
- **Behaviour** (all → RA20, all → RA25): deleting a field needs every reader gone, and the guard
  asserts the result. A contract cannot stand in for either (R5).

RA8 produces `config.RetiredAuthOf`, the one new interface; RA20 is its only other consumer and
already waits on RA8.

## Shared files

| File | Writers | Level |
| --- | --- | --- |
| `internal/cli/run.go` | RA3, RA4 | 1, 2 |
| `internal/cli/init.go` | RA2, RA7 | 1, 2 |
| `internal/cli/models_write.go` | RA8 | 1 (RA11 deletes what it called) |
| `internal/runstore/runstore.go` | RA14, RA16 | 1, 2 |
| `internal/config/validate.go` | RA6, RA20 | 1, 3 |
| `internal/config/resolve.go` | RA11, RA20 | 2, 3 |
| `internal/runner/gateway.go` | RA10, RA20 | 1, 3 |
| `internal/runner/poolchoice.go` | RA11, RA20 | 2, 3 |
| `docs/gcp-live-checklist.md` | RA24 | 1 |
| `website/content/*.md` | RA7 (`cli-reference.md`), RA21 (`security.md`) | 2, 1 (different files) |

No level holds two writers of one file. Test files: each task edits the tests of its own source files;
a test file that exercises two tasks' files is edited by the earlier task only, and the later one
rebases on it.

## The estimate

`fugaro plan graph` (0.34.1) printed **no estimate line** for this plan. It read the graph with no
refusal: 25 tasks, 27 edges, four levels, critical path RA2 → RA7 → RA20 → RA25, no edge broken. Any
estimate is informational and reserves no budget.

## Checks the plan takes

None. No check number is reserved. If RA12 finds U1 true, it stops and the owner decides whether a
live check is needed.

## After deploy

None beyond `fugaro update`: X5 already strips the layer key, and no task adds a migration step. The
release that carries RA17 and the console release that carries RA18 note the feed change in their
own notes.
