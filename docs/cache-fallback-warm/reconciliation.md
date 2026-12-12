# Reconciliation: cache fallback, rollover and warm

Checked against `main` at `cd6558874f`, 2026-12-11. Where this file and `spec.md` disagree, this file wins.

One capability (a workflow's cache entry, `internal/cache` and the runner's restore and write-back), so no capability map.

## Assumptions

- A1. "Entry" is one item of a workflow's `cache:` list (`config.CacheEntry`, `internal/config/config.go:1321`), in `fugaro.yaml` or a project-layer profile (`config.Profile.Cache`, `layer.go:664`), or the Node default (`config.DefaultCache`, `nodepm.go:147`).
- A2. "Newest" is the archive created last, by the object's creation time. It is not the one read or touched last (F3).
- A3. A review run neither reads nor writes the cache today (`restoreCaches`, `writeback`, G12). Nothing here changes that: a review run never falls back and never runs `warm`.
- A4. Both issues are one change set: #5264's own notes say it complements #5263.

## Findings

- **F1 (Wrong, a live bug).** The runner names archives `cache/<slug>/<workflow>/<key>.tar.zst` (`cache.ObjectKey`, `internal/cache/key.go:317`). A run's storage token is cut to `runs/`, `locks/`, `tokens/` and `cache2/` of its repository (`identitywire.StorageCacheRoot`, `runscope.go:248`; `credsvc/storagetoken.go:132-147`). Nothing rewrites the prefix. On an installation that serves the token route (`runner.go:1040`), GCS refuses every restore and every write-back: they are logged as "cache restore failed" and "cache write-back failed", and no run has a cache. It is fixed outside this plan (D3970, F16).
- **F2 (Gap).** The object name is the bare key hash, so "the same entry" cannot be found. The spec's own note proposes an entry ID. Resolution R1.
- **F3 (Gap).** `cache.Store` has no listing. `blobx.Bucket` embeds gocloud's `*blob.Bucket`, whose `List` returns `ModTime`. On GCS that is the object's `Updated` (`gocloud.dev/blob/gcsblob/gcsblob.go:493`), and `Touch`, which `Restore` and `Save` call (`cache.go:75`, `:151`), bumps it. Ordering by `ModTime` would therefore keep the archive last restored first for ever. The creation time is `storage.ObjectAttrs.Created`, read through `ListObject.As`. Off GCS, `Touch` is a no-op, so a hermetic test needs an injected order. The boundary token can list: its condition carries `objectListPrefix` (`storagetoken.go:139`), and spike U3 listed under `cache2/` (`docs/job-model/spike-rs0.md:14`).
- **F4 (Conflict with the spec's own rejected alternative).** A fallback restores the old archive and adds to it, so the cache only grows, which is the spec's objection to overwriting. A bad file inside a valid archive (a truncated jar) also rides every fallback forward. So `rollover` bounds a bad archive's life (as #5264 says) only if a fallback never crosses a period. Unbounded, an entry grows to `DefaultMaxBytes` (8 GiB); `Save` then returns `ErrTooLarge` and no archive is written again. Settled by D3973.
- **F5 (Gap).** If restore and write-back fall in different periods, the run writes the new period's archive from the old period's content, which defeats the rollover. Resolution R3.
- **F6 (Gap, the spec's own open question).** A fallback widens the reach of what a run leaves. Today an archive reaches only runs whose tree hashes to its key, and `Save` never overwrites. With the newest archive winning across the entry's prefix (D3972), one coding run on any branch, including an abandoned or prompt-injected one, becomes the restore for every miss in that workflow and period, the default branch's runs included. Their `build` and `warm` then run with that content and the workflow's secrets. It widens no write: any coding run's agent already fills the cache it writes. The owner took this trade knowingly (D3972). SECURITY.md states it (F17).
- **F7 (Gap).** `restoreCaches` runs before the workflow's secrets are fetched and before the agent's environment is built (`runner.go:4389`, then `fetchWorkflowSecrets` at `:4429`, then `r.env` at `:4595`). Resolution R5.
- **F8 (Gap).** Write-back recomputes the key from the final tree (`writeback`, `lockcache.go`), so after a key-file change the end-of-run key is not the one the run started with. Settled by D3971 as amended and D3975.
- **F9 (Rule).** `warm` is shell. `config.ExecutableKeys` (`scope.go:357`) and `Profile.HasExecutable` (`layer.go:687`) list every key that runs as shell. Resolution R6.
- **F10 (Gap).** Three readers decode `fugaro.yaml` strictly at the installation's release, not the launcher's: the credentials service (`config.RepoOf`, `config.go:1856`, `:1892`), Cloud Build's render, and the orchestrator daemon (command-lists F2). The runner upgrades itself to the launcher's release. An installation that has not been updated refuses, loudly, a file that writes `warm` or `rollover`. Resolution R7.
- **F11 (Gap).** The runner already runs one repository command outside the verify stages: `runRender` (`internal/runner/artifact.go:285`), with `procgroup.Run`, `childFence`, `r.env`, the redactor and a log tail. `warm` follows its execution, but not its run-record writes (`r.rec.Stage` and `StageTiming`, `artifact.go:302`, `:323`). Resolution R4.
- **F12 (Gap).** These state today's behaviour: `docs/design/v1.md` (line 1034 names `cache/…`), `docs/project-layer.md`, `schemas/fugaro.schema.json` (cache items are `additionalProperties: false`), `schemas/project-layer.schema.json`, the layer's validation (`layer.go:1237`), and the `workflows.*.cache` settings help (`internal/settings/meta_workflows.go:159`).
- **F13 (Verified, no change).** The bucket already expires `cache2/`: 30 days after the custom time (`bucket.tf:52`), 180 days after creation (`bucket.tf:62`, `cache_age_days`), and noncurrent versions (`bucket.tf:139`). No Terraform change. An archive therefore does expire, in spite of the spec's "never expires", but at least 180 days after it was written.
- **F14 (Gap, found in review).** Adding the key to `ExecutableKeys` reaches past `internal/config`:
  - `executableKeyValues` refuses an unknown key (`internal/cli/config_publish.go:577-579`), so every `config publish` would fail until it renders `warm`. `TestExecutableKeyValuesCoversEveryExecutableKey` (`config_publish_executable_test.go:268`) pins this.
  - `TestExecutableKeysMatchDocs` (`internal/config/docs_scope_test.go:159`) pins the `executable-keys` list in `docs/project-layer.md`.
  - `workflowExecutableChanges` (`internal/cli/workflow.go:563`) reads keys as scalar paths, so a `warm` inside the `cache` list reads as empty on both sides and passes the gate. `writersExecutableKey` (`writers_table.go:127`) and `layerAnnounceKeys` (`run_layer.go:26`) do not name it either.
  - Resolution R6.
- **F15 (Gap, found in review).** A launcher decodes the project layer strictly (`ParseProjectLayer`, `layer.go:799-801`). A profile carrying a new key would be refused by every older launcher, in every repository of the project. Resolution R7.
- **F16 (Gap, found in review).** On the no-route path (`runner.go:1033-1036`) the bucket opens on the job's own account, whose condition covers `runs/`, `cache/` and `locks/` (`deploy/terraform/gcp/modules/project/sa.tf:20`), not `cache2/`. H0 must pick the root by how the bucket was opened. Otherwise it breaks caches that work today.
- **F17 (Gap, found in review).** `SECURITY.md:67` names `cache/<slug>/`, and `SECURITY.md:513` describes what runs of one repository share. Neither states F6. `website/content/security.md` is generated from `SECURITY.md` (`go run ./internal/clidoc`, `.claude/rules/credentials-service.md`).
- **F18 (Gap, round 2).** The job account's bucket grant is object-name clauses only (`gcp.ProjectBucketCondition`, `internal/backend/gcp/names.go:697-714`), with no `objectListPrefix` clause, so it cannot LIST (`deploy/terraform/terraform_test.go:6396` says as much). On the no-route path every fallback would be refused. Settled by D3977.
- **F19 (Gap, round 2).** `warm` runs in the checkout before the agent starts. `npm install` can rewrite a lockfile, and `mvn` creates `target/`. A tracked change would enter the agent's tree and diff, and would leave the start key false. Settled by D3976.
- **F20 (Gap, round 2).** An entry ID over paths, base, toolchain and period alone gives two entries of one workflow, with the same `paths` and different `key` patterns, one prefix, so a fallback would cross between them. R1 hashes the key patterns too (not the key files' contents).
- **F21 (Gap, round 2).** T1 lets a profile carry `warm` at level 0. If T5, which runs it, reached `main` before the gates of F14, a `warm` could change with no `--executable-changes` line. The plan orders T5 after T8 and T9.
- **F22 (Gap, round 3).** The settings registry must hold a row for every yaml leaf of the layer (`TestRegistryCoversEveryConfigField`, `internal/settings/registry_test.go:138`). It holds `profiles.*.cache.*.key` and `.paths` only (`registry.go:933-934`), beside their meta (`meta_layer.go`), their schema defaults (`schemas/settings.schema.json`) and the write allow-list (`internal/cli/settings_set.go:259-260`). The new fields and their rows change together (T1).
- **F23 (Gap, round 3).** Every run except a review restores caches (`lockcache.go:222`). A diagnose run promises that no repository command runs at all (`runner.go:259-265`); evaluate, commit-reports and rebase runs run no build. Settled by D3978.
- **F24 (Gap, round 3).** The runner commits with `git add -A` (`gitops.go:802`), so an untracked, un-ignored file `warm` creates enters the pull request. Settled by D3980.
- **F25 (Gap, round 3).** The bucket opens on the job's own account on two paths: a run with no ticket (`OpenRunBucket`, `runner.go:981-983`) and a service with no storage route (`:1033-1036`). F16 and D3977 apply to both.

## Resolutions

- **R1. Entry ID in the name.** An archive is `<root><slug>/<workflow>/<entry>/<key>.tar.zst`, with the root chosen by H0 (F16) and held in `cache.Store.Root`.
  - `<entry>` is a SHA-256 over a `fugaro-cache-entry-v1` header, the key patterns, the base image, the toolchain, the paths and the period (F20).
  - `<key>` is today's key with the period added.
  - A fallback lists `…/<entry>/` and restores the object with the latest `Created` (F3), once. On any failure it carries on cold; a corrupt archive is discarded as `Restore` does today.
  - Only on the token route (D3977). Where the bucket opened on the job's own account (F25), a miss is a miss, with one info line.
- **R2. Rollover values.** `week` (ISO week, UTC, so 2027-01-01 is `2026-W53`), `month` (calendar month, UTC) and `none`. Absent means `month` (D3973). The period goes into both hashes as `rollover month 2026-12`; `none` writes nothing. The docs say in one line that `none` lets an entry grow until it is too large to write, and keeps a bad archive until the 180-day rule (F4, F13).
- **R3. One period per run.** The period is read once, at restore, and reused at write-back.
- **R4. Logs only.** A fallback logs `cache restored from fallback` with the source key, and a `warm` or a skipped write logs its outcome. There is no new run-record field, no `r.rec.Stage` value and no `StageTiming` entry.
- **R5. `warm` seeds a miss (D3971, amended by the owner).**
  - Only in a coding run: one whose stages run the repository's build and test (implement, hotfix, follow-up). Never in a review, diagnose, evaluate, commit-reports or rebase run (D3978).
  - At the end of bootstrap, once the secrets are fetched and the agent's environment and budget exist, and before the first stage, the runner warms each entry that has a `warm`, whose start key was read, and whose exact key missed. A plain miss, a fallback hit and a failed fallback all count as a miss.
  - It runs the command once, in the checkout, as `runRender` runs its command, but under `miseFence` and `provisionEnv(r.env, "")` rather than `childFence` and `r.env` (docs/fence-egress D4054, D4057, 2026-12-11): the job's network, so a first run can download. That is wider than `mise install`'s residual: `warm` also holds the workflow's secrets, and on a follow-up it runs build files the agent wrote, so a hostile branch can send those secrets out and reach the metadata server (docs/fence-egress F19, D4061, kept by the owner). A fenced agent can also plant code in an entry without `warm` that a later networked `warm` runs (F20, D4062, accepted).
  - Afterwards, tracked files `warm` changed go back to `HEAD` (D3976), and untracked, un-ignored paths it created are removed (D3980), with one warning giving the counts. Ignored files stay, so cache paths inside the checkout keep working.
  - If it exits 0, the runner saves the archive under the start key at once, before the agent starts, so the run leaves a cache whether it then succeeds or fails. A run cancelled before the save skips it, as `writeback` skips caches on a cancel today.
  - A failure, timeout or start error logs one warning; nothing is written and the run carries on.
  - Each command is bounded by `timeouts.verify`, and all the commands together by the restore's own bound (`restoreBound`) a second time. Each eager save is bounded only by the run's budget (D3979), so a slow cold start costs once and the cache then exists.
  - A hit runs nothing, and neither does an exact restore that failed on anything but not-found: the archive may exist. An entry the restore bound skipped, before or after its key was read, is neither warmed nor written.
- **R6. Executable.**
  - `workflows.*.cache.warm` joins `ExecutableKeys`, and a profile entry with `warm` makes `HasExecutable` true.
  - `config publish`'s gate renders each profile cache entry's `warm`.
  - `fugaro workflow`'s and the settings writers' gates compare the `cache` list's `warm` values.
  - The layer announcement names a profile's `warm`.
  - The `executable-keys` list in `docs/project-layer.md` changes in the same task.
- **R7. Readers.** No launch gate: an old reader refuses loudly, not silently (CLAUDE.md, "A writer never judges a reader's release"). `fugaro update` of this release raises the required-CLI stamp (`docs/required-version-stamp/`), so after it an older launcher is told to upgrade before it reads anything. The keys' docs and the release notes' `### For operators` say, in one line: run `fugaro update` before a repository or a profile uses `warm` or `rollover`.
- **R8. The move to entry names.** It changes every archive's name once. Old archives are left to expire (F13). Runs of the release behind keep reading and writing their own names, so `update` with runs in flight changes nothing they hold.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3970 | How is F1, the dead cache root, fixed? | A hotfix now, outside this plan | **Hotfix now.** Owner, 2026-12-11. It is the prerequisite H0 of the plan. F16 adds that the root follows how the bucket was opened. |
| D3971 | When does `warm` run? | At write-back, only when the key's archive is absent, against the final tree | First answer: **after the restore, as the issue says** (not the recommendation). **Amended by the owner, 2026-12-11:** `warm` runs only on a miss, eagerly, and a 0 exit writes the archive at once, so a run that later fails still leaves a cache (R5). The owner confirmed R5's reading the same day: a fallback restore is a miss, and the eager save is an entry's only write. |
| D3972 | Which archives may a fallback restore? | Only those written by a fresh run whose key files the agent left unchanged | **Any run's archive of the entry** (not the recommendation). Owner, 2026-12-11. No metadata; the latest created wins. The trade is stated in F6. |
| D3973 | How do fallback and rollover combine? | Fallback stays inside one period; every entry rolls over monthly unless `rollover: none` | **As recommended.** Owner, 2026-12-11. |
| D3974 | What shape is `warm`? | The commands' shape in the file's version: a string in version 1, a list in version 2 | **As recommended.** Owner, 2026-12-11. The version-2 form is T10, after command-lists T1. |
| D3975 | After D3971: may write-back save under a key `warm` never checked (the agent changed a key file)? | No | **Skip the write (default).** The owner had no preference, 2026-12-11. Under D3971 as amended, an entry with `warm` is written only by its eager save. It is never written at the end of the run: the next run on a changed tree misses, warms and writes. An entry without `warm` is written at the end as today. |
| D3976 | What happens to work-tree changes `warm` makes (F19)? | Revert tracked changes to `HEAD`, warn with the count, keep untracked files | **As recommended.** Owner, 2026-12-11 (round-2 review). |
| D3977 | A fallback on the no-route path, whose account cannot LIST (F18)? | No fallback there: exact keys and `warm` only, one info line; no Terraform change | **As recommended.** Owner, 2026-12-11 (round-2 review). F25 extends it to the no-ticket path. |
| D3978 | Which runs may run `warm` (F23)? | Coding runs only | **As recommended.** Owner, 2026-12-11 (round-3 review). |
| D3979 | Does the eager save share the warms' bound? | No: the warms share `restoreBound`; each save is bounded by the run's budget only | **As recommended.** Owner, 2026-12-11 (round-3 review). |
| D3980 | Untracked, un-ignored files `warm` creates (F24)? | Remove those that were not there before it, and warn with the count; ignored files stay | **As recommended.** Owner, 2026-12-11 (round-3 review). |

Considered and declined:
- Overwriting an archive when its checksum changes (the spec's own rejected alternative).
- A fallback across periods (D3973), and a `fallback:` switch per entry (D3973).
- Ordering fallback candidates by `ModTime` (F3).
- A list clause on the job account's grant (D3977).

## Open tensions

None. D3971 as amended and D3975 agree: an entry with `warm` is written once, early, under the key `warm` ran for.

## Open items

- H0, the cache-root hotfix (D3970), is written in [h0-cache-root.md](h0-cache-root.md). It carries F16 and F25, and names the field `cache.Store.Root`. Every fallback task builds on it.
- A follow-up to file, not in this plan: the strict project-layer decode (`ParseProjectLayer`, `layer.go:799-801`) refuses a whole published layer over one key an older launcher does not know. CLAUDE.md's "Independent components ignore what they do not know" argues for ignoring an unknown profile key there. R7 relies on the required-CLI stamp meanwhile.

## UNVERIFIED

- That live runs log "cache restore failed" today (F1). Verified in code only; Check 1130's first step reads it live.
- That a boundary token lists `cache2/<slug>/<workflow>/<entry>/` on live GCS, and that `ListObject.As` yields `Created` on that route. Check 1130.
- That `fugaro update` raises the required-CLI stamp to its own release, and not to an earlier one (R7).
