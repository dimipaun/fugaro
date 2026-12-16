# Implementation plan: image build source

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4310: update keeps rebuilding the last build's commit, and says so (U1).
- D4311: `image build` prints the source line at submit and names the sha at the end (B1); update stays compact: one moved-on line per entry, the guard's (U1).
- D4312: `image ls` shows the short sha, and `--json` adds `source_commit` and `context_commit` (L1).
- D4313: the checkout-HEAD Dockerfile mismatch (F9) is a follow-up issue, not a task.
- D4314–D4316 are resolutions: S1, U1, R1.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, and `.claude/rules/console.md` for L1's contract row. `internal/cli` is opted in to test labels: a new test file carries its `//fugaro:labels` (`docs/test-labels/map.json`); prefer the existing test file the plan names.
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only (`internal/gcpfake`, `internal/testutil`, `t.TempDir()`); no secret-shaped literal.
- Every line is one short line under about 140 characters, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` for a changed line a doc might pin. **Ask first:** any change to what is built (the commit, the clone, the record), or a removed or retyped `--json` field. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a change to the `catalogRebuild` signature (about fifteen test stubs use it; F5).
- Rigor is `pro` (`rigor.default` unset). The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- Output only: no task changes which commit a build pins, clones or records (A4). Pinned by the existing build tests staying green, and by B1's `TestImageBuildSourceLineDoesNotMoveThePin`.
- A commit the guard could not read is not guessed: the entry is named bare (D4315), U1's `TestUpdateCatalogNoRecordHasNoSha`.
- A prebuilt-image entry prints no source line (A2): B1's `TestImageBuildPrebuiltHasNoSourceLine`.
- `--json` fields are added, never renamed (F8): L1's `TestImageLsJSONKeepsDigest`.

## Tasks

### S1: the source line
- Acceptance: a value `catalogBuildSource{Entry, Repo, Branch, Commit, Why}` and its `Line()` give `<entry>: building <repo>@<branch> at <sha7> (<why>)`, with `@<branch>` left out when the branch is empty; `Why` is one of three constants: `branch head`, `checkout HEAD`, `last build's commit` (D4314). The repository and branch print through `pluginwire.Printable`.
- Files: `internal/cli/catalog_build_source.go` (new), `internal/cli/catalog_build_source_test.go` (new, with its labels).
- Interfaces: produces `catalogBuildSource` and the three `Why` constants for B1 and R1.
- Tests: `TestCatalogBuildSourceLine`, `TestCatalogBuildSourceLineNoBranch`, `TestCatalogBuildSourceLineShortSha`.
- Command: `go test ./internal/cli/ -run 'TestCatalogBuildSource' -count=1`
- Red step: the tests do not compile.
- Depends on: none.
- Commit: `image: one line naming a catalog build's source (#5658)`
- Reviewer tier: standard.

