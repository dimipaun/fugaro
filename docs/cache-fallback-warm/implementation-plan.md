# Implementation plan: cache fallback, rollover and warm

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- The dead cache root (F1) is a hotfix outside this plan, H0 below (D3970).
- `warm` runs after the restore (D3971), at the end of bootstrap (R5), and a write is skipped unless `warm` passed for the archive's own key (D3975, default).
- A fallback restores the entry's newest archive, written by any run (D3972).
- The period is part of the entry; absent `rollover` means `month`, and `none` turns it off (D3973).
- `warm` takes the commands' shape in the file's version (D3974).

## Before this plan: H0

H0 is D3970's hotfix, not a task here: `cache.ObjectKey` names `identitywire.StorageCacheRoot` instead of `cache/`, with a test pinning the two together. It merges first, and T3's branch starts from a `main` that has it, since both edit `internal/cache/key.go`.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply: hermetic tests (`gcpfake`, `t.TempDir()`), no secret-shaped literal, no message over 140 characters. No package this plan touches is opted in to `//fugaro:labels` (`docs/test-labels/map.json` lists `internal/cli` only).
- Run the named tests only; `internal/runner` takes about 25 minutes in full. Before each commit: `go build ./... && gofmt -l . && go vet ./...`.
- Always: a schema or doc changes with the code that needs it; a review run never restores, falls back, warms or writes (A3).
- Ask first: a new key beyond `warm` and `rollover`; a run-record field (R4 says none); a launch gate on the installation's release (R7 says none); any Terraform change (F13 says none).
- Never: edit `.github/workflows/`; let a failing `warm` fail the run; list or read outside `cache2/<slug>/<workflow>/`.

## Global constraints and review focus

- An entry with neither key set behaves as today apart from its new name and its monthly period. Pinned by T4's `TestRestoreCachesWithoutNewKeys`.
- A fallback never crosses a period (D3973) and never another workflow's or entry's prefix (R1). Pinned by T3's `TestRestoreNewestStaysInItsEntry`.
- Restore and write-back use the same period, however long the run (R3). Pinned by T4's `TestWritebackKeepsTheRestorePeriod`.
- An entry with `warm` is written only when `warm` exited 0 for the key the archive gets (D3975). Pinned by T5's `TestWarmGatesWriteback`.
- `warm` output passes the redactor, as `commands.render` does (F11). Pinned by T5's `TestWarmOutputIsRedacted`.

## Tasks

### T1: the `warm` and `rollover` keys

- Acceptance:
  - `config.CacheEntry` gains `Rollover` (`week`, `month` or `none`; absent reads as `month`) and `Warm` (one command). Any other rollover value is a problem naming the three.
  - `Warm` has the commands' shape in the file's version (D3974): a string in version 1. If command-lists T1 is on `main` when this task starts, a version-2 file takes a list through its item decoder and refuses a string, as its six keys do.
  - `validate.go` and the layer's validation (`layer.go:1237`) apply the same rules; an empty `warm` is unset.
  - `workflows.*.cache.warm` is in `ExecutableKeys`, and a profile entry with `warm` makes `HasExecutable` true (R6).
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/config/layer.go`, `internal/config/scope.go`, `internal/config/scope_test.go` (it pins `ExecutableKeys`), `internal/config/cache_entry_test.go` (new).
- Interfaces: produces `CacheEntry.Rollover`, `CacheEntry.Warm` and `CacheEntry.Period() string` (the rollover with its default applied).
- Tests: `TestCacheEntryRollover`, `TestCacheEntryWarmShape`, `TestLayerCacheEntryWarmIsExecutable`, the existing `TestExecutableKeys`.
- Command: `go test ./internal/config/ -run 'TestCacheEntry|TestLayerCacheEntryWarm|TestExecutableKeys' -count=1`
- Red step: `TestCacheEntryRollover` fails on `rollover: fortnight` being accepted.
- Depends on: none.
- Commit: `config: a cache entry's warm and rollover keys`
- Reviewer tier: opus with an independent review: it adds an executable key to the publish gate.

### T2: the schemas

- Acceptance: `cache` items in `schemas/fugaro.schema.json` and in the profiles of `schemas/project-layer.schema.json` accept `rollover` (enum `week`, `month`, `none`) and `warm` (a non-empty string), and still refuse any other key.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Interfaces: the shapes in R2 and D3974 as of version 1. Command-lists T3 adds the list form for version 2.
- Tests: `TestFugaroSchemaCacheEntry`.
- Command: `go test ./schemas/ -run TestFugaroSchemaCacheEntry -count=1`
- Red step: an example with `rollover: week` fails validation.
- Depends on: none.
- Commit: `schemas: a cache entry's warm and rollover`
- Reviewer tier: standard.

