# Implementation plan: fixes after 0.42.2

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4380: a non-default runs bucket gets no layer from either door (A1).
- D4381: the layer stage asks the access gate before it publishes an edit, and skips on refusal (A2).
- D4382: `accounts add` writes a pool with a project principal and no owner; `update` repairs 0.42.2's shape (F1, F2).
- D4383, D4391: a run's credential is chosen by `--pool` and the routing table; `--token <account>` is refused, a recorded one runs on the table with one line (G1, G2).
- D4384: `repos add` asks nothing (C1, C2). D4385: the typed deletes stay, as a follow-up.
- D4386: the workflow-secrets reader selects like the git proxy (B1); `creds rm` removes a Bitbucket token (B2, B3).
- D4387, D4388: the run variables as listed, `CI` only by opt-in (E1–E4).
- D4389, D4390: `provider/owner/name` is stripped and matched, never a provider source on its own; `repos add` and its bulk names ask the allow-list (D1–D3).
- D4392, D4393: `internal/sharedjob` goes; `config.RetiredJobProfileKeys` is the one list (H2, H3).

## Conventions

- `CLAUDE.md`, `.claude/rules/credentials-service.md` (B1, B2, B3, C3), `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- A task that changes a command's help or adds a command regenerates `website/content/cli-reference.md` (`go run ./ee/clidoc`) in the same commit; `TestCliReferenceIsCurrent` fails otherwise.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire or JSON field's meaning; a new `fugaro.yaml` key beyond E3's. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a credential value in a log, message or test, a confirmation prompt (CLAUDE.md, "Fugaro asks for nothing").
- Rigor is `pro`. The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- `creds rm` never leaves an admitted Bitbucket repository with no covering token, and removes the bundle entry before the records that point at it (B2's `TestCredsRmRefusesLeavingAnAdmittedRepositoryUncovered`, `TestCredsRmRemovesTheEntryFirst`). A wildcard admission cannot be listed, so B2 names it rather than guaranteeing it.
- The workflow-secrets reader still serves a legacy-only installation (B1's `TestRepoFilesLegacyOnlyStillReads`).
- A non-admin's `fugaro update` finishes every other stage when the layer publish is refused (A2's `TestUpdateLayerStageSkipsThePublishForACallerTheRolesRefuse`).
- `repos add` reads nothing from stdin at a terminal or without one (C1's `TestReposAddAsksNothing`, `TestReposAddBulkAsksNothing`).
- A stage variable can't be shadowed by an image `ENV` or a launch `--env` (E1's `TestStageEnvRunVarsCannotBeShadowed`); none holds a credential or a bucket path.
- No repository's runs change on upgrade: `CI` is unset unless the repository opts in (E3's `TestCIUnsetByDefault`).
- A follow-up of a run recorded on a named account launches (G1's `TestFollowUpOfAnAccountRunLaunches`).
- The 0.42.2 `rkt` shape converges under `update` with no other step (F2's `TestUpdateGivesAnOwnerlessPoolOfOneTheProjectPrincipal`).

## Slices and tasks

### Slice A: `layer-publish`

#### A1: a non-default runs bucket gets no layer from update either
- Acceptance: on an installation whose runs bucket is not `fugaro-runs-<gcp>`, `update`'s layer stage writes no object and seeds no local layer file, and its row is a skip carrying the sentence `findLayer` prints; `config publish` prints the same sentence from one helper (no `strings.Replace`). `checkout` still runs after it.
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/layer_resolve.go`, `internal/cli/config_publish.go`, `internal/cli/init_layer_stage_test.go`.
- Interfaces: a helper `projectLayerBucketNote(lc)` both doors and `findLayer` call.
- Tests: `TestUpdateLayerStageSkipsANonDefaultRunsBucket`, `TestConfigPublishNamesTheDefaultBucketRule`; kept: `TestFindLayerNonDefaultBucketNameGetsNoLayer`.
- Command: `go test ./internal/cli/ -run 'TestUpdateLayerStage|TestFindLayer|TestConfigPublish|TestTheLayerStage' -count=1`
- Red step: `TestUpdateLayerStageSkipsANonDefaultRunsBucket` fails today: the stage publishes to the custom bucket.
- Depends on: none. If update-executable-changes T1 is in flight, run after it (same three files, F7).
- Commit: `update: no project layer on a non-default runs bucket, from either door (#5783)`
- Reviewer tier: standard. First read U1.

