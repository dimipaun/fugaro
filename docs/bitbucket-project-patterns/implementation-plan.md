# Implementation plan: Bitbucket project patterns

Builds `spec.md` as amended by `reconciliation.md`.

**Status: plan only; nothing is implemented; no task approved.** Each task needs the owner's explicit go. Shaped by D4740–D4746: admission everywhere, no marker (third segment is the project), `@KEY` still read and rewritten, workspace patterns stay, the runner asks the service once, the CLI uses the listing check, and UUIDs are pinned at publish.

## Conventions

- `CLAUDE.md` and the rules it loads: `.claude/rules/credentials-service.md` (S1–S3, S2a–S2c, D1), `.claude/rules/terraform.md` (L2: `internal/infra`), `.claude/rules/tests.md` (every test file; a new test file in an opted-in package carries its `//fugaro:labels`), `.claude/rules/website.md` (D1, D2).
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, a fake Bitbucket server. No secret-shaped literal, and no live call from an agent. Check 1510 is the owner's.
- Always: a caller not yet converted refuses (R2). Ask first: any new prompt, any version bump. Never: a stored list of a project's repositories, or a wider token spent on a project read (R3).
- Targeted tests, never a whole package: name them with `-run`.

## Global constraints and review focus

| Risk | Pinned by |
| --- | --- |
| A 4-segment `bitbucket/` pattern still matches a nested name by path | P1 `TestMatchRepoBitbucketProjectNeverByPath` |
| A repository in another project is admitted (key reused, stale cache) | P1 `TestProjectPatternPinWinsOverKey`, S1 `TestRepoProjectEvictsOn403` |
| A converted site admits when the resolver errors | S2a–S2c, R2, L1: each `...ResolverErrorRefuses` test |
| A wider token reads the project | S1 `TestRepoProjectUsesSelectedToken` |
| An older reader widens | none can (F8); I1 `TestOldMatcherRefusesProjectPattern` pins it |
| `update` with runs in flight | U1 runs `TestUpdateLeavesARunInFlightRunning` |

## Slices

1. **Grammar and contract** (C1, P1, P2, P3): inert alone. Every existing matcher refuses a project pattern, as today.
2. **The service decides** (S1, S2a, S2b, S2c, S3): the fence.
3. **The run and the CLI ask** (R1, R2, L1, L2, L3a, L3b, U1).
4. **Wire and document** (I1, D1, D2).

## Tasks

### C1: the project contract
- Acceptance: the types, the resolver interface, the admit signature, the node field and the run route's wire shape exist and compile. The stub admits exactly what `AdmitRepo` does.
- Files: `internal/projectpolicy/repoproject.go` (new: `RepoProject{Key, UUID}`, `ProjectResolver`, `ProjectPattern(p) (ws, key, repo string, ok bool)`), `internal/projectpolicy/repoproject_stub.go` (new: `AdmitRepoIn`, stub), `internal/projectpolicy/policy.go` (`BitbucketProjectPins map[string]string` `json:"bitbucket_project_pins,omitempty"`), `internal/creds/repoproject.go` (new: request/response and client signature), `docs/bitbucket-project-patterns/contract.md` (new).
- Interfaces: produces everything above. `AdmitRepoIn(ctx, patterns, pins, canonical, ProjectResolver) (bool, error)` calls the resolver only when no path pattern admits and a project pattern names the repository's workspace.
- Tests: `TestProjectPatternSplits`, `TestAdmitRepoInStubIsAdmitRepo`.
- Command: `go test ./internal/projectpolicy/ -run 'TestProjectPatternSplits|TestAdmitRepoInStub' -count=1`
- Red step: `TestProjectPatternSplits` fails until `ProjectPattern` exists.
- Depends on: none.
- Commit: `feat(projectpolicy): the Bitbucket project pattern contract (D4740, D4744)`
- Reviewer tier: opus, with an independent review before any dependent starts (a wire and admission contract).

