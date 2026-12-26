# Personal Tokens Only Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Allow a routing chain of `launcher-pool` alone, and refuse a launch whose launcher has no pool.

**Architecture:** Drop the D3180 table check. The CLI marks the slip grant `pool_required` when a model of the run can only go out on the launcher's pool; the credentials service refuses the grant when no pool resolves; the CLI never starts such a run without a slip.

**Tech Stack:** Go (`internal/routing`, `internal/credsvc`, `internal/cli`).

**Spec:** [spec.md](spec.md)

## Global Constraints

- No new setting or flag, no migration, no operator step beyond `fugaro update`.
- Wire member `pool_required` (omitempty); error code `no_pool`.
- Service line, exactly: `you have no pool: add your token with fugaro accounts add, or check fugaro accounts pool ls and designate one`
- A resume (`Resumes != ""`) never sends `pool_required`: an older service's strict decode would refuse the resume.
- Every grant refusal writes exactly one audit line; no credential value in a line or an error.
- Refusals are one line, about 140 characters; no decision numbers in them.
- No command prompts. Targeted tests only, never the whole `internal/cli` package.
- Tasks 2 and 3 are security paths: independent review before merge.

## Review Focus

- A resume on a pool-only project: starts as today, no `pool_required` sent (Task 3).
- A review on a deployed review-only job, which never gets a slip: refused with that cause when a pool is required (Task 3).
- A repository the project's key does not admit, on `launcher-pool, anthropic`: requires a pool (Task 3).
- One model pool-only, another with a fallback: requires a pool (Task 3).
- A dangling designation while a sole personal pool exists: `no_pool`, never the sole pool (Task 2).

---

### Task 1: Table checks

**Files:**
- Modify: `internal/routing/checks.go` (`CodeLauncherPoolOnly`, `chainProblems`, `sourceProblem`), `internal/cli/routing.go` (file comment naming the rule)
- Test: `internal/routing/checks_test.go`, `internal/cli/routing_test.go`

**Interfaces:**
- Produces: `routing.Problems` accepts a Claude `launcher-pool`-only chain; `CodeLauncherPoolOnly` no longer exists.

- [ ] **Step 1: Write the failing tests.** Replace subtest `launcher_pool_only_chain` of `TestProblems` with:

```go
t.Run("launcher_pool_only_chain", func(t *testing.T) {
	only := []Source{{Kind: KindLauncherPool}}
	wantProblems(t, checksFixture(Table{{Match: "claude-*", Chain: only}}, "claude-sonnet-5-5"))
	// A person's pool holds Claude tokens.
	wantProblems(t, checksFixture(Table{{Match: "deepseek/*", Chain: only}}, "deepseek/deepseek-v4"), CodeNoReach)
})
```

In `TestRoutingSetRefusesWithTheFix`, replace the `deepseek/* launcher-pool` block with: `execute(t, "routing", "set", "claude-*", "launcher-pool")` returns no error and `routingTableOf` the saved file has `claude-*` with that one source.

- [ ] **Step 2:** `go test ./internal/routing/ ./internal/cli/ -run 'TestProblems|TestRoutingSet' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.** Delete the constant and its rule. In `sourceProblem`, `case KindLauncherPool`: when `len(in.Table[i].Chain) == 1 && !config.IsClaudeModel(served)`, answer `CodeNoReach`: `the launcher's pool holds Claude tokens, and %q is not a Claude model: add a source that serves it`.
- [ ] **Step 4:** Same command, then `go vet ./internal/routing/ ./internal/cli/`. Expected: PASS.
- [ ] **Step 5: Commit** `routing: allow a chain of launcher-pool alone (#6655)`

### Task 2: The grant refuses a launcher with no pool

**Files:**
- Modify: `internal/credsvc/slip.go` (`SlipGrantRequest`, grant handler after `grantResolvedPool`), `internal/credsvc/wire.go`, `internal/credsvc/audit.go` (the closed set that holds `ErrorMultiplePersonalPools`)
- Test: `internal/credsvc/slip_pin_test.go`, `internal/credsvc/audit_test.go`

**Interfaces:**
- Produces: `SlipGrantRequest.PoolRequired bool` (`json:"pool_required,omitempty"`); `credsvc.ErrorNoPool = "no_pool"`, answered with `StatusRequestRefused`.

- [ ] **Step 1: Write the failing tests**, built on the helpers of `slip_pin_test.go` and `slip_test.go`:
  - `TestGrantRefusesARequiredPoolThatIsMissing`: table of cases no pool, one empty personal pool, designation naming a missing pool beside a sole personal pool. Each: status `StatusRequestRefused`, `Error == ErrorNoPool`, the exact service line, one audit line with `ErrorNoPool`, `wantNoSlipWritten`.
  - `TestGrantAdmitsARequiredPool`: sole personal pool, `--pool` name, designation: a slip is written.
  - `TestAResumeIgnoresPoolRequired`: resume grant with `PoolRequired: true` answers as without it.
  - `audit_test.go`: add `{ErrorNoPool, "no_pool"}` to the vocabulary table.
