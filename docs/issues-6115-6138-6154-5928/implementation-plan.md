# Implementation plan: four issues (#6115, #6138, #5928; #6154 out)

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved, and each needs the owner's explicit go.** Answers that shaped the plan:
- D4840: D862 stands; `accounts add --claude` gains one scrollback line (H1).
- D4841, D4842, D4848, D4849, R1–R5: `fugaro project destroy` retires everything, deletes a whole project only on the label **and** the creation mark, lists open pull requests from the host, refuses members and runs in flight (C-teardown, T1, T2, T3, D1, D2, I-teardown, DOC).
- D4843 (not the recommendation): destroy reads the Firebase project's ID at the owner's terminal, an exception the no-prompt policy records (NP, D1).
- D4844: #6154 is out of this plan.
- D4845, D4846, D4847: the policy publish fails closed, six update stages write with nobody present, the layer publish is cut, the effort publish goes through the classifier (P1–P5).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/terraform.md` (T1–T3 and I-teardown touch `internal/infra`), `.claude/rules/website.md` (DOC). `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name below that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal, and no real token prefix in H1's test.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a new dependency, a wire field's meaning. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a confirmation prompt other than D4843's one read, an authoritative IAM binding.
- No wire format changes. `project destroy` has no `--json` (it refuses one, D4843).
- The decoupling pass is on (`planning.decoupling: true`); the repository's rigor is `pro` with no area rules.

## Global constraints and review focus

