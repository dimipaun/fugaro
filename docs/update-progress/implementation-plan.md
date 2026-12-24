# Update progress: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved: each needs the owner's explicit go.** D5050 and D5051 were answered on 2026-12-24.

## Conventions

- `CLAUDE.md`, and `.claude/rules/tests.md` for every `_test.go`. A new test file in `internal/cli` carries `//fugaro:labels update`.
- **The update HARD RULE**: no new step, command or question; `TestUpdateLeavesARunInFlightRunning` stays green.
- New screen text passes `TestMessagesAreLaconic`. No ANSI off a terminal; `--json` stdout is unchanged.
- Hermetic tests only, with the fake providers. No secret-shaped literal.
- **Always**: the red test first, the decision numbers in the commit. **Ask first**: a new dependency. **Never**: a live cloud action by an agent, an edit under `.github/workflows/`, a deleted failing test.
- Rigor is `pro` (the default). The decoupling pass is on.

## Constraints and who pins them

| Constraint | Pinned by |
| --- | --- |
| A typical Bitbucket repository costs at most 6 calls (A2) | T2 |
| Absence is never guessed: a failed listing reads every path | T2 |
| At most 8 reads at once; order, isolation and cancellation as today | T3 |
| One token mint for many repositories, never logged or stored | T4 |
| A step is in flight from the reporter's opening to the first stage, and leaves nothing on the final screen | T5 |
| `setup` and `apply` screens unchanged | T5 |
| Each repository is still read once per run | T6 |
| An agent's session never uses the shared reader or its opener | T7 |

## Slices

1. **Fewer, parallel reads**: T2, T3, T4. Useful alone: `doctor` and `update --check` get faster.
2. **The screen**: T1, T5.
3. **Both joined in `update`**: T6, T7, then T8.

## Tasks

### T1: a step in flight can change its text
- Acceptance: a new `Step` method replaces the text a person sees on the step in flight, at the next redraw and in the "still ..." line. The log keeps the step's name. On an ended step it does nothing. It is safe for concurrent use.
- Files: `internal/report/report.go`, `internal/report/spinner_test.go`.
- Interfaces: produces the method. Consumes nothing.
- Tests: `TestStepInFlightChangesItsText`, `TestStepTextChangeAfterTheEndIsNothing`.
- Command: `go test -race ./internal/report/ -count=1`.
- Red step: the drawn line still carries the first text.
- Depends on: none.
- Commit: `feat(report): a step in flight can change its text`.
- Reviewer tier: standard.

### T2: fewer calls per repository
- Acceptance: `readOne` reads the repository document, resolves its default branch by name, lists the root at that commit where the provider is a `DirLister`, and reads `fugaro.yaml`, `.fugaro/recipes/` and the extra paths at that commit, skipping a path whose first segment the listing lacks. A failed listing, or no `DirLister`, reads every path. A host that names no default branch is asked with the empty ref, as today. A repository as in A2 costs at most 6 HTTP calls through the real Bitbucket adapter.
- Files: `internal/repofiles/reader.go`, `internal/repofiles/reader_test.go`, `internal/repofiles/calls_test.go` (new: the adapter against an `httptest` server that counts).
- Interfaces: `Read`'s signature and `Repo` are unchanged.
- Tests: `TestReadCostsAtMostSixBitbucketCalls`, `TestReadSkipsWhatTheRootLacks`, `TestReadFailedListingReadsEveryPath`, `TestReadEverythingAtOneCommit`.
- Command: `go test ./internal/repofiles/ -count=1`.
- Red step: the counting server sees 10 calls.
- Depends on: none.
- Commit: `perf(repofiles): read a repository at one commit in fewer calls (D5050)`.
- Reviewer tier: **opus** with an independent review: `fugaro.yaml` feeds security decisions, and absence must not be guessed.

