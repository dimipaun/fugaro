# Implementation plan: `repos add` enrols many repositories at once

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. The answers that shaped the plan:
- D4370: `repos add` takes many
- D4371 and D4372: `exclude_repos` per provider, with a Bitbucket project form
- D4373: the exclude list applies to the listing only
- D4374: Bitbucket is listed through the credentials service (amended after review: bulk enrolment is refused in an agent session)
- D4375: a repository that is not admitted is skipped (amended after review: listed ones are reported as a count)

## Conventions

- Follow `CLAUDE.md` and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries `//fugaro:labels project`.
- T3 touches `internal/creds` and `internal/credsvc`, so `.claude/rules/credentials-service.md` applies to them.
- Tests are hermetic: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`, and an `httptest` Bitbucket. No secret-shaped literal, and no token value in any message, log or error (`agent.Redact`, as `syncBitbucketSource` does).
- Messages are one line, under about 140 characters, and name the command to run. Bulk enrolment adds no prompt (F9).
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes.
- **Ask first:** any change to `allow_repos` validation or admission (F5, D4373).
- **Never:** edit `.github/workflows`, make a live Bitbucket or cloud call from an agent, or add a confirmation step.

## Global constraints and review focus

- A bulk enrolment is refused in a coding agent's session before any listing or read (F12). T4 pins it.
- The service never returns a repository `allow_repos` does not admit, and refuses a workspace no entry names (F13). T3 pins it.
- A bulk enrolment never widens `allow_repos` (D4375). T4 pins it: a listed repository that is not admitted is skipped, and the node is unchanged.
- An excluded repository is never read. T4 pins it: the fake Bitbucket records no `fugaro.yaml` read for an excluded repository.
- An unknown project key in `exclude_repos` fails closed. T2 and T4 pin it.
- The service's listing returns names, project keys and project UUIDs, never a token. T3 pins it: the response is decoded strictly in the test, and the token is absent from every error.
- A single exact name behaves exactly as today. The existing `TestReposAdd*` tests pass unchanged in T4.

## Slices and tasks

### Slice A: listing through the credentials service

#### T1: Bitbucket's listing reports each repository's project
- Acceptance:
  - First, settle U1 from Bitbucket's API documentation (does the listing carry `project.key` and `project.uuid`?). If it does not, report and stop.
  - `bitbucket.ListRepositoryProjects(ctx, ListOptions) ([]RepositoryProject, error)` (new, beside `ListRepositories`, sharing its paging and bound) returns each repository's `<ws>/<slug>`, project key and project UUID, sorted.
  - `ListRepositories` and `project sync` are unchanged.
- Files: `internal/gitprov/bitbucket/list.go`, `internal/gitprov/bitbucket/list_test.go`.
- Interfaces: produces `ListRepositoryProjects`, which T3 consumes.
- Tests: `TestListRepositoryProjectsReadsTheProject`, `TestListRepositoryProjectsRefusesPastThePageCap`.
- Command: `go test ./internal/gitprov/bitbucket/ -run 'TestListRepositoryProjects' -count=1`
- Red step: the tests fail to compile before the function exists.
- Depends on: none.
- Commit: `feat(bitbucket): list a workspace's repositories with their projects`
- Reviewer tier: standard.