- Destroy never deletes a whole GCP project on the label alone, and never an adopted one (T1's `TestTeardownCreatedNeedsTheLabelAndTheMark`, `TestTeardownAdoptedTakesTheInstalledPath`).
- Destroy never runs in an agent's session, with no terminal, under `--json`, on a member's machine, with runs in flight, or on a mistyped Firebase ID, and in each of those deletes nothing (D1's `TestProjectDestroyRefusesAndDeletesNothing`, table-driven).
- The typed read never hangs on a closed stdin (D1's `TestProjectDestroyNoTerminalRefusesAtOnce`).
- A cloud failure leaves the local config in place (I-teardown's `TestProjectDestroyCloudFailureKeepsTheConfig`).
- The state buckets go last (T3's `TestTeardownDeletesStateBucketsLast`).
- A policy member with no classifier that differs is a loosening (P1's `TestPolicyLooseningFailsClosedOnAnUnknownMember`, over every `knownTopLevelKeys` entry).

## Slices and tasks

### Slice 1: the Claude login hint (#6115)

#### H1: the login says to clear the scrollback
- Acceptance: after `accounts add <name> --claude` stores the pasted token, one line says the login printed the token and to clear the terminal's scrollback. Nothing else changes: the paste, the refusals and the log behaviour are as today (D862).
- Files: `internal/cli/accounts_add_login.go`, `internal/cli/accounts_add_claude_test.go`, `docs/project-claude-accounts.md`.
- Interfaces: none.
- Tests: `TestAccountsAddClaudeSaysToClearTheScrollback` (new); `TestAccountsAddClaudeRunsTheLoginThenAsksForOnePaste` (unchanged, must pass).
- Command: `go test ./internal/cli/ -run 'TestAccountsAddClaude|Docs' -count=1`
- Red step: the new test fails: no such line.
- Depends on: none.
- Commit: `accounts add --claude: say to clear the scrollback after storing (#6115)`
- Reviewer tier: opus (the credential's terminal path).

### Slice 2: the policy fails closed (#5928)

#### P1: an unclassified member that differs is a loosening
- Acceptance: `(*policyMigration).loosening` counts every top-level member that differs (over `projectpolicy.knownTopLevelKeys`) and has no classifier of its own as a loosening, one per member; with no terminal such an edit is cut (`cutTo`) and the update names `fugaro update`. `policyCeilingMembers`' comment no longer says the other members raise nothing. `docs/policy-migration.md` says so, says a scripted `settings set` of such a member with no terminal is cut, that the project layer's publish is cut with no terminal (P3), and that `--ask` with no terminal on an unmanaged project writes (F30).
- Files: `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_publish_test.go`, `docs/policy-migration.md`.
- Interfaces: produces the classifier P2 calls (unchanged signature of `loosening`).
- Tests: `TestPolicyLooseningFailsClosedOnAnUnknownMember` (new, table over `knownTopLevelKeys`), `TestPolicyLooseningModelPricesWithNoTerminalIsCut` (new), `TestUpdatePolicyLooseningWithNoTerminalStillMigrates` (unchanged).
- Command: `go test ./internal/cli/ -run 'TestPolicyLoosening|TestUpdatePolicy|Docs' -count=1`
- Red step: the unknown-member table fails for `model_prices`, `verifier_accounts`, `review_floor`, `routing`, `bitbucket_api_roots`.
- Depends on: none.
- Commit: `policy publish: a member with no classifier is a loosening (#5928)`
- Reviewer tier: opus (a write guard).

#### P2: the craft-effort publish asks the classifier
- Acceptance: the effort publish stage asks `loosening()` before its write; with no terminal a raised effort is cut and the update names `fugaro update`; a lowered or unchanged one publishes as today.
- Files: `internal/cli/update_effort_publish_stage.go`, `internal/cli/craft_effort_publish_test.go`.
- Interfaces: consumes P1's classifier.
- Tests: `TestEffortPublishRaiseWithNoTerminalIsCut` (new), `TestEffortPublishedWithNobodyAtTheSession` (unchanged).
- Command: `go test ./internal/cli/ -run 'TestEffortPublish' -count=1`
- Red step: the new test publishes the raise.
- Depends on: P1 (behaviour: it needs the fail-closed classifier, which decides an effort member P1 adds).
- Commit: `update: the effort publish fails closed like the policy publish (#5928)`
- Reviewer tier: opus (a write guard).

#### P3: the layer and migration stages write with nobody present
- Acceptance: with no terminal and no agent marker, the layer stage's seed, shell and re-seed, the clone-URL import and the policy re-seed write with one info line (the re-seed's names its backup); the layer stage's **publish** is cut and names `fugaro update`. An agent's session refuses as today.
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/stage_nobody_layer_test.go` (new).
- Interfaces: none.
- Tests: `TestLayerStageSeedsWithNobodyAtTheSession`, `TestLayerPublishWithNobodyAtTheSessionIsCut`, `TestCloneURLImportWithNobodyAtTheSession`, `TestPolicyReseedWithNobodyAtTheSessionNamesTheBackup`, `TestStageWritesStillRefuseAnAgentSession` (all new).
- Command: `go test ./internal/cli/ -run 'NobodyAtTheSession|StageWritesStillRefuse' -count=1`
- Red step: each new test refuses today ("needs a real terminal").
- Depends on: none.
- Commit: `update: layer and migration stages write with nobody present; the layer publish is cut (#5928)`
- Reviewer tier: opus (a write guard).

#### P4: four more update stages write with nobody present
- Acceptance: the image-map retirement, the model-keys copy, the credential route and the version stamp write with one info line with no terminal and no agent marker; an agent's session refuses as today.
- Files: `internal/cli/repo_images_retire.go`, `internal/cli/update_keys.go`, `internal/cli/update_route.go`, `internal/cli/update_version_stamp.go`, `internal/cli/stage_nobody_update_test.go` (new).
- Interfaces: none.
- Tests: `TestImageMapRetireWithNobodyAtTheSession`, `TestKeysCopyWithNobodyAtTheSession`, `TestRoutePublishWithNobodyAtTheSession`, `TestVersionStampWithNobodyAtTheSession` (all new).
- Command: `go test ./internal/cli/ -run 'NobodyAtTheSession' -count=1`
- Red step: each new test refuses today.
- Depends on: none.
- Commit: `update: four more stages write with nobody present (#5928)`
- Reviewer tier: opus (credentials bundle and route writes).

#### P5: the missing tests and the widening banner
- Acceptance: a test covers D4405 with `yes` and no terminal, and `--json` with no terminal at `confirmOwnWrite` (pinning today's refusal); `confirmWidening` prints `⚠ CONFIRM` only in its `Ask` arm, as `confirmStageWrite` does.
- Files: `internal/cli/update_workspace.go`, `internal/cli/confirm_own_write_test.go` (new).
- Interfaces: none.
- Tests: `TestLooseningWithYesAndNoTerminalIsCut`, `TestConfirmOwnWriteJSONWithNoTerminalRefuses`, `TestConfirmWideningPrintsNoBannerWhereNothingIsAsked` (all new).
- Command: `go test ./internal/cli/ -run 'TestLooseningWithYes|TestConfirmOwnWrite|TestConfirmWidening' -count=1`
- Red step: the banner test sees `⚠ CONFIRM` at a terminal.
- Depends on: none.
- Commit: `update: pin the no-terminal confirmations; no banner where nothing is asked (#5928)`
- Reviewer tier: standard.

### Slice 3: project destroy (#6138)

#### NP: the no-prompt policy names destroy's one read
- Acceptance: `docs/no-prompt-policy/reconciliation.md` gains a dated amendment recording D4843 (the owner's ruling of 2026-12-22): `project destroy` reads the Firebase project's ID at the owner's terminal; it refuses at once with no terminal, in an agent's session and under `--json`. The `CLAUDE.md` "Fugaro asks for nothing" paragraph names this as the one exception besides `--ask`. The owner confirms the wording in the pull request (O1).
- Files: `docs/no-prompt-policy/reconciliation.md`, `CLAUDE.md`.
- Interfaces: none.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (documents only).
- Depends on: none.
- Commit: `docs(no-prompt-policy): project destroy's typed Firebase ID (#6138)`
- Reviewer tier: opus (`CLAUDE.md`).

#### C-teardown: the teardown contract
- Acceptance: `internal/infra/teardown.go` holds `TeardownPlan` (the GCP and Firebase projects, `Created` and its evidence, the roots, the buckets and state buckets, the protected jobs, the steps left to the owner) and the signatures `PlanTeardown(ctx, TeardownInput) (TeardownPlan, error)` and `ApplyTeardown(ctx, TeardownPlan, io.Writer) error`; `internal/infra/teardown_stub.go` returns an empty plan and nil and does nothing else; `docs/issues-6115-6138-6154-5928/teardown-contract.md` says what each side may rely on (the order of R2 and F9, the evidence of D4842, R4).
- Files: `internal/infra/teardown.go` (new), `internal/infra/teardown_stub.go` (new), `docs/issues-6115-6138-6154-5928/teardown-contract.md` (new).
- Interfaces: produces the plan type and the two calls.
- Tests: `TestTeardownStubPlansNothing` (new, in `internal/infra/teardown_test.go`).
- Command: `go test ./internal/infra/ -run TestTeardown -count=1`
- Red step: none beyond the build.
- Depends on: none.
- Commit: `infra: the project teardown contract (#6138)`
- Reviewer tier: opus (IAM and irreplaceable deletes rest on it).

#### T1: a project Fugaro created
- Acceptance: `planCreatedTeardown` marks the plan `Created` only when the project carries `fugaro_created=true` **and** the runs bucket holds the creation mark `markCreated` wrote; `adopted`, a missing label or a missing mark takes the installed path. Applied, it deletes the GCP project through Resource Manager and states the 30-day restore window; a separate Firebase project is deleted only with the same evidence, else it is a step left to the owner (R4).
- Files: `internal/infra/teardown_created.go` (new), `internal/infra/teardown_created_test.go` (new), `internal/gcpfake/crm.go`.
- Interfaces: produces `planCreatedTeardown` and `deleteCreatedProject` on its own arguments; I-teardown calls them from the contract's shapes.
- Tests: `TestTeardownCreatedNeedsTheLabelAndTheMark`, `TestTeardownAdoptedTakesTheInstalledPath`, `TestTeardownSeparateFirebaseWithoutEvidenceIsLeftToTheOwner` (all new).
- Command: `go test ./internal/infra/ -run TestTeardown -count=1`
- Red step: the label-only case is planned as created.
- Depends on: none (it writes its own functions; the contract binds only the command's side).
- Commit: `infra: tear down a project Fugaro created (#6138)`
- Reviewer tier: opus (a whole-project delete).

#### T2: the roots of a project Fugaro was installed into
- Acceptance: every root with a state (`installation`, `firebase`, `compute`, `workspace`, `managed`, and any legacy `repos/<slug>`) is destroyed from its state with an empty configuration (the `PrepareRepoDestroyWorkdir` pattern); a job whose state says `deletion_protection=true` is taken out of the state and deleted through the Cloud Run API first.
- Files: `internal/infra/teardown_roots.go` (new), `internal/infra/teardown_roots_test.go` (new), `internal/gcpfake/run.go`.
- Interfaces: produces `destroyRootsFromState` on its own arguments; I-teardown calls it.
- Tests: `TestTeardownDestroysEveryRootFromState`, `TestTeardownDeletesProtectedJobsThroughTheAPI` (new; the fake Terraform the infra tests use).
- Command: `go test ./internal/infra/ -run TestTeardown -count=1`
- Red step: the new tests fail with no such function.
- Depends on: none (it writes its own functions; the contract binds only the command's side).
- Commit: `infra: destroy an installation's roots from state (#6138)`
- Reviewer tier: opus (IAM and Terraform).

#### T3: the stores and the state buckets
- Acceptance: what the roots leave (a bucket's objects and versions, the secrets, the Realtime Database instance) is emptied and deleted, then the state buckets (`StateBucketName`, `ManagedStateBucketName`) last.
- Files: `internal/infra/teardown_stores.go` (new), `internal/infra/teardown_stores_test.go` (new), `internal/gcpfake/gcs.go`, `internal/gcpfake/secrets.go`.
- Interfaces: produces `deleteStores` on its own arguments; I-teardown calls it.
- Tests: `TestTeardownEmptiesVersionedBuckets`, `TestTeardownDeletesStateBucketsLast` (new).
- Command: `go test ./internal/infra/ ./internal/gcpfake/ -run 'TestTeardown|TestGCS|TestSecrets' -count=1`
- Red step: the order test sees the state bucket first.
- Depends on: none (it writes its own functions; the contract binds only the command's side).
- Commit: `infra: delete a project's stores, state last (#6138)`
- Reviewer tier: opus (irreplaceable deletes).

#### D1: the command
- Acceptance: `fugaro project destroy --project <name>`: refuses in an agent's session, with no terminal, under `--json`, on a member's machine or a workspace with other members (D4849), and with runs in flight (R1), each in one line and deleting nothing; prints what goes (from `PlanTeardown`) and the runs in flight; reads the Firebase project's ID at the terminal and refuses a mismatch (D4843); then follows R2: `orchestrator_daemon: false`, `ApplyTeardown`, this machine's files (F13) and its entries in `checkouts.json`, `update.json`, `default-project.json` and the caches; ends with the git credentials to revoke by name (R5). The stdin read is allow-listed in the lint with its reason.
- Files: `internal/cli/project_destroy.go` (new), `internal/cli/project_destroy_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/noprompt_lint_test.go`.
- Interfaces: consumes C-teardown (the stub until I-teardown).
- Tests: `TestProjectDestroyRefusesAndDeletesNothing` (table), `TestProjectDestroyNoTerminalRefusesAtOnce`, `TestProjectDestroyMistypedFirebaseRefuses`, `TestProjectDestroyRemovesTheMachinesFiles`, `TestProjectDestroyNamesTheGitCredentials` (all new), `TestNoDecisionReadOutsideTheTwoHelpers` (changed: a third allowed read, with its reason).
- Command: `go test ./internal/cli/ -run 'TestProjectDestroy|TestNoDecisionRead' -count=1`
- Red step: `unknown command "destroy"`.
- Depends on: C-teardown.
- Commit: `project destroy: the command, its fences and the machine's files (#6138)`
- Reviewer tier: opus (an irreplaceable delete and a terminal read).

#### D2: the open pull requests
- Acceptance: destroy's inventory lists, per enrolled repository, the open pull requests whose head is one of the project's runs, from the host (`ListOpenPRLabels`); a host failure prints that repository as unknown and does not refuse (D4848).
- Files: `internal/cli/project_destroy_prs.go` (new), `internal/cli/project_destroy_prs_test.go` (new), `internal/cli/project_destroy.go`.
- Interfaces: consumes `gitprov`'s fake provider.
- Tests: `TestProjectDestroyListsOpenPullRequests`, `TestProjectDestroyHostFailureSaysUnknown` (new).
- Command: `go test ./internal/cli/ -run 'TestProjectDestroy' -count=1`
- Red step: the inventory lists none.
- Depends on: D1 (one file: `internal/cli/project_destroy.go`).
- Commit: `project destroy: list the open pull requests from the host (#6138)`
- Reviewer tier: standard.

#### I-teardown: wire the teardown end to end
- Acceptance: `teardown_stub.go` is deleted; `PlanTeardown` and `ApplyTeardown` call T1, T2 and T3; an end-to-end test on `gcpfake` destroys a created project and an installed-into one through the command, and a cloud failure leaves the local config in place.
- Files: `internal/infra/teardown_stub.go` (deleted), `internal/infra/teardown_apply.go` (new), `internal/cli/project_destroy.go`, `internal/cli/project_destroy_e2e_test.go` (new).
- Interfaces: consumes C-teardown, T1, T2, T3, D1, D2.
- Tests: `TestProjectDestroyCreatedEndToEnd`, `TestProjectDestroyInstalledEndToEnd`, `TestProjectDestroyCloudFailureKeepsTheConfig` (new).
- Command: `go test ./internal/cli/ ./internal/infra/ -run 'TestProjectDestroy|TestTeardown' -count=1`
- Red step: the end-to-end tests see the stub's empty plan.
- Depends on: T1, T2, T3, D1, D2 (it runs each; one file with D1 and D2). It writes the contract's stub file only to delete it.
- Commit: `project destroy: wire the teardown end to end (#6138)`
- Reviewer tier: opus.

#### DOC: the docs and the checks
- Acceptance: `docs/how-to/offboarding.md` points at `project destroy` and drops the stale registry `prevent_destroy` line; the CLI reference, regenerated with `go run ./ee/clidoc`, carries the command; `docs/gcp-live-checklist.md` holds Checks 1560 and 1561.
- Files: `docs/how-to/offboarding.md`, `website/content/cli-reference.md`, `docs/gcp-live-checklist.md`.
- Interfaces: none.
- Tests: `TestCliReferenceNamesEveryCommandAndFlag`, `TestCoreCommandsAreInTheReference`, the Docs tests, `npm run check` in `website/`.
- Command: `go test ./internal/cli/ ./internal/clidoc/ -run 'Docs|TestCliReference|TestCoreCommands' -count=1 && (cd website && npm run check)`
- Red step: the CLI reference test fails until regenerated.
- Depends on: I-teardown (documents the finished command).
- Commit: `docs: project destroy, offboarding and Checks 1560-1561 (#6138)`
- Reviewer tier: standard.

## Parallel execution

### The dependencies broken and kept

- **Broken:** D1 needs T1, T2 and T3 only for `PlanTeardown`'s and `ApplyTeardown`'s shapes, not for what they delete. C-teardown settles the shapes; I-teardown re-joins them.
- **Kept:** P2 on P1 (behaviour: the fail-closed classifier); D2 on D1 (one file); I-teardown on all its sides (integration); DOC on I-teardown (documents the finished command).

The gain, as `fugaro plan graph` reads it: three edges broken, two kept, three tasks added; the critical path goes from 4 tasks of weight 7 (T2 → D1 → D2 → DOC) to 5 tasks of weight 6.5, and T1–T3 start at once beside the command.

### Levels

| Level | Tasks |
| --- | --- |
| 0 | H1, P1, P3, P4, P5, NP, C-teardown, T1, T2, T3 |
| 1 | P2, D1 |
| 2 | D2 |
| 3 | I-teardown |
| 4 | DOC |

Critical path: C-teardown → D1 → D2 → I-teardown → DOC.

### Shared files

| File | Tasks (in order) |
| --- | --- |
| `internal/cli/project_destroy.go` | D1 → D2 → I-teardown |
| `internal/infra/teardown_stub.go` | C-teardown → I-teardown (deletes it) |

No other file is written by two tasks. P1 writes `docs/policy-migration.md` alone, including P3's sentence.

### Contract changes anticipated

A T task, or D1, that finds the plan type short (a field for a legacy `repos/<slug>` root, a Firebase evidence field) raises `R-teardown`, reaching T1, T2, T3, D1 and I-teardown.

## Checks the plan takes

- **Check 1560** (owner-run): `fugaro setup --create-project` a throwaway project, launch one run, let it end, then `fugaro project destroy --project <name>` at your own terminal: the project is pending deletion, `~/.config/fugaro/projects/<name>.*` is gone, the daemon no longer lists it, and the closing lines name the git credentials. Settles U3.
- **Check 1561** (owner-run): the same on a throwaway project Fugaro was installed into (not created): every root destroyed, the buckets, secrets, Realtime Database and state buckets gone, the project itself left. Settles U2.

No agent runs any step of either.

## After-deploy steps

None. #5928 changes what an unattended update publishes; the release notes say so in one line (P1's pull request).

## Considered and declined

- #6115's pty capture (D4840, D862 stands).
- #6154 (D4844): its own spec.
