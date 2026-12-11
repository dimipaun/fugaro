# Reconciliation: cache fallback, rollover and warm

Checked against `main` at `cd6558874f`, 2026-12-11. Where this file and `spec.md` disagree, this file wins.

One capability (a workflow's cache entry, `internal/cache` and the runner's restore and write-back), so no capability map.

## Assumptions

- A1. "Entry" is one item of a workflow's `cache:` list (`config.CacheEntry`, `internal/config/config.go:1321`), in `fugaro.yaml` or a project-layer profile (`config.Profile.Cache`, `layer.go:664`), or the Node default (`config.DefaultCache`, `nodepm.go:147`).
- A2. "Newest" is the archive created last (its object's creation time), not the one read last.
- A3. A review run neither reads nor writes the cache today (`restoreCaches`, `writeback`, G12), and nothing here changes that: it never falls back and never runs `warm`.
- A4. Both issues are one change set: #5264's own notes say it complements #5263.

## Findings

- **F1 (Wrong, a live bug).** The runner names archives `cache/<slug>/<workflow>/<key>.tar.zst` (`cache.ObjectKey`, `internal/cache/key.go:318`). A run's storage token is cut to `runs/`, `locks/`, `tokens/` and `cache2/` of its repository (`identitywire.StorageCacheRoot`, `runscope.go:248`; `credsvc/storagetoken.go`). On an installation that serves the token route (`runner.go:1040`, `OpenOnToken`), every restore and every write-back is refused, logged as "cache restore failed" and "cache write-back failed", and no run has a cache. Fixed outside this plan (D3970).
- **F2 (Gap).** The object name is the bare key hash, so "the same entry" cannot be found. The spec's own note proposes an entry ID. Resolution R1.
- **F3 (Gap).** `cache.Store` has no listing. `blobx.Bucket` embeds gocloud's `*blob.Bucket`, whose `List` returns each object's `ModTime` (its creation time on GCS) with no metadata. The run's boundary token can list its prefixes: the condition carries `objectListPrefix` (`storagetoken.go:139`) and spike U3 listed under `cache2/` (`docs/job-model/spike-rs0.md`).
- **F4 (Conflict with the spec's own rejected alternative).** A fallback restores the old archive and adds to it, so the cache only grows, which the spec rejects for overwriting. A bad file inside a valid archive (a truncated jar) also rides every fallback forward, so `rollover` bounds a bad archive's life (as #5264 says) only if a fallback never crosses a period. Without a bound an entry grows to `DefaultMaxBytes` (8 GiB), after which `Save` returns `ErrTooLarge` and no archive is written again. Settled by D3973.
- **F5 (Gap).** A run whose restore and write-back fall in different periods would write the new period's archive from the old period's content, defeating the rollover. Resolution R3.
- **F6 (Gap, the spec's own open question).** A fallback widens what a run may restore: today only runs with the same key read an archive. It does not widen what a run may write: any coding run's agent already fills the cache it writes, under whatever key its key files give. Settled by D3972.
- **F7 (Gap).** The issue places `warm` "after the restore", but `restoreCaches` runs before the workflow's secrets are fetched and the agent's environment is built (`runner.go:4389`, then `fetchWorkflowSecrets` at `:4429` and `r.env` at `:4595`). Resolution R5. Timing settled by D3971 (not the recommendation) and D3975.
- **F8 (Gap).** Write-back recomputes the key from the final tree (`writeback`, `lockcache.go`), so after a key-file change the archive's key is not the one `warm` checked at the start. Settled by D3975.
- **F9 (Rule).** `warm` is shell. `config.ExecutableKeys` (`scope.go:357`) and `Profile.HasExecutable` (`layer.go:687`) list every key that runs as shell; `config publish`'s `--executable-changes` gate reads them. `warm` must join both. Resolution R6.
- **F10 (Gap).** Three readers decode `fugaro.yaml` strictly at the installation's release, not the launcher's: the credentials service (`config.RepoOf`), Cloud Build's render and the orchestrator daemon (command-lists F2). The runner upgrades itself to the launcher's release. An installation not yet updated refuses a file that writes `warm` or `rollover`, loudly. Resolution R7.
- **F11 (Gap).** The runner already runs one repository command outside the verify stages: `runRender` (`internal/runner/artifact.go:285`) with `procgroup.Run`, `childFence`, `r.env`, the redactor and a log tail. `warm` follows it. Secrets stay in place until Run's deferred `removeSecretFiles`.
- **F12 (Gap).** Places that state today's behaviour: `docs/design/v1.md` (line 1034 names `cache/…`), `docs/project-layer.md`, `schemas/fugaro.schema.json` (`cache` items are `additionalProperties: false`), `schemas/project-layer.schema.json`, and the layer's own validation (`layer.go:1237`).
- **F13 (Verified, no change).** The bucket's lifecycle rules already cover `cache2/`: delete 30 days after the custom time (`bucket.tf:52`), and purge noncurrent versions (`bucket.tf:139`). `Save` and `Restore` set the custom time (`Touch`), so an old period's archives expire 30 days after their last read. No Terraform change.

## Resolutions

- **R1. Entry ID in the name.** An archive is `cache2/<slug>/<workflow>/<entry>/<key>.tar.zst`. `<entry>` is a SHA-256 over a `fugaro-cache-entry-v1` header, the base image, the toolchain, the paths and the rollover period; `<key>` is today's key with the period added. A fallback lists `…/<entry>/` and restores the object with the newest `ModTime`, one attempt only: on any failure it carries on cold, and a corrupt archive is discarded as `Restore` does today.
- **R2. Rollover values.** `week` (ISO week, UTC), `month` (calendar month, UTC) and `none`. Absent means `month` (D3973). The period is written into both hashes as `rollover month 2026-12`; `none` writes nothing.
- **R3. One period per run.** The period is read once, at restore, and reused at write-back.
- **R4. Logging.** A fallback logs `cache restored from fallback` with the source key; a skipped write logs why. Logs only: no new run-record field.
- **R5. Where `warm` runs.** At the end of bootstrap, once secrets are fetched and the agent's environment exists, before the first stage: each entry that has a `warm` and a key runs it once, in the checkout, as `runRender` runs its command. It is bounded by `timeouts.verify` and the run's budget. A failure or timeout warns and carries on; it never fails the run.
- **R6. Executable.** `workflows.*.cache.warm` joins `ExecutableKeys`, and a profile cache entry with `warm` makes `HasExecutable` true.
- **R7. Readers.** No launch gate: an old reader refuses loudly, not silently (CLAUDE.md, "A writer never judges a reader's release"). The release notes' `### For operators` is "run `fugaro update`" before a repository adds `warm` or `rollover`, and the key's docs say so in one line.
- **R8. The move to entry names** changes every archive name once. Old archives are left to expire (F13). Runs of the release behind keep reading and writing their own names, so `update` with runs in flight changes nothing they hold.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3970 | How is F1, the dead cache root, fixed? | A hotfix now, outside this plan | **Hotfix now.** Owner, 2026-12-11. It is the prerequisite H0 of the plan. |
| D3971 | When does `warm` run? | At write-back, only when the key's archive is absent, against the final tree | **After the restore, as the issue says** (not the recommendation). Owner, 2026-12-11. R5 places it at the end of bootstrap (F7). |
| D3972 | Which archives may a fallback restore? | Only those written by a fresh run whose key files the agent left unchanged | **Any run's archive of the entry** (not the recommendation). Owner, 2026-12-11. No metadata; newest wins. |
| D3973 | How do fallback and rollover combine? | Fallback stays inside one period; every entry rolls over monthly unless `rollover: none` | **As recommended.** Owner, 2026-12-11. |
| D3974 | What shape is `warm`? | The commands' shape in the file's version: a string in version 1, a list in version 2 | **As recommended.** Owner, 2026-12-11. |
| D3975 | After D3971: may write-back save under a key `warm` never checked (the agent changed a key file)? | No: write only when `warm` passed for the same key the archive gets | **Skip the write (default).** Owner had no preference, 2026-12-11. A run that changed a key file writes no archive for an entry with `warm`; the next run on that tree falls back, warms and writes. |

Considered and declined: overwriting an archive when its checksum changes (the spec's own rejected alternative); a fallback across periods (D3973); a `fallback:` switch per entry (D3973).

## Open tensions

None. D3971 and D3975 pull the same way: `warm` checks the starting tree, and only an archive under that tree's key is written.

## Open items

- H0, the cache-root hotfix (D3970), is not written yet. Every fallback task builds on `cache2/`.

## UNVERIFIED

- That live runs log "cache restore failed" today (F1). Verified in code only; Check 1130 covers the live read.
- That a downscoped token lists `cache2/<slug>/<workflow>/<entry>/` on live GCS. Spike U3 listed the repository's prefix; the deeper prefix should follow. Check 1130.
- Which runs open the bucket on the job's own credentials (the no-route fallback, `runner.go:1033`), and whether that account reaches `cache2/`.