#### T3: the `bitbucket-repositories` person check, service and client
- Acceptance:
  - First, settle U2 from the documentation (reconciliation U2): what does a project token see when it lists its workspace?
  - `creds.PersonCheckBitbucketRepos = "bitbucket-repositories"`. The request carries the workspace. The answer is a new field, `bitbucket_projects`: a list of `{key, uuid, repositories}` plus `not_admitted` (a count). The existing `repositories` field keeps its meaning. `(*ServicePersonCheck).BitbucketRepositories(ctx, workspace)` posts it and decodes it as `Repositories` does. An answer of 2000 repositories stays under `personCheckMaxAnswer`.
  - `credsvc` answers the kind through `ListRepositoryProjects`, using the bundle's Bitbucket token that covers the workspace. If U2 shows that a project token lists only its own project, a bundle that holds only project tokens is listed with each of them and the union returned; if U2 shows otherwise, the task records what it found and the union test is renamed to match. Names are canonical `bitbucket/<ws>/<slug>`, and the list is sorted. It returns every project's key and UUID, each with only the names `projectpolicy.AdmitRepo` admits against the published `allow_repos` (possibly none), counts the rest, and refuses a workspace that no entry names, as R4 defines it (F13). A listing over the page cap is refused, never truncated.
  - It has its own counter, six answers per hour per instance, separate from the token probes. It refuses a workspace the bundle holds no token for, naming `fugaro creds set`, and is refused by a workspace service (git-credentials-through-service's R10) and for run, build, review, verifier and orchestrator callers. No token value is in an answer, a log line or an error, and the audit line names the credential used.
  - It refuses a workspace that is not a slug before any call to Bitbucket.
  - `SECURITY.md` and the check route's sentence in `.claude/rules/credentials-service.md` say the route also lists a workspace: every project's key and UUID, the repositories `allow_repos` admits, and a count of the rest. `website/content/security.md` is regenerated with `go run ./internal/clidoc`.
- Files: `internal/creds/personcheck.go`, `internal/creds/personcheck_bitbucket.go` (new), `internal/creds/personcheck_test.go`, `internal/credsvc/personcheck.go`, `internal/credsvc/personcheck_test.go`, `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md`. That is over five files, but the security text must change in the same pull request as the route.
- Interfaces: consumes T1, and produces the client method that T4 consumes.
- Tests: `TestPersonCheckListsABitbucketWorkspace`, `TestPersonCheckBitbucketListReturnsOnlyAdmitted`, `TestPersonCheckBitbucketListRefusesAnUnnamedWorkspace`, `TestPersonCheckBitbucketListUnionsProjectTokens`, `TestPersonCheckBitbucketListNeverCarriesTheToken`, `TestPersonCheckBitbucketListHasItsOwnRate`, `TestPersonCheckBitbucketListRefusesOtherCallerClasses`, `TestPersonCheckBitbucketListRefusesANonSlugWorkspace`, `TestPersonCheckBitbucketRepositoriesDecodesTwoThousand` (maximum-length names; if that passes `personCheckMaxAnswer`, the task raises the client's cap for this kind only and says so).
- Command: `go test ./internal/creds/ ./internal/credsvc/ -run 'TestPersonCheck.*Bitbucket' -count=1 && go test ./internal/clidoc/ ./internal/cli/ -run 'Docs|Security' -count=1 && (cd website && npm run check)`
- Red step: `TestPersonCheckListsABitbucketWorkspace`, which drives the service's handler directly (not through the client), fails with "it answers github-app and bitbucket-tokens".
- Depends on: T1 (it calls the function; T1 is smaller than a contract for it).
- Commit: `feat(credsvc): list a Bitbucket workspace with the installation's token`
- Reviewer tier: opus with an independent review (credentials service).

### Slice B: the exclude list

#### T2: `exclude_repos` in the project file
- Acceptance:
  - `localcfg.Config` gains `ExcludeRepos []string` (`exclude_repos`) and `ExcludeProjectUUIDs map[string]string` (`exclude_project_uuids`, written by fugaro).
  - Validation refuses an entry that is not provider-qualified, and a project form (`bitbucket/<ws>/@<KEY>/*`) on any provider other than Bitbucket.
  - `localcfg.Excluded(canonical, projectKey, projectUUID) (entry string, ok bool)` matches the pattern form with `projectpolicy.MatchRepo`, and the project form by its recorded UUID only, or by key when no UUID is recorded (R6).
  - A project form with `*` in its workspace segment is refused. A stale or malformed `exclude_project_uuids` row is ignored when the file is read, never refused, and dropped by the next write (R6).
  - Both keys have a row in `internal/settings/registry.go`. `exclude_repos`, which a person types, gets a label in `internal/cli/writers_labels.go`; `exclude_project_uuids` is registered under its writer, `repos add`, in `internal/cli/writers_repos.go` (new).
  - `localcfg.UnresolvedExclusions(listed)` names each project-form entry for a workspace in `listed` whose key matches no listed project and that has no recorded UUID. Entries for other workspaces are not judged.
  - `docs/gcp-setup.md` documents both keys in one short paragraph.
  - Both keys are `ClassProject` rows in `localcfg.ProjectKeys`, so they are published (F14).
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/projectkeys.go`, `internal/localcfg/exclude.go` (new), `internal/localcfg/exclude_test.go` (new), `docs/gcp-setup.md`, `internal/settings/registry.go`, `internal/cli/writers_labels.go`, `internal/cli/writers_repos.go` (new). That is over five files, but the last three are completeness tables that fail CI without a row.
- Interfaces: produces `Excluded` and `UnresolvedExclusions`, which T4 consumes.
- Tests: `TestEveryConfigKeyIsClassified`, `TestRegistryCoversEveryConfigField`, `TestEveryUnwrittenRowCarriesALabelAndAReason`, `TestExcludeIgnoresAStaleUUIDRow`, `TestExcludeProjectFormRefusesAWildcardWorkspace`, `TestUnresolvedExclusionsJudgesOnlyListedWorkspaces`, `TestExcludedIgnoresAReusedKeyOnceAUUIDIsRecorded`, `TestExcludedMatchesAPattern`, `TestExcludedMatchesARenamedProjectByUUID`, `TestExcludeProjectFormIsBitbucketOnly`, `TestUnresolvedExclusionsNamesAnUnknownKey`.
- Command: `go test ./internal/localcfg/ -run 'TestExclu|TestUnresolvedExclusions|TestEveryConfigKeyIsClassified' -count=1 && go test ./internal/settings/ -run TestRegistryCoversEveryConfigField -count=1 && go test ./internal/cli/ -run 'Docs|TestEveryUnwrittenRowCarriesALabelAndAReason' -count=1`
- Red step: the tests fail to compile before `Excluded` exists.
- Depends on: none.
- Commit: `feat(localcfg): exclude_repos keeps repositories out of a bulk enrolment`
- Reviewer tier: standard.

### Slice C: bulk `repos add`

#### T4: `repos add` takes several names and patterns
- Acceptance:
  - `repos add <repo|pattern>...` takes `cobra.MinimumNArgs(1)` (R1). One exact name runs today's path unchanged. A bulk enrolment is refused in a coding agent's session before any listing or read (F12). `--allow-list-only` still takes exactly one argument, and `*` is still refused.
  - Patterns are listed: GitHub with `ServicePersonCheck.Repositories(ctx, appID)`, the App ID from `projectGitHubAppID`; Bitbucket through T3's client (R4). An older service's refusal, as an unknown kind or a malformed body (F15), is printed with `fugaro update` as the fix.
  - Exclusions apply to listed repositories only. An exactly named repository is enrolled even when an exclusion covers it (R1). An exclusion that matched nothing gets one summary line (R6).
  - A GitHub pattern on a project with no single App ID is refused with one line naming the fix (R4).
  - The exit code follows R2.
  - A Bitbucket pattern with a wildcard workspace is refused, naming `bitbucket/<ws>/*` (R4).
  - Check 1340 is written into `docs/gcp-live-checklist.md`, as an owner-run row and section.
  - Exclusions are applied before any read (R6). An unresolved project-form entry refuses the command before anything is read. A newly resolved UUID is written in the same local write as the batch.
  - The remaining repositories are read in one `repofiles.Read` walk (R5). Each one gets one `initflow.RepoLine` (R2), and excluded repositories get one summary line.
  - One plan, one confirmation, one local write and one stage run cover the whole batch (R3). The allow-list node is unchanged.
  - The help text and `plugin/skills/working/reference/repos.md` show the new usage, and `website/content/cli-reference.md` is regenerated with `go run ./ee/clidoc`.
- Files: `internal/cli/project_enroll.go`, `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go` (new), `internal/cli/project_enroll_bulk_test.go` (new, the end-to-end test included), `website/content/cli-reference.md`, `plugin/skills/working/reference/repos.md`, `docs/gcp-live-checklist.md`.
- Interfaces: consumes T3's client and T2's functions.
- Tests:
  - `TestReposAddBulkEnrolsEveryAdmittedRepositoryOnce`
  - `TestReposAddBulkRefusedInAnAgentSession`
  - `TestReposAddBulkSkipsNotAdmittedAndLeavesTheNode`
  - `TestReposAddBulkOlderServiceNamesUpdate`
  - `TestReposAddBulkGitHubPatternWithoutAnAppID`
  - `TestReposAddBulkNamesAnExclusionThatMatchedNothing`
  - `TestReposAddBulkDoesNotRefuseAProjectWithNoAdmittedRepository`
  - `TestReposAddBulkRefusesAWildcardWorkspace`
  - `TestReposAddBulkIgnoresAnExclusionForAnotherWorkspace`
  - `TestReposAddBulkSkipsNoFugaroYAMLWithoutAStarter`
  - `TestReposAddBulkSkipsOwnRoot`
  - `TestReposAddBulkNeverReadsAnExcludedRepository`
  - `TestReposAddBulkRefusesAnUnknownExcludeKey`
  - `TestReposAddBulkRunsTheStagesOnce`
  - `TestReposAddBulkBitbucketEndToEnd`: against the in-process `credsvc` handler and an `httptest` Bitbucket with an `ARCHIVE` project in `exclude_repos`, it enrols the admitted repositories, reads nothing in `ARCHIVE` and records its UUID
  - the existing `TestReposAdd*` tests
  - `TestCliReference`, and `ee/clidoc`'s `TestCliReferenceIsCurrent`
- Command: `go run ./ee/clidoc && go test ./internal/cli/ -run 'TestReposAdd|TestProjectReposAdd|TestAgentMayEnrol|TestEnrollableArgAgreesWithReposAddOnEveryName|TestCliReference' -count=1 && go test ./ee/clidoc/ ./plugin/... -count=1 && (cd website && npm run check)`
- Red step: `TestReposAddBulkEnrolsEveryAdmittedRepositoryOnce` fails with cobra's "accepts 1 arg(s), received 3".
- Depends on: T3 (the client), T2 (its two functions).
- Size: seven files, over five, because the generated reference, the skill and the checklist must move with the change.
- Commit: `feat(repos): add enrols several repositories or a pattern at once`
- Reviewer tier: standard. It reads through the service and writes what a single `repos add` writes.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2 |
| 2 | T3 |
| 3 | T4 |

Critical path: T1 → T3 → T4. The order is sequential because each step calls the one before it.

### Edges kept, and the break that was undone

- **T3 on T1:** T3 calls the listing function. T1 is two files, smaller than any contract.
- **T4 on T2:** T4 calls two small functions, again smaller than a contract.
- **T4 on T3: kept after a trial break.** A first draft put a contract C1 (the check's wire shape and client) and an integration task between them. `fugaro plan graph` read that trial graph as no gain: in that draft's sizes, its critical path went from 2 tasks of weight 5 to 3 tasks of weight 5. Today's path, T1 → T3 → T4, has weight 6. So it was undone, and T4 carries the end-to-end test itself.

### Shared files

| File | Writer |
| --- | --- |
| `internal/gitprov/bitbucket/list.go`, `list_test.go` | T1 |
| `internal/localcfg/localcfg.go`, `projectkeys.go`, `exclude.go`, `exclude_test.go`, `docs/gcp-setup.md`, `internal/settings/registry.go`, `internal/cli/writers_labels.go`, `internal/cli/writers_repos.go` | T2 |
| `internal/creds/personcheck*.go`, `internal/credsvc/personcheck.go`, `personcheck_test.go`, `SECURITY.md`, `website/content/security.md`, `.claude/rules/credentials-service.md` | T3 |
| `internal/cli/project_enroll*.go`, `website/content/cli-reference.md`, `plugin/skills/working/reference/repos.md`, `docs/gcp-live-checklist.md` | T4 |

No level holds two writers of one file.

## Checks the plan takes

- **Check 1340 (owner-run, after release).** Run `fugaro project repos add 'bitbucket/<ws>/*'` on the installation, with an archive project in `exclude_repos`. Every admitted repository with a `fugaro.yaml` is enrolled, `repos status` shows no layer-copy failure for them, and no `fugaro.yaml` in the archive project is read (the service still lists it, D4373). This also settles U2 live.

## After-deploy steps

- The release's `### For operators` is "run `fugaro update`". It redeploys the credentials service with the new check. Until then, a Bitbucket pattern is refused with that fix. `exclude_repos` is optional and needs no step.

## Considered and declined

- `fugaro update` enrolling pattern-admitted repositories (D4370).
- A `--bitbucket-project` flag, and project segments in `allow_repos` (D4371).
- Subtracting `exclude_repos` from admission (D4373).
- Skipping GitHub archived repositories: the App listing returns names only, and changing it is a credentials-service change nobody asked for (F8).
- A `--json` report (R7).
- A server-side BBQL filter for exclusions (U3): the request carries only the workspace.
- Fixing the existing typed confirmation (O1): it gets its own task.
- Capping `allow_repos` at three segments (F5): the missing cap is deliberate, and a cap once halted every run.
