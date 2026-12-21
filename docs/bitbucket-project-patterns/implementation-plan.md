# Implementation plan: Bitbucket project patterns

Builds `spec.md` as amended by `reconciliation.md`.

**Status: plan only; nothing is implemented; all 21 tasks approved by the owner on 2026-12-21, none launched.** Shaped by D4740–D4749:
- admission everywhere, with no marker (the third segment is the project);
- `@KEY` still read and rewritten, and workspace patterns stay;
- the runner asks the service once, and the CLI asks a new cached person route (D4745, amended after review);
- UUIDs are pinned once at publish;
- entries already published get a notice only;
- the runner's first-upgrade window is named (D4748), and the person route allows 60 reads an hour (D4749).

## Conventions

- `CLAUDE.md` and the rules it loads:
  - `.claude/rules/credentials-service.md`: C1 and R1 (`internal/creds`), S1–S4, S2a (it owns `internal/gitproxy/rules.go`), D1;
  - `.claude/rules/terraform.md`: L2 (`internal/infra`);
  - `.claude/rules/tests.md`: every test file; a new test file in an opted-in package carries its `//fugaro:labels`;
  - `.claude/rules/website.md`: D1, D2.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, a fake Bitbucket server. No secret-shaped literal, and no live call from an agent. Check 1510 is the owner's.
- Always: a caller not yet converted refuses (R2).
- Ask first: any new prompt, any version bump.
- Never: a stored list of a project's repositories, a wider token spent on a project read (R3), or a tightened reader validator (R9).
- Targeted tests, never a whole package: name them with `-run`.
- **Release fence:** no release is cut between S1's merge and the merge of both I1 and U1. Until then the service admits by key with no pins (the C1 stub), against D4746. Slice 1 alone is inert and may ship.

## Global constraints and review focus

| Risk | Pinned by |
| --- | --- |
| A 4-segment `bitbucket/` pattern still matches a nested name by path | P1 `TestMatchRepoBitbucketProjectNeverByPath` |
| A repository in another project is admitted (key reused, stale cache) | P1 `TestProjectPatternPinWinsOverKey`, U1 `TestPinNeverRederived`, S1 `TestRepoProjectEvictsOn403` |
| A converted site admits when the resolver errors | each `...ResolverErrorRefuses` test (the C1 stub calls the resolver, so these are not vacuous) |
| A wider token reads the project | S1 `TestRepoProjectUsesSelectedToken`, `TestCoverageAsksCandidateToken` |
| An older reader widens | none can (F8); I1 `TestPreChangeMatcherRefusesProjectPattern` runs the pre-change matcher, copied into the test |
| An agent's publish refused for an unchanged project entry | U1 `TestWidenedAllowListProjectUnchanged` |
| A route answers another caller or another run's repositories | S3 `TestRepoProjectRouteRefusesOtherClasses`, `TestRepoProjectRouteSignedReposOnly`, `TestRepoProjectRouteAnswersReviewRun` |
| The person route reveals a repository's existence or project | S4 `TestPersonProjectsSameNoneForHiddenAndMissing` |
| A job with the service switched off is refused | R1 `TestRunnerNoAskWithoutProjectPattern` |
| `update` with runs in flight | U1 runs `TestUpdateLeavesARunInFlightRunning` |

## Slices

1. **Grammar and contract** (C1, P1, P2, P3): inert alone. Every existing matcher refuses a project pattern, as today.
2. **The service decides** (S1, S2a, S2b, S2c, S3, S4): the fence.
3. **The run and the CLI ask** (R1, R2, L1, L2, L3a, L3b, U1).
4. **Wire and document** (I1, D1, D2).

## Tasks

### C1: the project contract
- Acceptance: these exist and compile:
  - the types, the resolver interface and `ProjectPattern`;
  - `AdmitRepoIn` and resolver-aware `Policy.AdmitsIn` / `AdmissionRefusalIn`;
  - the node field, listed in `knownTopLevelKeys`;
  - the wire shapes of the run route and the person route.

  The stub `AdmitRepoIn` calls the resolver when a project pattern names the repository's workspace, and matches by key without pins. So every dependent's positive and resolver-error tests can go green before I1.
