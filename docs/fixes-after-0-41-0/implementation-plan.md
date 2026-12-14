# Implementation plan: fixes after 0.41.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4180: five independent modules, one plan.
- D4181: the runner serves the agent's verify (T3), and the final verify reuses a runner-held chain (T4 and T9, building on in-run-targeted-verify's TV6).
- D4184 (after review): the agent's fence is frozen while a served verify runs (T10). An unfenced stage gets no served verify.
- D4185 (after review, amended in round 3): TV6 (run 5538) finishes as approved. T4 is stacked on TV6's branch and merges right after it, in the same release. T9 builds on both.
- D4182: watch stays read-only.
- D4183: every fenced child and the fence's services run as the run user.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels` (`docs/test-labels/map.json` opts the package in).
- A test name the plan gives that is not in the code today is a new test.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`, and an `httptest` server for the person proxy. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`. **Ask first:** a change to a wire field's meaning. **Never:** a `.github/workflows` edit, a live cloud call by an agent, or a change to which records readiness counts beyond T9's rule.
- Rigor is `pro`. The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- Readiness still counts only records the runner made in its own process (D3980). T3 adds a way for the runner to make them. It never reads an agent-written file as one.
- The fence still isolates everything it isolates today. T7 only drops privilege inside it.
- Watch writes nothing (D4182).

## Slices and tasks

### Slice A: `run-title`

#### T1: a title from a brief drops the `# Task:` marker
- Acceptance:
  - `task.Spec.TitleLine` returns the prompt's first line with a leading `# Task:` and the spaces after it removed, when `Title` is empty. A stored `Title` is returned as given (F2).
  - A brief whose first line is `# Task:` alone yields `""`, and `createTask` refuses it with its existing sentence.
  - `chainTitle` (`internal/cli/followup.go`) no longer strips the marker itself.
  - `runs ls --json`, watch's row and the runner's fallback pull-request title of a run launched with `--task-file` and no `--title` read the text after the marker. A summary written before the fix keeps its stored title (F2).
- Files: `internal/task/task.go`, `internal/task/title_test.go`, `internal/cli/followup.go`, `internal/cli/run_title_test.go`.
- Tests: `TestTitleLineDropsTheTaskMarker`, `TestTitleLineKeepsAStoredTitle`, `TestTitleLineOfABareMarkerIsEmpty`, and `TestRunTitleFromBriefHasNoMarker` (end to end through `createTask`). The existing `TestFollowUpInheritsTheBriefLineOfTheRunItContinues` keeps passing.
- Command: `go test ./internal/task/ ./internal/cli/ -run 'TestTitleLine|TestRunTitleFromBrief|TestFollowUpInherits' -count=1`
- Red step: `TestTitleLineDropsTheTaskMarker` fails on main with `# Task: …`.
- Depends on: none.
- Commit: `fix(task): a title taken from a brief drops the # Task: marker`
- Reviewer tier: light.

### Slice B: `settings-list`

