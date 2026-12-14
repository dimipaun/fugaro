# In-run targeted verification: reconciliation

Checked against `origin/main` at `c5f777f72`, 2026-11-28. **It wins over [spec.md](spec.md).**

## Assumptions

- A1. "Stages" are the implement, review and fix rounds of one run; "full run at the end" is the last verify before the run decides its outcome.
- A2. No new test is ever skipped at the end that runs today: the end is today's selection, so nothing is added to the merge gate's job (CI is the gate, `fugaro.yaml` `commands`).

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Exists | This repository's `commands.test` already narrows to the packages the diff against the base branch reaches (`fugaro.yaml`, #3815), through `ciselect.SelectVerify` (`internal/ciselect/verify.go:45`), which measures the working tree from a given `Base`. | The selector needs no change; what is missing is a second base. |
| F2 | Gap | Every verify of a run runs the same selection: `verify.Record` carries `HeadSHA` and `CleanTree` and no scope, and `verify.Run` passes the process environment to the command unchanged (`internal/verify/verify.go:116,168,195`). | No cheap in-between run exists. |
| F3 | Exists | The agent calls `fugaro verify test` itself; the runner calls `verifyOnce` for its own steps (`internal/runner/gate.go:475`, `digest.go:105`, `reports_commit.go:148`). | The split is made where `verify` runs, so both callers get it. |
| F4 | Gap | `docs/ci-affected-tests` is CI only (11 of 12 done); no document names in-run staging. | New folder. |
| F5 | Cause | A documents-only change still reaches 14 of the tree's 167 packages, `internal/cli` among them, because tests pin the docs (`fugaro.yaml` comment). | A README typo compiles `internal/cli`. |
| F6 | Cause | The command runs two `internal/cli` invocations at once, and the 2026-11-28 probe (run `20261128-194533-38ff`) ran out of memory in the 8Gi job even on one compile. | The peak is a task here (D3502). |
| F7 | Cause | Added 2026-12-13. The final verify runs even when the commit's passing records already cover the whole change: run `20261213-110422-f51b` (#5416) passed the whole change on 4c63 (verifies 1 and 2, a failure re-run), then everything since 4c63 on 5e4f (verify 6), and its final verify ran the same 40,645 tests on 5e4f again, 31 minutes (`latestVerifiedTest`, `internal/runner/outcome.go:28`, refuses every `since` record). `verify.Record` keeps the base only in its `selection` words. | A run whose change reaches most of the tree pays the full suite twice (D3503). |
| F8 | Gap | Added 2026-12-13. A re-run record copies the earlier record's `tests` (`internal/verify/verify.go`, the `default:` case, so it stands for the selection it completes), and the pull request's verify table (`internal/runner/report.go:248`) prints that count with no re-run mark: run f51b's 3-second re-run of one test reads "40644 tests". | The table says a re-run ran the whole suite (D3504). |
| F9 | Cause | Added 2026-12-13. A `[build failed]` ID re-runs as a rebuild of the whole package (`scripts/verify-rerun.sh`) in the same memory that killed it: in run f51b the build cache the first verify wrote had grown to 3.7 GiB in the job's in-memory disk, both re-runs of `internal/cli` were killed again, and only deleting the entries the job itself had written (the baked cache kept) let the compile through. The script keeps the whole cache because `go clean -cache` makes the compile heavier (its header). | A build-failure re-run repeats its own death (D3505). |

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D3500 | What are the in-between and end runs? | A stage's verify runs what changed since the last passing verify; the last one before the run decides its outcome runs today's selection against the base branch. Recommended, 2026-11-28. |
| D3501 | Where does the logic live? | The engine hands the command the commit to measure from and the scope as environment variables; each repository's `commands.test` decides what to run. No new config key. Recommended, 2026-11-28. |
| D3502 | Is the memory peak in scope? | Yes: cut the peak first (serialize or cap the compile, measure); raising the job's memory stays the owner's cost call (O1). Recommended, 2026-11-28. |
| D3503 | Must the final verify run when earlier records already cover the commit? (F7) | No. A commit is verified when a passing clean-tree test record on it chains back, base by base, to a record that measured the whole change against the base branch, every link with the same launch scope. The final verify runs only when no such chain exists, and says in one line which records it trusted. This amends D3500 and TV2. As safe as the selector itself, which every `since` verify already relies on. Alternatives: skip only an exact repeat on the same commit (would not have saved F7's run); keep it. **Owner, 2026-12-13** (the recommendation). Amended 2026-12-14 by D4181 of docs/fixes-after-0-41-0: TV6 moved there as T4. |
| D3504 | How does a re-run read in the verify table? (F8) | The row says what ran: "re-ran N of M", N the record's `retried`, M its `tests`; the record's fields keep their meaning. **Owner, 2026-12-13** (the recommendation). |
| D3505 | What does a `[build failed]` re-run do first? (F9) | It deletes the build-cache entries this job wrote and keeps the baked cache, then rebuilds; never `go clean -cache`. **Owner, 2026-12-13** (the recommendation). |

## Open items

- O1. Job memory (8Gi to 16Gi) if cutting the peak is not enough: owner's cost call.

## UNVERIFIED

- U1. Where the ready decision reads the test records (`internal/runner/outcome.go`, `prflow.go`): TV2 starts by reading it, and the plan changes if a scope-`since` record can already satisfy it.
- U2. How far serializing the two `internal/cli` invocations lowers the peak: only a job can measure it (TV4).