- Files:
  - `internal/projectpolicy/repoproject.go` (new): `RepoProject{Key, UUID}`, `ProjectResolver`, `ProjectPattern(p) (ws, key, repo string, ok bool)`, `AdmitsIn`, `AdmissionRefusalIn`;
  - `internal/projectpolicy/repoproject_stub.go` (new): `AdmitRepoIn`, the stub;
  - `internal/projectpolicy/policy.go`: `BitbucketProjectPins map[string]string` `json:"bitbucket_project_pins,omitempty"`, plus its `knownTopLevelKeys` row;
  - `internal/creds/repoproject.go` (new): both routes' request and response shapes and client signatures, including the person route's key→UUID question (R12);
  - `docs/bitbucket-project-patterns/contract.md` (new).
- Tests: `TestProjectPatternSplits`, `TestAdmitRepoInStubAsksResolver`.
- Command: `go test ./internal/projectpolicy/ -run 'TestProjectPatternSplits|TestAdmitRepoInStub' -count=1`
- Red step: `TestProjectPatternSplits` fails until `ProjectPattern` exists.
- Depends on: none.
- Commit: `feat(projectpolicy): the Bitbucket project pattern contract (D4740, D4744, D4745)`
- Reviewer tier: opus, with an independent review before any dependent starts (an admission and wire contract).

### P1: the matcher
- Acceptance:
  - `MatchRepo` never matches a 4-segment `bitbucket/` pattern, or a 4-segment pattern with a wildcard provider, by path.
  - `MatchProjectPattern(pattern, pins, canonical, RepoProject)` matches the pinned UUID if one exists, otherwise the key, case-insensitively.
  - It matches nothing with a wildcard key (R1, R5, R9).
  - `ValidWritePattern` refuses a wildcard key or a wildcard provider on the write path. The reader validators `ValidPattern`, `ValidBitbucketTokenCoverage` and `validReachPattern` are unchanged (F15).
- Files: `internal/projectpolicy/match.go`, `internal/projectpolicy/match_project.go` (new), `internal/projectpolicy/match_project_test.go` (new).
- Tests: `TestMatchRepoBitbucketProjectNeverByPath`, `TestProjectPatternPinWinsOverKey`, `TestProjectPatternWildcardKeyMatchesNothing`, `TestValidWritePatternProjectForm`.
- Command: `go test ./internal/projectpolicy/ -run 'TestMatchRepoBitbucketProject|TestProjectPattern|TestValidWritePattern' -count=1`
- Red step: `TestMatchRepoBitbucketProjectNeverByPath` fails, because today `bitbucket/acme/group/*` matches `bitbucket/acme/group/app`.
- Depends on: none.
- Commit: `feat(projectpolicy): match a Bitbucket project pattern (D4741, D4746)`
- Reviewer tier: opus (admission).

### P2: the two secret lists
- Acceptance:
  - `project_secrets` and `workflow_secrets` get their own entry validator that accepts `<ws>/<key>/<repo>` (R11). `bitbucket_tokens` and `claude_accounts` keep `invalidAllowDataToEntry` unchanged.
  - `ProjectSecret.AllowsDataIn(repo, provider string, project RepoProject, pins map[string]string)` matches the form only for `provider == "bitbucket"`, and `AllowsData` refuses it. `AllowedForWorkflowSecretIn` and `AllowedForProjectSecretIn` follow.
  - UV3 is checked and the answer recorded.
- Files: `internal/config/project_secrets.go`, `internal/config/workflow_secrets.go`, `internal/config/project_secrets_project_test.go` (new).
- Tests: `TestAllowDataToProjectForm`, `TestAllowsDataProjectOnlyBitbucket`, `TestBitbucketTokenCoverageUnchanged`.
- Command: `go test ./internal/config/ -run 'TestAllowDataToProjectForm|TestAllowsDataProject|TestBitbucketTokenCoverageUnchanged' -count=1`
- Red step: `TestAllowDataToProjectForm` fails, because today the entry is refused as not owner/name.
- Depends on: none.
- Commit: `feat(config): secret lists take a Bitbucket project (D4740, R11)`
- Reviewer tier: opus (secret reach).