#### T2: a plain value on a string-list key is refused before the edit
- Acceptance:
  - `fugaro settings set <key> <value>` on a key `settingsHintListKeys` holds (by the row's registry key, so `workflows.web.needs` counts) is refused before the file is read, with `--dry-run` too: `<key> is a list: use --add <value> or --remove <value>`, where `<key>` is the spelling the person typed (F4).
  - No file is touched. `--add` and `--remove` work as before.
- Files: `internal/cli/settings_set.go`, `internal/cli/settings_set_test.go`.
- Tests: `TestSettingsSetRefusesAPlainValueOnAListKey` (over every key in the table, each with a file whose bytes are compared before and after), `TestSettingsSetDryRunRefusesAPlainValueOnAListKey`.
- Command: `go test ./internal/cli/ -run 'TestSettingsSet.*ListKey|TestSettingsAddHintListKeys' -count=1`
- Red step: `TestSettingsSetRefusesAPlainValueOnAListKey` fails on main with "would not read back after the edit".
- Depends on: none.
- Commit: `fix(settings): name --add when a list key is given a plain value`
- Reviewer tier: light.

### Slice C: `verify-reuse`

#### T4: verify records carry their base, and the runner's verifies take it from runner-held records
- Acceptance:
  - A `since` verify with no earlier passing record is handed the base that bootstrap froze (`Settings.BaseSHA`) in `FUGARO_VERIFY_BASE`, not `""` (F7).
  - `verify.Record`'s `base_sha` (added by TV6) is the commit `FUGARO_VERIFY_BASE` named, except on a `--rerun-failed` re-run, which carries its previous record's `base_sha`. A between-rounds `failed`-scope record keeps the commit `FUGARO_VERIFY_BASE` named. Every test record from now on carries it, sharded ones included (`executeShards`).
  - `verify.Options` gains `Held []Record`. When `Options.Runner` is set, `lastPassingHead` (both paths) and `previousTest` read `Held`, even when it is empty, and never the record files (F19). `Prev` keeps its meaning and wins over `Held` for a rerun. The runner's own verifies (`gate.go`, `rebase.go`) pass `runnerVerifyRecords()`.
  - `schemas/result.schema.json` gains `base_sha` on the verify item (if TV6 did not add it) and `final_verify_reused` on the record (F8). `runstore.Record` gains `FinalVerifyReused int` with `json:"final_verify_reused,omitempty"`. Nothing sets it yet.
- Files: `internal/verify/verify.go`, `internal/verify/shards.go`, `internal/verify/verify_test.go`, `internal/runner/gate.go`, `internal/runner/rebase.go`, `internal/runstore/runstore.go`, `schemas/result.schema.json` (seven files; two of them a few lines).
- Interfaces: produces `Record.BaseSHA`, `Options.Held` and `runstore.Record.FinalVerifyReused`.
- Tests: `TestASinceVerifyWithNoEarlierPassGetsTheFrozenBase`, `TestARecordCarriesItsBase`, `TestAForgedRecordFileDoesNotSetTheBase` (with an empty `Held`), `TestAFailedScopeRecordKeepsItsOwnBase`, `TestARerunTakesItsPreviousRecordFromHeld`, `TestARerunCarriesItsPreviousBase`, `TestAShardedRecordCarriesItsBase`, and the schema tests (`go test ./schemas/`).
- Command: `go test ./internal/verify/ ./schemas/ -count=1 && go test ./internal/runner/ -run 'TestARunEndsWith|TestRecipeRebase|TestGate|TestLintAutofix' -count=1 -timeout 30m`
- Red step: `TestAForgedRecordFileDoesNotSetTheBase` fails on main: a forged file sets the base.
- Depends on: TV6 of in-run-targeted-verify (run 5538: it adds `base_sha` and writes `verify.go`). T4 is built on TV6's branch (stacked), and the two merge back to back into one release (D4185, amended after review). That task is outside this plan, so the graph does not show it.
- Commit: `feat(verify): a record carries its base, read from the runner's own records`
- Reviewer tier: security (it feeds the ready decision).

#### T3: the runner serves the agent's `fugaro verify`
- Acceptance:
  - The runner serves a unix socket in the state directory for the whole of every agent stage that runs fenced (`agentFence(stage) != nil` on an isolated run), and names it to the agent in an environment variable (F9). An unfenced stage gets no socket.
  - `fugaro verify build|test|lint` with that variable set sends only the kind, `--rerun-failed`, `--final` and `--shard` to the socket. It prints the command's output once the verify ends, then the record's summary, and exits as it does today. With no variable set, it runs in-process as today.
  - The runner refuses what the CLI refuses today (an unknown kind, `--shard` with `--final` or `--rerun-failed`, an unknown shard) with the same sentences. It runs `verify.Run` with its in-memory settings (`r.verifySettings`), `Held: runnerVerifyRecords()`, `childFence()` and `Runner: true`, bounded by the stage's context, `timeouts.verify` and the finalize reserve. It keeps the record with `final` false, even for `--final` (F9).
  - It freezes the agent's fence through T10 before it reads the head and whether the tree is clean, and resumes it only after the second read, on every path out, errors and cancellation included (D4184). A freeze that fails runs no verify, and the request gets one line saying so.
  - The runner reads the head and whether the tree is clean before and after the command. A record whose head or cleanliness changed is stored as unclean (F10).
  - Requests run one at a time. A request made while a served verify runs is refused, and the socket's variable is removed from the served command's environment.
  - At the end of a stage, the runner cancels an in-flight served verify and waits for it before it commits, runs the gate or runs the final verify.
- Files: `internal/verify/remote.go` (new: the request, the response and the client), `internal/runner/verifyserve.go` (new), `internal/runner/runner.go` (start and stop the server, set the variable, wait at stage end), `internal/cli/verify.go`, `internal/runner/verifyserve_test.go` (new), `internal/cli/verify_test.go`.
- Interfaces: consumes `Options.Held` (T4) and the freeze (T10). Calls `verify.Run` and `noteRunnerVerify(rec, false)` itself, not `verifyRecord` (F9), and wires T10's agent PID in `runner.go`.
- Tests: `TestServedVerifyIsARunnerRecord`, `TestServedVerifyFreezesBeforeItReads`, `TestServedVerifyResumesOnError`, `TestServedVerifyRunsNothingWhenTheFreezeFails`, `TestAnUnfencedStageGetsNoSocket`, `TestServedVerifyRefusesWhatTheCLIRefuses`, `TestServedVerifyRefusesANestedRequest`, `TestServedVerifyMarksATreeThatChanged`, `TestServedFinalDoesNotMarkTheFinalVerify`, `TestStageEndWaitsForAServedVerify`, `TestVerifyWithoutTheSocketRunsInProcess`.
- Command: `go test ./internal/runner/ ./internal/cli/ ./internal/verify/ -run 'TestServedVerify|TestServedFinal|TestStageEndWaits|TestVerifyWithoutTheSocket|TestAnUnfencedStage|^TestVerify' -count=1 -timeout 30m`
- Red step: `TestServedVerifyIsARunnerRecord` fails on main: no socket exists, and an agent-stage verify is absent from `runnerVerifyRecords`.
- Depends on: T4 (`Options.Held`), T10 (the freeze). Merges only after T9 (O2): served records must not feed TV6's chain before T9 hardens it. The tests use a fake freezer, so they run on every OS.
- Commit: `feat(runner): the runner runs and holds the agent's verify`
- Reviewer tier: security (it decides which records readiness counts).

#### T10: the runner can freeze the agent's fence
- Acceptance:
  - `procgroup.Run` reports the PID of the process it started (a callback or a field on `Cmd`), and `internal/agent` exposes it on its request (T3 wires it into the run). Nothing else in `procgroup` changes.
  - On Linux, `freezeFence(pid)` sends SIGSTOP to every descendant of `pid`, walked from `/proc`, repeating until every process found is in state `T` or `t`, with a bound after which it resumes what it stopped and fails. It returns a resume function that sends SIGCONT to the same set. Elsewhere it fails, so no verify is served.
  - It catches a `setsid` child, a child in a nested PID namespace, and a process forked during the walk.
- Files: `internal/procgroup/procgroup.go`, `internal/agent/agent.go`, `internal/runner/freeze_linux.go` (new), `internal/runner/freeze_other.go` (new), `internal/runner/freeze_linux_test.go` (new).
- Interfaces: produces `freezeFence(pid int) (resume func(), err error)` and the agent's PID.
- Tests: `TestFreezeStopsEveryDescendant`, `TestFreezeCatchesASetsidChild`, `TestFreezeCatchesANestedPIDNamespace`, `TestFreezeCatchesAForkDuringTheWalk`, `TestResumeContinuesWhatWasStopped`. They are Linux-only real-process tests that skip where the kernel refuses namespaces, as the fence's tests do.
- Command: `go test ./internal/runner/ -run 'TestFreeze|TestResumeContinues' -count=1 && go test ./internal/procgroup/ ./internal/agent/ -count=1` (on Linux; it compiles on macOS)
- Red step: `TestFreezeStopsEveryDescendant` does not compile on main (no `freezeFence`).
- Depends on: none.
- Commit: `feat(runner): freeze and resume every process of the agent's fence`
- Reviewer tier: security (D4184).

#### T9: TV6's chain rule is hardened, and the run names the verify it reused
- Acceptance:
  - TV6's chain in `latestVerifiedTest` ends only at a record whose `base_sha` is the frozen base, not at one with no `base_sha`. A record without `base_sha` breaks the chain, as does one whose `base_sha` is its own `head_sha`. The walk keeps a visited set. A `--rerun-failed` link keeps the chain, a `failed`-scope record is never a link, and an empty frozen base ends no chain (F7, F19).
  - Only records the runner holds are read (D3980).
  - `TestASinceRecordDoesNotMakeAPullRequestReady` matches the chain rule: TV6 rewrites it, or T9 does if TV6 left it (F20).
  - `finalVerify` runs nothing when the head is already verified by that rule. It sets `final_verify_reused` to the `n` of the record at the head of the chain, logs one line, and the verify table's final row reads `reused verify N` (F8). The run still counts as having made its final verify.
- Files: `internal/runner/outcome.go`, `internal/runner/gate.go`, `internal/runner/report.go`, `internal/runner/outcome_test.go`, `internal/runner/finalverify_test.go`, `internal/runner/report_verify_test.go`.
- Interfaces: consumes `Record.BaseSHA` and `runstore.Record.FinalVerifyReused` (T4).
- Tests: `TestTheReportedRunReusesItsSinceVerify` (the #5505 run as the fixture: one `since` record from the frozen base on the final head, no final verify), `TestAChainEndingAtAnotherBaseRunsTheFinalVerify`, `TestASelfBasedRecordBreaksTheChain`, `TestAReRunLinkKeepsTheChain`, `TestAFailedScopeRecordIsNeverALink`, `TestAnEmptyFrozenBaseEndsNoChain`, `TestAPickedRecordNeverVerifies`, `TestTheVerifyTableSaysWhichVerifyWasReused`. TV6's own chain tests keep passing.
- Command: `go test ./internal/runner/ -run 'TestTheReportedRun|TestAChain|TestARecordWithoutBaseSHA|TestASelfBasedRecord|TestAReRunLink|TestAPickedRecord|TestTheVerifyTableSays|TestAFailedScopeRecord|TestAnEmptyFrozenBase|TestARunEndsWith|TestASinceRecord|TestReport' -count=1 -timeout 30m`
- Red step: `TestAChainEndingAtAnotherBaseRunsTheFinalVerify` fails on TV6's code: a chain ending at a record with no `base_sha` is trusted.
- Depends on: T4 (the fields it reads and sets; `gate.go` is T4's in level 1 too). Also TV6 and TV7 of in-run-targeted-verify (runs 5538 and 2a92, which edit `outcome.go`, `gate.go` and `report.go`), outside the graph.
- Commit: `feat(runner): the final verify reuses a chain of passing verifies`
- Reviewer tier: security (the ready decision).

### Slice D: `watch-bitbucket`

#### T5: the PR-state cache reads Bitbucket pull requests
- Acceptance:
  - `PRStateOptions` gains `Bitbucket func(ctx, workspace, repo string, number int) (state, error)`. Nil means no Bitbucket lookup.
  - A URL of exactly `https://bitbucket.org/<ws>/<repo>/pull-requests/<n>` is looked up through it, with the cache, TTLs, backoff, concurrency bound and `Filter`, `MergeNow` and `PRRepo` behaviour a GitHub URL has (F12). Merged and closed drop the row. Any failure leaves it listed, with one note that holds nothing the lookup printed.
  - `prNumberOf` (`internal/watch/build.go`) reads the number from either form.
  - A GitHub URL is read as before.
- Files: `internal/watch/prstate.go`, `internal/watch/prstate_query.go`, `internal/watch/build.go`, `internal/watch/prstate_test.go`.
- Interfaces: produces `PRStateOptions.Bitbucket`.
- Tests: `TestPRStateDropsADeclinedBitbucketPR`, `TestPRStateDropsAMergedBitbucketPR`, `TestPRStateKeepsABitbucketPRWhenTheLookupFails`, `TestPRStateRefusesALookalikeBitbucketURL`, `TestPRNumberOfReadsBitbucket`.
- Command: `go test ./internal/watch/ -run 'TestPRState|TestPRNumberOf' -count=1`
- Red step: `TestPRStateDropsADeclinedBitbucketPR` fails on main: the row stays listed.
- Depends on: none.
- Commit: `feat(watch): read a Bitbucket pull request's state`
- Reviewer tier: standard.

#### T6: watch and plan status read Bitbucket through the person proxy
- Acceptance:
  - `fugaro watch` and `fugaro plan status` set `PRStateOptions.Bitbucket` to a read through `personProxyProvider` (`internal/cli/reviewverify.go`), mapping the provider's open, merged and closed. They set it only when the installation has a credentials-service URL. With none, Bitbucket rows stay listed, as today.
  - `watch --help` says the list drops a pull request that GitHub (through `gh`) or Bitbucket (through the credentials service) reports merged, closed or declined. `website/content/cli-reference.md` is regenerated (`go run ./ee/clidoc`), and `plugin/skills/working/reference/status.md` says the same in one sentence.
  - Nothing is written to a run record (D4182).
- Files: `internal/cli/watch.go`, `internal/cli/plan_status.go`, `internal/cli/watch_prstate_test.go`, `website/content/cli-reference.md`, `plugin/skills/working/reference/status.md`.
- Interfaces: consumes `PRStateOptions.Bitbucket` (T5).
- Tests: `TestWatchDropsADeclinedBitbucketPR` (an `httptest` person proxy), `TestWatchWithoutAServiceKeepsBitbucketRows`, then the Docs filter and the plugin tests.
- Command: `go test ./internal/cli/ -run 'TestWatchDrops|TestWatchWithoutAService|TestWatchPlain|TestWatchNeverExecutesGH|Docs' -count=1 && go test ./plugin/... -count=1`
- Red step: `TestWatchDropsADeclinedBitbucketPR` fails on main.
- Depends on: T5 (its option).
- Commit: `fix(watch): drop merged or declined Bitbucket pull requests from the ready list`
- Reviewer tier: security (it reads through the person proxy, and it edits a plugin skill).

### Slice E: `fence-uid`

#### T7: fenced commands and services run as the run user
- Acceptance:
  - After its setup, the fence entry starts the child (`runChild`) and `fugaro-services start` (`startServices`) in a nested user namespace mapped `ContainerID: <the runner's real uid>`, `HostID: 0`, `Size: 1`, with the real uid read from the second column of `/proc/self/uid_map`. The gid is mapped the same way from `gid_map`, and setgroups is denied (F15). This holds with and without `KeepNetwork`. The Linux-only mapping lives in `fence_linux.go`, with a no-op in `fence_other.go`.
  - `rewritePasswdHome` puts the home on the line of that uid, not uid 0 (F16).
  - In the fence, `id -u` prints the runner's own uid. `initdb` succeeds, and a test in the child reaches the services on loopback.
  - Signals still reach the child, and the entry still reaps as the namespace's init.
  - `images/common/fugaro-services`' header ("as the calling (non-root) user") becomes true, with no edit.
- Files: `internal/fence/fence.go`, `internal/fence/fence_linux.go`, `internal/fence/fence_other.go`, `internal/fence/passwd.go`, `internal/fence/passwd_linux.go`, `internal/fence/fence_test.go`, `internal/fence/passwd_test.go` (seven files, all in one package, and two of them a few lines).
- Tests: `TestTheFencedChildRunsAsTheRunUser`, `TestTheFencesServicesRunAsTheRunUser`, `TestAKeepNetworkChildRunsAsTheRunUser`, and `TestPasswdHomeIsOnTheRunUsersLine`. They use the existing child-probe pattern and skip where the kernel refuses user namespaces, as the package's tests already do.
- Command: `go test ./internal/fence/ -count=1` (on Linux; it compiles on macOS)
- Red step: `TestTheFencedChildRunsAsTheRunUser` fails on Linux on main: the child's uid is 0.
- Depends on: none.
- Commit: `fix(fence): run fenced commands and services as the run user`
- Reviewer tier: security (the fence).

### Slice F: `checks`

#### T8: Checks 1210–1212 in the live checklist
- Acceptance: `docs/gcp-live-checklist.md` holds Checks 1210, 1211 and 1212 (below), marked NOT RUN, in the checklist's own format.
- Files: `docs/gcp-live-checklist.md`.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a document).
- Depends on: none.
- Commit: `docs(checklist): Checks 1210-1212, fixes after 0.41.0`
- Reviewer tier: light.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T4, T5, T7, T8, T10 |
| 2 | T3, T6, T9 |

Critical path: T4 → T3 (or T10 → T3, T4 → T9, T5 → T6), two levels.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/runner/gate.go` | T4, T9 | 1, 2 |

No level holds two writers of one file. T3 calls `gate.go` without changing it.

Files other plans' tasks also write, so their merges may conflict trivially: `docs/gcp-live-checklist.md` (update-after-0-41-0 T6, fence-egress N1) and `internal/runner/report.go` with `report_verify_test.go` (in-run-targeted-verify TV7).

### Edges broken and kept

- **T4 → T3, kept.** T3 passes `Options.Held`. A contract for it would be one field, but it would add a contract task and an integration task, and the path would grow to three levels to save nothing.
- **T10 → T3, kept.** T3's tests use a fake freezer, so the edge could be broken by a contract. But T3 is in level 2 anyway behind T4, so breaking it saves nothing.
- **T4 → T9, kept.** T9 reads and sets T4's fields, and both write `gate.go`.
- **T5 → T6, kept.** T6 needs only T5's option. A contract would add two tasks and a level, for no gain.
- **TV6 → T4 and T9; TV7 → T9, kept (outside the graph).** TV6 adds `base_sha` and the chain T4 and T9 change, and TV7 edits `report.go`'s `verifyTable`. T4 is stacked on TV6's branch and merges right after it (D4185, amended). T9 starts once both and TV7 have merged.
- **T3 and T9, no edge.** The ~45% saving in #5505 needs both, but neither needs the other's code. T9 is tested on runner records directly, and T3 is correct with or without the reuse rule.

`fugaro plan graph` (0.41.0) reads the graph with no refusal: 2 levels, critical path T10 → T3 (T4 → T3 is as long). No edge is broken, so the path is 2 before and after. It printed no estimate line, so there is nothing to quote, and nothing is reserved.

## Checks the plan takes

Block: Checks 1210–1219 (1210–1212 used).

- **Check 1210** (owner-run, after the release and `fugaro update`): launch a run on a repository whose catalog entry lists `postgres` in `services` and whose test command uses it. Expect: the verify passes, and no `initdb: cannot be run as root`.
- **Check 1211** (owner-run, on the Bitbucket project): decline a pull request a run left ready, then run `fugaro watch`. Expect: it leaves "Ready for your review" within a minute.
- **Check 1212** (owner-run): a run whose review finds nothing and whose agent ran `fugaro verify test` on the final commit. Expect: the pull request's verify table ends with `reused verify N`, and the run's log shows no second suite.

## Release notes

The release that ships T7 says in `### Changed`: fenced commands run as the run user, so `sudo` and root-only operations no longer work inside a run (F17). The release that ships T3 says the agent's verify now runs in a fresh fence, with the agent paused while it runs.

## After-deploy steps

None. T3, T4, T7 and T9 reach a run through the runner, and the run upgrades to its launcher's release. The release's `### For operators` is "run `fugaro update`".
