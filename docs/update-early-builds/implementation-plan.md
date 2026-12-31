# Early catalog builds: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use
> checkbox (`- [ ]`) syntax for tracking.

**Goal:** `fugaro update` submits its catalog image builds right after the base image is pinned and
collects them near its end, so they run beside the other steps.

**Architecture:** A new `catalog-submit` stage starts today's `rebuildCatalogEntry` in goroutines and
returns once each has submitted or given up. `catalog-images` waits for them and builds what is left.
The build's credential step rides out the credentials service's replacement.

**Tech stack:** Go, Cloud Build API v1. No new dependency.

**Spec:** [design.md](design.md)

## Global constraints

- One pull request, closing #7542, on `docs/7542-early-image-builds` (it holds the design).
- At most four builds at once (`catalogRebuildAtOnce`).
- The credential step retries for at most 10 minutes.
- No prompt. A warning or error line is at most 140 characters.
- After `catalog-submit` returns, its goroutines never read `initEngine.lc` and never write to the
  run's reporter: later stages use both. `catalog-images` prints their lines.
- Comments say why. New test files carry `//fugaro:labels update`.
- Run named tests, never the whole of `internal/cli`.

## Review focus

1. The kill switch is on during a build: refused at once, never retried (Task 1).
2. Another update holds an entry's lease: `catalog-submit` does not block on it (Task 2).
3. More than four stale entries: each is built exactly once (Task 2).
4. A build already failed by the time it is collected: reported once, not built again (Task 2).
5. The operator may not cancel a build: one warning, and the update's own error is kept (Task 3).

---

### Task 1: the credential step rides out the service's replacement

**Files:**
- Modify: `internal/credsvc/buildtoken.go:495`, `internal/cli/gitcred_build.go`,
  `internal/cli/gitcred.go:136`
- Test: `internal/cli/gitcred_build_test.go`

**Interfaces:**
- Produces: `credsvc.BuildPolicyUnread` (string constant), the exact sentence line 495 sends today.
  Deployed services already send it, so it must not change; its comment says so.
- Produces: `mintRetrying(ctx context.Context, c buildtoken.Client, req buildtoken.Request, w io.Writer) (buildtoken.Response, error)`
  and `var buildTokenRetryFor, buildTokenRetryEvery = 10 * time.Minute, 10 * time.Second`.

- [ ] **Step 1: Write the failing tests**, each with a fake service and both variables shrunk:
  - `TestBuildCredentialWaitsOutThePolicy`: two 503 `state_unavailable` answers with
    `BuildPolicyUnread`, then a token. Assert the token, three requests, and one waiting line on `w`.
  - `TestBuildCredentialWaitsOutAnUnreachableService`: two transport errors, then a token.
  - `TestBuildCredentialGivesUp`: always `BuildPolicyUnread`. Assert the error holds that sentence.
  - `TestBuildCredentialNeverRetriesARefusal`: a table of the kill switch sentence (503
    `state_unavailable`), a bare 403 and a bare 503. Assert one request each.
  - `TestBuildPolicyUnreadIsPinned`: the constant equals `"the project's policy could not be read, so
    the entry's repositories could not be read"`.
- [ ] **Step 2:** `go test ./internal/cli/ -run 'TestBuildCredential|TestBuildPolicyUnread' -count=1`
  fails to compile.
- [ ] **Step 3: Implement.** `Mint` stays one call and returns an unexported retryable error type for
  the two cases; `mintRetrying` loops on it and stops on `ctx`. `gitcred.go:136` calls it with the
  command's stderr. Rewrite the "Nothing is retried" comment.
- [ ] **Step 4:** the same command passes, and so does
  `go test ./internal/cli/ -run 'TestTheBuildCall|TestTheSeam|GitCred' -count=1`.
- [ ] **Step 5: Commit** `image build: the credential step waits out a policy the service cannot read yet (#7542)`

### Task 2: submit early, collect at the end

**Files:**
- Create: `internal/cli/update_catalog_submit.go`, `internal/cli/update_catalog_submit_test.go`
- Modify: `internal/initflow/stage.go` (constant, `order`, `displayNames`),
  `internal/initflow/groups.go`, `internal/initflow/loop_test.go:259`,
  `internal/cli/init_stages.go`, `internal/cli/init_images_catalog.go`,
  `internal/cli/setup_refusals_test.go`, `internal/cli/testdata/setup_events.golden.ndjson`,
  `console/test/support/newOpAnswers.ts`, `docs/design/update-in-flight.md`

**Interfaces:**
- Produces: `initflow.CatalogSubmit = "catalog-submit"`, needing `Images`, ordered between `Images`
  and `Installation2`, displayed as "Starting the catalog image builds", in `GroupImages`.
- Produces: `newCatalogSubmitStage(e *initEngine) *catalogSubmitStage`.
- Produces: `initEngine.early []*earlyBuild`, with
  `type earlyBuild struct { se catalogStaleEntry; id string; res catalogBuildResult; took time.Duration; done chan struct{} }`.
  `id` is set before `catalog-submit` returns; `res` and `took` are read only after `done` closes.
- `rebuildCatalogEntry` gains an early mode that returns `errLeftToCollect` when another machine
  holds the lease, instead of waiting for it.