### P3: the person access scope
- Acceptance: `patternSubset` follows R4 and is exported as `access.PatternInside`, for U1's managed gate. `access.Effective`'s `allow_repos` gate (`resolve.go`) and `scopeCovers` (`scope.go`) take a resolver and use `AdmitRepoIn`.
- Files: `internal/access/scope.go`, `internal/access/resolve.go`, `internal/access/scope_project_test.go` (new).
- Tests: `TestPatternSubsetProject`, `TestEffectiveAdmitsByProject`, `TestScopeResolverErrorRefuses`.
- Command: `go test ./internal/access/ -run 'TestPatternSubsetProject|TestEffectiveAdmitsByProject|TestScopeResolverError' -count=1`
- Red step: `bitbucket/ws/core/*` inside `bitbucket/ws/*` is false today.
- Depends on: C1 (the signature).
- Commit: `feat(access): person scope admits by Bitbucket project (R4)`
- Reviewer tier: opus (access).

### S1: the service's project lookup
- Acceptance:
  - For `allow_repos` and the other lists, the service resolves a repository's key and UUID with the token its selector would serve that repository with.
  - For a token record's coverage, the legacy record included, it asks with the candidate record's own token (R3, F13).
  - Answers are held for `ProjectLookupTTL` and evicted on 403/404.
  - `credsvc` gains `s.admits(ctx, patterns, canonical)` and `s.policyAdmits(...)` over C1's functions.
  - UV1 is settled from Bitbucket's documentation and recorded in the PR.
- Files: `internal/bbtokens/repoproject.go` (new), `internal/bbtokens/select.go`, `internal/credsvc/admit.go` (new), `internal/bbtokens/repoproject_test.go` (new), `internal/credsvc/admit_test.go` (new).
- Tests: `TestRepoProjectUsesSelectedToken`, `TestCoverageAsksCandidateToken`, `TestRepoProjectEvictsOn403`, `TestAdmitsResolverErrorRefuses`.
- Command: `go test ./internal/bbtokens/ ./internal/credsvc/ -run 'TestRepoProject|TestCoverageAsksCandidate|TestAdmitsResolver' -count=1`
- Red step: `TestRepoProjectUsesSelectedToken` fails, because `ProjectLookup` asks only with a project token (F5).
- Depends on: C1 (the interface).
- Commit: `feat(credsvc): resolve a Bitbucket repository's project for admission (R3)`
- Reviewer tier: opus, independent review (credentials).

### S2a: the service's git paths
- Acceptance:
  - The Bitbucket proxy, the build token and the person check decide admission with `s.admits`.
  - `gitproxy.Decide` takes S1's resolver, so the proxy's rules for a run's own repository and a nested one admit by project (F9).
  - `personcheck.go`'s workspace test counts a project pattern (F7).
  - The `bitbucket-repositories` listing filters with the listing's own project.
- Files: `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_person.go`, `internal/credsvc/buildtoken.go`, `internal/credsvc/personcheck.go`, `internal/gitproxy/rules.go`.
- Tests: `TestBitbucketProxyProjectPattern`, `TestGitProxyDecideProjectPattern`, `TestPersonCheckListsProjectPattern`, `TestGitPathsResolverErrorRefuses`.
- Command: `go test ./internal/credsvc/ ./internal/gitproxy/ -run 'TestBitbucketProxyProjectPattern|TestGitProxyDecideProjectPattern|TestPersonCheckListsProjectPattern|TestGitPathsResolverError' -count=1`
- Red step: `TestPersonCheckListsProjectPattern` fails on the `len(segs) == 3` test.
- Depends on: S1 (calls `s.admits`; the helper is too small for a contract to gain).
- Commit: `feat(credsvc): git paths admit by Bitbucket project`
- Reviewer tier: opus, independent review.

