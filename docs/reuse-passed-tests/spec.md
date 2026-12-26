# Reuse passed tests

**Owner:** Dimi Paun. **Date:** 2026-12-25. **Issue:** #6704. Agreed in conversation.

## Problem

A run that starts on a commit an earlier run already tested runs the whole suite again before its review. The reported case:

1. `fugaro run --recipe rebase --pr N` rebases the branch, runs the suite and pushes. It makes no review, so the pull request stays a draft.
2. `fugaro run --pr N` follows up, for the review the first run never reached. Its implement stage changes nothing, and still runs the suite on the same commit.

On a repository whose suite takes 12 to 14 minutes, that time is paid twice.

## Goal

A commit that passed is passed, whichever run of the chain tested it. A follow-up on an unchanged, passed commit reaches its review without running the suite.

## Behaviour

1. **Load the pass at the start.** Before any stage, a follow-up looks through the runs it continues for a passed test of the commit it starts on, and adds it to the records the runner already trusts.
2. **It counts for the commit and as a base.** The run's last verify is skipped on that commit. After a later commit, a test measures the change since the pass, as it does within one run (D3503).
3. **One rule for a repeat.** `fugaro verify test` on a clean commit that already passed answers at once, whether this run or an earlier one tested it.
4. **What must match:** the repository, the workflow, the resolved configuration, the launch's variables and its test scope. The image build need not match.
5. **A selection counts by file.** With `test_selection` on, the files an earlier test passed on this commit are not run again; the rest of the list is.
6. **Any doubt runs the suite.** A record that is missing, unreadable or different is not used, and the run goes on as today.
7. **It is said.** The status section reads "tests passed on `<sha>` (from run `<id>`)".

## Never reused

- a failed test, or one on a tree that was not clean
- a test of shards the agent picked, or of the earlier failures alone
- a time-budgeted selection (`test_selection`), for a file it did not run or a later commit

## Non-goals

- Skipping the implement stage.
- Reviewing inside a rebase run.
- Reusing a build or a lint.
- Reuse across pull requests: only the runs this one continues are read.

## Failure even if it works

A pull request marked ready on a commit whose tests did not pass.