- [ ] **Step 1: Write the failing tests.** They use `catalogStaleRig` or `newCatalogLeaseRig`, and a
  `catalogRebuild` that calls `o.submitted` and then blocks on a channel.
  - `TestUpdateRunsItsStepsBesideTheBuild`: `laterStepRan(r)` turns true while the build is blocked;
    `update` has not returned; after release it exits 0, with one build and
    `rebuilt 1 catalog image(s) FROM this release's base image: server`.
  - `TestEarlyBuildFailureFailsOnlyTheCatalogStep`: the build fails after submitting. Assert one
    call, a non-zero exit, and that `VersionStamp`, `Lift` and `Checkout` ran.
  - `TestEarlySubmitFailureIsBuiltAtTheEnd`: the first call fails before `o.submitted`, the second
    succeeds. Assert exit 0 and two calls.
  - `TestCatalogSubmitLeavesToTheEnd`: a table of a custom base, no `credentials_service.url`, a
    recreated registry with a run in flight, and a lease held elsewhere. Assert `early` is empty.
  - `TestCatalogSubmitTakesFour`: six stale entries give four early builds, six in all, none twice.
  - `TestPlanOnlySubmitsNothing`.
- [ ] **Step 2:** `go test ./internal/cli/ -run 'TestUpdateRunsItsSteps|TestEarly|TestCatalogSubmit|TestPlanOnlySubmits' -count=1`
  fails.
- [ ] **Step 3: Implement the stage.** `Check` answers `Skipped` when nothing qualifies. `Apply` runs
  `newMachineGuard`, then `staleCatalog(ctx, true)`, then `registryRecreation`, drops what the design
  leaves to the end, and starts at most four goroutines. It returns when each has an `id` or has
  ended. One that ended without an `id` is dropped from `early`.
- [ ] **Step 4: Implement the collect.** `catalogOutcome` waits for `early` and puts its results ahead
  of the ones it builds itself, never building an early entry again. `Check` and `Plan` answer `Todo`
  while `early` is not empty, even when no record is stale any more.
- [ ] **Step 5: Update the stage lists.** Regenerate the golden with
  `go test ./internal/cli/ -run SetupEvents -update-setup-events -count=1`, read its diff, and add
  the same line to `newOpAnswers.ts`. In `update-in-flight.md` add the stage's row and correct the
  `catalog-images` row. Correct every comment saying the rebuild must follow the credentials service.
- [ ] **Step 6: Run**
  `go test -race ./internal/cli/ -run 'Catalog|TestEarly|TestUpdateRuns|TestUpdateWaits|TestPlanOnly|TwoUpdaters|RefusalMatrix|SetupEvents|TestUpdateLeavesARunInFlightRunning' -count=1`,
  `go test ./internal/initflow/ -count=1`, `go test ./internal/cli/ -run Docs -count=1`, and in
  `console/` the unit tests that read `newOpAnswers.ts`. All pass, with no race.
- [ ] **Step 7: Commit** `update: the catalog images build beside the other steps (#7542)`

### Task 3: an update that stops before the policy cancels its builds

**Files:**
- Modify: `internal/backend/gcp/build.go`, `internal/cli/init_repo_engine.go:1026` (`cloudBuilder`),
  `internal/cli/init_stages.go:876`, `internal/cli/update_catalog_submit.go`,
  `internal/cli/init_review_test.go` (`fakeBuilder`)
- Test: `internal/backend/gcp/build_test.go`, `internal/cli/update_catalog_submit_test.go`

**Interfaces:**
- Consumes: `initEngine.early`.
- Produces: `(*gcp.Builder).Cancel(ctx context.Context, id string) error`, also on `cloudBuilder`. It
  validates the ID as `Status` does.
- Produces: `(e *initEngine) settleEarlyBuilds(ctx context.Context, res *initflow.Result)`, called
  after `runStages` returns, on success and on error.

- [ ] **Step 1: Write the failing tests**
  - `TestBuilderCancel`: posts to `.../builds/<id>:cancel`; refuses `"../x"`.
  - `TestStopBeforeThePolicyCancelsTheBuilds`: the rules stage fails. Assert the build's ID was
    cancelled and its lease is gone.
  - `TestStopAfterThePolicyLeavesTheBuilds`: the credentials service stage fails. Assert no cancel,
    and that the lease still stands and names the build.
  - `TestInterruptBeforeThePolicyCancelsTheBuilds`: the run's context is cancelled. Assert the cancel
    call was still made.
  - `TestCancelRefusedWarnsOnce`: `Cancel` answers 403. Assert one warning of at most 140 characters,
    and the update's own error unchanged.
- [ ] **Step 2:** `go test ./internal/backend/gcp/ ./internal/cli/ -run 'TestBuilderCancel|TestStop|TestInterrupt|TestCancelRefused' -count=1`
  fails.
- [ ] **Step 3: Implement.** "Before the policy" means the `Policy` stage's result is none of `Done`,
  `Changed` and `Skipped`. Cancel on `context.WithoutCancel(ctx)` with a 30-second limit, then wait
  for the goroutines within that limit so each releases its lease. After the policy, return without
  waiting.
- [ ] **Step 4:** the same command passes with `-race`.
- [ ] **Step 5: Check the branch:** `go build ./... && gofmt -l . && go vet ./...` prints nothing;
  rerun Task 2's Step 6.
- [ ] **Step 6: Commit** `update: a stop before the policy cancels the image builds it started (#7542)`

## After the merge

Time the next real update that rebuilds an image and record it on #7542: the 13 to 15 minutes is an
estimate.
