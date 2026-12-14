# Implementation plan: the 0.41.0 update reads every repository

Builds `spec.md` as amended by `reconciliation.md`, for a 0.41.x patch release.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4170: confirm absence of `.fugaro/recipes/` with a one-level listing.
- D4171: `page` takes a bounded cursor on every call that allows it.
- D4172 (amended after review): the update warning uses the effective base branch. `sharedTree` has no caller and is left alone.
- D4173: an HTTP failure's reason is the status and the host's message, with no echoed request.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels` (`docs/test-labels/map.json` opts the package in).
- A test name the plan gives that is not in the code today is a new test.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`, and an `httptest` server standing in for Bitbucket and the proxy. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`. **Ask first:** a change to a wire field or to stage order. **Never:** a new bucket read in `update --check` (F3), a `.github/workflows` edit, or a live cloud call by an agent.
- Rigor is `pro` (no area rules). The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- The update stays safe with runs in flight. No task touches the run record, the ledger or the counters.
- The proxy refuses everything it refused before, except a `page` cursor of the new shape. T5 tests that `//`, a trailing `/` on any route but a src read, and a `page` with any other character are still refused.
- A failed confirmation never turns a failure into "no recipes". T3 tests that when the root listing fails, the repository is still unread with the original cause.

## Slices and tasks

### Slice A: `layer`

#### T1: the enrolled read resolves every file over the published project layer
- Acceptance:
  - In a run of `fugaro update`, a repository whose `fugaro.yaml` names a profile the published layer defines is read, with its resolved config. The layer is read once per list read, through `projectLayerOf` (F1).
  - The layer read comes after the `refuseKeyReadInAgent` guard in `readEnrolledRepos`, so an agent's session reads nothing, as today.
  - The layer is applied only to a file whose anchor (`anchorOf`) is the installation's `project` and `gcp_project`. Any other file resolves with no layer, as today, and stays read (F14). The `--check` layer file follows the same rule.
  - `enrolledIn` gains `PublishedLayer bool`. The run's three callers (`update_repos.go`, and both calls in `update_job_model_migrate.go`) and `doctor.go` set it. The reader reads the bucket only when it is set and `Layer` is nil.
  - `update --check` does not set it, so it makes no bucket read for the layer, even when its layer file is missing. It still uses its `--project-layer` file, or no layer (F3).
  - When the layer read fails, a repository the layer would have resolved is unread with one short line naming the failed layer read. A repository whose file resolves without a layer is still read (F4).
- Files: `internal/cli/update_repos_read.go`, `internal/cli/update_repos.go`, `internal/cli/update_job_model_migrate.go`, `internal/cli/doctor.go`, `internal/cli/update_repos_read_layer_test.go` (new).
- Interfaces: `projectLayerOf(ctx, lc)`, `anchorOf`; `enrolledIn.PublishedLayer` (new field).
- Tests: `TestEnrolledReadResolvesAProfileFromThePublishedLayer`, `TestEnrolledReadKeepsAnUnanchoredFileWithoutTheLayer`, `TestEnrolledReadNamesAFailedLayerRead`, `TestDoctorReadsReposOverTheLayer`, `TestUpdateCheckReadsNoLayerFromTheBucket`.
- Command: `go test ./internal/cli/ -run 'TestEnrolledRead|TestDoctorReadsReposOverTheLayer|TestUpdateCheckReadsNoLayerFromTheBucket' -count=1`
- Red step: `TestEnrolledReadResolvesAProfileFromThePublishedLayer` fails on main, because the repository is unread with "names profile …, but profiles come from the project layer".
- Depends on: none.
- Commit: `fix(update): read every repository's fugaro.yaml over the published project layer`
- Reviewer tier: standard.

### Slice B: `recipes`

#### T2: a one-level directory listing for Bitbucket
- Acceptance:
  - `gitprov.DirLister` is an optional interface: `Entries(ctx, dir, ref) ([]gitprov.DirEntry, error)`, the names directly under `dir` with whether each is a directory. It reads no file's bytes.
  - The Bitbucket provider implements it on the src endpoint with `pagelen=100` (`srcPageLen`) and no `max_depth`, following the body's `next` through `PagePath` and bounded by `maxSrcPages`. A root past one page needs T5's proxy to page by cursor. Both ship in one release, and `fugaro update` redeploys the service, so there is no edge.
  - The root is listed with its trailing slash, as `srcListingURL` does.