### T3: read repositories 8 at a time
- Acceptance: `Read` runs `readOne` on at most 8 repositories at once and answers in the listed order. One failure stays that repository's own; cancellation returns the error and leaves no goroutine. After a throttle, no Bitbucket repository not yet started is read: each is answered `Unread` with that `Throttle`; others go on. An optional `Input` callback gets (answered, total), calls never overlapping. A second function reads only given paths of a repository already read, at its `Head`.
- Files: `internal/repofiles/reader.go`, `internal/repofiles/parallel_test.go` (new).
- Interfaces: produces the callback and the paths-only read, for T6 and T7.
- Tests: `TestReadAtMostEightAtOnce`, `TestReadKeepsTheListedOrder`, `TestReadThrottleStartsNoOtherBitbucketRead`, `TestReadCancelledReturns`, `TestReadReportsProgress`, `TestReadPathsAtTheHeldCommit`.
- Command: `go test -race ./internal/repofiles/ -count=1`.
- Red step: a provider that blocks until two reads are in flight never returns.
- Depends on: T2 (both rewrite `reader.go`; a contract cannot separate two writers of one file).
- Commit: `perf(repofiles): read repositories 8 at a time (D5050)`.
- Reviewer tier: standard.

### T4: one identity token per opener
- Acceptance: `enrolledProvider`, `liftOpener` and `serviceRepoOpener` each mint the person's token once per service address and share it, and its alternate, across every repository they open. Refresh near expiry stays. Each read's own refusal sentence stays. Other callers of `serviceReadProvider` and `openRepoProvider` behave as today.
- Files: `internal/cli/reviewverify.go`, `internal/cli/catalog_provider.go`, `internal/cli/update_repos_read.go`, `internal/cli/update_lift.go`, `internal/cli/image_survey.go`, `internal/cli/update_identity_once_test.go` (new). Six files: one argument threaded through.
- Interfaces: the openers' signatures are unchanged.
- Tests: `TestOneMintForManyRepositories` (each opener, 8 at once), `TestSharedMintKeepsTheAlternate`.
- Command: `go test -race ./internal/cli/ -run 'TestOneMint|TestSharedMint|TestEnrolledRepos|TestLift' -count=1`.
- Red step: 8 repositories make 8 mints.
- Depends on: none.
- Commit: `perf(cli): mint one identity token per repository read (R3)`.
- Reviewer tier: **opus** with an independent review: credentials.

