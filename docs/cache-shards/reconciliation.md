# Reconciliation: restore a cache entry only when a shard that uses it runs

Checked against `main` at `b050ad1a84`, 2026-12-15. Where this file and `spec.md` disagree, this file wins.

One capability (a cache entry's `shards` key and a lazy restore), so no capability map.

## Assumptions

- A1. "Entry" is one item of a workflow's `cache:` list or of a project-layer profile's (`config.CacheEntry`, `config.Profile.Cache`). The Node default (`config.DefaultCache`) is never written by a person and takes no `shards`.
- A2. "Shard" is a `config.Shard` of a version-2 `commands.test` list, named in `Shard.Name`.
- A3. A review run neither reads nor writes the cache (`restoreCaches`, G12). Nothing here changes that.
- A4. The issue builds on [docs/cache-fallback-warm](../cache-fallback-warm/): its `rollover` and `warm` keys and its fallback. Its T1, T2 and T3 are merged (`CacheEntry.Rollover`, `CacheEntry.Warm`, the schemas, `cache.Store.RestoreNewest`); its T4 (fallback in the runner) and T5 (`warm`) are not. No plan holds a shared `restoreEntry`: the lazy step's task extracts it (D4302).

## What the repository already has

| Spec concept | In the repository |
| --- | --- |
| Restore at bootstrap, one entry after another | `restoreCaches` (`internal/runner/lockcache.go`), bounded by `restoreBound`, appends each entry's `cacheSlot` to `r.caches` |
| "A shard runs" | `executeShards` (`internal/verify/shards.go`), called by `runSharded` for every test verify |
| "The agent's own run of that shard" | `fugaro verify test [--shard]`, served by the runner (`verifyServer.serve`, `internal/runner/verifyserve.go`) into the same `verify.Run` |
| Write-back, immutable, never empty | `writeback` over `r.caches`; `cache.Store.Save` |
| Validation against the workflow's shards | `validateShards` (`internal/config/shards.go`), beside `validateCacheEntry` at `validate.go` and `layer.go` |

## Findings

- **F1 (Gap).** The spec names two triggers, "a verify, or the agent's own run of that shard". They are one. An agent runs a shard only through `fugaro verify test`, which asks the runner's socket to run it; the runner's own verifies (`verifyAttempt` in `gate.go`, the final verify, `rebase.go`) call `verify.Run` too. All of them reach `executeShards`, so one hook there covers every path. A shard the agent runs by hand in its own shell never reaches it and stays cold; the build rule says to use verify, and nothing enforces it. Resolution R1.
- **F2 (Gap).** `verify` knows nothing of the cache, and its `Settings` are a JSON file the local `fugaro verify` also reads. The hook is code, a field of `verify.Options` the runner's callers set; the local command sets none. Resolution R1.
- **F3 (Gap, security).** Bootstrap restores into a tree the agent has not touched. A lazy restore runs after the agent has had it: it could have planted a symlink at or above a root so the extraction lands in `.git`, `~/.claude` or the runner's credentials, and could have edited a lockfile to pick which archive restores. `writeback` re-checks links for the same reason (`cache.CheckLinks`). Resolution R2, R3.
- **F4 (Gap).** `verifyServer.serve` freezes the agent and runs the verify under one deadline (`StepDeadline(timeouts.verify)`), and `executeShards` adds its own `timeouts.verify` clock. A restore inside either charges the archive's download to the test. D4301 settles it: the restore has its own bound and neither clock includes it. Resolution R4.
- **F5 (Gap).** The spec's write-back rule, "only if it was restored or one of its shards ran", has one case: a lazy entry is restored only when a shard is about to run, so "restored" implies "ran". The rule is "a shard of the entry ran". An entry no shard ran is not written, even though its paths may exist. Resolution R5.
- **F6 (Gap).** A verify may run again (a rerun, a later pick, the final verify). Restoring an entry twice would overwrite what the first shard run had already built in it. Resolution R5.
- **F7 (Gap).** `validateCacheEntry` takes one entry and knows no shard names; it is called from `validate.go` (a workflow) and `layer.go` (a profile), each beside `validateShards` for the same document. The spec's "a name that is not one of the workflow's shards" needs the names passed in at both sites. A profile's `cache` and a repository's `commands.test` do come from different documents: `resolveWorkflows` overlays key by key and replaces a list whole, then `Resolve` runs `Validate` on the merged config (`internal/config/resolve.go`). A name check there would refuse every launch of a repository whose test is not sharded as the profile expects. D4303 settles it. Resolution R6.
- **F8 (Gap).** Adding `shards` to `CacheEntry` reaches past `internal/config`:
  - `schemas/fugaro.schema.json` and `schemas/project-repos.schema.json` close a cache item with `additionalProperties: false`.
  - `TestRegistryCoversEveryConfigField` pins the settings registry to every yaml leaf, so the registry row, its meta, its schema default and the write allow-list (`internal/cli/settings_set.go`) change in the same task as the field.
  - `docs/design/v1.md`, `docs/project-layer.md` and SECURITY.md describe the cache.
- **F9 (Gap).** Three readers decode `fugaro.yaml` strictly at the installation's release (the credentials service, Cloud Build's render, the orchestrator daemon), and a launcher decodes the project layer strictly. An installation that has not run `fugaro update` refuses, loudly, a file that writes `shards`. Same as cache-fallback-warm F10 and F15. Resolution R7.
- **F10 (Gap).** The spec says nothing of `warm` on a lazy entry. The cache-fallback-warm plan runs `warm` at the end of bootstrap, which would download every app's dependencies on every cold run and defeat the issue. D4300 settles it. Resolution R8.
- **F11 (Gap).** `build` and `lint` verifies never run a shard, so they never restore a lazy entry. A repository whose `commands.build` needs the cache leaves `shards` off that entry. Resolution R9.
- **F12 (Gap).** The runner's own verifies are not all coding runs: a rebase run runs a test verify, a review run runs none with a cache. The lazy step follows the same run-kind rules as bootstrap restore: never a review run; `warm` only in coding runs (cache-fallback-warm D3978).