- Files: `internal/gitprov/gitprov.go`, `internal/gitprov/bitbucket/commits.go`, `internal/gitprov/bitbucket/commits_test.go`.
- Interfaces: produces `gitprov.DirLister` and `gitprov.DirEntry`.
- Tests: `TestEntriesListsOneLevel`, `TestEntriesFollowsACursorPage`, `TestEntriesReadsNoFile`.
- Command: `go test ./internal/gitprov/... -run 'TestEntries' -count=1`
- Red step: `TestEntriesListsOneLevel` does not compile on main (no `Entries`).
- Depends on: none.
- Commit: `feat(bitbucket): list one directory level without reading files`
- Reviewer tier: standard.

#### T3: a missing recipes folder is confirmed absent, and an HTTP failure's reason is short
- Acceptance:
  - When the recipes listing fails with an error `absent` does not match, and the provider is a `gitprov.DirLister`, the reader lists the root at the same commit. If there is no `.fugaro` directory, or `.fugaro` holds no `recipes` directory, the repository is read with no recipes (D4170).
  - If either confirming listing fails, the repository is unread with the original failure.
  - An extra directory path (`docs/backlog/`, through `readExtra`) is confirmed the same way: listed from its parent when its own listing fails with anything but a 404.
  - `failed` writes an `httpjson.StatusError` as `<what>: HTTP <status>: <message>`, with no method, URL or wrapping chain. `<message>` is Bitbucket's `error.message` for Bitbucket's JSON error, and the refusal class (`error`, e.g. `request_refused`) for the credentials service's `WireError`, whose `message` is for the operator's log and is never printed (`internal/credsvc/wire.go`). Any other body is printed as is. Any other error is written as before (D4173).
  - `enrolledReads` forwards `Entries` when the wrapped provider has it, with the same refusal translation as its other reads (F7).
- Files: `internal/repofiles/reader.go`, `internal/repofiles/reader_test.go`, `internal/cli/update_repos_read.go`, `internal/cli/update_repos_read_cause_test.go`.
- Interfaces: consumes `gitprov.DirLister` (T2).
- Tests: `TestReadConfirmsNoRecipesFolder`, `TestReadConfirmsNoBacklogFolder`, `TestReadKeepsTheFailureWhenTheRecipesFolderExists`, `TestReadKeepsTheFailureWhenTheConfirmationFails`, `TestFailedWritesTheStatusNotTheRequest`, `TestEnrolledReadsForwardsEntries`.
- Command: `go test ./internal/repofiles/ ./internal/cli/ -run 'TestReadConfirmsNo|TestReadKeepsTheFailure|TestFailedWritesTheStatusNotTheRequest|TestEnrolledReadsForwardsEntries' -count=1`
- Red step: `TestReadConfirmsNoRecipesFolder` fails on main: a fake whose recipes listing answers 400 leaves the repository unread.
- Depends on: T2 (the interface it calls); T1 (both write `internal/cli/update_repos_read.go`).
- Commit: `fix(update): a repository with no recipes folder is read, and a failed read names its status`
- Reviewer tier: standard.

### Slice C: `base-branch`