### P1: the matcher
- Acceptance: `ValidPattern`, `ValidBitbucketTokenCoverage` and `validReachPattern` accept `bitbucket/<ws>/<key>/<repo>` with a literal workspace and key. `MatchRepo` never matches a 4-segment `bitbucket/` pattern by path. `MatchProjectPattern(pattern, pins, canonical, RepoProject)` matches the pinned UUID if one exists, otherwise the key, case-insensitively (R1, R5).
- Files: `internal/projectpolicy/match.go`, `internal/projectpolicy/match_project.go` (new), `internal/projectpolicy/tokens_shape.go`, `internal/projectpolicy/accounts.go`, `internal/projectpolicy/match_project_test.go` (new).
- Interfaces: produces `MatchProjectPattern`; consumes nothing new.
- Tests: `TestMatchRepoBitbucketProjectNeverByPath`, `TestProjectPatternPinWinsOverKey`, `TestValidPatternProjectForm`, `TestTokenCoverageProjectForm`.
- Command: `go test ./internal/projectpolicy/ -run 'TestMatchRepoBitbucketProject|TestProjectPattern|TestValidPatternProject|TestTokenCoverageProject' -count=1`
- Red step: `TestMatchRepoBitbucketProjectNeverByPath` fails: today `bitbucket/acme/group/*` matches `bitbucket/acme/group/app`.
- Depends on: none.
- Commit: `feat(projectpolicy): match a Bitbucket project pattern (D4741, D4746)`
- Reviewer tier: opus (admission).

### P2: the owner/name lists
- Acceptance: `invalidAllowDataToEntry` accepts `<ws>/<key>/<repo>`. `ProjectSecret.AllowsDataIn(repo, provider, key, uuid, pin)` matches it only for `provider == "bitbucket"`, and `AllowsData` refuses it (R1, R2).
- Files: `internal/config/project_secrets.go`, `internal/config/workflow_secrets.go`, `internal/config/project_secrets_project_test.go` (new).
- Tests: `TestAllowDataToProjectForm`, `TestAllowsDataProjectOnlyBitbucket`.
- Command: `go test ./internal/config/ -run 'TestAllowDataToProjectForm|TestAllowsDataProject' -count=1`
- Red step: `TestAllowDataToProjectForm` fails: today the entry is refused as not owner/name.
- Depends on: none.
- Commit: `feat(config): allow_data_to takes a Bitbucket project (D4740)`
- Reviewer tier: opus (secret reach).

### P3: grants inside grants
- Acceptance: `patternSubset` follows R4.
- Files: `internal/access/scope.go`, `internal/access/scope_project_test.go` (new).
- Tests: `TestPatternSubsetProject`.
- Command: `go test ./internal/access/ -run TestPatternSubsetProject -count=1`
- Red step: `bitbucket/ws/core/*` inside `bitbucket/ws/*` is false today.
- Depends on: none.
- Commit: `feat(access): a project grant lies inside its workspace grant (R4)`
- Reviewer tier: opus (access).

### S1: the service's project lookup
- Acceptance: the service resolves a repository's key and UUID with the token its selector would serve that repository with, holds the answer for `ProjectLookupTTL`, and evicts it on 403/404. `credsvc` gains `s.admits(ctx, patterns, canonical)` over `AdmitRepoIn`. `bbtokens/select.go` coverage uses it. U1 is settled from Bitbucket's documentation and recorded in the PR.
- Files: `internal/bbtokens/repoproject.go` (new), `internal/bbtokens/select.go`, `internal/credsvc/admit.go` (new), `internal/bbtokens/repoproject_test.go` (new), `internal/credsvc/admit_test.go` (new).
- Interfaces: consumes C1's `ProjectResolver`; produces `s.admits`.
- Tests: `TestRepoProjectUsesSelectedToken`, `TestRepoProjectEvictsOn403`, `TestAdmitsResolverErrorRefuses`.
- Command: `go test ./internal/bbtokens/ ./internal/credsvc/ -run 'TestRepoProject|TestAdmitsResolver' -count=1`
- Red step: `TestRepoProjectUsesSelectedToken` fails: `ProjectLookup` asks only with a project token (F5).
- Depends on: C1 (the interface).
- Commit: `feat(credsvc): resolve a Bitbucket repository's project for admission (R3)`
- Reviewer tier: opus, independent review (credentials).

