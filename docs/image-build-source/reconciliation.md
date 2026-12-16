# Reconciliation: image build source

Amends `spec.md` (issue #5658, as filed). Where this disagrees with the spec, this wins. Checked against `origin/main` at 05b0f57b3a on 2026-12-15; the round-3 review re-checked the cited claims at 2dc02833c9.

One capability: a catalog build says which commit it builds, and `image ls` shows the commit an image was built from. No capability map.

## Assumptions

- A1. "Every catalog build" covers the three ways one is submitted: `fugaro image build <entry>` (`runImageBuildCatalog`), `fugaro update`'s catalog stage, and the nightly catalog check job. The last two share one submit (`catalogCheckTarget.submit`).
- A2. A prebuilt-image entry (`config.SourceImage`) is only smoked and clones nothing, so it has no source line.
- A3. "Short sha" means the first seven hex characters.
- A4. The behaviour of what gets built does not change: this is output only, plus two additive `--json` fields.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The commit a build is pinned to | `catalogTarget.commit` (image build), `rec.SourceCommit` or the staged context commit in `catalogCheckTarget.submit` (update, nightly) |
| The built commit, after the build | the catalog record `builds/catalog/<entry>/image.json`, written by `catalogRecordStep` (`internal/backend/gcp/catalog.go`): `source_commit`, `context_commit` (`imagecheck.CatalogRecordState`) |
| The branch head during update | `catalogGuard` resolves it (`catalog.Resolve`) and compares it in `copyBehind` |
| "The branch moved on" | `copyBehind`'s warning `image catalog: <entry> is at a different commit than its last build; run …` (D4003) |
| `image ls` reading the record | `catalogEntryDigest` (`internal/cli/image_catalog.go`) decodes the whole record and keeps only `ImageDigest` |

## Findings

- **F1 (Exists).** The commit `image build` picks is one of three, as the issue guesses. In `catalogTarget.commit`: the checkout's HEAD when `pinsTheCheckoutHead()` (run in a checkout of the entry's own repository, with no `--ref` and no context); otherwise the commit the copy resolved (`catalog.Resolve`, the head of the definition's branch or `--ref`); for an inline entry outside its checkout, `catalog.ResolveRef` (a remote head). An entry with a context is pinned to the staged context commit (D1395). `refuseUnpushedCommit` already refuses a checkout HEAD the remote does not have.
- **F2 (Rule).** update rebuilding the last build's commit is deliberate: D3811(a) (`docs/catalog-builds-are-the-projects/reconciliation.md`: "a base-image rebuild moves no source"), kept by D4003 (`docs/update-after-0-39-0/reconciliation.md`: "Out of scope, warn"). The `catalogResubmitter` comment says a rebuild "moves no source and reads no repository". The issue's Expected agrees: it asks that the line *say* so, not that update move the source (D4310).
- **F3 (Gap).** Nothing prints the commit. `image build` prints `fugaro: Cloud Build build <id> of <image> submitted; log: …` to the run log only (`TestImageBuildWritesALog` pins that it is off the default view) and ends `built <image>@<digest> (Cloud Build build <id>)`. update captures the nested build's output and prints it only on failure; its line is `rebuilt N catalog image(s) FROM this release's base image: <names>` (`reportCatalogBuilds`, `internal/cli/init_images_catalog.go`).
- **F4 (Gap).** update's head is known only in the guard stage, which runs before the first cloud step. `catalogGuard` keeps no head per entry, so the catalog stage cannot say "the branch moved on" without carrying it there. No new read is needed: the guard already resolves it.
- **F5 (Gap).** `catalogRebuild` (`runCatalogResubmit`) returns only an error, and about fifteen tests stub it with that signature. The stage takes the rebuilt commit from what the guard already read (D4315), not from a changed signature or a new read.
- **F6 (Wrong).** The issue says the Cloud Build substitutions carry no commit. That is true of the substitutions (`_REPO_URL`, `_BASE_BRANCH`, `_ENTRY`, …), but the commit reaches the build as step env `COMMIT` (pin, clone and record steps) and as the image label `org.opencontainers.image.revision`. The build already knows it; only the CLI does not say it. No substitution is added.
- **F7 (Gap).** The record holds no repository and no branch. The line takes them from the entry's definition at submit (`Source.Repo`, `Source.Branch`; the assigned repository for an inline entry); in the checkout-HEAD case the branch is the checkout's own (`HEAD` when detached), since that is what is built. A definition that names no branch prints the repository alone. No record field is added.
- **F8 (Exists).** `image ls --json` (`catalogLsOut`, `catalogEntryRow`) carries `digest`; adding `source_commit` and `context_commit` is additive under "a field never changes meaning". The console reads it (`imageEntryAt` in `console/src/shared/new-ops.ts`, contract `console/docs/json-contract.md` §6.30) and ignores unknown keys, so the new fields break nothing there; the contract table gains their rows. No reader outside the binary decodes the catalog record itself, and no schema in `schemas/` describes it.
- **F9 (Gap, declined here).** In the checkout-HEAD case the clone and the record use the checkout's HEAD, but the Dockerfile copy is read at the branch head (`writeCatalogDockerfile` with `t.source()`, then `commit` ignores `src.Commit`). The two can differ. Read in the code, not run. Out of scope (D4313): follow-up issue #5698.
- **F11 (Gap).** No output surface carries a resubmit's commit. `runCatalogResubmit` calls `catalogResubmitter.Resubmit`, which calls `catalogCheckTarget.submit` and returns only the build id; `submitOne` (the nightly) writes only its lease notes. Resubmit returns the source beside the id, `runCatalogResubmit` prints its line (in an update that output is captured and printed on failure), and `submitOne` adds it to its notes (R1).
- **F12 (Gap).** For an entry with a context, a rebuild is pinned to the staged context commit (`catalogResubmitInputs` reads it from the bucket), which the guard does not read and which can differ from the record's `context_commit`. update's own line therefore names such an entry without a sha; R1's line, which `submit` builds from the pinned commit, names it. The guard resolves the head with the context dropped (`guardEntry`) and `copyBehind` compares it to `source_commit`, which stays the moved-on test. The guard skips inline entries, so update names an inline entry without a sha too.
- **F13 (Gap).** `image build`'s reporter has no mid-step info line (`internal/report`: `Step` has only end states), and the existing submit line goes to the run log only. The source line reaches the default view the way `catalogBuildBanner` does, on stderr, between the submit and the wait (B1).
- **F14 (Gap).** A `--ref` build is pinned to that ref, not to the definition's branch (`pinsTheCheckoutHead` requires `t.ref == ""`; the copy resolves the ref). Its line names the ref as the branch, with `branch head` (B1).
- **F10 (Rule).** update's output is compact by the owner's standing rule, so update gets one line per fact, not the two-line submit/end pair (D4311).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4310 | What commit does update's catalog rebuild build? (F2) | Keep D3811/D4003: the last build's commit; the line names it and, when the branch moved, the `image build` command | **As recommended** (2026-12-15): update moves no source |
| D4311 | Where does the source line show? (F3, F10) | `image build`: `<entry>: building <repo>@<branch> at <sha> (<why>)` on the default view at submit, and the end line names the sha. update: `<entry>@<sha>` in its rebuilt line, plus one line per entry whose branch moved on | **As recommended** (2026-12-15) |
| D4312 | What does `image ls` show? (F8) | A short-sha column beside the digest; `--json` adds `source_commit` and `context_commit` | **As recommended** (2026-12-15) |
| D4313 | Fix the checkout-HEAD Dockerfile mismatch here? (F9) | No: a follow-up issue | **As recommended** (2026-12-15): out of #5658's scope; filed as #5698 |
| D4314 | (resolution) The three reasons | `branch head` (the copy or ref resolved it), `checkout HEAD` (`pinsTheCheckoutHead`), `last build's commit` (a resubmit, including the staged context commit) | resolution |
| D4315 | (resolution) The guard's commits reach the catalog stage | `catalogGuard` records, per Dockerfile entry with no context, the `source_commit` its last build recorded on the engine; the catalog stage reads them, so it makes no read of its own and `reportCatalogBuilds` keeps its signature. An entry with nothing recorded is named without a sha. The moved-on line is `copyBehind`'s warning alone, reworded to name both shas, so a moved entry gets one line, not two | resolution |
| D4316 | (resolution) The nightly job | Its log gets the same line from the shared submit; nothing else changes | resolution |

## Open tensions and items

None.

## Checks taken

- Check 1280 (owner-run, after the release and `fugaro update`): `fugaro image build <entry>` prints the source line and names the sha at the end, and `fugaro image ls` shows the same sha beside the digest.

## UNVERIFIED

- U1. F9 is read from the code, not exercised. The follow-up issue says so.
- U2. Whether a `docs_*_test.go` pins an `image ls` column indirectly: a name grep found none. The task's targeted run (`-run Docs`) settles it.