### B1: `image build` names its source at submit and at the end
- Acceptance: for each Dockerfile or inline target, `runImageBuildCatalog` prints S1's line right after the submit and before `b.Wait`, on stderr as `catalogBuildBanner` does (the default view; the reporter has no mid-step line, F13), pausing a live step around it. `Why` follows F1: `checkout HEAD` when `pinsTheCheckoutHead()` (the branch is the checkout's, `HEAD` when detached; F7), `branch head` otherwise, including an entry with a context (its staged context commit) and a `--ref` build, whose line names the ref as the branch (F14). The end step reads `built <image>@<digest> from <sha7> (Cloud Build build <id>)`; the digest-unknown `built` variant and the `--no-wait` submitted step name the sha too. A prebuilt entry prints no source line, and its `smoked` end lines are unchanged. The commit printed is the one `catalogTarget.commit` returned, not read again.
- Files: `internal/cli/image_build_catalog.go`, `internal/cli/image_build_catalog_test.go`, `internal/cli/image_test.go` (`TestImageBuildWritesALog`, if the end line it reads changes).
- Interfaces: consumes S1.
- Tests: `TestImageBuildSourceLineCheckoutHead`, `TestImageBuildSourceLineBranchHead`, `TestImageBuildSourceLineNoWait`, `TestImageBuildSourceLineRef`, `TestImageBuildDigestUnknownNamesTheSha`, `TestImageBuildPrebuiltHasNoSourceLine`, `TestImageBuildSourceLineDoesNotMoveThePin`, `TestImageBuildWritesALog`.
- Command: `go test ./internal/cli/ -run 'TestImageBuildSourceLine|TestImageBuildDigestUnknownNamesTheSha|TestImageBuildPrebuiltHasNoSourceLine|TestImageBuildWritesALog' -count=1`
- Red step: `TestImageBuildSourceLineBranchHead` fails today: no line names the commit.
- Depends on: S1 (it prints S1's line; a contract would be S1 itself).
- Commit: `image build: name the repository, branch and commit a catalog build is built from (#5658)`
- Reviewer tier: standard.


### R1: a resubmit names the commit it rebuilds
- Acceptance: `catalogResubmitter.Resubmit` returns, beside the build id, the `catalogBuildSource` of what `catalogCheckTarget.submit` pinned (`Why` = `last build's commit`; the commit is `rec.SourceCommit`, or the staged context commit for an entry with a context; repository and branch from the stored definition) (F11, D4316). `runCatalogResubmit` prints its line to the command's stdout after the submit, so a failed update's captured output names it. `catalogCheckTarget.submit` returns the source it pinned to both callers. `submitOne` (the nightly) adds the line to its notes only after a successful submit, since the check command prints the notes of a failed one too. A refused submit prints nothing.
- Files: `internal/cli/catalog_resubmit.go`, `internal/cli/image_build_catalog_resubmit.go`, `internal/cli/image_check_catalog.go`, `internal/cli/image_build_catalog_resubmit_test.go`, `internal/cli/catalog_check_spec_test.go` (its one `Resubmit` call), `internal/cli/image_check_catalog_test.go`.
- Interfaces: consumes S1; changes `Resubmit`'s return, whose callers are `runCatalogResubmit` and `catalog_check_spec_test.go`. `catalogRebuild`'s signature is unchanged.
- Tests: `TestCatalogResubmitNamesItsCommit` and `TestCatalogResubmitContextNamesTheStagedCommit` (through `Resubmit` against the fake builder, as `catalog_check_spec_test.go` already calls it), `TestCatalogResubmitPrintsItsSource` (`runCatalogResubmit`'s stdout), `TestCatalogCheckNotesNameTheSource` (the check command's output, through its existing fake-builder harness: no test calls `submitOne` directly).
- Command: `go test ./internal/cli/ -run 'TestCatalogResubmitNames|TestCatalogResubmitContextNames|TestCatalogResubmitPrints|TestCatalogCheckNotesNameTheSource' -count=1`
- Red step: `TestCatalogResubmitNamesItsCommit` does not compile: `Resubmit` returns no source.
- Depends on: S1 (as B1).
- Commit: `image: a catalog rebuild names the commit it rebuilds (#5658)`
- Reviewer tier: standard.


### U1: update's catalog line names each rebuilt commit, and when the branch moved on
- Acceptance: (1) `catalogGuard` records on the engine, per Dockerfile entry with no context, the `source_commit` its last build recorded (read in `copyBehind`, recorded before its equal-head return and only when `ent.Source.Context` is empty); a refused or failed read records nothing (D4315). (2) `imagesStage.catalogOutcome` passes each rebuilt entry to `reportCatalogBuilds` as `<entry>@<sha7>` when a commit is recorded, and as the bare name otherwise (an entry with a context or an inline entry; F12); `reportCatalogBuilds` keeps its signature. (3) `copyBehind`'s warning, the one moved-on line, becomes `image catalog: <entry> was last built at <sha7>, its branch is at <sha7>; run fugaro image build <entry>`. No new repository or record read.
- Files: `internal/cli/update_catalog_guard.go`, `internal/cli/update_catalog_guard_test.go`, `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_stale_test.go`, and any of the tests below that pin `…base image: <name>` and run with a record (the task runs them all).
- Interfaces: none from other tasks; its lines are its own wording, not S1's.
- Tests: `TestUpdateCatalogNamesRebuiltCommits`, `TestUpdateCatalogContextEntryHasNoSha`, `TestUpdateCatalogNoRecordHasNoSha`, `TestCatalogGuardCopyBehind`; and the existing tests that pin the rebuilt line: `TestBelowFloorRebuildsEagerly`, `TestUpdateWaitsForItsCatalogRebuild`, `TestUpdateWaitsOnlyOnEpoch`, `TestPreviousBaseIsRebuiltAndStaysCurrent`, `TestPreviousReleaseConverges`, `TestRecreatedRegistryRebuiltEagerly`, `TestPreviousReleaseConvergesOnARecreatedRegistry`, `TestEpochStillBuiltByUpdate`, `TestUpdateRebuildsTheStaleCatalogImageOfThisCheckout`, `TestUpdateRebuildsStaleEntriesOfEveryRepository`.
- Command: `go test ./internal/cli/ -run 'TestUpdateCatalogNamesRebuilt|TestUpdateCatalogContextEntry|TestUpdateCatalogNoRecord|TestCatalogGuard|TestBelowFloorRebuildsEagerly|TestUpdateWaits|TestPreviousBaseIsRebuilt|TestPreviousReleaseConverges|TestRecreatedRegistryRebuiltEagerly|TestEpochStillBuiltByUpdate|TestUpdateRebuilds' -count=1`
- Red step: `TestUpdateCatalogNamesRebuiltCommits` fails today: the stage line names no commit.
- Depends on: none.
- Commit: `update: name each rebuilt catalog commit, and when its branch moved on (#5658)`
- Reviewer tier: standard.


### L1: `image ls` shows the built commit
- Acceptance: `catalogEntryDigest` returns the record's `SourceCommit` and `ContextCommit` beside the digest; the text row prints the short source sha after the digest (nothing when the entry was never built); `catalogEntryRow` gains `source_commit` and `context_commit` (`omitempty`), and `digest` is unchanged; `image survey --json`, which builds the same row (`image_survey.go`), leaves them unset. `console/docs/json-contract.md` §6.30 gains the two rows (F8); the console's code is not changed.
- Files: `internal/cli/image_catalog.go`, `internal/cli/image_catalog_test.go`, `console/docs/json-contract.md`.
- Interfaces: reads the record as today.
- Tests: `TestImageLsShowsTheSourceCommit`, `TestImageLsJSONCarriesCommits`, `TestImageLsJSONKeepsDigest`, `TestImageLsNotBuiltHasNoCommit`, and the Docs tests.
- Command: `go test ./internal/cli/ -run 'TestImageLs|Docs' -count=1`
- Red step: `TestImageLsJSONCarriesCommits` fails today: the row has no such field.
- Depends on: none.
- Commit: `image ls: show the commit each catalog image was built from (#5658)`
- Reviewer tier: standard.


## Parallel execution

Edges kept:
- B1 needs S1: it prints S1's line.
- R1 needs S1: the same.

Edges broken: none. The pass found no edge that pays: S1 is half a unit, and a contract to separate it would be S1 itself.

Levels: **1** S1, U1, L1. **2** B1, R1. Critical path by weight: S1, B1 (2 units of the graph's sizes), level with U1 alone (2).

Contract changes anticipated: none.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/catalog_build_source.go`, `catalog_build_source_test.go` | S1 |
| `internal/cli/image_build_catalog.go`, `image_build_catalog_test.go`, `image_test.go` | B1 |
| `internal/cli/catalog_resubmit.go`, `image_build_catalog_resubmit.go`, `image_check_catalog.go`, `image_build_catalog_resubmit_test.go`, `catalog_check_spec_test.go`, `image_check_catalog_test.go` | R1 |
| `internal/cli/update_catalog_guard.go`, `update_catalog_guard_test.go`, `init_images_catalog.go`, `update_catalog_stale_test.go`, and the rebuilt-line tests it must change (`run_image_floor_test.go`, `update_catalog_background_test.go`, `update_recreate_test.go`, `update_catalog_age_test.go`) | U1 |
| `internal/cli/image_catalog.go`, `image_catalog_test.go`, `console/docs/json-contract.md` | L1 |

No level holds two writers of one file.

## Checks the plan takes

Check 1280 (from the block D4310–D4319 / Checks 1280–1289). Owner-run, after the release and `fugaro update`; no agent runs any step.
- 1280: the owner runs `fugaro image build <entry>` for a Dockerfile entry and reads the source line and the sha in the end line, then `fugaro image ls` and reads the same sha beside the digest.

## After-deploy steps

None beyond `fugaro update`. R1 reaches the nightly job with the job image that update rebuilds.

## Considered and declined

- Rebuilding the branch head in update (D4310: reverses D3811).
- Two lines per entry in update (D4311: update stays compact).
- A `_COMMIT` substitution, or repository and branch fields in the record (F6, F7: the build already has the commit, and the line reads the rest from the definition).
- Fixing the checkout-HEAD Dockerfile read (D4313): follow-up issue #5698.
