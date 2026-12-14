# Implementation plan: cache fallback, rollover and warm

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- The dead cache root (F1) is a hotfix outside this plan, H0 below (D3970).
- `warm` runs only on a miss, at the end of bootstrap, and a 0 exit saves the archive at once (D3971 as amended, R5). An entry with `warm` is never written at the end of the run (D3975, default).
- A fallback restores the entry's latest created archive, written by any run (D3972), on the token route only (D3977).
- Tracked files `warm` changes go back to `HEAD` (D3976), and new un-ignored files it creates are removed (D3980).
- `warm` runs only in coding runs (D3978); each eager save is bounded by the run's budget alone (D3979).
- The period is part of the entry; an absent `rollover` means `month`, and `none` turns it off (D3973).
- `warm` takes the commands' shape in the file's version (D3974): a string here, a list in version 2 through T10.

## Before this plan: H0

H0 is D3970's hotfix, not a task here.
- On the token route, the cache root is `identitywire.StorageCacheRoot`.
- Wherever the bucket opens on the job's own account, it stays `cache/` (F16). That covers both paths: no ticket, and no storage route (F25).
- `cache.Store.Root` carries the chosen root, and a test pins each route to its root.

H0 merges before T3 starts, since both edit `internal/cache`. The graph cannot hold it, so whoever launches T3 checks it.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply:
  - Hermetic tests: `gcpfake`, `t.TempDir()`, no network.
  - No secret-shaped literal.
  - No message over 140 characters.
  - A new or changed test file in `internal/cli`, which is opted in, carries its `//fugaro:labels` (T8, T9).
- Run only the named tests: `internal/runner` and `internal/cli` take about 25 minutes each in full. Before each commit run `go build ./... && gofmt -l . && go vet ./...`.
- Always:
  - A schema or a doc changes with the code that needs it.
  - A review run never restores, falls back, warms or writes (A3).
- Ask first before:
  - a new key beyond `warm` and `rollover`;
  - a run-record field or stage (R4 says none);
  - a launch gate on the installation's release (R7 says none);
  - any Terraform change (F13 says none).
- Never:
  - edit `.github/workflows/`;
  - let a failing `warm` fail the run;
  - list or read outside the run's own `<root><slug>/<workflow>/`;
  - order fallback candidates by `ModTime` (F3).

## Global constraints and review focus

Each constraint names the test that pins it.

- An entry with neither key set behaves as today, except for three things: its new name, its monthly period, and the fallback on a miss. Pinned by T4's `TestRestoreCachesWithoutNewKeys`.
- A fallback never crosses a period (D3973), and never another workflow's or entry's prefix (R1). Pinned by T3's `TestRestoreNewestStaysInItsEntry`.
- The latest created archive wins, never the one last touched (F3). Pinned by T3's `TestRestoreNewestByCreation`.
- Restore and write-back use the same period, however long the run (R3). Pinned by T4's `TestWritebackKeepsTheRestorePeriod`.
- An entry with `warm` is written only by its eager save after a 0 exit (R5, D3975). Pinned by T5's `TestWarmSeedsAMiss` and `TestWarmEntryNotWrittenAtEnd`.
- `warm` output passes the redactor, as `commands.render` does (F11). Pinned by T5's `TestWarmOutputIsRedacted`.
- Every executable gate sees a changed `warm` (F14). Pinned by T8's `TestExecutableKeyValuesCoversEveryExecutableKey` and T9's `TestWorkflowGateSeesCacheWarm`.

## Tasks

### T1: the `warm` and `rollover` keys

