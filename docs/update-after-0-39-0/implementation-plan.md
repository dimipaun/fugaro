# Implementation plan: the 0.39.0 update converges

Builds `spec.md` as amended by `reconciliation.md`, for 0.39.1 (D4002).

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4000: read again after the service moves.
- D4001: the client resolves branches through `refs/branches`.
- D4003: catalog staleness is a warning only.
- D4004: copy the first per-repository App key found.
- D4005: a ⚠ state, and the update still exits 0.
- D4006: `runs ls` reads the bucket while the index is incomplete.
- D4007: the interim owner step is documented.
- D4008: the client drops the PR list's `sort`; the proxy's allow-list is not widened for it.

## Conventions

- `CLAUDE.md`, `.claude/rules/credentials-service.md` (it applies to K1, P2 and P3) and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels` (`docs/test-labels/map.json` opts the package in).
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal; an App key in a test is generated at test time.
- Messages are one short line, under about 140 characters, with no decision number or internal name. A changed pinned doc sentence changes its test in the same task.
- **Always:** run the named tests plus `go build ./... && gofmt -l . && go vet ./...`. **Ask first:** any change to stage order beyond D4000, or to a wire field. **Never:** a token on the person's machine (D3903), a `.github/workflows` edit, a live cloud call by an agent.
- Rigor is `pro` (no area rules). The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- Every fix must converge both a 0.38.x installation and one already at 0.39.0. X1 pins both.
- The update stays safe with runs in flight. No task touches the run record, the ledger or the counters (`TestUpdateLeavesARunInFlightRunning` runs in X1's command).
- The proxy keeps refusing everything it refused before, except the trailing `/` that R1 admits on a src listing. P2 tests that `//`, and a trailing `/` on every other route, are still refused.
- The git copy writes a secret's value, so it runs only in the owner's own `fugaro update`, never in an agent session (F27). An agent-run update skips the credentials-service stage too (F32), so only the owner's own `fugaro update` converges the reads. An agent-run update says so in one line.

## Slices and tasks

### Slice A: `git-copy`

#### K1: copy a per-repository GitHub App key into the bundle
- Acceptance:
  - With no project-wide `github-app-key` container and per-repository containers that hold values, the policy stage's git copy writes the first value, in canonical repository order, into the bundle's App key (D4004).
  - When another repository's value differs, it prints one line naming the repository whose key it copied.
  - A project-wide container still wins over the per-repository ones.
  - It also names the repositories that still cannot mint, judged by a recorded `github_app_id` that differs from the copied repository's (F29). Two keys of one App both mint.
  - A key already in the bundle is never replaced.
  - A repository with an empty provider and a recorded GitHub App ID counts as GitHub (R8).
  - When no container holds a key and the bundle holds none, one line names `fugaro creds set github-app-key` (R9).
  - In an agent session the skip line says the owner's own `fugaro update` makes the copy (F27). That is already true on main; the test pins it.
  - A 0.39.0 installation whose bundle lacks the key converges on its next update.
- Files: `internal/cli/update_git_copies.go`, `internal/cli/update_git_copies_test.go`.
- Interfaces: `gcp.SecretID(slug, config.GitHubAppKeySecret)`, as the Bitbucket loop already uses it.
- Tests: `TestGitCopyGitHubAppKeyFromRepoContainers`, `TestGitCopyGitHubAppKeyDiffersNamesTheCopied`, `TestGitCopyGitHubAppKeyBundleWins`, `TestGitCopyGitHubAppKeyEmptyProvider`, `TestGitCopyNoAppKeyAnywhere`, `TestGitCopyAgentSessionNamesOwner`.
- Command: `go test ./internal/cli/ -run 'TestGitCopy' -count=1`
- Red step: `TestGitCopyGitHubAppKeyFromRepoContainers` fails on main, because the bundle holds no key after the stage.
- Depends on: none.
- Commit: `fix(update): copy a repository's GitHub App key into the credentials bundle`
- Reviewer tier: opus with an independent review (credentials).

### Slice B: `read-order`