- [ ] **Step 2:** `go test ./internal/credsvc/ -run 'PoolRequired|RequiredPool|Audit' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.** After `grantResolvedPool` succeeds, when `req.PoolRequired`: `designatedPool(ctx, caller.Principal, cmp.Or(req.NamedPool, resolved))`. `errTwoPersonalPools` goes to `refuseGrantPools`; another error is `StatusUnavailable` with `personalPoolStoreUnread`; `!found` refuses with `ErrorNoPool`. The resume branch already returns earlier.
- [ ] **Step 4:** `go test ./internal/credsvc/ -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `credsvc: refuse a slip that needs a pool the launcher does not have (#6655)`

### Task 3: The launch gate

**Files:**
- Modify: `internal/cli/run.go` (beside `chainNamesTheLaunchersPool`; `runSlipEnv`; its caller; `slipGrantOverService`)
- Test: `internal/cli/run_slip_test.go`, `internal/cli/run_pool_test.go`

**Interfaces:**
- Consumes: `SlipGrantRequest.PoolRequired`, `credsvc.ErrorNoPool`.
- Produces: `chainRequiresPool(table routing.Table, models []string, repo string) bool`: true when some model's entry, filtered by `infra.ChainSourceServes`, is non-empty and all `launcher-pool`. No models: false.

- [ ] **Step 1: Write the failing tests:**
  - `TestChainRequiresPool`: pool-only → true; `launcher-pool, anthropic` admitted → false, not admitted → true; two models, one pool-only → true; no models → false.
  - `TestALaunchThatNeedsAPoolNeverStartsWithoutASlip` (rig `newSlipLaunchRig` with a pool-only table), one case each: grant answers `no_pool` (error is the service's line); grant error; `errSlipRouteAbsent` (error names `fugaro update`); unusable slip id; names unreadable; no credentials service URL; deployed review-only job. Each: the launch fails, nothing is executed, the claim is released.
  - `TestAResumeSendsNoPoolRequired`, and on a mixed table the request's `PoolRequired` is false and a grant error still only warns (`TestRunFallsBackWithoutSlipRoute` stays green).
  - In `TestTheGrantCallAsksTheGrantRoute`'s server shape: a `no_pool` answer comes back as an error carrying its `Message`.
- [ ] **Step 2:** `go test ./internal/cli/ -run 'ChainRequiresPool|NeedsAPool|NoPoolRequired|Slip|TheGrantCall' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - `slipGrantOverService`: `no_pool` returns `&noPoolError{e.Message}` (bounded with `oneLine`).
  - `runSlipEnv`: `required := spec.Resumes == "" && env.lc != nil && chainRequiresPool(env.lc.ModelRouting, launchRunModels(ctx, env, spec), spec.Repo)`; set `req.PoolRequired`. `noPoolError` is a `userErr` as it stands. Every other path that today returns `nil, nil` returns, when required, `userErr("this run can only use your own pool and got no slip: %s", cause)`; the absent-route cause is `the credentials service is older: run fugaro update`.
  - Caller: the `deployedReview` and no-URL paths refuse the same way when required, releasing the claim as the existing error path does.
- [ ] **Step 4:** Same command, then `-run 'Run.*Pool|Resume'`. Expected: PASS.
- [ ] **Step 5: Commit** `run: refuse a launch whose launcher has no pool (#6655)`

### Task 4: Documents

**Files:**
- Modify: `SECURITY.md` (personal-pool paragraph), `website/content/security.md` (generated), `plugin/skills/setup/reference/decisions.md` (`launcher-pool` row), `docs/model-credentials-routing/contract-pools.md` (the D3180 sentence about a pool-only chain), the next release's `docs/releases/` notes if that file exists

- [ ] **Step 1:** In `SECURITY.md`, after "A person with two pools and no designation is refused at launch with the fix." add: `A launch that only its own pool can serve is refused when the launcher has none, and never starts without a slip.`
- [ ] **Step 2:** Decisions row: append `alone in a chain, a launcher with no pool is refused at launch`. Contract: replace "A chain of only the launcher's pool, with no pool designated, is refused with the fix rather than served by nothing." with "A chain of only the launcher's pool is allowed; a launch with no pool is refused at the grant (docs/personal-tokens-only)."
- [ ] **Step 3:** `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`, and `npm run check` in `website/`. Expected: PASS.
- [ ] **Step 4: Commit** `docs: a chain of launcher-pool alone (#6655)`