### S2b: the service's model paths
- Acceptance: cascade, chain, forward, workspace pairing and project secrets decide with `s.admits` / `AllowsDataIn`.
- Files: `internal/credsvc/cascade.go`, `internal/credsvc/chain.go`, `internal/credsvc/forward.go`, `internal/credsvc/workspace.go`, `internal/creds/projectsecrets.go`.
- Tests: `TestCascadeProjectPattern`, `TestProjectSecretProjectPattern`, `TestModelPathsResolverErrorRefuses`.
- Command: `go test ./internal/credsvc/ ./internal/creds/ -run 'TestCascadeProjectPattern|TestProjectSecretProjectPattern|TestModelPathsResolverError' -count=1`
- Red step: `TestCascadeProjectPattern` refuses today.
- Depends on: S1 (`s.admits`), P2 (`AllowsDataIn`).
- Commit: `feat(credsvc): model paths admit by Bitbucket project`
- Reviewer tier: opus, independent review.

### S2c: the service's identity and GitHub paths
- Acceptance:
  - Identity scope (including its `accesslib.Allowed` and `Policy.Admits` calls), ticket, person act, GitHub and GitHub-read checks decide with `s.admits` / `s.policyAdmits`.
  - A GitHub repository never resolves a project.
- Files: `internal/credsvc/identity_scope.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/github.go`, `internal/credsvc/githubread.go`, `internal/credsvc/personact.go`.
- Tests: `TestTicketProjectPattern`, `TestIdentityScopeProfileAdmitsByProject`, `TestGitHubNeverResolvesProject`.
- Command: `go test ./internal/credsvc/ -run 'TestTicketProjectPattern|TestIdentityScopeProfileAdmits|TestGitHubNeverResolvesProject' -count=1`
- Red step: `TestTicketProjectPattern` refuses today.
- Depends on: S1 (`s.admits`), P3 (the scope functions it calls take a resolver).
- Commit: `feat(credsvc): identity paths admit by Bitbucket project`
- Reviewer tier: opus, independent review.

### S3: the run's project route
- Acceptance:
  - Every verified run identity, review runs included, gets key and UUID, or "none", for its signed repository and its signed `fcr` context list, never for what `task.json` says (R13).
  - A job or review-job token with no run identity, and a build, verifier, orchestrator, coordinator, launcher or person caller, are refused, with one audit line per refusal.
- Files: `internal/credsvc/repoprojectroute.go` (new), `internal/credsvc/server.go` (registration), `internal/credsvc/repoprojectroute_test.go` (new).
- Tests: `TestRepoProjectRouteSignedReposOnly`, `TestRepoProjectRouteRefusesOtherClasses`, `TestRepoProjectRouteAnswersReviewRun`, `TestRepoProjectRouteAnswers`.
- Command: `go test ./internal/credsvc/ -run TestRepoProjectRoute -count=1`
- Red step: the route does not exist.
- Depends on: S1 (the resolver). It implements C1's wire, so it does not wait on C1.
- Commit: `feat(credsvc): a run asks for its repositories' projects (D4744)`
- Reviewer tier: opus, independent review.

### S4: the person project route
- Acceptance:
  - A person gets key and UUID for named Bitbucket repositories, and the UUID of a project key a published pattern names, from S1's cache, never from a workspace listing (R12).
  - A repository no pattern admits and one that does not exist both get the same "none".
  - It allows 60 Bitbucket reads an hour per instance; cache hits are free (D4749).
  - A workspace service refuses it. Every caller that is not a person is refused, with one audit line per refusal.
- Files: `internal/credsvc/personprojects.go` (new), `internal/credsvc/personprojects_test.go` (new).
- Tests: `TestPersonProjectsFromCache`, `TestPersonProjectsBudgetSixtyCacheFree`, `TestPersonProjectsSameNoneForHiddenAndMissing`, `TestPersonProjectsKeyToUUID`, `TestPersonProjectsRefusesNonPerson`, `TestPersonProjectsRefusedOnWorkspaceService`.
- Command: `go test ./internal/credsvc/ -run TestPersonProjects -count=1`
- Red step: the route does not exist.
- Depends on: S1 (the resolver). It implements C1's wire.
- Commit: `feat(credsvc): a person asks for repositories' projects (D4745)`
- Reviewer tier: opus, independent review.