- Acceptance:
  - `config.CacheEntry` gains `Rollover` and `Warm`:
    - `Rollover` is `week`, `month` or `none`. Absent means `month`. Any other value is a problem that names the three.
    - `Warm` is one command, a string (version 1). An empty one is unset.
    - `CacheEntry.RolloverOrDefault()` answers the rollover with its default applied.
  - `validate.go` and the layer's validation (`layer.go:1237`) apply the same rules.
  - A profile cache entry with `warm` makes `Profile.HasExecutable` true.
  - The settings registry has a row, a meta entry, a schema default and a write allow-list entry for `layer.profiles.*.cache.*.warm` and `.rollover`, beside `key` and `paths` (F22).
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/config/layer.go`, `internal/config/cache_entry_test.go` (new), `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `schemas/settings.schema.json`, `internal/cli/settings_set.go`. That is eight, because `TestRegistryCoversEveryConfigField` pins the registry to every yaml leaf: split, the level would be red.
- Interfaces: produces `CacheEntry.Rollover`, `CacheEntry.Warm` and `RolloverOrDefault`.
- Tests: `TestCacheEntryRollover`, `TestCacheEntryWarm`, `TestProfileCacheWarmIsExecutable`, and the existing `TestRegistryCoversEveryConfigField` and `TestRegistryHasARowForEveryRealConfigField`.
- Command: `go test ./internal/config/ -run 'TestCacheEntry|TestProfileCacheWarm' -count=1 && go test ./internal/settings/ -run 'TestRegistry' -count=1 && go test ./schemas/ -count=1`
- Red step: `TestCacheEntryRollover` fails because `rollover: week` is refused as an unknown key.
- Depends on: none.
- Commit: `config: a cache entry's warm and rollover keys`
- Reviewer tier: opus with an independent review (an executable key).

### T2: the schemas

- Acceptance: `cache` items in `schemas/fugaro.schema.json`, and in the profiles of `schemas/project-layer.schema.json`, accept `rollover` (enum `week`, `month`, `none`) and `warm` (a string; empty means unset, as the loader reads it), and still refuse any other key.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Tests: `TestFugaroSchemaCacheEntry`.
- Command: `go test ./schemas/ -run TestFugaroSchemaCacheEntry -count=1`
- Red step: an example with `rollover: week` fails validation.
- Depends on: none.
- Commit: `schemas: a cache entry's warm and rollover`
- Reviewer tier: standard.

### T3: entry names, periods and the latest archive

- Acceptance: every addition sits beside today's API. `KeyOf`, `ObjectKey`, `Store.Restore` and `Store.Save` keep their signatures and their meaning when the store has no entry, so no caller changes.
  - `cache.Period(rollover string, now time.Time) string`:
    - `week` answers the ISO week, for example `2026-W50`. 2027-01-01 answers `2026-W53`.
    - `month` answers `2026-12`.
    - `none` answers `""`.
    - All in UTC.
  - `cache.EntryOf(e, base, toolchain, period)` hashes a `fugaro-cache-entry-v1` header, the key patterns, the base, the toolchain, the paths and the period, never the key files' contents (F20).
  - `cache.KeyOfPeriod` is `KeyOf` with a period. It adds a `rollover` line only when the period is set, and `KeyOf` calls it with `""`.
  - With `Store.Entry` set, `Restore` and `Save` use `<root><slug>/<workflow>/<entry>/<key>.tar.zst`, and `Store.Object(key)` answers that name (T4 logs it, and its tests plant under it).
  - `Store.RestoreNewest(ctx, roots) (key string, hit bool, err error)`:
    - It lists the entry's prefix and restores the object with the latest `Created`, read through `ListObject.As`, once (R1, F3).
    - A seam in `export_test.go` orders the candidates in this package's tests, because `Touch` does nothing off GCS. The runner's tests use one candidate.
    - An empty listing is a miss, and a corrupt archive is discarded as `Restore` does today.
- Files: `internal/cache/key.go`, `internal/cache/key_test.go`, `internal/cache/cache.go`, `internal/cache/cache_test.go`, `internal/cache/export_test.go`.
- Interfaces: produces `Period`, `EntryOf`, `KeyOfPeriod`, `Store.Entry`, `Store.Object` and `RestoreNewest`.
- Tests: `TestPeriod`, `TestEntryOfIgnoresKeyFiles`, `TestKeyOfPeriod`, `TestRestoreNewestByCreation`, `TestRestoreNewestStaysInItsEntry`, `TestRestoreNewestEmpty`, plus the package's existing `TestRestore|TestSave` tests.
- Command: `go test ./internal/cache/ -run 'TestPeriod|TestEntryOf|TestKeyOf|TestRestore|TestSave' -count=1`
- Red step: `TestRestoreNewestByCreation` fails when the archive touched last wins over the one created last.
- Depends on: none in the graph (H0 is on `main` first).
- Commit: `cache: entry names, rollover periods and the latest archive`
- Reviewer tier: standard.

### T4: the runner falls back on a miss