## Resolutions

- **R1. One hook.** `verify.Options` gains `BeforeShards func(ctx context.Context, names []string)`. `runSharded` calls it once, after it has selected the shards and before any shard's clock starts, with the names of the shards that will run. Every runner call of `verify.Run` sets it to the run's lazy step; the local command sets none (F1, F2).
- **R2. The key is the start key.** A lazy entry's key is read at bootstrap, from the checkout the agent has not touched, and kept in its slot. The restore uses it later. An agent that edits a lockfile cannot choose the archive (F3). Write-back recomputes the key from the final tree, as today.
- **R3. Links re-checked, and the root opened without following one.** Right before a lazy restore the runner runs `cache.CheckLinks` again over the entry's paths; a refusal logs `cache skipped` and the shard runs cold (F3). A check then extract can be raced, and `extract` calls `os.MkdirAll` and `os.OpenRoot` on the root path, which follow a link above it. `extract` knows no base (only the caller does: the checkout or `HOME`), and walking from `/` would refuse a trusted link such as macOS `/var`. T9 pairs each root with its base, walks from the base without following links and extracts inside that handle, so the lazy restore fails closed even if the agent's freeze does not hold.
- **R4. Time.** One hook call has one bound, `restoreBound(timeouts.total)`, shared by every entry it restores (restore, fallback, `warm` and its eager save per R8) and capped by the finalize deadline, so N shards never cost N bounds and never eat the finalize reserve. The agent's own Bash timeout (`timeouts.verify` plus `bashTimeoutSlack`, `runner.go`) is widened by the same cap, or the frozen agent would see a timeout on a verify that passed. The verify's clocks do not count it: the outer deadline (the served verify's and the runner's own `verifyAttempt`) is widened by that cap rather than cancelled and reset, because a cancel reports `Canceled`, not a timeout, and the final verify's retry after a timeout reads the latter; `executeShards`' own clock starts after the hook. A timeout or failure carries on cold, and nothing fails the run (D4301, F4).
- **R5. Once, and written back if a shard ran.**
  - The hook restores an entry at most once per run: the first time a shard that names it is about to run. A failed or timed-out attempt is not retried.
  - The entry joins `r.caches` for write-back at that moment, and only then. An entry no shard ran is never written (F5, F6).
  - A shard that ran and failed still counts: write-back is as today, whatever the run's outcome.
