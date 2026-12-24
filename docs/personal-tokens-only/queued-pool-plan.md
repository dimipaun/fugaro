# Queued runs on a pool-only project: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:test-driven-development. One task, one run.

**Goal:** `fugaro orchestrator run` starts queued work on a pool-only project, on its operator's pool.

**Spec:** [spec.md](spec.md), amended by [reconciliation.md](reconciliation.md), which wins. Builds on #6664.

**Status:** nothing here is approved or implemented.

## Global constraints

- No new setting, flag, prompt, wire member, route or operator step beyond `fugaro update`.
- Refusals are one line, about 140 characters.
- Targeted tests only. T1 and T2 touch `run.go`: independent security review.

## Tasks

### T1: a launch with no checkout reads the repository's file
- Files: `internal/cli/run.go`, `run_pool_required_test.go`.
- Do: where `cascadeRefConfig` finds no checkout, read through `launchDocumentAtTheRef`; a failed read answers nil, as now.
- Acceptance: with no checkout, a pool-only launch is granted a slip naming the file's credentials, and models come from the file; a failed read still refuses.
- Verify: `go test ./internal/cli/ -run 'PoolRequired|Slip|Resident' -count=1`

### T2: a pool refusal blocks the item, not the cycle
- Needs: T1 (shares `run.go`). Files: `internal/cli/run.go`, `orchestrator_launcher.go`, `orchestrator_followup.go`, `orchestrator_launcher_test.go`.
- Do: give `noSlipRefusal` a type; the daemon's launch answers `orchestrator.ItemRefused` for it, `noPoolError` and `multiplePoolsError`; a follow-up answers `followUpRefused`.
- Acceptance: a refused item is blocked with the refusal as its note, and the same cycle still carries the next item.
- Verify: `go test ./internal/cli/ -run 'Orchestrator.*(Pool|Refus)' -count=1`

### T3: documents
- Needs: T1, T2. Files: `SECURITY.md`, `website/content/security.md` (generated), the next release notes, `scripts/live-checks/check-881-chain-falls-through{,_test}.sh`.
- Do: the orchestrator's operator pays for queued runs; a resident re-issue can start with no slip and fails at its first model call; drop "D3180 refuses such a chain".
- Verify: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && bash scripts/live-checks/check-881-chain-falls-through_test.sh`, and `npm run check` in `website/`

## Levels

| Level | Tasks |
| --- | --- |
| 1 | T1 |
| 2 | T2 |
| 3 | T3 |

A chain: T1 and T2 write one file. No interface to split, so no contract task.

## Considered and declined

- The approver pays, by a recorded consent (D5043–D5045, withdrawn).
- A pool for the resident service (F5).
