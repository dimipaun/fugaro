# Update progress: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved: each needs the owner's explicit go.** D5050 and D5051 were answered on 2026-12-24; R4 was amended after review.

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
| Absence is never guessed: a failed or empty listing reads every path | T2 |
| At most 8 repositories at once; order, isolation and cancellation as today | T3 |
| An enrolled read goes on after a throttle; lift stops | T3, T6, T7 |
| Ending one step keeps the others drawn | T1 |
| One token mint for many repositories, never logged or stored | T4 |
| A step is in flight from the reporter's opening to the first stage, and leaves nothing on the final screen | T5 |
| The screens of `setup`, `apply` and `project repos add` unchanged | T5 |
| No plan printed over a spinner's line | T9 |
| A long-lived process still retries a failed mint | T4 |
| Each repository is still read once per run | T6 |
| An agent's session never uses the shared reader or its opener | T7 |

## Slices

1. **Fewer, parallel reads**: T2, T3, T4. Useful alone: `doctor` and `update --check` get faster.
2. **The screen**: T1, T9, T5.
3. **Both joined in `update`**: T6, T7, then T8.

## Tasks

### T1: a step in flight can change its text
- Acceptance: a new `Step` method replaces the text a person sees on the step in flight, at the next redraw and in the "still ..." line. The log keeps the step's name. On an ended step it does nothing. It is safe for concurrent use. `Abandon` draws the steps still in flight again, as `end` does, on a terminal and off.
- Files: `internal/report/report.go`, `internal/report/spinner_test.go`.
- Interfaces: produces the method. Consumes nothing.
- Tests: `TestStepInFlightChangesItsText`, `TestStepTextChangeAfterTheEndIsNothing`, `TestAbandonKeepsTheOtherStepDrawn`.
- Command: `go test -race ./internal/report/ -count=1`.
- Red step: the drawn line still carries the first text.
- Depends on: none.
- Commit: `feat(report): a step in flight can change its text`.
- Reviewer tier: standard.

### T2: fewer calls per repository
- Acceptance: `readOne` reads the repository document, resolves the default branch (Bitbucket by the name just read, every other host with the empty ref, as today), lists the root at that commit where the provider is a `DirLister`, and reads `fugaro.yaml`, `.fugaro/recipes/` and the extra paths at that commit, skipping a path whose first segment the listing lacks. A failed or empty listing, or no `DirLister`, reads every path. A Bitbucket repository that names no default branch is unread, as today. A repository as in A2 costs at most 6 HTTP calls through the real Bitbucket adapter.
- Files: `internal/repofiles/reader.go`, `internal/repofiles/reader_test.go`, `internal/repofiles/calls_test.go` (new: the adapter against an `httptest` server that counts).
- Interfaces: `Read`'s signature and `Repo` are unchanged.
- Tests: `TestReadCostsAtMostSixBitbucketCalls`, `TestReadSkipsWhatTheRootLacks`, `TestReadFailedListingReadsEveryPath`, `TestReadEmptyListingReadsEveryPath`, `TestReadResolvesGitHubByTheEmptyRef`, `TestReadEverythingAtOneCommit`.
- Command: `go test ./internal/repofiles/ -count=1`.
- Red step: the counting server sees 10 calls.
- Depends on: none.
- Commit: `perf(repofiles): read a repository at one commit in fewer calls (D5050)`.
- Reviewer tier: **opus** with an independent review: `fugaro.yaml` feeds security decisions, and absence must not be guessed.