#### T4: the origin check uses the effective base branch
- Acceptance:
  - In `fugaro update` from a checkout whose base branch is set by the project (`base_branch: master`) or by `repos.<r>.base_branch`, the origin `fugaro.yaml` check fetches that branch and prints no warning when its `project:` matches (F8).
  - It resolves through `config.EffectiveBaseBranch`: the file's own `git.base_branch` only when `fileSetsBaseBranch(rf)` (a `*bool`) says the file writes it, then the repository's local entry looked up through `lc.RepoFor` (the key may be spelled differently from the repository's name), then the project's base branch as `cloudEnv.projectBaseBranch` reads it (the config's own, else the published policy's), then `main`.
- Files: `internal/cli/init.go`, `internal/cli/update_base_branch_test.go` (new).
- Interfaces: `config.EffectiveBaseBranch`, with `fileSetsBaseBranch(rf)` (already in scope in `repoEngine`).
- Tests: `TestUpdateOriginCheckUsesTheProjectBaseBranch`, `TestUpdateOriginCheckUsesTheRepoBaseBranch`.
- Command: `go test ./internal/cli/ -run 'TestUpdateOriginCheckUses' -count=1`
- Red step: `TestUpdateOriginCheckUsesTheProjectBaseBranch` fails on main with "couldn't check origin/main's fugaro.yaml".
- Depends on: none.
- Commit: `fix(update): check origin's fugaro.yaml on the base branch runs read it from`
- Reviewer tier: standard.

### Slice D: `proxy-paging`

#### T5: the proxy carries Bitbucket's page cursor and says why it refused
- Acceptance:
  - `validParam` accepts `page` as 1 to 64 characters of `[A-Za-z0-9_-]`. `pagelen` and `max_depth` stay digits only (D4171).
  - A second-page src listing (`…/src/<sha>/?max_depth=100&pagelen=100&page=67sER`) is classified as a src read with `Listing` set.
  - `Classify`'s trailing-slash branch returns `classifyPath`'s own refusal unchanged. A path that classifies as a call other than a src read, and `//`, are still `path_malformed`. Every path refused before is still refused (F11).
  - A `page` with any other character, or longer than 64, is refused `call_not_allowed`. The existing case "a page that is not a number" (`page=next`) is now accepted, so it is rewritten to `page=a.b` and a 65-character page. The guard is not weakened.
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_test.go`.
- Interfaces: none changed.
- Tests: `TestClassifySrcListingCursorPage`, `TestValidParamPageCursor`, `TestClassifyListingKeepsTheRealRefusal`, `TestClassifyRefusesTrailingSlashElsewhere` (extended to assert each reason), and `TestRulesRESTAllowList` (its `page=next` case rewritten).
- Command: `go test ./internal/gitproxy/ -count=1` (the whole package is fast, and `TestRulesPathTricks`, `TestClassifyRefusesEmptyInnerSegment` and `TestClassifySrcListingTrailingSlash` also pin trailing-slash reasons).
- Red step: `TestClassifySrcListingCursorPage` fails on main with `path_malformed`.
- Depends on: none.
- Commit: `fix(gitproxy): carry Bitbucket's page cursor and keep a listing's real refusal`
- Reviewer tier: opus, with an independent review (it decides what a Bitbucket token is used for, F13).

### Slice E: `check`

#### T6: Check 1200 in the live checklist
- Acceptance: `docs/gcp-live-checklist.md` holds Check 1200 (below), marked NOT RUN, in the checklist's own format.
- Files: `docs/gcp-live-checklist.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a document).
- Depends on: none.
- Commit: `docs(checklist): Check 1200, the 0.41.x update reads every repository`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T4, T5, T6 |
| 2 | T3 |

Critical path: T1 → T3 (or T2 → T3), two levels.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/cli/update_repos_read.go` | T1, T3 | 1, 2 |

No other file has two writers.

### Edges broken and kept

- **T2 → T3, kept.** T3 needs only T2's interface, so the edge could be broken. But the contract would be most of T2, and the path would stay two levels, because T1 → T3 is kept anyway. Breaking it adds two tasks and saves nothing.
- **T1 → T3, kept.** Both write `internal/cli/update_repos_read.go`.

No edge is broken, so there is no contract or integration task.

## Checks the plan takes

Block: Checks 1200–1209 (1200 used).

**Check 1200** (owner-run, after the 0.41.x release, `brew upgrade` and one `fugaro update`): run `fugaro update` from the checkout whose base branch is `master`. Expect: the secrets and checkout stages read every enrolled repository (no "unread"), and no "couldn't check origin/main" warning.

The #5499 image build is Check 1141 (a Bitbucket catalog entry over 100 context entries), owed under update-after-0-39-0's row in `docs/status.md`. It is expected to pass once T5 is deployed, so the plan adds no check of its own for it.

## After-deploy steps

None. The proxy fix reaches an installation when `fugaro update` redeploys the credentials service (F12). The release's `### For operators` is "run `fugaro update`".