### T3: entry names, periods and the newest archive

- Acceptance:
  - `cache.Period(rollover string, now time.Time) string` answers `2026-W50` for `week` (ISO, UTC), `2026-12` for `month` (UTC) and `""` for `none`.
  - `cache.EntryOf(e, base, toolchain, period)` hashes a `fugaro-cache-entry-v1` header, the base, the toolchain, the paths and the period, never the key files. `KeyOf` takes the period too and adds a `rollover` line only when it is set (R2).
  - `ObjectKey(slug, workflow, entry, key)` is `<StorageCacheRoot><slug>/<workflow>/<entry>/<key>.tar.zst`, and `Store.Restore` and `Store.Save` take the entry.
  - `Store.RestoreNewest(ctx, entry, roots) (key string, hit bool, err error)` lists `…/<entry>/` and restores the object with the newest `ModTime`, one attempt only (R1). An empty listing is a miss; a corrupt archive is discarded as `Restore` does today.
- Files: `internal/cache/key.go`, `internal/cache/key_test.go`, `internal/cache/cache.go`, `internal/cache/cache_test.go`, `internal/cache/export_test.go`.
- Interfaces: produces `Period`, `EntryOf`, the new `KeyOf` and `ObjectKey`, and `RestoreNewest`.
- Tests: `TestPeriod`, `TestEntryOfIgnoresKeyFiles`, `TestKeyOfPeriod`, `TestRestoreNewest`, `TestRestoreNewestStaysInItsEntry`, `TestRestoreNewestEmpty`.
- Command: `go test ./internal/cache/ -run 'TestPeriod|TestEntryOf|TestKeyOf|TestRestoreNewest' -count=1`
- Red step: `TestRestoreNewestStaysInItsEntry` fails when a newer archive of another entry is restored.
- Depends on: none (H0 is on `main` first).
- Commit: `cache: entry names, rollover periods and the newest archive`
- Reviewer tier: standard.

### T4: the runner falls back on a miss

- Acceptance:
  - `restoreCaches` reads each entry's period once (`CacheEntry.Period`, `cache.Period`) and keeps it, with the entry, in its `cacheSlot`; `writeback` uses that period, never the clock (R3).
  - On a miss it calls `RestoreNewest` within the same restore bound, and logs `cache restored from fallback` with the source key (R4). A fallback failure warns and carries on.
  - The Node default entry (`config.DefaultCache`) takes the same path, with a monthly period.
- Files: `internal/runner/lockcache.go`, `internal/runner/lockcache_test.go`.
- Interfaces: consumes T1's `CacheEntry.Period` and T3's API.
- Tests: `TestRestoreCachesFallsBack`, `TestRestoreCachesWithoutNewKeys`, `TestWritebackKeepsTheRestorePeriod`, `TestReviewRunNeverFallsBack`.
- Command: `go test ./internal/runner/ -run 'TestRestoreCaches|TestWritebackKeepsTheRestorePeriod|TestReviewRunNeverFallsBack' -count=1`
- Red step: `TestWritebackKeepsTheRestorePeriod` fails when the clock crosses a month between restore and write-back.
- Depends on: T3 (behaviour: it calls `RestoreNewest` and the new names); T1 (it reads `CacheEntry.Period`).
- Commit: `runner: restore the entry's newest archive on a miss`
- Reviewer tier: standard.

### T5: `warm` gates the write-back

- Acceptance:
  - At the end of bootstrap, after the agent's environment and budget exist and before the first stage, each restored entry with a key and a `warm` runs it once, in the checkout, through `procgroup.Run` with `childFence`, `r.env`, the redactor and a log tail, as `runRender` does (R5). It is bounded by `timeouts.verify` and the run's budget. Never in a review run.
  - A failure, a timeout or a start error logs one warning with the exit code and the tail, and the run carries on.
  - `writeback` saves an entry with `warm` only when `warm` exited 0 and the final key equals the key it ran under (D3975), and otherwise logs `cache not written: warm did not pass for this key`. An entry with no `warm` is written as today.