- **R6. Validation by shape only.** `shards` must be a non-empty list of names matching the shard-name rule (`shardNameRE`) with no duplicate. Names are not checked against the document's shards, in a file or after a merge (D4303): `Validate` judges the merged config at every launch. The runner logs one warning at bootstrap for an entry naming no shard of the run, and never restores it (F7).
- **R7. Readers.** No launch gate. `fugaro update` of the release carrying this raises the required-CLI stamp as cache-fallback-warm R7 does, and the release notes' `### For operators` say: run `fugaro update` before a repository or a profile writes `shards` (F9).
- **R8. `warm` on a lazy entry runs in the lazy step, strictly guarded** (D4300, D4304, D4305). On a miss (a fallback hit counts as one) in a coding run, `warm` runs there under the same fence as cache-fallback-warm R5, but only if `HEAD` is still the commit the run started from, the working tree is clean and the key recomputed now equals the start key. Just before it runs, the entry's roots are emptied, so nothing the agent pre-filled is saved. Otherwise it is skipped with one line and nothing is written early. An entry whose lazy `warm` was skipped by the guard is written back at the end like an entry without `warm`, because `warm` never ran for its key; this is the one exception to cache-fallback-warm D3975 (an entry that has `warm` is written only by its eager save) and is what D4305's text told the owner. An entry whose `warm` ran stays written only by its eager save. Why: lazily it runs after this run's agent has had the tree. Unguarded, it would run agent-written build files with the job's network and the workflow's secrets and save an archive the agent shaped under the start key; a clean tree alone is not enough, since a committed `postinstall` leaves the tree clean and the lockfile key unchanged. The strict guard means a lazy `warm` seeds only in a run whose agent has changed nothing yet; `HOME` is writable by the agent and stays an accepted risk, as docs/fence-egress D4062. A clean tree at `HEAD` also makes R5's cleanup (tracked files back to `HEAD`, new un-ignored files removed) unable to delete the agent's work. The eager save after a 0 exit runs inside the hook's bound (R4), not after it; the run's budget alone bounds it only for bootstrap `warm`. An entry with `warm` is never written at the end of the run (cache-fallback-warm D3975). Nothing about `warm` runs at bootstrap for a lazy entry (F10).
- **R9. Tests only.** A lazy entry is restored for test verifies, and nowhere else. The docs say so and what to do when a build needs it (F11).
- **R10. Logs only.** A lazy restore logs the entry, the shards that triggered it and the outcome (`cache restored`, `cache miss`, `cache restored from fallback`); there is no new run-record field or stage (cache-fallback-warm R4).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4300 | When does `warm` run for an entry that has `shards` (F10)? | Lazily, in the same step as the restore | **As recommended.** Owner, 2026-12-15. R8. |
| D4301 | How is a lazy restore's time counted (F4)? | Its own bound, outside the verify's clocks | **As recommended.** Owner, 2026-12-15. R4. |
| D4302 | How is this ordered against cache-fallback-warm T4 and T5? | After both, with one `restoreEntry` that bootstrap and the lazy step share | **As recommended.** Owner, 2026-12-15. The lazy step's task (T4) starts only after both merge and extracts the shared function itself, since neither plan builds one. |
| D4303 | A profile's `cache` entry names a shard a repository's `commands.test` does not have (F7)? | Warn and skip at run time; validate by shape only | **As recommended.** Owner, 2026-12-15 (round-1 review). Departs from the spec's "`validate` refuses a name that is not one of the workflow's shards", which a merged config cannot honour. |
| D4304 | May a lazy `warm` run unguarded after the agent has edited the tree? | No: only on a clean tree and an unchanged key | **As recommended.** Owner, 2026-12-15 (round-1 review). R8; narrows D4300. **Amended after review (D4305).** |
| D4305 | Round 2 found D4304's guard lets agent-committed build files, a planted `~/.npmrc` and pre-filled roots through. What now? | Strict guard: `HEAD` equal to the start commit, roots emptied before `warm`, `HOME` an accepted risk | **As recommended.** Owner, 2026-12-15 (round-2 review). R8. Alternatives declined: refusing `warm` with `shards`; accepting the risk. |

Considered and declined:
- Guessing the shards at bootstrap from the diff: a new run has no change yet (the spec's own reason).
- A shim or a hook on the agent's shell so a hand-run shard restores too (F1): it would put the cache in the agent's reach.
- Restoring a lazy entry for `build` and `lint` verifies (R9).
- Refusing `warm` with `shards` (D4300, D4304, D4305).
- Making `shards` an executable key: it is not shell, and `warm` already is one under cache-fallback-warm's gates; D4305's guard bounds when `warm` runs.
- Refusing a `shards` name the document's tests lack (D4303).
- Reading the key at the lazy moment (R2): an agent-edited lockfile would pick the archive.

## Open tensions

None.

## Open items

- None. The one exception to cache-fallback-warm D3975 in R8 (an entry whose lazy `warm` the guard skipped is still written at the end of the run) was confirmed by the owner on 2026-12-15, as recommended: it stands, as D4305 says.

## UNVERIFIED

- U1. Whether the freeze that a served verify takes always holds on every OS the runner runs on. `freeze_linux.go` says it can fail and detects that after the verify. T9's link-safe open makes the restore safe either way; Check 1270 reads the rest.
- U2. Whether a cache root inside the checkout that is not ignored makes a restore dirty the tree, which `verifyServer.serve` reads as a not-clean record. Bootstrap has the same property today; T4's test reads it.
- U3. That the lazy restore, run while the agent is frozen, does not trip the freeze's own checks on live Cloud Run. Check 1270 reads it; the owner runs it.
