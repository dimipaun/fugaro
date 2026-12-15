# Implementation plan: restore a cache entry only when a shard that uses it runs

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-15):
- `warm` on an entry with `shards` runs in the lazy step, on a miss, in coding runs only (D4300, R8).
- A lazy restore has its own bound; the verify's clocks start after it (D4301, R4).
- T4 starts only after cache-fallback-warm T4 and T5 have merged, and uses their one `restoreEntry` (D4302). The graph cannot hold a cross-plan edge, so whoever launches T4 checks it.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md` and `.claude/rules/credentials-service.md` (T7) apply. Hermetic tests: `gcpfake`, `t.TempDir()`, no network; no secret-shaped literal; no message over 140 characters.
- Run only the named tests: `internal/runner` and `internal/cli` take about 25 minutes each in full. Before each commit run `go build ./... && gofmt -l . && go vet ./...`.
- Always:
  - A schema or a doc changes with the code that needs it.
  - A review run never restores, falls back, warms or writes (A3).
  - Every lazy restore re-checks links first (R3).
- Ask first before: a key beyond `shards`; a run-record field or stage (R10 says none); a launch gate on the installation's release (R7 says none); any Terraform change.
- Never: edit `.github/workflows/`; let a failed or slow restore fail the run; read the key from the tree the agent has changed (R2).

## Global constraints and review focus

- An entry without `shards` behaves exactly as today. Pinned by T4's `TestEntriesWithoutShardsRestoreAtBootstrap`.
- A lazy entry is restored at most once per run, and only for a shard about to run (R5). Pinned by T4's `TestLazyEntryRestoredOnce` and `TestLazyEntryNotRestoredWhenNoShardRuns`.
- An entry no shard ran is never written back (R5). Pinned by T4's `TestUnrunLazyEntryNotWritten`.
- The key is the start key, whatever the agent does to a lockfile (R2). Pinned by T4's `TestLazyKeyIsTheStartKey`.
- A planted link refuses the restore (R3). Pinned by T4's `TestLazyRestoreRefusesAgentLink`.
- Restore time is on neither verify clock (R4). Pinned by T3's `TestBeforeShardsRunsBeforeTheClock` and T5's `TestLazyRestoreNotChargedToVerify`.
- Every `verify.Run` the runner makes restores lazily: the agent's, the final verify, the gates and a rebase (R1). Pinned by T5's `TestEveryRunnerVerifyCallsTheHook`.
- A review run never restores (A3). Pinned by T4's `TestReviewRunNeverRestoresLazily`.
- `warm` on a lazy entry runs only on a miss, only in a coding run, and never at bootstrap (R8). Pinned by T4's `TestLazyWarmOnAMissOnly` and `TestLazyWarmNeverAtBootstrap`.

## Slice

One slice, `shards` on a cache entry. T1 and T2 make the key readable and inert; T3 adds an unused hook; T4 and T5 turn it on.

## Tasks

### T1: the `shards` key and its validation

- Acceptance:
  - `config.CacheEntry` gains `Shards []string` (`yaml:"shards"`).
  - `validateCacheEntry` takes the document's shard names, at both call sites (`validate.go`, `layer.go`). `shards` must be a non-empty list, each name unique and one of the document's shards. When `commands.test` is not a shard list, any `shards` is refused naming `commands.test` (R6).
  - The settings registry has a row, a meta entry, a schema default and a write allow-list entry for `layer.profiles.*.cache.*.shards` (F8).
  - T1 reads how a profile's cache merges into a workflow and settles U1 in one line of its pull request body.
- Files: `internal/config/config.go`, `internal/config/validate.go`, `internal/config/layer.go`, `internal/config/cache_shards_test.go` (new), `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `schemas/settings.schema.json`, `internal/cli/settings_set.go`. Eight, because `TestRegistryCoversEveryConfigField` pins the registry to every yaml leaf: split, the level would be red.
- Interfaces: produces `CacheEntry.Shards`.
- Tests: `TestCacheEntryShards`, `TestCacheEntryShardsNeedAShardList`, `TestProfileCacheShards`, and the existing `TestRegistryCoversEveryConfigField`.
- Command: `go test ./internal/config/ -run 'TestCacheEntry|TestProfileCache' -count=1 && go test ./internal/settings/ -run TestRegistry -count=1`
- Red step: `TestCacheEntryShards` fails because `shards:` is refused as an unknown key.
- Depends on: none.
- Commit: `config: a cache entry names the shards that use it`
- Reviewer tier: standard.

