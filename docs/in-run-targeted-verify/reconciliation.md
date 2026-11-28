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

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D3500 | What are the in-between and end runs? | A stage's verify runs what changed since the last passing verify; the last one before the run decides its outcome runs today's selection against the base branch. Recommended, 2026-11-28. |
| D3501 | Where does the logic live? | The engine hands the command the commit to measure from and the scope as environment variables; each repository's `commands.test` decides what to run. No new config key. Recommended, 2026-11-28. |
| D3502 | Is the memory peak in scope? | Yes: cut the peak first (serialize or cap the compile, measure); raising the job's memory stays the owner's cost call (O1). Recommended, 2026-11-28. |

## Open items

- O1. Job memory (8Gi to 16Gi) if cutting the peak is not enough: owner's cost call.

## UNVERIFIED

- U1. Where the ready decision reads the test records (`internal/runner/outcome.go`, `prflow.go`): TV2 starts by reading it, and the plan changes if a scope-`since` record can already satisfy it.
- U2. How far serializing the two `internal/cli` invocations lowers the peak: only a job can measure it (TV4).