### S2a: the service's git paths
- Acceptance: the Bitbucket proxy, build token, person check and person act decide admission with `s.admits`. `personcheck.go`'s workspace test counts a project pattern (F7), and the `bitbucket-repositories` listing filters with the listing's own project.
- Files: `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_person.go`, `internal/credsvc/buildtoken.go`, `internal/credsvc/personcheck.go`, `internal/credsvc/personact.go`.
- Tests: `TestBitbucketProxyProjectPattern`, `TestPersonCheckListsProjectPattern`, `TestGitPathsResolverErrorRefuses`.
- Command: `go test ./internal/credsvc/ -run 'TestBitbucketProxyProjectPattern|TestPersonCheckListsProjectPattern|TestGitPathsResolverError' -count=1`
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
- Acceptance: identity scope, ticket, GitHub and GitHub-read checks decide with `s.admits`. A GitHub repository never resolves a project.
- Files: `internal/credsvc/identity_scope.go`, `internal/credsvc/identity_ticket.go`, `internal/credsvc/github.go`, `internal/credsvc/githubread.go`.
- Tests: `TestTicketProjectPattern`, `TestGitHubNeverResolvesProject`.
- Command: `go test ./internal/credsvc/ -run 'TestTicketProjectPattern|TestGitHubNeverResolvesProject' -count=1`
- Red step: `TestTicketProjectPattern` refuses today.
- Depends on: S1 (`s.admits`).
- Commit: `feat(credsvc): identity paths admit by Bitbucket project`
- Reviewer tier: opus, independent review.

### S3: the run's project route
- Acceptance: a run asks for the projects of its repository and its context repositories and gets key and UUID for each, or "none". The route answers only for repositories in that run's own task (D4744).
- Files: `internal/credsvc/repoprojectroute.go` (new), its registration beside `labelroute.go`'s, `internal/credsvc/repoprojectroute_test.go` (new).
- Interfaces: consumes C1's wire and S1's resolver.
- Tests: `TestRepoProjectRouteOwnReposOnly`, `TestRepoProjectRouteAnswers`.
- Command: `go test ./internal/credsvc/ -run TestRepoProjectRoute -count=1`
- Red step: the route does not exist.
- Depends on: S1 (resolver). It implements C1's wire, so it does not wait on C1.
- Commit: `feat(credsvc): a run asks for its repositories' projects (D4744)`
- Reviewer tier: opus, independent review.

### R1: the run asks once
- Acceptance: at bootstrap, before the admission check, the runner asks the route through C1's client and keeps the answers for the run. The pre-lease check in `runner/project.go` and `runner.go:3146` uses `AdmitRepoIn` with them. A failed ask refuses the run with one line.
- Files: `internal/creds/repoproject_client.go` (new), `internal/runner/project.go`, `internal/runner/runner.go`, `internal/runner/repoproject_test.go` (new).
- Tests: `TestRunnerAdmitsByProject`, `TestRunnerProjectAskFailsClosed`.
- Command: `go test ./internal/runner/ -run 'TestRunnerAdmitsByProject|TestRunnerProjectAsk' -count=1`
- Red step: `TestRunnerAdmitsByProject` refuses today.
- Depends on: C1 (wire and client signature; a fake route stands in for S3).
- Commit: `feat(runner): ask the service for the run's projects (D4744)`
- Reviewer tier: opus.

### R2: the run's other checks
- Acceptance: account choice, agent env, pool choice and the git proxy rules use the run's held answers.
- Files: `internal/runner/accountchoice.go`, `internal/runner/agentenv.go`, `internal/runner/poolchoice.go`, `internal/gitproxy/rules.go`, `internal/gitproxy/rules_project_test.go` (new).
- Tests: `TestGitProxyProjectPattern`, `TestAccountChoiceProjectPattern`.
- Command: `go test ./internal/gitproxy/ ./internal/runner/ -run 'TestGitProxyProjectPattern|TestAccountChoiceProjectPattern' -count=1`
- Red step: `TestGitProxyProjectPattern` refuses today.
- Depends on: R1 (reads the answers R1 holds on the run).
- Commit: `feat(runner): every run check admits by Bitbucket project`
- Reviewer tier: opus (git proxy).