### T2: the schemas

- Acceptance: `cache` items in `schemas/fugaro.schema.json` and in the profiles of `schemas/project-layer.schema.json` accept `shards` (a non-empty array of unique strings) and still refuse any other key.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Tests: `TestFugaroSchemaCacheShards`.
- Command: `go test ./schemas/ -run TestFugaroSchemaCacheShards -count=1`
- Red step: an example with `shards: [app-a]` fails validation.
- Depends on: none.
- Commit: `schemas: a cache entry's shards`
- Reviewer tier: standard.

### T3: the hook before the shards run

- Acceptance:
  - `verify.Options` gains `BeforeShards func(ctx context.Context, names []string)`.
  - `runSharded` calls it once, after the shards are selected and before `executeShards` creates its clock, with the names of the shards that will run, in order. It is not called when none will run or when it is nil; a rerun-failed calls it with the shards it reruns.
  - `verify.Validate` and the local `fugaro verify` are unchanged: they set none.
- Files: `internal/verify/verify.go`, `internal/verify/shards.go`, `internal/verify/shards_hook_test.go` (new).
- Interfaces: produces `Options.BeforeShards`.
- Tests: `TestBeforeShardsGetsTheSelectedNames`, `TestBeforeShardsRunsBeforeTheClock`, `TestBeforeShardsNotCalledWhenNoneRun`, `TestNoHookIsTheOldBehaviour`.
- Command: `go test ./internal/verify/ -run 'TestBeforeShards|TestNoHook' -count=1`
- Red step: `TestBeforeShardsGetsTheSelectedNames` fails to compile until the field exists.
- Depends on: none.
- Commit: `verify: a hook before the selected shards run`
- Reviewer tier: standard.

### T4: the lazy step

- Acceptance:
  - Bootstrap (`restoreCaches`) keeps an entry with `Shards` out of its loop's restore but still resolves its roots and reads its start key then (R2), so a lazy slot holds roots, key, entry ID and period. An entry whose `shards` name none of the run's shards logs one warning and is never restored (R6).
  - `r.lazyRestore(ctx, names []string)` restores each not-yet-attempted lazy entry that names one of `names`, through the shared `restoreEntry` (restore, fallback, and `warm` on a miss in a coding run: R8), once per entry (R5). Before each, it re-runs `cache.CheckLinks` and `cache.Resolve` (R3). Each entry has its own `restoreBound`, on a context derived from the run's, not from the verify's (R4). A failure or timeout logs and carries on cold.
  - The entry joins `r.caches` when its attempt starts, and not before, so `writeback` writes only entries a shard ran (R5). An entry with `warm` is skipped by `writeback` as cache-fallback-warm D3975 says.
  - It logs entry, triggering shards and outcome (R10); a review run restores nothing (A3).
  - A mutex guards the slots (an agent verify and a runner verify never overlap by design, but the state is shared).