#### O1: read the repositories again once the credentials service moves
- Acceptance:
  - When the credentials-service stage changes anything, or the git copy wrote a value, the update forgets the repository list memo and lift's plan.
  - Every later stage (lift, checkout, backlog fold, job-image check) reads through the new service.
  - An earlier stage can register a re-check. The re-checks run once, in registration order, in their own slot: a stage right after `credentials-copy` and before `catalog-images` (F33). They run only when the service moved or the git copy wrote, and only for the repositories first read after that. No existing stage moves (F31).
  - When nothing moved, nothing is read twice and no re-check runs.
- Files: `internal/cli/update_repos.go`, `internal/cli/update_lift.go`, `internal/cli/init_stages.go`, `internal/cli/update_git_copies.go` (the copy's "wrote" signal), `internal/cli/update_reread_test.go` (new).
- Interfaces: produces the re-check registration (`e.afterServiceMoves`) that O2–O4 call.
- Tests: `TestUpdateReReadsReposAfterServiceMoves`, `TestUpdateReReadsReposAfterGitCopy`, `TestUpdateReadsReposOnceWhenServiceUnchanged`, `TestReChecksRunOnceInOrder`.
- Command: `go test ./internal/cli/ -run 'TestUpdateReReadsRepos|TestUpdateReadsReposOnce|TestReChecksRunOnce' -count=1`
- Red step: `TestUpdateReReadsReposAfterServiceMoves` fails on main, because the checkout stage reports the first, refused read.
- Depends on: K1 and U1 (one file each: `update_git_copies.go` and `init_stages.go`).
- Commit: `fix(update): read the repositories again after the credentials service moves`
- Reviewer tier: standard.

#### O2: the images stage pins the base kinds a re-read repository adds
- Acceptance: the images stage registers a re-check (O1), so a base kind used only by a repository first read after the deploy is pinned and deployed in the same update (F24, R7). When it added a pin, the re-check slot applies the installation root once more (OI3).
- Files: `internal/cli/init_images.go`, `internal/cli/init_images_reread_test.go` (new).
- Interfaces: none new.
- Tests: `TestImagesPinsKindsOfReReadRepos`.
- Command: `go test ./internal/cli/ -run TestImagesPinsKindsOfReReadRepos -count=1`
- Red step: fails on main, because the kind stays unpinned.
- Depends on: O1. It needs O1's reset behaviour, not an interface.
- Commit: `fix(update): pin the base kinds of repositories read after the service moves`
- Reviewer tier: standard.

#### O3: the secrets check and the catalog guard read again after the move
- Acceptance:
  - The secrets stage registers a re-check of each repository it could not read.
  - The catalog guard registers a second pass that only reads, and only for the entries its first pass could not read. It writes no config and repeats no line (F25, F31).
- Files: `internal/cli/initsecrets.go`, `internal/cli/update_catalog_guard.go`, `internal/cli/update_reread_secrets_guard_test.go` (new).
- Interfaces: consumes O1's registration.
- Tests: `TestSecretsRecheckedAfterServiceMoves`, `TestCatalogGuardSecondPassReadsOnly`.
- Command: `go test ./internal/cli/ -run 'TestSecretsRechecked|TestCatalogGuardSecondPass' -count=1`
- Red step: `TestSecretsRecheckedAfterServiceMoves` fails on main, because the repositories stay unread.
- Depends on: O1 (its reset behaviour), and U3 (one file: `update_catalog_guard.go`).
- Commit: `fix(update): check secrets and the catalog again after the service moves`
- Reviewer tier: standard.

#### O4: roots and the default catalog entry are settled for re-read repositories
- Acceptance: the repository stage's root retirement and the policy stage's default catalog entry each register a re-check (O1). A repository first read after the deploy has its root retired and its default entry written in the same update (F30). The entry's policy write goes through the same rules-generation gate as the policy stage's, and runs before `catalog-images`.
- Files: `internal/cli/init_retire.go`, `internal/cli/init_policy_migrate.go`, `internal/cli/update_reread_roots_test.go` (new).
- Interfaces: consumes O1's registration.
- Tests: `TestRetireRootsOfReReadRepos`, `TestDefaultCatalogEntryForReReadRepos`.
- Command: `go test ./internal/cli/ -run 'TestRetireRootsOfReReadRepos|TestDefaultCatalogEntryForReReadRepos' -count=1`
- Red step: `TestDefaultCatalogEntryForReReadRepos` fails on main with "no default catalog entry written".
- Depends on: O1 (its reset behaviour).
- Commit: `fix(update): settle roots and the default catalog entry for re-read repositories`
- Reviewer tier: standard.

### Slice C: `proxy-shapes`

#### P1: the Bitbucket client sends only shapes the person proxy admits
- Acceptance:
  - `Commit` resolves a ref through `commit/<sha>` only when the proxy's `validHash` admits it (7–64 lowercase hex, `internal/gitproxy/rules.go:786`), and every other ref through `refs/branches?q=name="…"` (D4001).
  - `PullRequestByBranch` sends `q` only and picks the newest pull request itself (D4008).
  - `Contents` types a 404 as `ErrFileNotFound` or `ErrRefNotFound` through that path (F14).
  - Under a person proxy, `Comments` does not call `/user` (R3).
- Files: `internal/gitprov/bitbucket/commits.go`, `internal/gitprov/bitbucket/bitbucket.go`, `internal/gitprov/bitbucket/contents.go`, `internal/gitprov/bitbucket/comments.go`, `internal/gitprov/bitbucket/bitbucket_test.go`.
- Interfaces: none new.
- Tests: `TestCommitResolvesBranchThroughRefs`, `TestCommitUppercaseHexThroughRefs`, `TestContentsNotFoundTypedThroughRefs`, `TestCommentsSkipsUserUnderPersonProxy`, `TestPullRequestByBranchNoSort`.
- Command: `go test ./internal/gitprov/bitbucket/ -run 'TestCommitResolvesBranch|TestCommitUppercaseHex|TestContentsNotFoundTyped|TestCommentsSkipsUser|TestPullRequestByBranchNoSort' -count=1`
- Red step: `TestCommitResolvesBranchThroughRefs` fails on main, because the client requests `commit/master`.
- Depends on: none.
- Commit: `fix(bitbucket): resolve a branch through refs/branches`
- Reviewer tier: standard.

#### P2: the person proxy admits a listing's trailing slash
- Acceptance:
  - `GET …/src/<rev>/` and `…/src/<rev>/<dir>/` classify as `CallSrcRead`, and the upstream URL keeps the trailing `/` (R1).
  - `//` anywhere, and an empty rev (`src//`), are still refused, and so is a trailing `/` on every other route (`commit/<sha>/`, `pullrequests/1/`, `refs/branches/`, the git routes).
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_test.go`, `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_test.go`.
- Interfaces: none new.
- Tests: `TestClassifySrcListingTrailingSlash`, `TestClassifyRefusesEmptyInnerSegment`, `TestClassifyRefusesTrailingSlashElsewhere`, `TestUpstreamKeepsListingSlash`.
- Command: `go test ./internal/gitproxy/ ./internal/credsvc/ -run 'TestClassifySrcListing|TestClassifyRefusesEmpty|TestClassifyRefusesTrailingSlash|TestUpstreamKeepsListing' -count=1`
- Red step: `TestClassifySrcListingTrailingSlash` fails on main with `path_malformed`.
- Depends on: none.
- Commit: `fix(credsvc): admit a src listing's trailing slash`
- Reviewer tier: opus with an independent review (credentials service, an allow-list).

#### P3: every person Bitbucket read is tested through the real proxy rules
- Acceptance:
  - A contract test drives each Bitbucket provider method a person uses through the real person handler, and through `gitproxy.Classify` and `Decide`. The methods: `Commit("")` on `master`, `Tree` at the root and at a subdirectory, `Contents` (a hit and a 404), `PullRequestByBranch`, `Comments`.
  - `liftRepoAPI` classifies each request before answering, and fails a refused one (R4).
- Files: `internal/credsvc/bitbucketproxy_person_contract_test.go` (new), `internal/e2e/update_test.go`.
- Interfaces: consumes P1's client and P2's rules.
- Tests: `TestPersonProxyContractEveryClientShape`, plus the existing `internal/e2e` update tests under the classifying rig.
- Command: `go test ./internal/credsvc/ -run TestPersonProxyContract -count=1 && go test ./internal/e2e/ -run 'TestUpdate' -count=1`
- Red step: on main it fails at `Commit("")` (`call_not_allowed`) and at `Tree` (`path_malformed`).
- Depends on: P1 and P2. The test asserts their behaviour; it is not an interface a contract could stand in for.
- Commit: `test(credsvc): every person Bitbucket read goes through the real proxy rules`
- Reviewer tier: opus with an independent review (credentials service tests).

### Slice D: `run-index`

#### I1: Firestore queries take a projection and shrink a page that is too large
- Acceptance:
  - `firestore.Query` has `Select []string`, sent as `structuredQuery.select.fields`.
  - "response too large" is a typed `ErrTooLarge`.
  - A paged query that gets it halves its limit and retries the same cursor, down to one document, and fails only then.
  - The Firestore fake honours `select` and can be given a response cap, so a test can produce "too large" (F28).
- Files: `internal/firestore/query.go`, `internal/firestore/client.go`, `internal/firestore/query_test.go`, `internal/gcpfake/firestore.go`.
- Interfaces: produces `Query.Select` and `ErrTooLarge`.
- Tests: `TestQuerySelectSendsProjection`, `TestQueryHalvesPageOnTooLarge`, `TestQueryTooLargeAtOneDocFails`.
- Command: `go test ./internal/firestore/ -run 'TestQuerySelect|TestQueryHalvesPage|TestQueryTooLargeAtOne' -count=1`
- Red step: `TestQueryHalvesPageOnTooLarge` fails on main, because the first oversized page fails the whole query.
- Depends on: none.
- Commit: `fix(firestore): project fields and shrink a page that is too large`
- Reviewer tier: standard.

#### I2: the run index completes whatever its size
- Acceptance:
  - `recompute` selects only the fields its totals read, and `estimate` selects and pages its 5000 entries.
  - A failed completion keeps the end cursor, so the next pass retries only the completion (R5).
  - An index of 6500 entries whose full documents exceed 16 MiB a page rebuilds on the fake.
- Files: `internal/runindex/reindex.go`, `internal/runindex/fold.go`, `internal/runindex/reindex_test.go`.
- Interfaces: consumes I1's `Query.Select` and `ErrTooLarge`.
- Tests: `TestRecomputeLargeIndex`, `TestCompleteFailureKeepsCursor`, `TestEstimatePaged`.
- Command: `go test ./internal/runindex/ -run 'TestRecomputeLargeIndex|TestCompleteFailureKeepsCursor|TestEstimatePaged' -count=1`
- Red step: `TestCompleteFailureKeepsCursor` fails on main, because the lease and its cursor are released.
- Depends on: I1. Its large-index test needs I1's paging behaviour; the projection alone would not keep a page under the cap.
- Commit: `fix(runindex): complete a large index and keep the cursor on failure`
- Reviewer tier: standard.

#### I3: `runs ls` reads the bucket while the index is incomplete
- Acceptance:
  - While the index is incomplete, every `runs ls` reads from the runs bucket, with or without a window (D4006), and `--json` keeps `index_complete: false`.
  - A complete index still answers alone.
- Files: `internal/cli/runs.go`, `internal/cli/runs_incomplete_index_test.go` (new).
- Interfaces: none new.
- Tests: `TestRunsLsIncompleteIndexReadsBucket`, `TestRunsLsCompleteIndexAnswers`.
- Command: `go test ./internal/cli/ -run 'TestRunsLsIncompleteIndex|TestRunsLsCompleteIndex' -count=1`
- Red step: `TestRunsLsIncompleteIndexReadsBucket` fails on main with 0 runs.
- Depends on: none.
- Commit: `fix(runs): list from the bucket while the run index is incomplete`
- Reviewer tier: standard.

### Slice E: `update-report`

#### U1: a step that warned shows ⚠ and is counted
- Acceptance:
  - `report` has a `Warned` state, written to the log as `⚠ <name>`.
  - `tailStep` uses it when the step added a warning.
  - The closing line counts warned steps (D4005), and the exit code stays 0.
- Files: `internal/report/report.go`, `internal/report/report_test.go`, `internal/cli/init_stages.go`, `internal/cli/update_warned_step_test.go` (new).
- Interfaces: produces `Step.Warned`.
- Tests: `TestReportWarnedStep`, `TestUpdateTailStepWarned`.
- Command: `go test ./internal/report/ -run TestReportWarnedStep -count=1 && go test ./internal/cli/ -run TestUpdateTailStepWarned -count=1`
- Red step: `TestUpdateTailStepWarned` fails on main, because the log shows `=`.
- Depends on: none.
- Commit: `fix(update): a step that warned is shown and counted`
- Reviewer tier: standard.

#### U2: a repository the update could not read names its cause
- Acceptance:
  - An unread line names its cause in one line under about 140 characters, with no raw body (R6). The causes:
    - "the credentials service is behind this release; read again after it moves": a person-route 403 `unverified_run_identity` before the deploy. In an agent session, which deploys nothing (F32), the line names the owner's own `fugaro update` instead;
    - the mint's class and status, e.g. "the credentials service holds no GitHub App key";
    - a refused request shape.
  - The job-image line names the cause when every unread repository shares one.
- Files: `internal/cli/update_repos_read.go`, `internal/cli/update_jobimages.go`, `internal/cli/update_repos_read_cause_test.go` (new).
- Interfaces: none new.
- Tests: `TestEnrolledReadNamesServiceBehind`, `TestEnrolledReadNamesMintClass`, `TestJobImagesUnreadNamesCause`.
- Command: `go test ./internal/cli/ -run 'TestEnrolledReadNames|TestJobImagesUnreadNamesCause' -count=1`
- Red step: `TestEnrolledReadNamesMintClass` fails on main, because every class reads "could not mint this read".
- Depends on: none. Its "read again after it moves" is true only once O1 lands; both ship in 0.39.1.
- Commit: `fix(update): an unread repository names its cause in one line`
- Reviewer tier: standard.

#### U3: the catalog guard words a refusal as a refusal, and says when a copy is behind
- Acceptance:
  - A transport or service refusal reads "image catalog: <entry> not checked: <cause>".
  - "edit … or remove the entry" stays only for a definition error.
  - When the entry's branch head is past the commit its record names, one line names `fugaro image build <entry>` (D4003).
- Files: `internal/cli/update_catalog_guard.go`, `internal/cli/update_catalog_guard_test.go`.
- Interfaces: none new.
- Tests: `TestCatalogGuardRefusalWording`, `TestCatalogGuardDefinitionWording`, `TestCatalogGuardCopyBehind`.
- Command: `go test ./internal/cli/ -run 'TestCatalogGuard' -count=1`
- Red step: `TestCatalogGuardRefusalWording` fails on main, because it says "or remove the entry".
- Depends on: none.
- Commit: `fix(update): the catalog guard names a refusal and a copy that is behind`
- Reviewer tier: standard.

### Slice F: integration

#### X1: an installation at 0.38.3 converges with one update
- Acceptance: in `internal/e2e`, one `fugaro update` converges an installation with:
  - per-repository GitHub App key containers only,
  - one Bitbucket repository,
  - a credentials service that answers the person route as 0.38.3 did until the credentials-service stage,
  - a Bitbucket catalog entry with `source.kind: dockerfile` and a root context.

  After it: no unread repository, no ⚠ step, no withheld default catalog entry, the repository's own root retired, the catalog guard reads the entry, a GitHub read mint succeeds, and the Bitbucket default branch `master` resolves. The same holds starting from 0.39.0 with an empty bundle key.
- Files: `internal/e2e/update_converge_test.go` (new).
- Interfaces: consumes K1, O1, P1, P2, P3's classifying rig, U1, U2.
- Tests: `TestUpdateConvergesFrom0383`, `TestUpdateConvergesFrom0390EmptyAppKey`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/e2e/ -run 'TestUpdateConverges|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: fails on main at the GitHub mint (no App key).
- Depends on: K1, O1, O2, O3, O4, P1, P2, P3, U1, U2. It is the end-to-end proof of their behaviour.
- Commit: `test(e2e): an installation at 0.38.3 converges with one update`
- Reviewer tier: opus (credentials path end to end).

## Parallel execution

Edges kept (each needs the other task's behaviour):
- P3 → P1, P2: the contract test asserts their fixes.
- I2 → I1: the large-index test needs I1's paging.
- O2, O3, O4 → O1: they need O1's reset, not only its registration.
- O3 → U3: one file, `update_catalog_guard.go`.
- O1 → K1, U1: one file each, `update_git_copies.go` and `init_stages.go`.
- X1 → K1, O1, O2, O3, O4, P1, P2, P3, U1, U2: the end-to-end proof.

Edges broken: none. O2–O4 → O1 could take a contract for the registration alone, but each test needs the reset itself, and O1 is small. The other candidate, I2 → I1, carries behaviour, not just I1's two-field interface. A contract would stub away exactly what I2's test needs.

| Level | Tasks |
| --- | --- |
| 1 | K1, P1, P2, I1, I3, U1, U2, U3 |
| 2 | O1, P3, I2 |
| 3 | O2, O3, O4 |
| 4 | X1 |

Critical path: four tasks, K1 (or U1) → O1 → O2 → X1.

Shared files (no level holds two writers of one file):

| File | Tasks |
| --- | --- |
| `internal/e2e/update_test.go` | P3 only (X1 writes a new file) |
| `internal/cli/init_stages.go` | U1 (level 1), O1 (level 2) |
| `internal/cli/update_git_copies.go` | K1 (level 1), O1 (level 2) |
| `internal/cli/update_repos_read.go` | U2 only |
| `internal/cli/initsecrets.go` | O3 only |
| `internal/cli/update_catalog_guard.go` | U3 (level 1), O3 (level 2) |
| `internal/cli/init_retire.go`, `internal/cli/init_policy_migrate.go` | O4 only |
| `internal/cli/init_images.go` | O2 only |
| `internal/gcpfake/firestore.go` | I1 only |

## Estimate

`fugaro plan graph` (CLI 0.39.0) reads the graph with no refusal and reports 4 levels and a critical path of four tasks (K1 → O1 → O2 → X1). This release's read prints no estimate line, so none is quoted. Any estimate is informational and reserves no budget.

## Checks

From the reserved block (Checks 1140–1149):
- **Check 1140** (owner-run, after 0.39.1): `brew upgrade fugaro && fugaro update` on project fugaro. It passes when:
  - no step shows ⚠ and no repository is unread;
  - `fugaro runs ls --since 1d` lists runs;
  - a run on dimipaun/fugarosandbox opens its pull request.
- **Check 1141** (owner-run, open item OI1 in the reconciliation): `fugaro image build <entry>` for a Bitbucket catalog entry whose context directory holds more than 100 entries. It passes if the build reads the whole context through the person proxy.

## Follow-ups, not tasks

From review round 2 (OI2 in the reconciliation), each to file as an issue once the plan lands:
- The PR list admits no `pagelen`, so D4008 picks the newest pull request from the first page only.
- A branch named with 7–64 lowercase hex characters still goes through `commit/`.
- A test that `fugaro runs reindex` itself completes.

## After-deploy steps

None beyond `fugaro update`. The 0.39.1 notes' `### For operators` is "run `fugaro update`".

Until then, for D4007: a 0.39.0 installation whose GitHub App key lives in per-repository containers can mint again once the owner runs this from their own terminal. On project fugaro:

```sh
gcloud secrets versions access latest --project fugaro-dev --secret fugaro-dimipaun-fugaro-github-app-key-1eaa6863b6492e95 | fugaro creds set github-app-key
```

If dimipaun/fugarosandbox uses a different App, its mints stay refused until 0.39.1 (F29).