### T3: read repositories 8 at a time
- Acceptance: `Read` runs `readOne` on at most 8 repositories at once and answers in the listed order. One failure stays that repository's own; cancellation returns the error and leaves no goroutine. A throttled repository does not stop the others, unless an `Input` option asks for it: then no repository not yet started is read, and each is answered `Unread` with that `Throttle`. An optional `Input` callback gets (answered, total), calls never overlapping. A second function takes a list of repositories already read, each with its own paths, and reads only those paths at each one's `Head`, under the same limit, order, cancellation, throttle and callback.
- Files: `internal/repofiles/reader.go`, `internal/repofiles/parallel_test.go` (new).
- Interfaces: produces the callback and the paths-only read for T6, the callback and the stop option for T7.
- Tests: `TestReadAtMostEightAtOnce`, `TestReadKeepsTheListedOrder`, `TestReadGoesOnAfterAThrottle`, `TestReadStopsAfterAThrottleWhenAsked`, `TestReadCancelledReturns`, `TestReadReportsProgress`, `TestReadPathsAtTheHeldCommit`, `TestReadPathsAtMostEightAtOnce`.
- Command: `go test -race ./internal/repofiles/ -count=1 && go test -race ./internal/cli/ -run 'TestEnrolled|TestThrottle|TestUpdateReadsEach|TestLift|TestDoctorRepoNotices|TestJobImages|TestUpdateCheckRe' -count=1` (the second half: the reader's other callers).
- Red step: a provider that blocks until two reads are in flight never returns.
- Depends on: T2 (both rewrite `reader.go`; a contract cannot separate two writers of one file).
- Commit: `perf(repofiles): read repositories 8 at a time (D5050)`.
- Reviewer tier: standard.

### T4: one identity token per opener
- Acceptance: `enrolledProvider`, `liftOpener` and `serviceRepoOpener` each mint the person's token once per service address and share it across every repository they open. The alternate is minted once too, and a failed mint is asked once per opener; a cancelled one is not kept. Both live in the openers' variant: `personMintTokens` itself does not change for its other callers. Refresh near expiry stays for both. Each read's own refusal sentence stays. `serviceReadProvider` and `openRepoProvider` keep their signatures and call a variant that takes the token pair, so no other caller changes.
- Files: `internal/cli/personid.go`, `internal/cli/reviewverify.go`, `internal/cli/catalog_provider.go`, `internal/cli/update_repos_read.go`, `internal/cli/update_lift.go`, `internal/cli/image_survey.go`, `internal/cli/update_identity_once_test.go` (new). Seven files, two or three lines in most: one value threaded from three openers to two constructors.
- Interfaces: the openers' signatures are unchanged.
- Tests: `TestOneMintForManyRepositories` (each opener, 8 at once), `TestSharedMintMintsTheAlternateOnce`, `TestSharedMintFailsOnce`.
- Command: `go test -race ./internal/cli/ -run 'TestOneMint|TestSharedMint|TestEnrolledRepos|TestLift|TestPersonMint|TestPersonIdentity|TestReviewHead|TestServiceReads|TestCatalogRead|TestCatalogProvider|TestCatalogTarget|TestEnvReaders|TestSurveyOpener' -count=1`.
- Red step: 8 repositories make 8 mints.
- Depends on: none.
- Commit: `perf(cli): mint one identity token per repository read (R3)`.
- Reviewer tier: **opus** with an independent review: credentials.

### T5: update shows what it is doing before the first stage
- Acceptance: at the `update` door, `converge` opens `Reading the installation` first and ends it with `Abandon` before "Checking for runs in flight" and on every early return. That step now stays open until `inFlightSteps` has answered, and the early step opens again after it until the first `Checking:` line, the lease read of `runStages` included. `loop.preview` draws `Checking: <display name>` for each stage when an option only `update` sets is on, and abandons it on every return: a failed check, a failed plan, a cancelled run. Neither counts as a step or leaves a line. One engine helper takes (answered, total) and does nothing at any other door or with no reporter. At `update` it changes the open early step to `Reading repositories n/N` and gives its text back at the end, or opens and ends its own step when none is open. A second helper changes the early step's text for a while, for T6.
- Files: `internal/cli/init_stages.go`, `internal/cli/update_in_flight.go`, `internal/cli/update_progress.go` (new: the helpers), `internal/initflow/loop.go`, `internal/initflow/loop_test.go`, `internal/cli/update_progress_test.go` (new).
- Interfaces: consumes T1's method. Produces the helpers, for T6 and T7.
- Tests: `TestUpdateAlwaysHasAStepBeforeTheFirstStage`, `TestUpdateEarlyLinesLeaveNothing`, `TestOtherDoorsDrawNoEarlyLineAndNoCount` (`setup`, `project repos add`), `TestReadingCountReplacesTheEarlyLine`, `TestPreviewNamesTheStageItChecks`, `TestPreviewEndsItsLineOnAFailedCheck`.
- Command: `go test ./internal/initflow/ -count=1 && go test ./internal/cli/ -run 'TestUpdateAlwaysHas|TestUpdateEarlyLines|TestOtherDoorsDrawNo|TestReadingCount|TestUpdateInFlightLine|TestMessagesAreLaconic|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: with a blocked policy read, the terminal shows no line in flight.
- Depends on: T1 (calls its method), T9 (without it a plan prints over the new line).
- Commit: `feat(update): show progress before the first stage (#6661)`.
- Reviewer tier: standard.

### T6: the shared read is parallel and counted
- Acceptance: `readOnce` fetches everything its memo lacks in one `repofiles.Read`, and for the enrolled reads it reports the count, not its callers, through T5's helper, when it fetches two or more repositories. A throttled repository does not stop it. It never replaces a good read with a failed one. The Dockerfile pass asks each repository only for the Dockerfiles its own workflows name, through T3's paths-only read, and is counted like any other read; a view that already carries the file, or whose repository the memo does not hold, is left as it is. While the migration waits for image builds, the early step says `Building images`. Each repository is still read once per run.
- Files: `internal/cli/update_repos.go`, `internal/cli/update_repos_read.go`, `internal/cli/update_job_model_migrate.go`, `internal/cli/update_repos_test.go`.
- Interfaces: consumes T3's callback and paths-only read, T5's helper. `readOnce`'s signature is unchanged; the Dockerfile pass is a method beside it over the same memo.
- Tests: `TestReadOnceFetchesInParallel`, `TestReadOnceCountsOnlyWhatItFetches`, `TestDockerfilePassFetchesOnlyMissingPaths`, `TestMigrationBuildsAreNamedOnScreen`, and the existing `TestUpdateReadsEachRepositoryOnce`, `TestRereadFetchesOnlyRefusedRepositories`. `TestFailedWiderReadKeepsTheGoodOne` keeps its property (the failed wider read is unread for that call, the memo keeps the good one), but its fake must refuse in `Contents` and its count of 2 reads goes: the wider read no longer reads the repository document.
- Command: `go test -race ./internal/cli/ -run 'TestReadOnce|TestDockerfilePass|TestUpdateReadsEach|TestRereadFetches|TestFailedWider|TestEnrolled|TestThrottle|TestJobModel|TestMigrationBuilds|TestMigrationReads|TestUpdateMaps|TestEveryNewEntry|TestIdenticalSources|TestLift|TestReposAdd|TestUpdateSwitches|TestUpdateKeeps|TestUpdateStillDrops|TestUpdateMapping|TestUpdateReReads|TestServiceMoveReplans' -count=1`.
- Red step: a second repository is not opened until the first is read.
- Depends on: T3 (its parallel read), T4 (8 at once without 8 mints), T5 (the helper).
- Commit: `perf(update): read the enrolled repositories in parallel (#6661)`.
- Reviewer tier: standard.

### T7: an agent's session reads in parallel too
- Acceptance: in an agent's session `readLiftRepositories` makes one `repofiles.Read` of its whole list with `liftOpener`, the stop option and T5's count; a repository a throttle left unread still carries the retry time. At a person's terminal its loop over the memo is unchanged. `checkoutJobRepos` reports its count through T5's helper. An agent's session reads through the same openers as today and never through the shared one.
- Files: `internal/cli/update_lift.go`, `internal/cli/update_jobimages.go`, `internal/cli/update_agent_reads_test.go` (new).
- Interfaces: consumes T3's callback and stop option, T5's helper. It does not touch `readOnce`.
- Tests: `TestLiftReadsItsListAtOnceInAnAgentSession`, `TestLiftInAnAgentSessionStopsAtAThrottle`, `TestAgentJobReadsAreCounted`, and the existing `TestLiftInAnAgentSessionReadsAsToday`, `TestThrottleStopsLiftWithOneLine`.
- Command: `go test -race ./internal/cli/ -run 'TestLift|TestThrottle|TestAgentJobReads|TestJobImages|TestServiceMoveReplans' -count=1`.
- Red step: in an agent's session the second repository is not opened until the first is read.
- Depends on: T3 (its parallel read), T4 (the shared mint), T5 (the helper).
- Commit: `perf(update): an agent's update reads repositories in parallel (D5051)`.
- Reviewer tier: **opus** with an independent review: which opener an agent's session uses.

### T9: a printed plan takes the spinner down
- Acceptance: the six stages that print their plan from `Plan` write it through `streamThrough` (`restore.go`), so a step in flight comes down first and is drawn again after. The text and the stream it goes to do not change, and nothing new reaches the log.
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/update_keys.go`, `internal/cli/update_route.go`, `internal/cli/update_workspace.go`, `internal/cli/update_version_stamp.go`, `internal/cli/repo_images_retire.go`, `internal/cli/update_plan_print_test.go` (new). One line in each of the six.
- Interfaces: none.
- Tests: `TestPrintedPlanTakesTheSpinnerDown` (one case per stage).
- Command: `go test ./internal/cli/ -run 'TestPrintedPlan|TestVersionStamp|TestStamp|TestPlanOnlyWritesNoStamp|TestTheCopy|TestTheRoute|TestUpdatePublishesTheRoute|TestUpdatePublishesTheWorkspace|TestUpdatePolicyMigration' -count=1`.
- Red step: with a step open on a terminal, the plan's first line follows the frame on the same line.
- Depends on: none.
- Commit: `fix(update): a printed plan is not drawn over`.
- Reviewer tier: standard.

### T8: the release note and the live check
- Acceptance: the notes of the next version with no tag when T8 starts have one highlight, with no operator step beyond `fugaro update`; a version with no line in `website/data/release-summaries.yaml` gets one; `docs/gcp-live-checklist.md` has Check 1703.
- Files: that version's file in `docs/releases/`, `website/data/release-summaries.yaml`, `docs/gcp-live-checklist.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -timeout 30m -count=1`, from a clean clone, then `npm run check` in `website/` if the summary line was added.
- Red step: none; documents only.
- Depends on: T6, T7 (it describes what they ship).
- Commit: `docs: update progress release note and Check 1703`.
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T4, T9 |
| 2 | T3, T5 |
| 3 | T6, T7 |
| 4 | T8 |

**Critical path**: by size, T2, T3, T6, T8 (T7 ties with T6). Counted in tasks, T1 or T9, T5, T6, T8 is as long.

### Edges broken and kept

None broken. Kept:

- T2 to T3: both rewrite `internal/repofiles/reader.go`.
- T1 to T5: T5 needs only the method's shape, but T1 is smaller than a contract plus its integration.
- T9 to T5: behaviour. The new line would be printed over.
- T3 to T6 and T7: a contract for the callback would put a contract and an integration task on the path in place of T2 and T3's one remaining step, which is no gain.
- T4 to T6 and T7: behaviour. Without it, 8 reads at once are 8 mints.
- T5 to T6 and T7: one helper file; by size T5 is not on the critical path.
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
| 1703 | On an installation with many Bitbucket repositories: the time from the `project:` line to the step list before and after, the first line's delay (U1), and that no read is throttled (U2). At least one repository keeps a `docs/backlog/` folder | An owner of such an installation, with `time fugaro update` at their own terminal. No agent runs it |

## After deploy

Nothing beyond `fugaro update`.

## Considered and declined

- A cache by commit (D5050).
- `git ls-remote` for the head commit: one call saved per repository, for a second way in.
- Doctor's progress line instead of the reporter's: it has no animation, no elapsed time and nothing off a terminal.
- The new lines in `setup` (R5).
- A line per phase off a terminal: the once-a-minute line stays.