- Files: `internal/runner/cachelazy.go` (new), `internal/runner/cachelazy_test.go` (new), `internal/runner/lockcache.go`, `internal/runner/export_test.go`.
- Interfaces: consumes T1's `CacheEntry.Shards` and cache-fallback-warm's `restoreEntry`; produces `(*run).lazyRestore(ctx, names)`.
- Tests: `TestEntriesWithoutShardsRestoreAtBootstrap`, `TestLazyEntryRestoredOnce`, `TestLazyEntryNotRestoredWhenNoShardRuns`, `TestUnrunLazyEntryNotWritten`, `TestLazyKeyIsTheStartKey`, `TestLazyRestoreRefusesAgentLink`, `TestLazyRestoreHasItsOwnBound`, `TestLazyFailureRunsCold`, `TestUnmatchedShardsEntryWarnsAndSkips`, `TestReviewRunNeverRestoresLazily`, `TestLazyWarmOnAMissOnly`, `TestLazyWarmNeverAtBootstrap`, `TestLazyWarmEntryNotWrittenAtEnd`, and the existing restore and write-back tests `lockcache.go` reaches.
- Command: `go test ./internal/runner/ -run 'TestLazy|TestEntriesWithoutShards|TestUnrunLazy|TestUnmatchedShards|TestReviewRunNeverRestoresLazily|TestCachesRestoredAndWrittenBack|TestWriteback|TestRestoreCaches' -count=1`
- Red step: `TestLazyEntryNotRestoredWhenNoShardRuns` fails because bootstrap restores every entry.
- Depends on: T1 (interface: the field; a contract would be T1 itself, F8's registry test); cache-fallback-warm T4 and T5 (external, D4302).
- Commit: `runner: restore a cache entry when its shard runs`
- Reviewer tier: opus with an independent review: it extracts an archive into a tree the agent has changed (F3).

### T5: every runner verify calls the hook

- Acceptance:
  - `verifyServer.serve` sets `Options.BeforeShards` to the run's `lazyRestore`, and arranges that its deadline starts after the hook returns, as the hook's elapsed time is added back, capped by the run's own budget (R4). The mechanism is T5's to choose; its test pins it.
  - The runner's own calls (`verifyRecord`, `gate.go`, `rebase.go`) set the same hook.
  - A test lists every `verify.Run` call in `internal/runner` and fails on one that sets no hook, so a new call path cannot skip it.
- Files: `internal/runner/verifyserve.go`, `internal/runner/gate.go`, `internal/runner/rebase.go`, `internal/runner/verifyhook_test.go` (new).
- Interfaces: consumes T3's `Options.BeforeShards` and T4's `lazyRestore`.
- Tests: `TestEveryRunnerVerifyCallsTheHook`, `TestLazyRestoreNotChargedToVerify`, `TestServedVerifyRestoresLazily`, `TestFinalVerifyRestoresLazily`.
- Command: `go test ./internal/runner/ -run 'TestEveryRunnerVerify|TestLazyRestoreNotCharged|TestServedVerifyRestores|TestFinalVerifyRestores' -count=1`
- Red step: `TestServedVerifyRestoresLazily` fails because no lazy entry is restored by a served verify.
- Depends on: T3 and T4 (T4's behaviour: the method it calls; T3's interface, no gain from a contract since T4 already holds T5 later).
- Commit: `runner: every verify the runner makes restores lazily`
- Reviewer tier: standard.

### T6: docs

- Acceptance:
  - `docs/design/v1.md` and `docs/project-layer.md` document `shards` on a cache entry: what it does (R1, R5), that only test verifies restore it (R9), that `warm` runs lazily (R8), and one line to run `fugaro update` first (R7).
  - The release notes for the next release carry the `### For operators` line (`docs/releases/README.md`).
  - The Docs tests pass.
- Files: `docs/design/v1.md`, `docs/project-layer.md`, the next release's `docs/releases/vX.Y.Z.md` (the version the release cut names).
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: T1 (the key's name and rules); T4 (behaviour: it documents what ships).
- Commit: `docs: a cache entry's shards`
- Reviewer tier: standard.

### T7: SECURITY.md

- Acceptance:
  - `SECURITY.md` states that a lazy entry is restored after the agent has had the checkout, so links are re-checked and the key is the start key, and that this changes no archive's reach (the writer is as today).
  - `website/content/security.md` is regenerated with `go run ./internal/clidoc`.
- Files: `SECURITY.md`, `website/content/security.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`, then `npm run check` in `website/`.
- Red step: none (docs).
- Depends on: T4 (behaviour: it describes what T4 ships).
- Commit: `security: a cache entry restored after the agent has run`
- Reviewer tier: opus with an independent review (`.claude/rules/credentials-service.md`).

### T8: Check 1270's script

- Acceptance:
  - `scripts/live-checks/check-1270-cache-shards.sh` runs the check below, refuses `CLAUDECODE`, and prints one pass or fail line per step.
  - Its `_test.sh` drives it hermetically, as its neighbours' tests do; `docs/gcp-live-checklist.md` lists the check.
- Files: `scripts/live-checks/check-1270-cache-shards.sh` (new), `scripts/live-checks/check-1270-cache-shards_test.sh` (new), `docs/gcp-live-checklist.md`.
- Command: `bash scripts/live-checks/check-1270-cache-shards_test.sh`
- Red step: the test fails while the script does not exist.
- Depends on: T5 (behaviour: it asserts T4's and T5's log lines).
- Commit: `scripts: Check 1270, lazy cache entries`
- Reviewer tier: standard.
- Owner-run: the check itself, below.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2, T3 |
| 1 | T4 (after cache-fallback-warm T4 and T5) |
| 2 | T5, T6, T7 |
| 3 | T8 |

Critical path: T1 → T4 → T5 → T8, four levels.

Edges kept, each with its reason:
- T4 → T1: interface only (the field), but a contract holding the field would be T1, since the registry test pins it (F8).
- T5 → T3: interface only (the hook's type), but T4 already holds T5 at level 2 and a contract would cost a run for ten lines.
- T5 → T4: behaviour; it calls `lazyRestore`.
- T6 → T1, T6 → T4, T7 → T4, T8 → T5: behaviour; they document, state or assert what ships.

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`, rigor `pro`). Both interface-only edges sit beside a kept edge that holds the dependent later, so a contract would shorten nothing.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/runner/lockcache.go`, `export_test.go` | T4; cache-fallback-warm T4, T5 | after both, as D4302 says |
| `internal/config/config.go`, `validate.go`, `layer.go` | T1; command-lists T1, T2 | whichever merges second rebases |
| `internal/cli/settings_set.go` | T1; command-lists T5 | whichever merges second rebases |
| `schemas/*.schema.json` | T2; command-lists T3 | whichever merges second rebases |
| `docs/design/v1.md`, `docs/project-layer.md` | T6; cache-fallback-warm T6 | whichever merges second rebases |
| `SECURITY.md`, `website/content/security.md` | T7; cache-fallback-warm T11 | whichever merges second rebases |
| `docs/gcp-live-checklist.md` | T8 | 3 |

No level holds two writers of one file.

Contract changes anticipated: none.

## Checks

Check 1270 is owner-run on the sandbox installation, after the release that carries T1–T5, and then `fugaro update`. It uses a repository with two shards, one cache entry each (`shards: [app-a]`, `shards: [app-b]`):
1. **A run that changes only app-a.** It logs a restore (or a miss) for app-a's entry and nothing for app-b's, and writes only app-a's archive.
2. **A run that changes both.** Both entries restore, in the final verify at the latest.
3. **A run that changes neither.** No lazy entry is restored or written.
4. **An agent that planted a link at a root** (a prepared branch): the restore is refused, one warning, the shard runs cold.

Checks 1271–1279 are reserved and unused.

## After-deploy steps

The release that carries T1 adds this line under `### For operators`: "Run `fugaro update` before a repository or a profile writes `shards` on a cache entry" (R7), in T6's release-notes edit. After the update nothing else runs.

## Considered and declined

See `reconciliation.md`, "Considered and declined".