#### A2: the layer stage asks the access gate before it publishes an edit
- Acceptance: where the stage would publish a local edit or a rigor answer, it asks `settingsAccessGate` first; a refused caller, or a failed roles read, gets one warning line carrying the gate's own cause; nothing is published (the rigor answer's local write and `RigorPending` stay as today), and every later stage runs. Seed, shell, reseed and the generation record ask nothing. `settings_access.go`'s header and `docs/roles-scopes/spec.md` then name only the policy node as ungated.
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/init_layer_stage_test.go`, `internal/cli/settings_access.go` (comment), `docs/roles-scopes/spec.md`.
- Interfaces: consumes `settingsAccessGate` and the `userCallerLookup` fake `TestAccessSettings*` use.
- Tests: `TestUpdateLayerStageSkipsThePublishForACallerTheRolesRefuse`, `TestUpdateLayerStagePublishesForAProjectAdmin`, `TestUpdateLayerStageSeedAsksNoRole`, `TestUpdateLayerStageSkipLineCarriesTheGateCause` (a failed roles read is not called a refusal).
- Command: `go test ./internal/cli/ -run 'TestUpdateLayerStage|TestAccessSettings|TestTheLayerStage|Docs' -count=1`
- Red step: the first test fails today: the stage publishes for a caller the gate refuses.
- Depends on: A1 (one file, `init_layer_stage.go`).
- Commit: `update: the layer stage asks the same role as config publish (#5784)`
- Reviewer tier: opus with an independent review (a write guard).

### Slice B: `creds-rm`

#### B1: the workflow-secrets reader selects a Bitbucket token like the git proxy
- Acceptance: `repoFiles.bitbucketToken` takes the token the selector chooses over `bundleTokensOf`, honouring only the `broken` mark the proxy reads (an exhausted or backed-off state stays ignored, as `allAvailable` does today), and reads the untyped `bitbucket-token` only when no unmarked typed token covers the repository. A stale untyped entry beside a covering typed token is not read; a covering typed token marked broken falls back to the untyped entry, as today.
- Files: `internal/credsvc/workflowsecrets.go`, `internal/credsvc/workflowsecrets_test.go`.
- Interfaces: consumes `bundleTokensOf`, the selector and the status store as `bitbucketproxy.go` calls them.
- Tests: `TestRepoFilesPrefersACoveringTypedTokenOverTheLegacyEntry`, `TestRepoFilesLegacyOnlyStillReads`, `TestRepoFilesBrokenTypedTokenFallsBackToLegacy`, `TestRepoFilesExhaustedTypedTokenStillReads`; kept: `TestRepoFilesReadsWithATypedBitbucketToken`.
- Command: `go test ./internal/credsvc/ -run 'TestRepoFiles' -count=1`
- Red step: the first test fails today: the legacy value is returned.
- Depends on: none.
- Commit: `credsvc: workflow secrets read the covering Bitbucket token, not a stale legacy one (#5786)`
- Reviewer tier: opus with an independent review (the credentials service).

#### B2: `fugaro creds rm` removes a Bitbucket token
- Acceptance: `creds rm bitbucket-token` and `creds rm bitbucket-token--<name>` remove the bundle entry through `bundleAddVerified` (one verified write), then the local `bitbucket_tokens` record and the state node `creds/tokens/<name>`, and print what was removed plus the `fugaro update` line. Refused, naming the cause: a removal that leaves with no covering token a Bitbucket repository this config lists or a concrete name the published `allow_repos` holds (a wildcard admission cannot be listed: when one is published, the line says so and names it); a typed token marked broken still counts as covering, so removing the untyped entry when the only covering typed token is marked broken prints a warning that B1's fallback goes with it; a Secret Manager container `update`'s git copy would copy back (named); any name outside the Bitbucket family (naming its own command); an agent session or a run (`credsOwnerOnly`); the managed fence. It reads no value and asks nothing.
- Files: `internal/cli/creds_rm.go` (new), `internal/cli/creds.go` (registration and the unknown-subcommand text), `internal/cli/root.go` (`managedFencedCommands`, the parent's "set and ls" text), `internal/cli/report_exempt.go` (also its stale "behind one confirmation" comment, after C1), `internal/cli/creds_rm_test.go` (new, `//fugaro:labels`), and the regenerated `website/content/cli-reference.md`.
- Interfaces: consumes `openBundleStore`, `deleteBundleNode`, `bundleAddVerified`, `credsvc.ParseBundle`, `proxiedBitbucketRepos`/`bitbucketTokenAsks` widened by the published node's concrete `allow_repos` names (U5 settles non-proxied repositories), `bitbucketStateWriters`.
- Tests: `TestCredsRmRemovesOneEntryInOneVerifiedWrite`, `TestCredsRmRemovesTheEntryFirst`, `TestCredsRmRemovesTheRecordAndTheStateNode`, `TestCredsRmRefusesLeavingAnAdmittedRepositoryUncovered` (a config repository and a concrete published `allow_repos` name), `TestCredsRmNamesAWildcardAdmission`, `TestCredsRmWarnsWhenOnlyABrokenTokenCovers`, `TestCredsRmRefusesWhileACopySourceExists`, `TestCredsRmRefusesANameOutsideTheBitbucketFamily`, `TestCredsRmRefusesInAnAgentSession`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestCredsRm|TestCredsSet|ClosedStdin|TestCliReference|TestEveryCommandIsFencedOrExempt|TestEveryCommandIsOnTheReporterOrExempt|TestEveryCommandAcceptsVerbose' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: every test fails today: no `rm` subcommand.
- Depends on: C3 (one file, `creds.go`).
- Commit: `creds: rm removes a Bitbucket token, refusing to leave a repository uncovered (#5786)`
- Reviewer tier: opus with an independent review (the bundle's writer). First read U4 and U5.

#### B3: the documents name `creds rm`
- Acceptance: SECURITY.md says the bundle is written by `creds set` and `creds rm` (regenerated where `internal/clidoc` writes it); `docs/credentials-service/runbook.md` replaces "no Fugaro command clears a Bitbucket token's mark" with `creds rm`; Check 590's restore and Check 591's line (`docs/gcp-live-checklist.md`) are now true and stay as written.
- Files: `SECURITY.md`, `docs/credentials-service/runbook.md`, `website/content/security.md` if `internal/clidoc` mirrors it, `internal/cli/docs_security_creds_rm_test.go` (new, `//fugaro:labels`).
- Tests: `TestDocsSecurityNamesCredsRm` (new, pins SECURITY.md's sentence), the Docs tests and `internal/clidoc`'s.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./internal/clidoc/... -count=1`
- Red step: `TestDocsSecurityNamesCredsRm` fails until the sentence is written.
- Depends on: B2 (a doc states a command that exists).
- Commit: `docs: creds rm in SECURITY.md and the runbook (#5786)`
- Reviewer tier: opus (SECURITY.md).

### Slice C: `no-prompts`

#### C1: `repos add` asks nothing
- Acceptance: `runProjectReposEnroll` and `runProjectReposEnrollBulk` print their plan and proceed, with no `confirmTyped` and no stdin read; the lint's `pendingSites` entry for `runProjectReposEnroll` goes, and no entry is added for the bulk caller (which clears main's red lint, F21). An agent session whose enrolment needs the anchor line (`reposEnrolmentAnchorWrite`, which `reposAnchorGate` refuses to an agent) is refused before any write, naming the line for the owner, so no agent run ends half-enrolled; the comment above the removed read is rewritten. The tests that asserted `⚠ CONFIRM` lose that assertion.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go`, `internal/cli/noprompt_lint_test.go`, `internal/cli/project_enroll_converge_test.go`, `internal/cli/project_enroll_bulk_test.go`, `internal/cli/project_enroll_anchor_test.go`, `internal/cli/project_enroll_starter_test.go`. Seven files, but four are tests that each lose one assertion; splitting single from bulk would leave the lint red between them.
- Tests: `TestReposAddAsksNothing`, `TestReposAddBulkAsksNothing` (stdin closed, a terminal faked through `stdinIsTerminal`, no `to confirm` in the output, the write happens), `TestReposAddAgentNeedingTheAnchorIsRefusedBeforeAnyWrite`, `TestNoDecisionReadOutsideTheTwoHelpers`; the bulk goldens lose their `confirm` rows.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestReposAdd|TestNoDecisionRead|ClosedStdin|TestEnrolStarter' -count=1`
- Red step: `TestReposAddAsksNothing` fails today: the output asks `Type <name> to confirm:`.
- Depends on: none.
- Commit: `repos add: print the plan and proceed, no typed confirmation (#5810)`
- Reviewer tier: opus with an independent review (agents may now enrol: D3425's lift takes effect).

#### C2: the documents stop promising a confirmation
- Acceptance: the `repos add` Short and Long (`internal/cli/project_enroll.go`) no longer say "one confirmation", and `website/content/cli-reference.md` is regenerated; `plugin/skills/working/reference/repos.md`, `docs/checkout.md`, `docs/project-layer.md` (the repos add row), `docs/release.md` step 5 and `docs/gcp-live-checklist.md` Check 1340 step 2 no longer say `repos add` asks; Check 670's script and its test stop expecting `repos add`'s `⚠ CONFIRM` line (the `rm` confirmation stays); D2403's cell in `docs/repos-management/reconciliation.md` gets a dated line "amended by D4384".
- Files: `internal/cli/project_enroll.go` (help text), the regenerated `website/content/cli-reference.md`, the six documents above, `scripts/live-checks/check670.sh`, `scripts/live-checks/check670_test.sh`.
- Tests: the Docs tests, the plugin's and `TestCliReferenceIsCurrent`.
- Command: `go test ./internal/cli/ -run 'Docs|TestCliReference' -count=1 && go test ./ee/clidoc/ -count=1 && (cd plugin && go test ./...) && bash scripts/live-checks/check670_test.sh`
- Red step: none (documents).
- Depends on: C1 (the documents describe shipped behaviour). Between C1 and C2 the help text still says "one confirmation" for one level.
- Commit: `docs: repos add asks nothing (#5810)`
- Reviewer tier: opus (a plugin skill).

#### C3: `creds set` draws no spinner over its prompts
- Acceptance: `credsSet` starts its `Writing …` step only once every input has been read; the type, coverage, project and expiry prompts and the hidden value prompt each appear on a clean line. The prompts stay (D1540): no terminal still refuses naming the flag.
- Files: `internal/cli/creds.go`, `internal/cli/creds_pty_test.go`.
- Tests: `TestCredsSetBitbucketTokenPromptsWithNoLineInFlight` (PTY: no `Writing` before or between the prompts; it appears after the value); kept: the no-terminal refusals.
- Command: `go test ./internal/cli/ -run 'TestCredsSet' -count=1`
- Red step: the new test fails today: `Writing` is drawn before the type prompt. First read U9.
- Depends on: none.
- Commit: `creds set: the step starts after the last prompt (#5787)`
- Reviewer tier: opus (the credentials CLI).

### Slice D: `repo-spelling`

#### D1: `--repo` takes `provider/owner/name`
- Acceptance: `repoArg` strips a leading segment `providerKind` recognises when the value has more than two segments, matches the repos entry, and refuses a prefix that contradicts the entry's provider, naming both; a prefixed value with no entry is refused naming `fugaro project repos add`. A plain `owner/name` reads no config here, as today. `repoSlug` and its siblings (`followups.go`, `reviewverify.go`, `image_survey.go`) tell "no entry" from "an entry with no provider". The split is one helper in `repo_arg.go`.
- Files: `internal/cli/repo_arg.go`, `internal/cli/cloud.go`, `internal/cli/followups.go`, `internal/cli/reviewverify.go`, `internal/cli/image_survey.go`, `internal/cli/repo_arg_test.go`.
- Interfaces: produces `splitProviderPrefix(value) (provider, ownerName string)`.
- Tests: `TestRepoArgStripsAProviderPrefix`, `TestRepoArgRefusesAPrefixTheEntryContradicts`, `TestRepoSlugNamesAMissingEntry`; kept: `TestRepoArgPassesOwnerNameThrough`.
- Command: `go test ./internal/cli/ -run 'TestRepoArg|TestRepoSlug' -count=1`
- Red step: `TestRepoArgStripsAProviderPrefix` fails today: owner reads `bitbucket`.
- Depends on: none. First check U6: `rigor.go`, `rigor_security.go`, `backlog.go` and `budget_reconcile.go` define their own `--repo`; any that does not go through `repoArg` joins D1's Files (no other level-1 task writes them).
- Commit: `run: --repo accepts provider/owner/name (#5789)`
- Reviewer tier: standard.

#### D2: `repos add` settles `owner/name` from the allow-list
- Acceptance: with no checkout, `repos add owner/name` takes the provider from the entry, then a prefix, then the allow-list when exactly one provider admits it; two admits are refused naming both spellings; a prefix that contradicts the entry is refused. `reposEnrolmentName` uses D1's helper. The admits loop of `imageKeySources` becomes `allowListProviders`, shared.
- Files: `internal/cli/project_enroll_remote.go`, `internal/cli/project_enroll_converge.go`, `internal/cli/repo_images_migrate.go`, `internal/cli/project_enroll_remote_test.go`.
- Interfaces: consumes `splitProviderPrefix` (D1); produces `allowListProviders(node, ownerName) []string`.
- Tests: `TestReposAddWithoutCheckoutTakesTheProviderFromTheAllowList`, `TestReposAddWithoutCheckoutRefusesAnAmbiguousAllowList`, `TestReposAddRefusesAPrefixTheEntryContradicts`; kept: the repo-images migrate tests.
- Command: `go test ./internal/cli/ -run 'TestReposAdd|TestRepoImage|TestMigrateImageMap' -count=1`
- Red step: the first test fails today: "cannot tell which git provider".
- Depends on: D1 (its helper), C1 (one file, `project_enroll_converge.go`).
- Commit: `repos add: owner/name takes its provider from the allow-list (#5789)`
- Reviewer tier: standard.

#### D3: bulk `repos add` names use the same rule
- Acceptance: each named argument of a bulk `repos add` resolves as D2's single name does; `repos rm`, `--allow-list-only` and `user ls --repo` are unchanged.
- Files: `internal/cli/project_enroll_bulk.go`, `internal/cli/project_enroll.go` (`canonicalRepoArg`'s bulk caller), `internal/cli/project_enroll_bulk_test.go`.
- Tests: `TestReposAddBulkSettlesOwnerNameFromTheAllowList`, `TestReposRmOwnerNameUnchanged`.
- Command: `go test ./internal/cli/ -run 'TestReposAddBulk|TestReposRm' -count=1`
- Red step: the first test fails today.
- Depends on: D2 (`allowListProviders`), C1 (one file, `project_enroll_bulk.go`), C2 (one file, `project_enroll.go`).
- Commit: `repos add: bulk names settle owner/name from the allow-list (#5789)`
- Reviewer tier: standard.

### Slice E: `run-env`

#### E1: the run's fixed variables in every stage
- Acceptance: the bootstrap set carries `FUGARO=true`, `FUGARO_RUN_ID`, `FUGARO_REPO` (owner/name), `FUGARO_WORKFLOW`, `FUGARO_BASE_BRANCH`, `FUGARO_BRANCH`, so every stage, the agent's Bash, verify, gate, shards and render see them; an image `ENV` or a launch `--env` can't shadow them. Bare `FUGARO` joins `config.ReservedEnvNames` and both schemas that copy it.
- Files: `internal/runner/runner.go`, `internal/runner/runenv_test.go` (new), `internal/config/validate.go`, `schemas/fugaro.schema.json`, `schemas/project-repos.schema.json`, `schemas/schemas_test.go`, `internal/config/reservedenv_test.go`.
- Interfaces: produces the names D4388 fixes; E4 documents them.
- Tests: `TestStageEnvCarriesRunVars`, `TestStageEnvRunVarsCannotBeShadowed`, `TestReservedEnvHoldsBareFugaro`, `TestProjectLayerSchemaReservesTheSameEnv` (new, in `schemas/schemas_test.go`: the project-layer copy is pinned too).
- Command: `go test ./internal/runner/ -run 'TestStageEnv' -count=1 -timeout 20m && go test ./internal/config/ -run 'TestReservedEnv' -count=1 && go test ./schemas/ -run 'TestFugaroSchemaReservesTheSameEnv|TestProjectLayerSchemaReservesTheSameEnv' -count=1`
- Red step: `TestStageEnvCarriesRunVars` fails today: none is set.
- Depends on: none. First read U7.
- Commit: `runner: the run's variables in every stage (#5791)`
- Reviewer tier: opus with an independent review (the agent's environment).

#### E2: the per-stage variables
- Acceptance: agent stages carry `FUGARO_STAGE` ∈ {implement, fix, review, plan, render}; verify, gate and shard commands carry `FUGARO_VERIFY` = `intermediate` or `final`; `FUGARO_PR` is set once a pull request exists and unset before. One overlay helper, called where a stage's env is built; `FUGARO_PR` is read from the record when the overlay runs, so E2 does not touch `runner.go` (E1's).
- Files: `internal/runner/agentenv.go`, `internal/runner/gate.go`, `internal/runner/verifyserve.go`, `internal/runner/rebase.go`, `internal/runner/artifact.go` (the render command runs on `r.env`, not an agent stage), `internal/runner/stageenv_test.go` (new).
- Interfaces: consumes `r.env`; produces the overlay.
- Tests: `TestStageAgentEnvNamesTheStage`, `TestVerifyEnvSaysFinal`, `TestPRUnsetBeforeThePullRequest`, `TestRenderCommandSaysRender`. The artifact probe gets no `FUGARO_VERIFY` (it is not a verify).
- Command: `go test ./internal/runner/ -run 'TestStageAgentEnv|TestVerifyEnv|TestPRUnset|TestRenderCommand' -count=1 -timeout 20m`
- Red step: the first test fails today.
- Depends on: none (its own test file; it reads `r.env`, not E1's values).
- Commit: `runner: FUGARO_STAGE, FUGARO_VERIFY and FUGARO_PR (#5791)`
- Reviewer tier: opus with an independent review (the agent's environment).

#### E3: `CI=true` by opt-in
- Acceptance: a `fugaro.yaml` key (name settled in the task, under the existing env or agent section) sets `CI=true` in every stage, last, so it wins; unset by default. `CI` stays unreserved (F38).
- Files: `internal/config/config.go`, `internal/config/validate.go`, `schemas/fugaro.schema.json`, `internal/settings/` (the registry row `TestRegistryHasARowForEveryRealConfigField` asks for), `internal/runner/runner.go`, `internal/runner/runenv_test.go`.
- Tests: `TestCIUnsetByDefault`, `TestCIOptInSetsIt`, the schema round-trip test, `TestRegistryHasARowForEveryRealConfigField`.
- Command: `go test ./internal/runner/ -run 'TestCI' -count=1 -timeout 20m && go test ./internal/config/ ./internal/settings/ ./schemas/ -count=1`
- Red step: `TestCIOptInSetsIt` fails today: no key.
- Depends on: E1 (`runner.go`, `runenv_test.go`, the schema).
- Commit: `config: CI=true in a run's stages by opt-in (#5791)`
- Reviewer tier: opus (a config contract and the agent's environment).

#### E4: the run variables are documented and pinned
- Acceptance: one user-facing page lists every variable, its values, when it is unset, that names never change, and that the branch variables are text to quote; SECURITY.md says they hold no credential; the website configuration reference links it; a Docs test pins the list against the runner's constant.
- Files: `docs/run-env.md` (new), `SECURITY.md`, `website/content/` (the config reference page), `internal/cli/docs_run_env_test.go` (new, `//fugaro:labels`).
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: the Docs test fails until the page lists every name.
- Depends on: E1, E2, E3 (a doc states shipped behaviour); B3 (one file, `SECURITY.md`).
- Commit: `docs: the run variables a stage sees (#5791)`
- Reviewer tier: opus (SECURITY.md).

### Slice F: `accounts-add-pool`

#### F1: `accounts add` writes a pool that publishes and is served
- Acceptance: a new pool of one, or a new `--pool`, gets `principal: {kind: project, id: <project>}` and no owner; joining an existing pool leaves it alone; help text says so, and `website/content/cli-reference.md` is regenerated. A config `accounts add` writes publishes through `policyNodeForPublish` with the pool in `craft_pools` (legacy-open) and `model_routing`. D3198's cell in `docs/model-credentials-routing/reconciliation.md` gets a dated line "amended by D4382".
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_pool_rule_test.go`, `internal/cli/accounts_add_converge_test.go`, `docs/model-credentials-routing/reconciliation.md`, `docs/project-claude-accounts.md` (what `accounts add` writes), the regenerated `website/content/cli-reference.md`.
- Tests: `TestAccountsAddDefaultsToAPoolOfOneNamedAfterTheAccount` (tightened: the principal), `TestAConfigAccountsAddWritesPublishes`, `TestAccountsAddJoinsAPoolUnchanged`.
- Command: `go test ./internal/cli/ -run 'TestAccountsAdd|TestAConfigAccountsAdd|TestPublishAdmitsAPoolOfOne|TestAPoolTheProjectOwnsIsPublishedLegacyOpen|TestCliReference' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: `TestAConfigAccountsAddWritesPublishes` fails today with the issue's routing refusal.
- Depends on: none. U3 is proved here.
- Commit: `accounts add: the pool of one is the project's, so it publishes (#5803)`
- Reviewer tier: opus with an independent review (credential routing).

#### F2: `update` repairs 0.42.2's pool and names a dropped one
- Acceptance: before the policy publish, `update` gives the project principal to a local pool with no owner, principal or allowed users whose only member is the same-named claude-oauth credential, saying in one line that the pool is now served to every run (it served nobody before). When the routing check refuses, the refusal carries the `craft_pools <name> not published` line and its fix.
- Files: `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_publish_test.go`, and the converge step U2 picks: `internal/cli/init_policy_migrate.go` with `init_policy_migrate_test.go`, or a new `internal/cli/update_pool_principal.go` with its test.
- Tests: `TestUpdateGivesAnOwnerlessPoolOfOneTheProjectPrincipal` (the `rkt` shape converges and publishes), `TestPolicyPublishRefusalNamesTheDroppedPool`, `TestUpdateLeavesAnOwnedPoolAlone`.
- Command: `go test ./internal/cli/ -run 'TestUpdateGives|TestPolicyPublishRefusal|TestUpdateLeavesAnOwnedPool|TestUpdateStageAndTheExplicitDoorBuildTheSameNode' -count=1`
- Red step: the first test fails today with the routing refusal.
- Depends on: none (it writes the same shape F1 does, fixed by D4382).
- Commit: `update: an ownerless pool of one becomes the project's; a dropped pool is named (#5803)`
- Reviewer tier: opus with an independent review (policy publish).

### Slice G: `profile-job-launch`

#### G1: the launch stops deriving an account
- Acceptance: `projectJobAccountFor` and `launchProjectJob.Account` go; `--token <account>` is refused naming `--pool`; a sentinel is refused saying the routing table serves that key; a follow-up, retry or resume whose task recorded an account or sentinel launches with one info line. `launchProjectJob`'s stale `Timeout`/`RunTimeout` comments are rewritten (F56). The `--token` help says it is retired for `--pool`. `task.Spec.OAuthToken` keeps its name and meaning.
- Files: `internal/cli/project_job.go`, `internal/cli/run.go`, `internal/cli/run_oauth_shared_test.go`, `internal/cli/project_job_test.go` (also its retired-key fixture and the misnamed comment, F62), `internal/cli/launch_no_auth_test.go` (its `ra4GateFuncs` names `projectJobAgentAuth`: keep the function or change the sweep), and the regenerated `website/content/cli-reference.md`.
- Tests: `TestTokenOnAProfileJobNamesPool`, `TestSentinelSelectionRefusedWithItsRealCause`, `TestFollowUpOfAnAccountRunLaunches`; kept: `TestNonOAuthNeverTargetsAccountJob`.
- Command: `go test ./internal/cli/ -run 'TestTokenOnAProfileJob|TestSentinelSelection|TestFollowUpOfAnAccountRun|TestNonOAuthNeverTargetsAccountJob|TestCliReference' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: `TestSentinelSelectionRefusedWithItsRealCause` fails today: the refusal names an auth that can't be read.
- Depends on: none.
- Commit: `run: the routing table picks a profile job's credential; --token names --pool (#5804)`
- Reviewer tier: opus with an independent review (credential selection).

#### G2: the documents follow
- Acceptance: `docs/project-layer.md` says a run's credential is the routing table's and `--token` is refused naming `--pool`, with `TestDocsProjectLayerSaysWhichGateRefusesAnOAuthLaunch` changed with it; `accounts ls`'s help no longer offers `run --token`.
- Files: `docs/project-layer.md`, `internal/cli/docs_project_layer_test.go`, `internal/cli/accounts.go`, the regenerated `website/content/cli-reference.md`.
- Command: `go test ./internal/cli/ -run 'Docs|TestCliReference' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: none (documents and help).
- Depends on: G1 (states shipped behaviour); C2 (one file, `docs/project-layer.md`). Between G1 and G2 `docs/project-layer.md` names the deleted `projectJobAccountFor` for one level; its pin still passes.
- Commit: `docs: a profile job's credential is the routing table's (#5804)`
- Reviewer tier: standard.

### Slice H: `p5-cleanups`

#### H1: the managed gate's refusal of a changed profile is pinned
- Acceptance: `TestPolicyPublishManagedRefusesAChangedProfile` refuses a cpu raise under `policyUnjudgedRule`, and fails when `out.Profiles = nil` is added to `policyWithoutJudgedMembers`. The retired keys in `TestPolicyPublishManagedRefusesAWidenedAccountScope`'s fixture go (F62).
- Files: `internal/cli/project_policy_managed_test.go`.
- Command: `go test ./internal/cli/ -run 'TestPolicyPublishManaged' -count=1`
- Red step: with the mutation applied locally, the new test fails; without it, it passes. The PR body says the mutation was run.
- Depends on: none.
- Commit: `test: pin the managed gate's refusal of a changed profile (#5805)`
- Reviewer tier: standard.

#### H2: stale comments and the dead `sharedjob` package go
- Acceptance: `launchIdentityWindow`'s comment and `internal/projectpolicy/version.go`'s Version 2 and 3 paragraphs say what was true then and claim no present enforcement; `internal/sharedjob` is deleted, and `docs/shared-jobs-default/README.md` and `contract.md` say the shapes it declared are gone.
- Files: `internal/cli/launch_budget.go`, `internal/projectpolicy/version.go`, `internal/sharedjob/sharedjob.go` (deleted), `docs/shared-jobs-default/README.md`, `docs/shared-jobs-default/contract.md`.
- Command: `go build ./... && go vet ./... && go test ./internal/projectpolicy/ -count=1`
- Red step: none (comments and dead code).
- Depends on: none.
- Commit: `cleanup: stale job-model comments, and the unused sharedjob package (#5806)`
- Reviewer tier: standard.

#### H3: one retired-keys list, and the update step's untested branches
- Acceptance: `projectpolicy.RetiredProfileKeys` is gone and its users read `config.RetiredJobProfileKeys`; `--plan-only` keeps a local config's retired profile keys and says so; the update step removes them from a flow-style local profile end to end.
- Files: `internal/projectpolicy/policy.go`, `internal/cli/update_profile_keys.go`, `internal/cli/update_profile_keys_test.go`.
- Tests: `TestUpdatePlanOnlyKeepsRetiredLocalProfileKeys`, `TestUpdateRemovesRetiredKeysFromFlowStyleProfile`; kept: `TestUpdateRemovesRetiredProfileKeys`, `TestUpdateRemovesRetiredLocalProfileKeys`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRemovesRetired|TestUpdatePlanOnlyKeeps|TestUpdateRemovesProfileProvider' -count=1 && go test ./internal/projectpolicy/ -count=1`
- Red step: none fails today on behaviour; the two new tests pin untested branches.
- Depends on: none.
- Commit: `cleanup: one retired profile-keys list; test the plan-only and flow-style paths (#5806)`
- Reviewer tier: standard.

## Parallel execution

Edges kept (each has its reason in the graph):
- A2 needs A1: one file, `init_layer_stage.go`.
- B2 needs C3: one file, `creds.go`.
- B3 needs B2; C2 needs C1; G2 needs G1; E4 needs E1, E2 and E3: a document states shipped behaviour.
- D2 needs D1: it calls D1's helper (a few lines; a contract would be the helper itself).
- D2 and D3 need C1: one file each (`project_enroll_converge.go`, `project_enroll_bulk.go`). D3 needs C2: one file, `project_enroll.go`.
- D3 needs D2: it calls `allowListProviders`.
- E3 needs E1: `runner.go`, `runenv_test.go` and the schema.
- E4 needs B3: one file, `SECURITY.md`. G2 needs C2: one file, `docs/project-layer.md`.

Levels: **1** A1, B1, C1, C3, D1, E1, E2, F1, F2, G1, H1, H2, H3. **2** A2, B2, C2, D2, E3. **3** B3, D3, G2. **4** E4. `fugaro plan graph` reads 22 tasks in four levels, no refusal, and the critical path C3, B2, B3, E4 (four tasks, 5 units of the sizes in the graph; C3 is the bottleneck).

Edges broken: none. The pass found no edge that pays. Every kept edge is a shared file, a document that must follow its code, or a helper of a few lines (D1 to D2, D2 to D3), where a contract task would be as large as the helper it stands for. E2 was planned off E1 from the start by giving it its own test file and reading `r.env` rather than E1's values. Contract changes anticipated: none.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/init_layer_stage.go`, `init_layer_stage_test.go` | A1, then A2 |
| `internal/cli/layer_resolve.go`, `config_publish.go` | A1 |
| `internal/cli/settings_access.go`, `docs/roles-scopes/spec.md` | A2 |
| `internal/credsvc/workflowsecrets.go` | B1 |
| `internal/cli/creds.go` | C3, then B2 |
| `internal/cli/creds_rm.go`, `root.go`, `report_exempt.go` | B2 |
| `SECURITY.md` | B3, then E4 |
| `docs/credentials-service/runbook.md` | B3 |
| `internal/cli/project_enroll_converge.go` | C1, then D2 |
| `internal/cli/project_enroll_bulk.go`, `project_enroll_bulk_test.go` | C1, then D3 |
| `internal/cli/noprompt_lint_test.go`, `project_enroll_anchor_test.go`, `project_enroll_starter_test.go` | C1 |
| `docs/project-layer.md` | C2, then G2 |
| `plugin/skills/working/reference/repos.md`, `docs/checkout.md`, `docs/release.md`, `docs/gcp-live-checklist.md`, `docs/repos-management/reconciliation.md`, `scripts/live-checks/check670.sh`, `check670_test.sh` | C2 |
| `internal/cli/creds_pty_test.go` | C3 |
| `internal/cli/repo_arg.go`, `cloud.go`, `followups.go`, `reviewverify.go`, `image_survey.go` | D1 |
| `internal/cli/project_enroll_remote.go`, `repo_images_migrate.go` | D2 |
| `internal/cli/project_enroll.go` | C2, then D3 |
| `internal/runner/runner.go`, `runenv_test.go`, `schemas/fugaro.schema.json` | E1, then E3 |
| `internal/config/reservedenv_test.go` | E1 |
| `schemas/project-repos.schema.json`, `schemas/schemas_test.go` | E1 |
| `internal/settings/` | E3 |
| `internal/config/validate.go` | E1, then E3 |
| `internal/runner/agentenv.go`, `gate.go`, `verifyserve.go`, `rebase.go`, `artifact.go` | E2 |
| `internal/config/config.go` | E3 |
| `docs/run-env.md`, website config page | E4 |
| `internal/cli/accounts_add.go`, `docs/model-credentials-routing/reconciliation.md`, `docs/project-claude-accounts.md` | F1 |
| `internal/cli/init_policy_publish.go`, `init_policy_migrate.go` | F2 |
| `internal/cli/project_job.go`, `run.go`, `project_job_test.go`, `launch_no_auth_test.go` | G1 |
| `internal/cli/accounts.go`, `docs_project_layer_test.go` | G2 |
| `internal/cli/project_policy_managed_test.go` | H1 |
| `internal/cli/launch_budget.go`, `internal/projectpolicy/version.go`, `internal/sharedjob/`, `docs/shared-jobs-default/` | H2 |
| `internal/projectpolicy/policy.go`, `internal/cli/update_profile_keys.go` | H3 |
| `internal/credsvc/workflowsecrets_test.go` | B1 |
| `internal/cli/docs_security_creds_rm_test.go` | B3 |
| `website/content/cli-reference.md` (generated) | F1, G1 (level 1), B2, C2 (level 2), G2 (level 3) |

One exception, kept on purpose: `website/content/cli-reference.md` is generated from the command tree, and F1 and G1 both regenerate it in level 1, B2 and C2 in level 2. A merge conflict there is resolved by rerunning `go run ./ee/clidoc`, never by hand; ordering two unrelated slices over a generated file would lengthen the path for nothing. Every other file has one writer per level.

## Checks the plan takes

Checks 1350, 1351 and 1352 (reconciliation). All owner-run, after the release and `fugaro update`; no agent runs any step.
- 1350: the owner runs `fugaro update` on an installation holding 0.42.2's `rkt` shape and reads the policy published; then `accounts add` a token, `update`, and a run served from it.
- 1351: the owner enrols a Bitbucket repository outside a checkout as `<ws>/<repo>` and as `bitbucket/<ws>/<repo>`, reads that nothing is asked, and launches with `run --repo bitbucket/<ws>/<repo>`.
- 1352: the owner removes a stale `bitbucket-token` with `creds rm` where a typed token covers, and reads that the next run bootstraps.

## After-deploy steps

`fugaro update` only. F2's repair, A1's skip and A2's gate run inside it; B1 deploys with the credentials service `update` already redeploys; E1–E3 reach a job through the image rebuild. No task adds a `### For operators` line beyond "run `fugaro update`".

## Considered and declined

- Lifting L9 so a custom bucket carries a layer (D4380): its own spec if ever wanted.
- Gating the policy stage (F6), removing the typed deletes (D4385), and `accounts rm` leaving its bundle entry (F17): follow-up issues, filed when this lands.
- `creds rm` for model credentials (D4386): running cascades re-read them per call; it needs its own in-flight design.
- `CI=true` by default (D4387), a `FUGARO_RUN_URL` (D4388), and a `--repo` prefix as the provider's only source (D4389).
- An owner on `accounts add`'s pool (D4382, F63): served only to the owner on one path and to everyone on the other.
- A contract between D1 and D2: as large as the helper it would stand for.
