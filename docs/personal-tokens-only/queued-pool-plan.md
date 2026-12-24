# Queued runs on the approver's pool: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:test-driven-development. One task, one run.

**Goal:** A run the resident orchestrator starts uses the pool of whoever approved its item.

**Spec:** [spec.md](spec.md), amended by [reconciliation.md](reconciliation.md), which wins. Builds on #6664.

**Status:** nothing here is approved or implemented.

## Design

1. After an approval lands, the CLI calls `POST /v1/pool/consent` with `{slug, item, spec_digest, approved_at}`.
2. The service records it under the person it verified, at `creds/queue_consents/<slug>/<item>`, with its own expiry.
3. The orchestrator's grant sends `queued: {item, spec_digest, approved_at}`.
4. The service grants only from its record: slug, digest and approval match, not expired, under 10 runs, counted by compare-and-set. The slip's owner and launcher are the approver.
5. Pool resolution, `pool_required` and `no_pool` are then as for that person's own launch. No usable record answers `no_consent`.

## Global constraints

- No new setting, flag, prompt, rules change or operator step beyond `fugaro update`.
- Consent lasts 7 days and 10 runs.
- A resume sends no `queued`.
- One audit line per refusal; no credential value anywhere. Refusals are one line, about 140 characters.
- Targeted tests only. Every task gets an independent security review.

## Tasks

### C1: shared shapes
- Files: `internal/credsvc/queueconsent_wire.go` and its test, `slip.go`.
- Produces: `PoolConsentPath = "/v1/pool/consent"`; `PoolConsentRequest{Slug, Item, SpecDigest string; ApprovedAt time.Time}`; `PoolConsentResponse{ExpiresAt time.Time}`; `QueuedRef{Item, SpecDigest string; ApprovedAt time.Time}`; `SlipGrantRequest.Queued *QueuedRef` (`queued,omitempty`, refused until Q2); `ErrorNoConsent = "no_consent"`; `consentTTL = 7*24h`; `consentMaxRuns = 10`; interface `queueConsents{Record(ctx, slug string, c queueConsent) error; Take(ctx, slug string, q QueuedRef, run string, now time.Time) (queueConsent, error)}`; `queueConsent{Item, SpecDigest string; ApprovedAt, ExpiresAt time.Time; Principal routing.Principal; Sub, Account string; Runs []string}`.
- Acceptance: shapes round-trip; a grant with `queued` is refused with one audit line.
- Verify: `go test ./internal/credsvc/ -run 'QueueConsent|Grant' -count=1`

### Q1: the consent route and store
- Needs: C1. Files: `internal/credsvc/queueconsent_route.go`, `queueconsent_store.go`, their test, `server.go`.
- Do: person callers only; hold item and digest to their grammar; `Take` counts a run once and refuses expired, mismatched or an 11th run.
- Acceptance: run, build, review, verifier, orchestrator and service-account callers refused, one audit line each.
- Verify: `go test ./internal/credsvc/ -run QueueConsent -count=1`

### Q2: the orchestrator's grant from a consent
- Needs: C1. Files: `internal/credsvc/slip.go`, `audit.go`, `queueconsent_grant.go`, its test.
- Do: orchestrator class only: `Take`, then grant as the recorded person (credential names held to their `Sub`, pool resolution and `pool_required` as for them). Check they are still on the roster; if that cannot be checked, say so in the pull request and stop.
- Acceptance: granted from a fake store with the approver as launcher; `no_consent` and `no_pool` write no slip; other classes refused.
- Verify: `go test ./internal/credsvc/ -run 'Queued|Grant' -count=1`

### Q3: approving records consent
- Needs: C1. Files: `internal/cli/orchestrator_consent.go` and its test, `orchestrator_patch.go`, `run.go` (the hand launch of a plan task).
- Do: after the write, one call per approved item when the table names `launcher-pool` and the caller is a person; a failure warns once and the approval stands.
- Acceptance: `work_item_approve`, `plan_approve` and a plan-task launch each record; a failed call leaves the approval; no such chain, no call.
- Verify: `go test ./internal/cli/ -run 'Consent|OrchestratorPatch' -count=1`

### Q4: the orchestrator asks for the approver's pool
- Needs: C1, Q3 (shares `run.go`). Files: `internal/cli/run.go`, `orchestrator_launcher.go`, `run_queued_slip_test.go`.
- Do: an orchestrator launch of an approved item sends `queued` through `launchSlipEnv`; with no checkout, slip names and models come from `serviceReadRepoConfigAtRef`. `no_consent` where `requiresPool` is false starts as today; where true it refuses with the service's line. An older service's refusal of `queued` is read as for `pool_required`.
- Acceptance: the grant carries the item's digest and approval; a follow-up does too; a resume does not; no queued refusal tells the reader to run from a checkout.
- Verify: `go test ./internal/cli/ -run 'Queued|Resident|Slip|PoolRequired' -count=1`

### I1: integration
- Needs: Q1, Q2, Q3, Q4. File: `internal/cli/queued_pool_end_to_end_test.go`.
- Acceptance: against the real service handler over fakes: approve, queued launch served from the approver's pool; 11th run, edited item and expiry refused.
- Verify: `go test ./internal/cli/ -run QueuedPoolEndToEnd -count=1`

### Q5: documents
- Needs: Q1, Q2, Q4. Files: `SECURITY.md`, `website/content/security.md` (generated), the next release notes, `scripts/live-checks/check-881-chain-falls-through{,_test}.sh`.
- Do: who pays, the 7-day and 10-run limits, tension T2; drop "D3180 refuses such a chain".
- Verify: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && bash scripts/live-checks/check-881-chain-falls-through_test.sh`, and `npm run check` in `website/`

An owner-run live check of one queued run on a person's pool is proposed, not numbered.

## Levels and shared files

| Level | Tasks |
| --- | --- |
| 1 | C1 |
| 2 | Q1, Q2, Q3 |
| 3 | Q4 |
| 4 | I1, Q5 |

Critical path: C1, Q3, Q4, I1. Shared files, writers in order: `slip.go` C1, Q2; `run.go` Q3, Q4.

## Contract-first

The pass is on. C1 holds the shapes, so Q3 waits on neither route nor grant and Q4 not on the grant; I1 joins them. C1 is an ordinary task in the graph: its providers compile against its types and C1 and Q2 both write `slip.go`, which a contract node does not allow.

## Considered and declined

- A standing per-person consent (D5043). A per-item opt-in flag (D5044).