### L1: the CLI's resolver and launch checks
- Acceptance: one resolver over the `bitbucket-repositories` person check, one call per workspace per command and only when a project pattern names that workspace (D4745). The launch pre-check and the access gates use it. A failed listing makes the pre-check print one line and leave the decision to the service.
- Files: `internal/cli/bbprojects.go` (new), `internal/cli/run_allowlist.go`, `internal/cli/access_gate.go`, `internal/cli/access_run_gate.go`, `internal/cli/update_route.go`.
- Tests: `TestLaunchAdmitsByProject`, `TestBBProjectsOneCallPerWorkspace`, `TestLaunchProjectListingFails`.
- Command: `go test ./internal/cli/ -run 'TestLaunchAdmitsByProject|TestBBProjectsOneCall|TestLaunchProjectListing' -count=1`
- Red step: `TestLaunchAdmitsByProject` refuses today.
- Depends on: C1 (signature).
- Commit: `feat(cli): launch checks admit by Bitbucket project (D4745)`
- Reviewer tier: opus (access gate).

### L2: update's per-repository decisions
- Acceptance: `update` decides each repository's Bitbucket proxy and its unadmitted list with L1's resolver (F10).
- Files: `internal/infra/spec.go`, `internal/cli/unadmitted_repos.go`, `internal/cli/image_map.go`, `internal/cli/project_enroll_remote.go`, `internal/cli/repo_images_migrate.go`.
- Tests: `TestSpecProxiesProjectPatternRepo`, `TestUnadmittedHonoursProject`.
- Command: `go test ./internal/infra/ ./internal/cli/ -run 'TestSpecProxiesProjectPattern|TestUnadmittedHonoursProject' -count=1`
- Red step: `TestSpecProxiesProjectPatternRepo` gets no proxy today.
- Depends on: L1 (the resolver).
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
- Acceptance: doctor, `user ls`, `project` and the init readers honour a project pattern. `doctor` names an unpinned entry (R5).
- Files: `internal/cli/doctor_brokering.go`, `internal/cli/doctor_layer.go`, `internal/cli/user_ls.go`, `internal/cli/project_cmd.go`, `internal/cli/initsecrets.go`, `internal/cli/init_policy_migrate.go`.
- Tests: `TestDoctorNamesUnpinnedProject`, `TestUserLsProjectPattern`.
- Command: `go test ./internal/cli/ -run 'TestDoctorNamesUnpinnedProject|TestUserLsProjectPattern' -count=1`
- Red step: `TestDoctorNamesUnpinnedProject` finds no line.
- Depends on: L1 (the resolver).
- Commit: `feat(cli): doctor and readers honour a Bitbucket project`
- Reviewer tier: standard.

