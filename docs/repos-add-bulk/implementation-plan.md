# Implementation plan: `repos add` enrols many repositories at once

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. The answers that shaped the plan:
- D4360: `repos add` takes many
- D4361 and D4362: `exclude_repos` per provider, with a Bitbucket project form
- D4363: the exclude list applies to the listing only
- D4364: Bitbucket is listed through the credentials service
- D4365: a repository that is not admitted is skipped

## Conventions

- Follow `CLAUDE.md` and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries `//fugaro:labels project`.
- T3 touches `internal/creds` and `internal/credsvc`, so `.claude/rules/credentials-service.md` applies to them.
- Tests are hermetic: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`, and an `httptest` Bitbucket. No secret-shaped literal, and no token value in any message, log or error (`agent.Redact`, as `syncBitbucketSource` does).
- Messages are one line, under about 140 characters, and name the command to run. Bulk enrolment adds no prompt (F9).
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes.
- **Ask first:** any change to `allow_repos` validation or admission (O2, D4363).
- **Never:** edit `.github/workflows`, make a live Bitbucket or cloud call from an agent, or add a confirmation step.

## Global constraints and review focus

- A bulk enrolment never widens `allow_repos` (D4365). T4 pins it: a listed repository that is not admitted is skipped, and the node is unchanged.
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
  - First, settle U2 from the documentation: what does a project token see when it lists its workspace?
  - `creds.PersonCheckBitbucketRepos = "bitbucket-repositories"`. The request carries the workspace, and the answer is `[]creds.BitbucketRepo{Name, ProjectKey, ProjectUUID}`. `(*ServicePersonCheck).BitbucketRepositories(ctx, workspace)` posts it and decodes it as `Repositories` does.
  - `credsvc` answers the kind through `ListRepositoryProjects`. It uses the bundle's Bitbucket token that covers the workspace; when the bundle holds only project tokens, it lists with each of them and returns the union. Names are canonical `bitbucket/<ws>/<slug>`, and the list is sorted. A listing over the page cap is refused, never truncated.
  - It is rate-limited like `bitbucket-tokens`, and refuses a workspace the bundle holds no token for, naming `fugaro creds set`. No token value is in an answer, a log line or an error.
- Files: `internal/creds/personcheck.go`, `internal/creds/personcheck_bitbucket.go` (new), `internal/creds/personcheck_test.go`, `internal/credsvc/personcheck.go`, `internal/credsvc/personcheck_test.go`.
- Interfaces: consumes T1, and produces the client method that T4 consumes.
- Tests: `TestPersonCheckListsABitbucketWorkspace`, `TestPersonCheckBitbucketListUnionsProjectTokens`, `TestPersonCheckBitbucketListNeverCarriesTheToken`, `TestPersonCheckBitbucketRepositoriesDecodesTheAnswer`.
- Command: `go test ./internal/creds/ ./internal/credsvc/ -run 'TestPersonCheck.*Bitbucket' -count=1`
- Red step: `TestPersonCheckListsABitbucketWorkspace` fails with "it answers github-app and bitbucket-tokens".
- Depends on: T1 (it calls the function; T1 is smaller than a contract for it).
- Commit: `feat(credsvc): list a Bitbucket workspace with the installation's token`
- Reviewer tier: opus with an independent review (credentials service).

### Slice B: the exclude list

#### T2: `exclude_repos` in the project file
- Acceptance:
  - `localcfg.Config` gains `ExcludeRepos []string` (`exclude_repos`) and `ExcludeProjectUUIDs map[string]string` (`exclude_project_uuids`, written by fugaro).
  - Validation refuses an entry that is not provider-qualified, and a project form (`bitbucket/<ws>/@<KEY>/*`) on any provider other than Bitbucket.
  - `localcfg.Excluded(canonical, projectKey, projectUUID) (entry string, ok bool)` matches the pattern form with `projectpolicy.MatchRepo`, and the project form by recorded UUID first and then by key (R6).
  - `localcfg.UnresolvedExclusions(listed)` names each project-form entry whose key matches no listed project and that has no recorded UUID.
  - `docs/project-layer.md` documents both keys in one short paragraph.
