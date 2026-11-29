# T9 — the label route's purpose, gate and census — was already on `main`

**Nothing was implemented for this task: its deliverable was already on `main` when this run
started.** This note is the evidence, and — with the status lines it corrects in this folder's
two documents — the pull request's whole change. No Go file, no test and no golden was touched.

## Where it landed

`fb6c72a1`, *credsvc: the label route's purpose, gate and census (#2810)* — merged 2026-11-15,
an ancestor of this branch's base `8155e68`, and the commit line `### T9` names under
**Commit** with the pull request's own number appended and nothing else changed. Its diff is
the task.

`efd55463`, *credsvc: the label route (#2841)*, is T3 and filled the handler behind the same
gate in the commit after — which T9's own clause provides for ("a default refusal behind the
gate, in `internal/credsvc/labelroute.go`, until T3 fills it"). The rest of the plan is on
`main` too (`95f7514f` is T7, `31815f08` is CK and its Check 640), so the task was picked up
because of what this folder's own status lines still claimed, not because anything was left.
That is what the two amendments below answer.

The task looked open because `docs/forge-labels/README.md` and
`docs/forge-labels/implementation-plan.md` both open with "**Status: plan only; nothing is
implemented yet**" — a snapshot of 2026-11-15 that no later task moved — while `docs/status.md`
already counts this spec as having nothing left ("owner Check 640 passed on 2026-11-22 (U1 and
U3 answered YES; #3649 is closed) — nothing of the plan is left").

## The task, clause by clause

| T9's clause | state on `main` |
|---|---|
| a purpose `label` valid in the audit vocabulary | `PurposeLabel = "label"` — `internal/credsvc/audit.go:281`; named by `ValidPurpose` (`:485`, case `:488`), the tier rule `credentialWithoutTier` (`:519`, `:524`), `callerWithoutJobPurpose` (`:558`, `:562`) and `repositoryOnlyPurpose` (`:626`, `:628`) |
| the `routeAct` oracle | `internal/credsvc/server.go:126` — `case LabelPath: return PurposeLabel, config.GitHubAppKeySecret` |
| `internal/credsvc` owns the path constant `/v1/github/labels` | `const LabelPath = "/v1/github/labels"` — `internal/credsvc/labelroute.go:91`. The client's own mirror is `internal/creds/labelroute.go:41`, and the two are held together by `TestLabelRoutePathMatchesClient` (`internal/credsvc/labelroute_test.go`) |
| served, with the caller-class gate final | the method+path gate admits it (`server.go:297`), `ServeHTTP` answers it ahead of the shared parse (`server.go:1371`) into `labelRoute` (`labelroute.go:549`), which reads the class first and on its own token — `cfg.Auth.VerifyOrchestrator` (`:556`, `internal/credsvc/auth.go:1517`) — before anything of the call is read |
| only the orchestrator class passes, every other class is refused | the `labels` row of `TestRouteCallerClassMatrix` (`internal/credsvc/callerclass_test.go:466`) against the verdicts for job, review, verifier, person, coordinator and launcher — `:210`, `:218`, `:226`, `:234`, `:250`, `:266` for the service's audience and `:303`, `:311`, `:319`, `:327`, `:335`, `:350` for gcloud's, all `{StatusUnverified, ErrorUnverifiedJobIdentity}` |
| one audit line per call, served or refused | `TestAuditPurposeLabel` (`internal/credsvc/audit_answer_test.go:938`): the call the gate admits writes exactly one line, in the shape the route's caller gives it, and a job's token — refused before anything was verified — writes none |
| the route sits in the caller-class matrix | the row above; the matrix looks every cell up and fails on a missing verdict (`callerclass_test.go:497`) |
| the census pins that name served routes are updated | the 404 sentence names the path (`server.go:1296`); `TestServedRoutesCensus` (`internal/credsvc/slip_test.go:1402`, row `:1417`) holds that sentence and the served list to each other; `TestServedRoutesAreExactly` (`:1286`, served `:1300`, the near misses `:1344`-`:1346`) holds the near misses off it |
| the refusing default behind the gate | written by T9 and superseded by T3's filled handler; both are on `main`. A refusal behind the gate still exists for a call the reader cannot place (`labelroute.go:473`) and for a host with no labels at all (`ErrLabelUnsupported`, `:165`) |

## Evidence, run on this branch's base `8155e68`

- **The plan's own command is green.** `go test ./internal/credsvc/ -run
  'TestRouteCallerClassMatrix|TestAuditPurposeLabel|TestServedRoutesCensus' -count=1` →
  `ok github.com/dimipaun/fugaro/internal/credsvc 0.550s`.
- **The whole service package is green**, not only the three tests: `go test ./internal/credsvc/
  ./internal/creds/ -count=1` → `ok 16.762s` and `ok 3.035s`.
- **The census is load-bearing, not vacuous.** Dropping `+LabelPath+` from the 404 sentence in
  `server.go:1296` fails `TestServedRoutesCensus` on the sentence/census comparison — a route
  served without being named in the sentence, which is the half the pin exists for. The
  mutation was run and reverted (`git status` clean).
- **The six files the task names** — `internal/credsvc/labelroute.go`, `audit.go`, `server.go`,
  `callerclass_test.go`, `audit_answer_test.go`, `slip_test.go` — are the ones `fb6c72a1`
  touched, and T9 is the plan's only writer of `server.go`, `audit.go` and the census pins.
- **The step that fails is over its own bound, not wrong.** This change reaches 14 packages
  (`go run ./scripts/ci-affected --base origin/main`), `./internal/cli` among them, so the
  step still starts both halves of it. `fugaro verify test` reports one failure,
  `internal/cli.TestWriterConformanceTheOwnerWritesTheKey`, and that is the test in flight
  when the half hits its own `-timeout 20m` at 1200 s — a goroutine dump, not an assertion.
  Run alone on an idle container with the bound raised (`go test ./internal/cli/ -run
  '^Test[^U]' -count=1 -timeout 35m`) the same half is **green in 1210.6 s**: 10.6 s past the
  bound, and no test of it fails. The bound is the whole of the failure, it is the
  repository's own, and it is the owner's to move — `docs/test-time/measurement.md` is where
  that decision lives.

## Which statements this makes stale

Each is a dated snapshot of its own day, and only the status lines — the ones a reader decides
on, and the reason this task was dispatched again — are amended here. The rest are listed
rather than rewritten.

- `docs/forge-labels/README.md` (line 3) and `docs/forge-labels/implementation-plan.md` (line
  3): "plan only; nothing is implemented yet". *Amended in this pull request*, keeping the line
  as first written below the current one, as this repository's folders do.
- `docs/forge-labels/README.md`, the closing "**Waits on something external:**" line: it still
  says the daemon's identity to the service is "not built" and blocks T7's live path and Check
  640. *Amended in this pull request*, the line as first written kept below it.
- `docs/forge-labels/reconciliation.md` (line 3): "Checked against `origin/main` at
  `f70f520cc` on 2026-11-15". Left as written: it says what it is, and its own rows already
  carry the 2026-11-18 amendment for the prerequisite (F19, O2) and the amendment on the
  orchestrator's forge writes. `docs/forge-labels/README.md`'s file table and the plan's
  **After-deploy steps** carry the same dated framing and are left alone.
- `docs/status.md` is not touched: it already counts this spec done, and a task's own pull
  request does not move its row.

## What this run did not do

- **No red step.** T9's red step ("the matrix names a route that is not served") cannot be
  made red: the route is served. The red step is unrun rather than faked.
- **No Go file, no test and no golden.** The change is this note and two status lines, so the
  security review the task's tier calls for has nothing to review in it; the code it records
  is T9's and T3's, reviewed when they landed.
- **No `fugaro verify test` on this tree that goes green.** It fails in this container, and not
  on anything T9's acceptance names: `internal/cli`'s `^Test[^U]` half is cut off by this
  repository's own `-timeout 20m` at 1200 s, and on a cold build cache the cgroup's OOM killer
  takes its compile first. The half is green the moment the bound is raised — see the two
  bullets above. `fugaro verify test --rerun-failed` is not available either (this repository
  configures no `commands.rerun_failed`), and a rerun would not change a deterministic cap.
  The step's size is the owner's decision and no change here touches it.
- **No live cloud action, no network, no credentials.** Every command cited above is a hermetic
  package test, and Check 640 — the live proof — was run by the owner, not here.