### U1: pins, notice and the `@KEY` rewrite
- Acceptance: the policy publish writes `bitbucket_project_pins` from L1's listing (R5). `update` prints one line per reinterpreted entry (R7) and rewrites `exclude_repos` `@KEY` to the plain form with its UUID row, in place (R8). `localcfg.ProjectForm` reads both spellings. The PR's release notes say "run `fugaro update`". U2 is settled and the writer file named.
- Files: `internal/localcfg/exclude.go`, `internal/cli/project_policy_managed.go`, `internal/cli/update_exclude_migrate.go` (new), `internal/cli/update_project_pins_test.go` (new), `internal/localcfg/exclude_test.go`.
- Tests: `TestPublishPinsProjectUUID`, `TestUpdateRewritesAtKey`, `TestUpdateNamesReinterpretedEntry`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ ./internal/localcfg/ -run 'TestPublishPinsProjectUUID|TestUpdateRewritesAtKey|TestUpdateNamesReinterpreted|TestUpdateLeavesARunInFlightRunning|TestExclude' -count=1`
- Red step: `TestUpdateRewritesAtKey` finds `@CORE` unchanged.
- Depends on: L1 (the listing; C1's types reach it through L1).
- Commit: `feat(update): pin project UUIDs and rewrite @KEY exclusions (D4742, D4746)`
- Reviewer tier: opus (policy write).

### I1: wire it
- Acceptance: the stub is deleted and `AdmitRepoIn` calls `MatchProjectPattern`. An end-to-end test with `gcpfake` and a fake Bitbucket admits a repository of project `core` under `bitbucket/ws/core/*` at the CLI, the service and the runner, and refuses one in project `archive` at all three.
- Files: `internal/projectpolicy/repoproject_stub.go` (deleted), `internal/projectpolicy/repoproject_admit.go` (new), `internal/cli/project_pattern_e2e_test.go` (new), `internal/projectpolicy/old_matcher_test.go` (new).
- Tests: `TestProjectPatternEndToEnd`, `TestOldMatcherRefusesProjectPattern`.
- Command: `go test ./internal/cli/ ./internal/projectpolicy/ -run 'TestProjectPatternEndToEnd|TestOldMatcherRefuses' -count=1`
- Red step: `TestProjectPatternEndToEnd` refuses at the stub.
- Depends on: P1, P2, S1, S2a, S2b, S2c, S3, R1, R2, L1 (both sides of every edge C1 broke).
- Commit: `feat: Bitbucket project patterns end to end`
- Reviewer tier: opus, independent review.

### D1: security documents
- Acceptance: `SECURITY.md` and `website/content/security.md` say a project pattern admits a repository while Bitbucket reports it in that project, with at most the lookup TTL of lag, pinned by UUID.
- Files: `SECURITY.md`, `website/content/security.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`; `npm run check` in `website/`.
- Command: as above.
- Red step: none (documents).
- Depends on: I1 (documents behaviour that exists).
- Commit: `docs(security): Bitbucket project patterns`
- Reviewer tier: opus (security path).

### D2: guides, skills and Check 1510
- Acceptance: `docs/gcp-setup.md`, `docs/git-providers.md`, `plugin/skills/working/reference/repos.md`, `plugin/skills/setup/reference/decisions.md` and `website/content/cli-reference.md` show `bitbucket/<ws>/<KEY>/*`, and `exclude_repos` shows the plain form. `docs/gcp-live-checklist.md` gains Check 1510.
- Files: the five above and `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`; `go test ./plugin/... -count=1`; `npm run check` in `website/`.
- Red step: none (documents).
- Depends on: I1.
- Commit: `docs: Bitbucket project patterns in the guides and skills`
- Reviewer tier: opus (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, P1, P2, P3 |
| 1 | S1, R1, L1 |
| 2 | S2a, S2b, S2c, S3, R2, L2, L3a, L3b, U1 |
| 3 | I1 |
| 4 | D1, D2 |

Critical path (as `fugaro plan graph` reads it): C1 → R1 → R2 → I1 → D1, 5 tasks of weight 4.0. Before the pass it was 6 tasks of weight 5.5: 3 edges broken, 10 kept, 2 tasks added.

### Edges broken (contract C1, integration I1)

- S1 needed P1: only `AdmitRepoIn`'s signature and the resolver interface.
- L1 needed P1: the same signature.
- R1 needed S3: only the route's wire shape and client signature; a fake route stands in.

### Edges kept

- S2a, S2b, S2c, S3 → S1: they call `s.admits`, which is about 20 lines. A contract for it would be the task itself.
- S2b → P2: it calls `AllowsDataIn`.
- R2 → R1: it reads the answers R1 stores on the run.
- L2, L3a, L3b, U1 → L1: they call the resolver L1 builds, and all are in `internal/cli`.
- D1, D2 → I1: they document behaviour.

### Shared files

No level holds two writers of one file. The files that come closest:

| File | Writer |
| --- | --- |
| `internal/projectpolicy/policy.go`, `repoproject*.go`, `internal/creds/repoproject.go` | C1 (I1 replaces the stub only) |
| `internal/projectpolicy/match.go` | P1 |
| `internal/creds/projectsecrets.go` | S2b |
| `internal/cli/project_policy_managed.go` | U1 |
| `internal/cli/project_enroll_bulk.go` | L3a |

### Contract changes anticipated

- R-pins: if U1 finds that the pin key needs the workspace and key in another spelling, it reaches P1 and S1.
- R-wire: if S3 needs the task's generation in the request, it reaches R1.

## Checks

- **Check 1510** (owner-run, live): on a Bitbucket workspace with projects `core` and `archive`, with `allow_repos: [bitbucket/<ws>/core/*]`, a run on a `core` repository opens its PR, and a launch on an `archive` repository is refused with one line. Repeat with a repository token, which settles U1 live.

## After deploy

`fugaro update`, nothing more: it deploys the service, publishes the pins and rewrites `@KEY` exclusions (U1's release notes entry).