- Files: `internal/runner/cachewarm.go` (new), `internal/runner/cachewarm_test.go` (new), `internal/runner/runner.go` (the call), `internal/runner/lockcache.go` (the gate).
- Interfaces: consumes T1's `CacheEntry.Warm` and T4's `cacheSlot`.
- Tests: `TestWarmGatesWriteback`, `TestWarmFailureCarriesOn`, `TestWarmSkippedWhenKeyChanged`, `TestWarmOutputIsRedacted`, `TestReviewRunNeverWarms`.
- Command: `go test ./internal/runner/ -run 'TestWarm|TestReviewRunNeverWarms' -count=1`
- Red step: `TestWarmGatesWriteback` fails because an entry whose `warm` exits 1 is still written.
- Depends on: T4 (one file: `lockcache.go`, and it extends T4's `cacheSlot`); T1 (it reads `CacheEntry.Warm`).
- Commit: `runner: a cache entry's warm command gates its write-back`
- Reviewer tier: opus with an independent review: it runs repository shell with the workflow's secrets.

### T6: docs

- Acceptance: `docs/design/v1.md` names the new object layout (line 1034) and describes the fallback, the period and `warm` in the caches paragraph of §4.1; `docs/project-layer.md` lists the two keys for a profile's cache entries. Each key's docs say in one line to run `fugaro update` before using it (R7). Docs tests pass.
- Files: `docs/design/v1.md`, `docs/project-layer.md`.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: T5 (behaviour: it documents what T4 and T5 ship, and must not reach `main` before them).
- Commit: `docs: cache fallback, rollover and warm`
- Reviewer tier: standard.

### T7: Check 1130's script

- Acceptance: `scripts/live-checks/check-1130-cache-fallback-warm.sh` runs the owner's check below, refuses `CLAUDECODE` and prints one pass or fail line per step. Its `_test.sh` drives it hermetically, as its neighbours' tests do. The check is listed in `docs/gcp-live-checklist.md`.
- Files: `scripts/live-checks/check-1130-cache-fallback-warm.sh` (new), `scripts/live-checks/check-1130-cache-fallback-warm_test.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: the script's own `_test.sh`.
- Command: `bash scripts/live-checks/check-1130-cache-fallback-warm_test.sh`
- Red step: the test fails while the script does not exist.
- Depends on: T5 (behaviour: the script asserts T4's and T5's log lines).
- Commit: `scripts: Check 1130, cache fallback and warm`
- Reviewer tier: standard.
- Owner-run: the check itself, below.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T3 |
| 1 | T4 |
| 2 | T5 |
| 3 | T6, T7 |

Critical path: four levels. The graph read names T1 → T4 → T5 → T6; T3 → T4 → T5 → T6 is as long.

Edges kept, each with its reason:
- T4 → T3: behaviour; it calls `RestoreNewest` and the new names.
- T4 → T1: it reads `CacheEntry.Period`. Only an interface, but breaking it gains nothing: T3 already holds T4 at level 1.
- T5 → T4: one file, `lockcache.go`, and T4's `cacheSlot`.
- T5 → T1: it reads `CacheEntry.Warm`; T4 already holds T5 later.
- T6 → T5 and T7 → T5: behaviour; they describe and assert what T4 and T5 ship.

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`, rigor `pro`). Every edge left is behaviour or a shared file. The two interface edges (T4 → T1, T5 → T1) run parallel to a kept behaviour edge, so a contract would shorten nothing.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/cache/key.go` | H0, T3 | H0 before the plan, T3 at 0 |
| `internal/runner/lockcache.go` | T4, T5 | 1, 2 |
| `internal/config/config.go`, `validate.go` | T1; command-lists T1 (another plan) | whichever merges second rebases |
| `schemas/fugaro.schema.json` | T2; command-lists T3 (another plan) | whichever merges second rebases |

No level holds two writers of one file.

## Estimate

The installed `fugaro plan graph` (0.38.3) printed no estimate line for this plan, only the levels (4), the critical path (T1 → T4 → T5 → T6) and the bottleneck (T1), with no refusal. Any estimate is informational and reserves no budget.

## Checks

Check 1130 (owner-run, on the sandbox installation, after the release carrying H0 and T1–T5, then `fugaro update`): a repository with one cache entry and a `warm`.
1. Two runs on `main`: the second logs `cache restored`; the object sits under `cache2/<slug>/<workflow>/<entry>/` (H0, R1).
2. A run on a branch that changes a key file: it logs `cache restored from fallback`, and writes nothing, since its `warm` ran under the old key (D3975).
3. A run whose `warm` exits 1: it logs the warning and `cache not written: warm did not pass for this key`, and the run's outcome is unaffected.

Checks 1131–1139 are reserved and unused.

## After-deploy steps

The release notes' `### For operators`: "Run `fugaro update` before a repository adds `warm` or `rollover` to a cache entry" (R7). Every cache entry starts cold once after the update (R8); nothing to run.

## Considered and declined

- Breaking T4 → T1 and T5 → T1 with a contract: no gain (above).
- Splitting T3 into names and fallback: the second would wait on the first for the same file.
- A run-record field for the fallback or `warm` (R4).
