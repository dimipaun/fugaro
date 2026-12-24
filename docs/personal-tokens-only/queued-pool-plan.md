# Queued runs on a pool-only project: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:test-driven-development. One task, one run.

**Goal:** `fugaro orchestrator run` starts queued work on a pool-only project, on its operator's pool.

**Spec:** [spec.md](spec.md), amended by [reconciliation.md](reconciliation.md), which wins. Builds on #6664.

**Status:** nothing here is approved or implemented.

## Global constraints

- No new setting, flag, prompt, wire member, route or operator step beyond `fugaro update`.
- No item is blocked for a slip or pool refusal.
- Refusals are one line, about 140 characters.
- Targeted tests only. T1–T3 are security paths: independent review.

## Tasks

### T1: a slip or pool refusal holds, and the cycle goes on
- Files: `internal/cli/run.go`, `orchestrator_launcher.go`, `orchestrator_launcher_refusal_test.go`, `internal/orchestrator/unreadable.go`, `tick.go`, `carry_item_error_test.go`.
- Do: give `noSlipRefusal` a type; the daemon's launch hands it, `noPoolError` and `multiplePoolsError` to `carry` as a hold shaped like `RepoUnavailable`; the cycle report and `orchestrator health` name the cause.
- Acceptance: the held item stays approved, the same cycle carries the next one, and it starts on a later tick once the pool exists.
- Verify: `go test ./internal/cli/ -run 'TestLauncherMarksWhatTheItemSays|LauncherHoldsPool' -count=1 && go test ./internal/orchestrator/ -run 'CarryItemError|HeldPool' -count=1`

### T2: a launch with no checkout names its slip's credentials
- Needs: T1 (alone it would refuse an operator with two pools, ending the cycle). Files: `internal/cli/run.go`, `run_pool_required_test.go`.
- Do: in `slipCredentialNames` only, where `cascadeRefConfig` finds no checkout, read with `readRepoConfigAtRef` and resolve with `runner.ResolveConfig` over `spec.ProjectLayer`, as `projectJobAgentAuth` does. No other reader changes.
- Acceptance: a slip is asked for, naming what the installation's config resolves; a file that writes an access or a model changes neither; a failed read answers as now.
- Verify: `go test ./internal/cli/ -run 'PoolRequired|ASlip|TestEveryReaderDropsLiftedKeys' -count=1`

### T3: a daemon's resume presents the daemon's identity
- Needs: T2 (shares `run.go`). Files: `internal/cli/run.go`, `run_slip_test.go`.
- Do: on a resume's grant, present `env.identity` when set.
- Acceptance: the daemon resumes another person's pause and is granted; a hand `fugaro resume` is unchanged. Prove the refusal with a test before the fix.
- Verify: `go test ./internal/cli/ -run 'Resume|TheGrantCall' -count=1`

### T4: documents
- Needs: T1–T3. Files: `SECURITY.md`, `website/content/security.md` (generated), the next release notes, `docs/gcp-live-checklist.md`, `scripts/live-checks/check-881-chain-falls-through{,_test}.sh`.
- Do: the orchestrator's operator pays for queued runs, mixed chains included; a resident re-issue can start with no slip and fails at its first model call; drop "D3180 refuses such a chain".
- Verify: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && bash scripts/live-checks/check-881-chain-falls-through_test.sh`, and `npm run check` in `website/`

## Levels

| Level | Tasks |
| --- | --- |
| 1 | T1 |
| 2 | T2 |
| 3 | T3 |
| 4 | T4 |

A chain: T1–T3 write `run.go`. No interface to split, so no contract task.

## Considered and declined

- The approver pays, by a recorded consent (D5043–D5045, withdrawn).
- Blocking the item (D5047). A pool for the resident service (F6).