### R1: the run asks once
- Acceptance:
  - At bootstrap, before the admission check, the runner asks the run route through C1's client, only when a project pattern names the workspace of its repository or a context repository, and keeps the answers for the run (R14).
  - The pre-lease checks in `runner/project.go` (`AdmitRepo` and `AdmissionRefusal`) use them.
  - `runner.go:3146` does not refuse a submodule or LFS repository whose workspace a project pattern names; its fetch goes through the forwarder and the service decides (R14).
  - A failed ask refuses the run with one line.
- Files: `internal/creds/repoproject_client.go` (new), `internal/runner/project.go`, `internal/runner/runner.go`, `internal/runner/repoproject_test.go` (new).
- Tests: `TestRunnerAdmitsByProject`, `TestRunnerProfileAdmitsByProject`, `TestRunnerProjectAskFailsClosed`, `TestRunnerNoAskWithoutProjectPattern`, `TestNestedProjectRepoLeftToService`.
- Command: `go test ./internal/runner/ -run 'TestRunnerAdmitsByProject|TestRunnerProfileAdmits|TestRunnerProjectAsk|TestRunnerNoAsk|TestNestedProjectRepo' -count=1`
- Red step: `TestRunnerAdmitsByProject` refuses today.
- Depends on: C1 (wire and client signature; a fake route stands in for S3).
- Commit: `feat(runner): ask the service for the run's projects (D4744)`
- Reviewer tier: opus.

### R2: the run's other checks
- Acceptance: account choice, agent env and pool choice use the run's held answers.
- Files: `internal/runner/accountchoice.go`, `internal/runner/agentenv.go`, `internal/runner/poolchoice.go`, `internal/runner/choice_project_test.go` (new).
- Tests: `TestAccountChoiceProjectPattern`, `TestPoolChoiceProjectPattern`.
- Command: `go test ./internal/runner/ -run 'TestAccountChoiceProjectPattern|TestPoolChoiceProjectPattern' -count=1`
- Red step: `TestAccountChoiceProjectPattern` refuses today.
- Depends on: R1 (reads the answers R1 holds on the run).
- Commit: `feat(runner): every run check admits by Bitbucket project`
- Reviewer tier: opus (account choice).

### L1: the CLI's resolver and launch checks
- Acceptance:
  - One resolver over S4's route, through C1's client. It asks one call per command for every repository it needs, and only when a project pattern names its workspace.
  - The launch pre-check (`AdmitRepo` and `AdmissionRefusal` in `run_allowlist.go`), the access gates and `update_route.go` use it.
  - A failed ask makes the pre-check print one line and leave the decision to the service.
- Files: `internal/cli/bbprojects.go` (new), `internal/cli/run_allowlist.go`, `internal/cli/access_gate.go`, `internal/cli/access_run_gate.go`, `internal/cli/update_route.go`.
- Tests: `TestLaunchAdmitsByProject`, `TestBBProjectsOneCallPerCommand`, `TestLaunchProjectAskFails`.
- Command: `go test ./internal/cli/ -run 'TestLaunchAdmitsByProject|TestBBProjectsOneCall|TestLaunchProjectAsk' -count=1`
- Red step: `TestLaunchAdmitsByProject` refuses today.
- Depends on: C1 (signature and client; a fake route stands in for S4), P3 (the access gates call `Allowed` / `Effective` with a resolver).
- Commit: `feat(cli): launch checks admit by Bitbucket project (D4745)`
- Reviewer tier: opus (access gate).

### L2: update's per-repository decisions
- Acceptance:
  - `update` decides each repository's Bitbucket proxy (`spec.go` `Admits` and both `AdmitRepo` sites), its project and workflow secret mounts, and its unadmitted list with L1's resolver (F10).
  - A failed ask skips the decision with its reason and keeps the decision already applied; it never reads as "not admitted".
- Files: `internal/infra/spec.go`, `internal/cli/unadmitted_repos.go`, `internal/cli/image_map.go`, `internal/cli/project_enroll_remote.go`, `internal/cli/repo_images_migrate.go`.
- Tests: `TestSpecProxiesProjectPatternRepo`, `TestSpecKeepsProxyWhenAskFails`, `TestUnadmittedHonoursProject`.
- Command: `go test ./internal/infra/ ./internal/cli/ -run 'TestSpecProxiesProjectPattern|TestSpecKeepsProxyWhenAskFails|TestUnadmittedHonoursProject' -count=1`
- Red step: `TestSpecProxiesProjectPatternRepo` gets no proxy today.
- Depends on: L1 (the resolver), P2 (`AllowedForProjectSecretIn` / `AllowedForWorkflowSecretIn` for the mounts).
- Commit: `feat(update): per-repository decisions read the Bitbucket project`
- Reviewer tier: opus (Terraform input).