### T5: update shows what it is doing before the first stage
- Acceptance: at the `update` door, `converge` opens `Reading the installation` first and ends it with `Abandon` before "Checking for runs in flight" and on every early return. `loop.preview` draws `Checking: <display name>` for each stage when an option only `update` sets is on. Neither counts as a step or leaves a line. One engine helper takes (answered, total): it changes the open early step to `Reading repositories n/N` and gives its text back at the end, or opens and ends its own step when none is open.
- Files: `internal/cli/init_stages.go`, `internal/cli/update_progress.go` (new: the helper), `internal/initflow/loop.go`, `internal/initflow/loop_test.go`, `internal/cli/update_progress_test.go` (new).
- Interfaces: consumes T1's method. Produces the helper, for T6 and T7.
- Tests: `TestUpdateAlwaysHasAStepBeforeTheFirstStage`, `TestUpdateEarlyLinesLeaveNothing`, `TestSetupDrawsNoEarlyLine`, `TestReadingCountReplacesTheEarlyLine`, `TestPreviewNamesTheStageItChecks`.
- Command: `go test ./internal/initflow/ -count=1 && go test ./internal/cli/ -run 'TestUpdateAlwaysHas|TestUpdateEarlyLines|TestSetupDrawsNoEarly|TestReadingCount|TestMessagesAreLaconic|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: with a blocked policy read, the terminal shows no line in flight.
- Depends on: T1 (calls its method).
- Commit: `feat(update): show progress before the first stage (#6661)`.
- Reviewer tier: standard.

### T6: the shared read is parallel and counted
- Acceptance: `readOnce` fetches everything its memo lacks in one `repofiles.Read`, and reports through T5's helper only what it fetches. It never replaces a good read with a failed one. The Dockerfile pass asks each repository only for the Dockerfiles its own workflows name, and fetches only the missing paths at the held commit. Each repository is still read once per run.
- Files: `internal/cli/update_repos.go`, `internal/cli/update_repos_read.go`, `internal/cli/update_job_model_migrate.go`, `internal/cli/update_repos_test.go`.
- Interfaces: consumes T3's callback and paths-only read, T5's helper. `readOnce`'s signature is unchanged unless the per-repository paths need a field on its input.
- Tests: `TestReadOnceFetchesInParallel`, `TestReadOnceCountsOnlyWhatItFetches`, `TestDockerfilePassFetchesOnlyMissingPaths`, and the existing `TestUpdateReadsEachRepositoryOnce`, `TestRereadFetchesOnlyRefusedRepositories`, `TestFailedWiderReadKeepsTheGoodOne`.
- Command: `go test -race ./internal/cli/ -run 'TestReadOnce|TestDockerfilePass|TestUpdateReadsEach|TestRereadFetches|TestFailedWider|TestEnrolled|TestJobModel' -count=1`.
- Red step: a second repository is not opened until the first is read.
- Depends on: T3 (its parallel read), T4 (8 at once without 8 mints), T5 (the helper).
- Commit: `perf(update): read the enrolled repositories in parallel (#6661)`.
- Reviewer tier: standard.

### T7: an agent's session reads in parallel too
- Acceptance: `readLiftRepositories` makes one read of its whole list: through `readOnce` at a person's terminal, through `repofiles.Read` with `liftOpener` in an agent's session. Its own throttle loop goes; a repository a throttle left unread still carries the retry time. `checkoutJobRepos` reports its count through T5's helper. An agent's session reads through the same openers as today and never through the shared one.
- Files: `internal/cli/update_lift.go`, `internal/cli/update_jobimages.go`, `internal/cli/update_agent_reads_test.go` (new).
- Interfaces: consumes T3's callback, T5's helper.
- Tests: `TestLiftReadsItsListAtOnceInAnAgentSession`, `TestLiftKeepsTheRetryTime`, `TestAgentJobReadsAreCounted`, and the existing `TestLiftInAnAgentSessionReadsAsToday`.
- Command: `go test -race ./internal/cli/ -run 'TestLift|TestAgentJobReads|TestServiceMoveReplans' -count=1`.
- Red step: in an agent's session the second repository is not opened until the first is read.
- Depends on: T3 (its parallel read), T4 (the shared mint), T5 (the helper).
- Commit: `perf(update): an agent's update reads repositories in parallel (D5051)`.
- Reviewer tier: **opus** with an independent review: which opener an agent's session uses.

### T8: the release note and the live check
- Acceptance: the next unreleased `docs/releases/vX.Y.Z.md` has one highlight, with no operator step beyond `fugaro update`; `docs/gcp-live-checklist.md` has Check 1703.
- Files: `docs/releases/vX.Y.Z.md`, `docs/gcp-live-checklist.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -timeout 30m -count=1`, from a clean clone.
- Red step: none; documents only.
- Depends on: T6, T7 (it describes what they ship).
- Commit: `docs: update progress release note and Check 1703`.
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T4 |
| 2 | T3, T5 |
| 3 | T6, T7 |
| 4 | T8 |

**Critical path**: T2, T3, T6, T8 (T7 ties with T6).

### Edges broken and kept

None broken. Kept:

- T2 to T3: both rewrite `internal/repofiles/reader.go`.
- T1 to T5: T5 needs only the method's shape, but T1 is smaller than a contract plus its integration.
- T3 to T6 and T7: a contract for the callback would put a contract and an integration task on the path in place of T2 and T3's one remaining step, which is no gain.
- T4 to T6 and T7: behaviour. Without it, 8 reads at once are 8 mints.
- T5 to T6 and T7: one helper; T5 is not on the critical path.
- T6 and T7 to T8: the note describes what shipped.

No contract change is anticipated.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/repofiles/reader.go` | T2, T3 | 1, 2 |
| `internal/cli/update_repos_read.go` | T4, T6 | 1, 3 |
| `internal/cli/update_lift.go` | T4, T7 | 1, 3 |

No level holds two writers of one file.

## Checks

| Check | Measures | Who |
| --- | --- | --- |
| 1703 | On an installation with many Bitbucket repositories: the time from the `project:` line to the step list before and after, the first line's delay (U1), and that no read is throttled (U2) | An owner of such an installation, with `time fugaro update` at their own terminal. No agent runs it |

## After deploy

Nothing beyond `fugaro update`.

## Considered and declined

- A cache by commit (D5050).
- `git ls-remote` for the head commit: one call saved per repository, for a second way in.
- Doctor's progress line instead of the reporter's: it has no animation, no elapsed time and nothing off a terminal.
- The new lines in `setup` (R5).
- A line per phase off a terminal: the once-a-minute line stays.