- Acceptance:
  - `restoreCaches` reads each entry's period once and keeps it, with the entry ID and the start key, in its `cacheSlot`. It uses `RolloverOrDefault` and `cache.Period`.
  - Each slot uses a store with its `Entry` set, so archives take the entry names (R8).
  - `writeback` uses the slot's period, never the clock (R3).
  - On a miss on the token route, it calls `RestoreNewest` within the same restore bound and logs `cache restored from fallback` with the source key (R4). A fallback failure warns, and the run carries on.
  - Where the bucket opened on the job's own account (no ticket, or no storage route; F25) it never lists: a miss is a miss, with one info line per run (D3977).
  - The timeout warning names the entry's object.
  - The Node default entry (`config.DefaultCache`) takes the same path, with a monthly period.
- Files: `internal/runner/lockcache.go`, `internal/runner/lockcache_test.go`, `internal/runner/cachelink_test.go` (it plants its archive under today's name), `internal/runner/export_test.go` (the fallback and route seams).
- Interfaces: consumes T1's `RolloverOrDefault` and T3's API. Produces `cacheSlot`'s period, entry and start key, and whether the exact key hit.
- Tests:
  - New: `TestRestoreCachesFallsBack`, `TestRestoreCachesWithoutNewKeys`, `TestWritebackKeepsTheRestorePeriod`, `TestReviewRunNeverFallsBack`, `TestNoRouteNeverLists`.
  - Existing, which the change reaches: `TestCachesRestoredAndWrittenBack`, `TestWritebackRekeysFromFinalTree`, `TestCorruptCacheDoesNotFailTheRun`, `TestDefaultCacheOnTheImplicitBaseKind`, `TestRestoreTimeoutLoggedOnce`, `TestAgentLinkedCacheRootIsNotWrittenBack` and `TestCommittedLinkAboveCacheRootIsNotRestored` (`cachelink_test.go`), and the review-mode restore counter in `reviewmode_test.go`.
- Command: `go test ./internal/runner/ -run 'TestRestoreCaches|TestWriteback|TestReviewRunNeverFallsBack|TestNoRouteNeverLists|TestCachesRestoredAndWrittenBack|TestCorruptCache|TestDefaultCache|TestRestoreTimeout|TestAgentLinkedCacheRoot|TestCommittedLinkAboveCacheRoot|TestReview.*Cache' -count=1`
- Red step: `TestWritebackKeepsTheRestorePeriod` fails when the clock crosses a month between restore and write-back.
- Depends on: T3 (behaviour: it calls `RestoreNewest` and sets `Entry`); T1 (it reads `RolloverOrDefault`).
- Commit: `runner: restore the entry's latest archive on a miss`
- Reviewer tier: standard.

### T5: `warm` seeds a miss

- Acceptance, as R5:
  - **When.** At the end of bootstrap, after the agent's environment and budget exist and before the first stage. Each entry with a `warm`, a start key and an exact-key miss runs it once. A fallback hit and a failed fallback count as misses. Never in a review run.
  - **Which runs.** Coding runs only (implement, hotfix, follow-up). Never review, diagnose, evaluate, commit-reports or rebase (D3978).
  - **Not a miss.** A hit, an exact restore that failed on anything but not-found, and an entry the restore bound skipped all run nothing and write nothing.
  - **How.** In the checkout, through `procgroup.Run` with `miseFence` (the job's network, `fence.Options.KeepNetwork`) and `provisionEnv(r.env, "")` (no `GITHUB_TOKEN`; the workflow's secrets kept), the redactor and a log tail. Amended by docs/fence-egress D4054, D4057: under `childFence` it could not download, so it could never seed a first run (#5288). It writes no `r.rec.Stage` and no `StageTiming` (R4).
  - **The tree.** Afterwards, tracked files it changed go back to `HEAD` (D3976), and untracked, un-ignored paths it created are removed (D3980), with one warning giving the counts. Ignored files stay.
  - **Bounds.** Each command gets `timeouts.verify`, and all the commands together get `restoreBound`. Each eager save is bounded only by the run's budget (D3979).
  - **On a 0 exit.** The archive is saved at once under the start key, unless the run was cancelled first, and the runner logs `cache written after warm`.
  - **Otherwise.** One warning with the exit code and the redacted tail; nothing is written, and the run carries on.
  - **End of the run.** `writeback` skips every entry that has a `warm`. Entries without `warm` are written as today.
- Files: `internal/runner/cachewarm.go` (new), `internal/runner/cachewarm_test.go` (new), `internal/runner/runner.go` (the call), `internal/runner/lockcache.go` (the end-of-run skip), `internal/runner/export_test.go` (the bound seam).
- Interfaces: consumes T1's `CacheEntry.Warm` and T4's `cacheSlot`.
- Tests: `TestWarmSeedsAMiss`, `TestWarmRunsWithTheJobNetwork` (with `IsolationOff` false and a recording seam like `miseRun`: the mise fence's argv, and no `FUGARO_` name or `GITHUB_TOKEN` in its environment), `TestWarmSkippedOnAHit`, `TestWarmSkippedOnARestoreError`, `TestWarmRunsAfterAFallback`, `TestWarmFailureWritesNothing`, `TestWarmRevertsTrackedChanges`, `TestWarmRemovesNewUnignoredFiles`, `TestWarmSaveSkippedOnCancel`, `TestWarmSaveOutsideTheBound`, `TestWarmEntryNotWrittenAtEnd`, `TestWarmsShareOneBound`, `TestWarmOutputIsRedacted`, `TestWarmOnlyInCodingRuns`, `TestReviewRunNeverWarms`, and the existing write-back tests its skip reaches.
- Command: `go test ./internal/runner/ -run 'TestWarm|TestReviewRunNeverWarms|TestCachesRestoredAndWrittenBack|TestWriteback' -count=1`
- Red step: `TestWarmSeedsAMiss` fails because no archive exists before the first stage.
- Depends on: T4 (one file, `lockcache.go`, and it extends T4's `cacheSlot`); T1 (it reads `CacheEntry.Warm`); T8 and T9 (order: no `warm` runs on `main` before every gate sees it, F21).
- Commit: `runner: a cache entry's warm command seeds a miss`
- Reviewer tier: opus with an independent review: it runs repository shell with the workflow's secrets.

### T6: docs

- Acceptance:
  - `docs/design/v1.md`: line 1034 names the new object layout, and the caches paragraph describes the fallback, the period and `warm`.
  - `docs/project-layer.md`: the prose names the two keys for a profile's cache entries.
  - `docs/checkout.md`: "The dependency warm-up is the agent's job (or your `commands.build`)" becomes one line saying a cache entry's `warm` runs with the job's network and is how a fenced build gets its dependencies (docs/fence-egress F14).
  - Each key's docs say, in one line, to run `fugaro update` before using it (R7). `rollover: none` says, in one line, that the entry then grows until it is too large to write and keeps a bad archive until the 180-day rule (R2).
  - The Docs tests pass.
- Files: `docs/design/v1.md`, `docs/project-layer.md`, `docs/checkout.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./internal/config/ -run TestExecutableKeysMatchDocs -count=1`
- Red step: none (docs).
- Depends on: T5 (behaviour: it documents what T4 and T5 ship); T8 (one file, `docs/project-layer.md`).
- Commit: `docs: cache fallback, rollover and warm`
- Reviewer tier: standard.

### T7: Check 1130's script

- Acceptance:
  - `scripts/live-checks/check-1130-cache-fallback-warm.sh` runs the owner's check below, refuses `CLAUDECODE`, and prints one pass or fail line per step.
  - Its `_test.sh` drives it hermetically, as its neighbours' tests do.
  - `docs/gcp-live-checklist.md` lists the check.
- Files: `scripts/live-checks/check-1130-cache-fallback-warm.sh` (new), `scripts/live-checks/check-1130-cache-fallback-warm_test.sh` (new), `docs/gcp-live-checklist.md`.
- Command: `bash scripts/live-checks/check-1130-cache-fallback-warm_test.sh`
- Red step: the test fails while the script does not exist.
- Depends on: T5 (behaviour: the script asserts T4's and T5's log lines).
- Commit: `scripts: Check 1130, cache fallback and warm`
- Reviewer tier: standard.
- Owner-run: the check itself, below.

### T8: `config publish` sees `warm`

- Acceptance:
  - `workflows.*.cache.warm` is in `ExecutableKeys`.
  - `executableKeyValues` renders each profile cache entry's `warm`, so a publish that changes one shows in the `--executable-changes` gate.
  - `layerAnnounceKeys` names `cache.warm`, announced only when a profile entry really sets `warm` (`SourceOf` falls back to the `cache` ancestor, `resolve.go:91-103`).
  - The `executable-keys` list in `docs/project-layer.md` matches.
- Files: `internal/config/scope.go`, `internal/config/scope_test.go`, `docs/project-layer.md` (the list only), `internal/cli/config_publish.go`, `internal/cli/config_publish_executable_test.go`, `internal/cli/run_layer.go`, `internal/cli/run_layer_test.go`. Seven, because three tests pin these lists together: `TestExecutableKeysMatchDocs`, `TestExecutableKeyValuesCoversEveryExecutableKey` and `TestLayerAnnounceKeysCoversEveryExecutableKey`.
- Tests: `TestExecutableKeys`, `TestExecutableKeysMatchDocs`, `TestExecutableKeyValuesCoversEveryExecutableKey`, `TestLayerAnnounceKeysCoversEveryExecutableKey`, `TestPublishGateSeesCacheWarm` (new), `TestLayerAnnouncesCacheWarmOnlyWhenSet` (new).
- Command: `go test ./internal/config/ -run 'TestExecutableKeys' -count=1 && go test ./internal/cli/ -run 'TestExecutableKeyValues|TestLayerAnnounce|TestPublishGateSeesCacheWarm' -count=1`
- Red step: `TestPublishGateSeesCacheWarm` fails because a changed `warm` publishes with no gate line.
- Depends on: T1 (interface: it reads `Profile.Cache[i].Warm`; no gain from a contract, since T1 is small and alone at level 0 on this path).
- Commit: `config publish: a cache entry's warm is an executable change`
- Reviewer tier: opus with an independent review (a write guard).

### T9: the other gates see `warm`

- Acceptance:
  - `workflowExecutableChanges` compares the `warm` values in the `cache` list, so a `fugaro workflow` change to one counts as executable.
  - `writersExecutableKey` treats `workflows.*.cache`, `layer.profiles.*.cache` and `layer.profiles.*.cache.*.warm` as executable.
  - The `workflows.*.cache` settings help mentions `warm` and `rollover` in one line.
- Files: `internal/cli/workflow.go`, `internal/cli/writers_table.go`, `internal/settings/meta_workflows.go`, `internal/cli/cache_warm_gates_test.go` (new).
- Tests: `TestWorkflowGateSeesCacheWarm`, `TestWritersCacheIsExecutable`.
- Command: `go test ./internal/cli/ -run 'TestWorkflowGateSeesCacheWarm|TestWritersCacheIsExecutable' -count=1`
- Red step: `TestWorkflowGateSeesCacheWarm` fails because both sides read `warm` as empty.
- Depends on: T8 (behaviour: `workflowExecutableChanges` walks `ExecutableKeys`).
- Commit: `cli: every executable gate sees a cache entry's warm`
- Reviewer tier: opus with an independent review (a write guard).

### T11: SECURITY.md

- Acceptance:
  - `SECURITY.md:67` names the cache root as it now is.
  - Beside `:513`, `SECURITY.md` states F6: a fallback lets one run's archive seed every miss of its workflow's entry for the period, other branches included, and `warm` runs with the workflow's secrets and the job's network: the metadata server is reachable from it, so a hostile branch's build files can send those secrets out of the job (docs/fence-egress D4054, D4061). It also states that a fenced agent can plant code in a cache entry without `warm` that a later networked `warm` runs (D4062). The `mise install` item names `warm` beside it.
  - `website/content/security.md` is regenerated with `go run ./internal/clidoc`.
- Files: `SECURITY.md`, `website/content/security.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`, then `npm run check` in `website/`.
- Red step: none (docs).
- Depends on: T5 (behaviour: it describes what T4 and T5 ship).
- Commit: `security: what a cache fallback and warm reach`
- Reviewer tier: opus with an independent review (`.claude/rules/credentials-service.md`).

### T10: `warm` in version 2 (after command-lists T1–T3; not in the graph)

- Acceptance:
  - In a version-2 `fugaro.yaml`, `warm` takes a list through command-lists' item decoder, joined as that plan's R1 says. A string there is refused, as for the six keys.
  - The same holds for a version-2 layer.
  - The schemas gain the list form.
- Files: `internal/config/config.go`, `internal/config/layer.go`, `internal/config/cache_entry_test.go`, `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`.
- Command: `go test ./internal/config/ -run 'TestCacheEntry' -count=1 && go test ./schemas/ -count=1`
- Depends on: T1, T2, and command-lists T1, T2 and T3. That is a cross-plan edge the graph cannot hold.
- Release: if command-lists' version 2 is already released when T1 merges, T10 rides the same release as T1, so no released version 2 ever takes `warm` as a string.
- Commit: `config: a cache entry's warm is a list in version 2`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T3 |
| 1 | T4, T8 |
| 2 | T9 |
| 3 | T5 |
| 4 | T6, T7, T11 |

Critical path: five levels, T1 → T8 → T9 → T5 → T11 as the graph read reports it. The F21 order costs the fifth.

Edges kept, each with its reason:
- T4 → T3: behaviour; it calls `RestoreNewest` and sets `Entry`.
- T4 → T1: an interface edge, but breaking it gains nothing, since T3 already holds T4 at level 1.
- T5 → T4: one file (`lockcache.go`, `export_test.go`) and T4's `cacheSlot`.
- T5 → T1: an interface edge, but T4 already holds T5 later.
- T5 → T8 and T5 → T9: order, not code. No `warm` runs on `main` before every gate sees it (F21). A contract cannot replace an order.
- T8 → T1: an interface edge (it reads `Profile.Cache[i].Warm`), but a contract would be most of T1.
- T9 → T8: behaviour; the gate walks `ExecutableKeys`.
- T6 → T5, T7 → T5 and T11 → T5: behaviour; they describe and assert what ships.
- T6 → T8: one file (`docs/project-layer.md`).

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`, rigor `pro`). Every edge left is either behaviour or a shared file. The two interface-only edges each sit beside a kept behaviour edge, so a contract would shorten nothing.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/cache/*` | H0, T3 | H0 before the plan, T3 at 0 |
| `internal/runner/lockcache.go`, `export_test.go` | T4, T5 | 1, 3 |
| `docs/project-layer.md` | T8, T6; command-lists T8 | 1, 4; across plans, whichever merges second rebases |
| `internal/config/config.go`, `validate.go` | T1, T10; command-lists T1 | T10 after both; whichever plan merges second rebases |
| `internal/config/layer.go` | T1, T10; command-lists T2 | as above |
| `internal/cli/workflow.go` | T9; command-lists T5 | whichever merges second rebases |
| `internal/cli/settings_set.go` | T1; command-lists T5 | whichever merges second rebases |
| `docs/gcp-live-checklist.md` | T7; command-lists T9 | whichever merges second rebases |
| `docs/checkout.md` | T6; fence-egress P1, E7 | whichever merges second rebases |
| `SECURITY.md`, `website/content/security.md` | T11; fence-egress E7 | whichever merges second rebases |
| `schemas/*.schema.json` | T2, T10; command-lists T3 | as above |

No level holds two writers of one file.

## Estimate

The installed `fugaro plan graph` (0.39.0) printed no estimate line for this plan. It reported only the levels (5), the critical path and the bottleneck, and no refusal. Any estimate is informational and reserves no budget.

## Checks

Check 1130 is owner-run, on the sandbox installation, after the release that carries H0, T1–T5, T8 and T9, and then `fugaro update`. It uses a repository with one cache entry and a `warm`.
1. **A cold run on `main`.** It logs `cache miss`, then `cache written after warm` before its first stage. The object sits under `cache2/<slug>/<workflow>/<entry>/` (H0, R1).
2. **A second run on `main`.** It logs `cache restored`, and its `warm` does not run.
3. **A run on a branch that changes a key file.** It logs `cache restored from fallback`, writes after its `warm`, and writes nothing at the end (D3975).
4. **A run whose `warm` exits 1.** It logs the warning and writes nothing, and the run's outcome is unaffected.

Checks 1131–1139 are reserved and unused.

## After-deploy steps

The release that carries T1 adds this line under `### For operators`: "Run `fugaro update` before a repository or a profile adds `warm` or `rollover` to a cache entry" (R7). T1's pull-request body names the line for the release cut. After the update, every cache entry starts cold once (R8); there is nothing to run.

## Considered and declined

- Breaking T4 → T1 and T5 → T1 with a contract: no gain (above).
- Changing `KeyOf`, `ObjectKey`, `Restore` and `Save` in place in T3: that breaks the `internal/runner` build until T4. T3 adds beside them instead.
- A run-record field or stage for the fallback or `warm` (R4).