### L3a: enrolment and listing commands
- Acceptance: `repos status`/`view`, enrolment, bulk enrolment, `repos rm` and fan-out selection name a project pattern as the entry that admits a repository.
- Files: `internal/cli/repos_view.go`, `internal/cli/project_enroll.go`, `internal/cli/project_enroll_bulk.go`, `internal/cli/project_repos_rm.go`, `internal/cli/run_fanout_select.go`.
- Tests: `TestReposViewProjectEntry`, `TestReposRmProjectEntry`.
- Command: `go test ./internal/cli/ -run 'TestReposViewProjectEntry|TestReposRmProjectEntry' -count=1`
- Red step: `TestReposViewProjectEntry` shows the repository as not admitted.
- Depends on: L1 (the resolver).
- Commit: `feat(cli): repos commands name a project entry`
- Reviewer tier: standard.

### L3b: doctor and the remaining readers
- Acceptance: doctor (including the shared Bitbucket check's `Admits`), `user ls` and the init readers honour a project pattern. `doctor` names an unpinned entry and a pin whose key now resolves to another UUID (R5).
- Files: `internal/cli/doctor_brokering.go`, `internal/cli/doctor_layer.go`, `internal/cli/doctor_bitbucket_shared.go`, `internal/cli/user_ls.go`, `internal/cli/initsecrets.go`, `internal/cli/init_policy_migrate.go`.
- Tests: `TestDoctorNamesUnpinnedProject`, `TestDoctorNamesRepointedPin`, `TestUserLsProjectPattern`.
- Command: `go test ./internal/cli/ -run 'TestDoctorNamesUnpinnedProject|TestDoctorNamesRepointedPin|TestUserLsProjectPattern' -count=1`
- Red step: `TestDoctorNamesUnpinnedProject` finds no line.
- Depends on: L1 (the resolver), P3 (`user ls` calls `accesslib.Effective`).
- Commit: `feat(cli): doctor and readers honour a Bitbucket project`
- Reviewer tier: standard.

### L3c: the remaining secret and access readers
- Acceptance: `settings set --layer repo`'s access gate (`settings_access.go`), `validate`'s workflow-secret check (`internal/cli/validate.go`), `update_keys.go`'s reach check and `projectpolicy.accounts_own.go`'s `ProjectSecretReaches` honour a project pattern.
- Files: `internal/cli/settings_access.go`, `internal/cli/validate.go`, `internal/cli/update_keys.go`, `internal/projectpolicy/accounts_own.go`, `internal/cli/secret_reach_project_test.go` (new).
- Tests: `TestValidateWorkflowSecretProjectPattern`, `TestSecretReachProjectPattern`, `TestSettingsAccessProjectPattern`.
- Command: `go test ./internal/cli/ -run 'TestValidateWorkflowSecretProjectPattern|TestSecretReachProjectPattern|TestSettingsAccessProjectPattern' -count=1`
- Red step: `TestValidateWorkflowSecretProjectPattern` reports the secret as not reachable.
- Depends on: L1 (the resolver), P2 (`AllowsDataIn`), P3 (`Allowed` with a resolver).
- Commit: `feat(cli): secret and access readers honour a Bitbucket project`
- Reviewer tier: opus (secret reach).

### U1: pins, the managed gate, the notice and the `@KEY` rewrite
- Acceptance:
  - **Pins.** The policy publish (`project_cmd.go`, `init_policy_publish.go`) publishes the lists, then asks S4 for each new `<ws>/<key>` any list names, naming one repository of that project from the inventory, then writes the missing `bitbucket_project_pins` rows in a second compare-and-swap in the same command (R5, R12). It never rewrites a row and drops an orphan. If the ask fails it prints the reason, and `doctor` names the unpinned entry.
  - **Managed gate.** `widenedAllowList` follows R10, using `access.PatternInside`. A first pin equal to the service's current UUID is a narrowing. Changing or removing a pin an entry still names is a loosening, and dropping an orphan is neither.
  - **Notice.** `update` prints one line per reinterpreted entry and publishes (R7, D4747).
  - **`@KEY` rewrite.** `update` rewrites `exclude_repos` `@KEY` to the plain form with its UUID row, in place (R8). `localcfg.ProjectForm` reads both spellings. The `project_cmd.go` matcher sites are converted.
  - **Write path and release.** The commands that write a list refuse what R9 refuses. UV2 is verified. The PR's release notes entry is "run `fugaro update`", plus one line saying project patterns admit runs after the next nightly image rebuild (D4748) and that every CLI that enrols or validates the project config should be upgraded (UV3).
- Files: `internal/localcfg/exclude.go`, `internal/cli/project_cmd.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_policy_managed.go`, `internal/cli/update_project_pins.go` (new; holds the notice and the rewrite), `internal/cli/update_project_pins_test.go` (new).
- Tests: `TestPublishPinsProjectUUID`, `TestFirstPublishOfNewKeyPins`, `TestBitbucketTokenDerivesProjectPattern`, `TestPinNeverRederived`, `TestOrphanPinDropIsNeither`, `TestWidenedAllowListProjectUnchanged`, `TestPinChangeIsLoosening`, `TestUpdateRewritesAtKey`, `TestUpdateNamesReinterpretedEntry`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ ./internal/localcfg/ -run 'TestPublishPinsProjectUUID|TestFirstPublishOfNewKey|TestBitbucketTokenDerivesProjectPattern|TestPinNeverRederived|TestOrphanPinDrop|TestWidenedAllowListProject|TestPinChangeIsLoosening|TestUpdateRewritesAtKey|TestUpdateNamesReinterpreted|TestUpdateLeavesARunInFlightRunning|TestExclude' -count=1`
- Red step: `TestWidenedAllowListProjectUnchanged` fails once P1's matcher is in. `TestUpdateRewritesAtKey` finds `@CORE` unchanged.
- Depends on: L1 (the resolver; C1's types reach it through L1), P1 (`ValidWritePattern`), P3 (`access.PatternInside` for R10).
- Commit: `feat(update): pin project UUIDs, judge them, and rewrite @KEY exclusions (D4742, D4746, D4747)`
- Reviewer tier: opus (policy write, managed gate).

### I1: wire it
- Acceptance:
  - The stub is deleted, and `AdmitRepoIn` calls `MatchProjectPattern` with the node's pins.
  - An end-to-end test with `gcpfake` and a fake Bitbucket admits a repository of project `core` under `bitbucket/ws/core/*` at the CLI, the service and the runner.
  - The same test refuses one in project `archive` at all three.
- Files: `internal/projectpolicy/repoproject_stub.go` (deleted), `internal/projectpolicy/repoproject_admit.go` (new), `internal/cli/project_pattern_e2e_test.go` (new), `internal/projectpolicy/prechange_matcher_test.go` (new).
- Tests: `TestProjectPatternEndToEnd`, `TestPreChangeMatcherRefusesProjectPattern`.
- Command: `go test ./internal/cli/ ./internal/projectpolicy/ -run 'TestProjectPatternEndToEnd|TestPreChangeMatcherRefuses' -count=1`
- Red step: `TestProjectPatternEndToEnd` fails while the stub ignores a pin that disagrees with the key.
- Depends on: P1, P2, P3, S1, S2a, S2b, S2c, S3, S4, R1, R2, L1 (both sides of every edge C1 broke).
- Commit: `feat: Bitbucket project patterns end to end`
- Reviewer tier: opus, independent review.

### D1: security documents
- Acceptance: `.claude/rules/credentials-service.md` names the fourth person route and the run route (F17). `SECURITY.md` and `website/content/security.md` say:
  - a project pattern admits a repository while Bitbucket reports it in that project, with at most the lookup TTL of lag;
  - it is pinned once by UUID;
  - a published 4-segment entry is reinterpreted at upgrade with a notice.
- Files: `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`; `npm run check` in `website/`.
- Red step: none (documents).
- Depends on: I1 (behaviour), U1 (pins and the notice).
- Commit: `docs(security): Bitbucket project patterns`
- Reviewer tier: opus (security path).

### D2: guides, skills and Check 1510
- Acceptance:
  - `docs/gcp-setup.md`, `docs/git-providers.md`, `plugin/skills/working/reference/repos.md`, `plugin/skills/setup/reference/decisions.md` and `website/content/cli-reference.md` show `bitbucket/<ws>/<KEY>/*`, the plain `exclude_repos` form and doctor's pin lines.
  - `docs/gcp-live-checklist.md` gains Check 1510.
- Files: the five above and `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`; `go test ./plugin/... -count=1`; `npm run check` in `website/`.
- Red step: none (documents).
- Depends on: I1, U1 (the plain form, pins), L3b (doctor's lines).
- Commit: `docs: Bitbucket project patterns in the guides and skills`
- Reviewer tier: opus (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, P1, P2 |
| 1 | P3, S1, R1 |
| 2 | S2a, S2b, S2c, S3, S4, R2, L1 |
| 3 | L2, L3a, L3b, L3c, U1, I1 |
| 4 | D1, D2 |

Critical path (as `fugaro plan graph` reads it): C1 → P3 → L1 → I1 → D1, 5 tasks of weight 4.0. Before the pass it was 6 tasks of weight 5.5. The pass broke 5 edges and added 2 tasks (C1, I1); the graph also carries the 2 anticipated contract changes as nodes.

### Edges broken (contract C1, integration I1)

- S1 needed P1: only `AdmitRepoIn`'s signature and the resolver interface.
- L1 needed P1, and L1 needed S4: the signature, the person route's wire and the client; a fake route stands in.
- R1 needed S3: the run route's wire and the client; a fake route stands in.
- P3 needed P1: the signature.

### Edges kept

- S2a, S2b, S2c, S3, S4 → S1: they call `s.admits` or the resolver, about 20 lines. A contract for it would be the task itself.
- S2b → P2: it calls `AllowsDataIn`.
- S2c → P3: it calls the scope functions that take a resolver.
- R2 → R1: it reads the answers R1 stores on the run.
- L2, L3a, L3b, L3c → L1: they call the resolver L1 builds, all in `internal/cli`.
- L1, L3b, L3c → P3: they call `Allowed` / `Effective` with the resolver P3 adds.
- L2, L3c → P2: they call the secret lists' `...In` functions.
- U1 → L1, P1, P3: the resolver, `ValidWritePattern`, and `access.PatternInside`.
- D1, D2 → I1, U1 (and D2 → L3b): they document behaviour.

### Shared files

No level holds two writers of one file among the tasks. The anticipated contract-change nodes R-pins and R-wire both name `contract.md`; they run only if raised, one at a time. The files that come closest:

| File | Writer |
| --- | --- |
| `internal/projectpolicy/policy.go`, `repoproject*.go`, `internal/creds/repoproject.go` | C1 (I1 replaces the stub only) |
| `internal/projectpolicy/match.go` | P1 |
| `internal/creds/projectsecrets.go` | S2b |
| `internal/credsvc/server.go` | S3 |
| `internal/gitproxy/rules.go` | S2a |
| `internal/cli/validate.go`, `settings_access.go`, `update_keys.go` | L3c |
| `internal/cli/project_cmd.go`, `init_policy_publish.go`, `project_policy_managed.go` | U1 |
| `internal/cli/project_enroll_bulk.go` | L3a |

### Contract changes anticipated

- R-pins: if U1 needs the pin key in another spelling, it reaches P1 and S1.
- R-wire: if S3 or S4 needs another field in a request, it reaches R1 or L1.

## Checks

- **Check 1510** (owner-run, live): on a Bitbucket workspace with projects `core` and `archive`, with `allow_repos: [bitbucket/<ws>/core/*]`, a run on a `core` repository opens its PR, and a launch on an `archive` repository is refused with one line. Repeat with a repository token, which settles U1 live.

## After deploy

`fugaro update`, nothing more: it deploys the service, publishes the pins, prints the reinterpretation lines and rewrites `@KEY` exclusions (U1's release notes entry).