- Files: `internal/localcfg/localcfg.go`, `internal/localcfg/exclude.go` (new), `internal/localcfg/exclude_test.go` (new), `docs/project-layer.md`.
- Interfaces: produces `Excluded` and `UnresolvedExclusions`, which T4 consumes.
- Tests: `TestExcludedMatchesAPattern`, `TestExcludedMatchesARenamedProjectByUUID`, `TestExcludeProjectFormIsBitbucketOnly`, `TestUnresolvedExclusionsNamesAnUnknownKey`.
- Command: `go test ./internal/localcfg/ -run 'TestExclu|TestUnresolvedExclusions' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the tests fail to compile before `Excluded` exists.
- Depends on: none.
- Commit: `feat(localcfg): exclude_repos keeps repositories out of a bulk enrolment`
- Reviewer tier: standard.

### Slice C: bulk `repos add`

#### T4: `repos add` takes several names and patterns
- Acceptance:
  - `repos add <repo|pattern>...` takes `cobra.MinimumNArgs(1)` (R1). One exact name runs today's path unchanged. `--allow-list-only` still takes exactly one argument, and `*` is still refused.
  - Patterns are listed: GitHub through `syncAppRepos`'s check, Bitbucket through T3's client (R4). An older service's refusal is printed with `fugaro update` as the fix.
  - Exclusions are applied before any read (R6). An unresolved project-form entry refuses the command before anything is read. A newly resolved UUID is written in the same local write as the batch.
  - The remaining repositories are read in one `repofiles.Read` walk (R5). Each one gets one `initflow.RepoLine` (R2), and excluded repositories get one summary line.
  - One plan, one confirmation, one local write and one stage run cover the whole batch (R3). The allow-list node is unchanged.
  - The help text, `website/content/cli-reference.md` and `plugin/skills/working/reference/repos.md` show the new usage.
- Files: `internal/cli/project_enroll.go`, `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_bulk.go` (new), `internal/cli/project_enroll_bulk_test.go` (new, the end-to-end test included), `website/content/cli-reference.md`, `plugin/skills/working/reference/repos.md`.
- Interfaces: consumes T3's client and T2's functions.
- Tests:
  - `TestReposAddBulkEnrolsEveryAdmittedRepositoryOnce`
  - `TestReposAddBulkSkipsNotAdmittedAndLeavesTheNode`
  - `TestReposAddBulkSkipsNoFugaroYAMLWithoutAStarter`
  - `TestReposAddBulkSkipsOwnRoot`
  - `TestReposAddBulkNeverReadsAnExcludedRepository`
  - `TestReposAddBulkRefusesAnUnknownExcludeKey`
  - `TestReposAddBulkRunsTheStagesOnce`
  - `TestReposAddBulkBitbucketEndToEnd`: against the in-process `credsvc` handler and an `httptest` Bitbucket with an `ARCHIVE` project in `exclude_repos`, it enrols the admitted repositories, reads nothing in `ARCHIVE` and records its UUID
  - the existing `TestReposAdd`
  - `TestCliReference`
- Command: `go test ./internal/cli/ -run 'TestReposAdd|TestCliReference' -count=1 && go test ./plugin/... -count=1`
- Red step: `TestReposAddBulkEnrolsEveryAdmittedRepositoryOnce` fails with cobra's "accepts 1 arg(s), received 3".
- Depends on: T3 (the client), T2 (its two functions).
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
- **T4 on T3: kept after a trial break.** A first draft put a contract C1 (the check's wire shape and client) and an integration task between them. `fugaro plan graph` read that break as no gain: 3 tasks and weight 5 on the path, against 2 tasks and weight 5 without it. So it was undone, and T4 carries the end-to-end test itself.

### Shared files

| File | Writer |
| --- | --- |
| `internal/gitprov/bitbucket/list.go`, `list_test.go` | T1 |
| `internal/localcfg/localcfg.go`, `exclude.go`, `exclude_test.go`, `docs/project-layer.md` | T2 |
| `internal/creds/personcheck*.go`, `internal/credsvc/personcheck.go`, `personcheck_test.go` | T3 |
| `internal/cli/project_enroll*.go`, `website/content/cli-reference.md`, `plugin/skills/working/reference/repos.md` | T4 |

No level holds two writers of one file.

## Checks the plan takes

- **Check 1330 (owner-run, after release).** Run `fugaro project repos add 'bitbucket/<ws>/*'` on the installation, with an archive project in `exclude_repos`. Every admitted repository with a `fugaro.yaml` is enrolled, `repos status` shows no layer-copy failure for them, and nothing in the archive project is listed. This also settles U2 live.

## After-deploy steps

- The release's `### For operators` is "run `fugaro update`". It redeploys the credentials service with the new check. Until then, a Bitbucket pattern is refused with that fix. `exclude_repos` is optional and needs no step.

## Considered and declined

- `fugaro update` enrolling pattern-admitted repositories (D4360).
- A `--bitbucket-project` flag, and project segments in `allow_repos` (D4361).
- Subtracting `exclude_repos` from admission (D4363).
- Skipping GitHub archived repositories: the App listing returns names only, and changing it is a credentials-service change nobody asked for (F8).
- A `--json` report (R7).
- Fixing the existing typed confirmation (O1) and the four-segment `allow_repos` entry (O2): each gets its own task.
