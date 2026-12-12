# Implementation plan: mirror a catalog Dockerfile's downloads

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-12):
- The files reach the Dockerfile as the local image `fugaro-downloads`, mounted with `RUN --mount=from=fugaro-downloads,target=/downloads` (D4070).
- `fugaro image add --download` sets them, and a new `fugaro image set <name>` changes them in place (D4071).
- A download is pinned by `sha256` or `sha512`; its copy is `mirror/<alg>/<hex>` (D4072).
- `fugaro image prune` removes copies no published entry names, and copies whose bytes do not match (D4073).

## Conventions

- `CLAUDE.md`, `.claude/rules/terraform.md` (T2) and `.claude/rules/tests.md` apply:
  - Hermetic tests: `gcpfake`, `t.TempDir()`, no network. The one live test (T4) is behind the `live` tag and the owner runs it.
  - No secret-shaped literal; no message over 140 characters.
  - A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- Run only the named tests. Before each commit: `go build ./... && gofmt -l . && go vet ./...`.
- Always:
  - An entry with no downloads builds, hashes and records exactly as today (R6).
  - Every byte that enters `fugaro-downloads` is checked against the published checksum first (R4).
  - A schema, the settings registry or a doc changes with the code that needs it.
- Ask first before: a run-time reader of the mirror; a version gate on the published `image_downloads` (F15 says none); any grant beyond R3.
- Never: edit `.github/workflows/`; let the build identity delete or overwrite under `mirror/`; publish `downloads` inside the `image_catalog` block (F3).

## Global constraints and review focus

- An entry without downloads: same request, same inputs hash, no rebuild on update. Pinned by T4's `TestCatalogRequestWithoutDownloadsUnchanged` and T5's `TestCatalogInputsHashWithoutDownloads`.
- A copy whose bytes do not match is never used (R4). Pinned by T4's `TestDownloadsStepRefusesBadCopy`.
- An older reader of the policy still reads it with `image_downloads` present (F3, R1). Pinned by T3's `TestPolicyImageDownloadsIsTopLevel`.
- The build identity holds no delete under `mirror/` (R3). Pinned by T2's Terraform test.

## Tasks

### T1: the `downloads` member and its validation

- Acceptance:
  - `config.Download` is `{URL, SHA256, SHA512}`; `config.Entry.Downloads []Download` is `yaml:"downloads,omitempty" json:"-"` (R1).
  - `Download.Key()` answers `mirror/<alg>/<hex>`; `Download.FileName()` the URL's last path segment.
  - Validation (R8): only on `dockerfile` and `inline` entries; `https` URLs; exactly one of `sha256` (64 hex) or `sha512` (128 hex); file names unique within the entry; at most 32. Each refusal names the entry and the fix.
  - The settings registry has rows for `image_catalog.entries.*.downloads.*.url`, `.sha256`, `.sha512`; the catalog's schema accepts them.
- Files: `internal/config/catalog.go`, `internal/config/catalog_downloads_test.go` (new), `internal/settings/registry.go`, `schemas/fugaro.schema.json`.
- Interfaces: produces `config.Download`, `Entry.Downloads`, `Key`, `FileName`.
- Tests: `TestCatalogDownloads*`, and the existing `TestRegistryCoversEveryConfigField`.
- Command: `go test ./internal/config/ -run 'TestCatalogDownloads' -count=1 && go test ./internal/settings/ -run TestRegistry -count=1 && go test ./schemas/ -count=1`
- Red step: `TestCatalogDownloadsOnImageEntryRefused` fails: the member is an unknown key.
- Depends on: none.
- Commit: `config: a catalog entry's downloads`
- Reviewer tier: standard.

### T2: the mirror grant and its lifecycle

- Acceptance:
  - A condition helper for `mirror/` beside `CatalogReadCondition` in `internal/backend/gcp/names.go`.
  - `modules/installation/build_identity.tf` binds `roles/storage.objectViewer` and `roles/storage.objectCreator` on that condition, and nothing else (R3).
  - `bucket.tf`'s noncurrent-version rule names `mirror/` (R5).
  - The next release's notes, `### For operators`: run `fugaro update` (it applies the grant).
- Files: `internal/backend/gcp/names.go`, `deploy/terraform/gcp/modules/installation/build_identity.tf`, `deploy/terraform/gcp/modules/installation/bucket.tf`, `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`, the next `docs/releases/vX.Y.Z.md`.
- Tests: the tftest's new run on the grant's roles and condition; `TestMirrorCondition`.
- Command: `terraform fmt -check -recursive deploy/terraform && go test -tags terraform ./internal/infra/... -run Installation -count=1 && go test ./internal/backend/gcp/ -run TestMirrorCondition -count=1`
- Red step: the tftest run fails: no binding names the mirror condition.
- Depends on: none.
- Commit: `installation: the build identity reads and creates mirror copies`
- Reviewer tier: opus with an independent review (IAM).

### T3: publish `image_downloads`

- Acceptance: the publisher writes a top-level `image_downloads` (entry name → downloads) derived from the catalog, as `ImageServicesFromCatalog` does for services; `image_downloads` is a known top-level key; the reader answers an entry's downloads from it. A node without the key reads as no downloads.
- Files: `internal/projectpolicy/policy.go`, `internal/projectpolicy/policy_downloads_test.go` (new).
- Interfaces: consumes T1's types; produces `Policy.ImageDownloads` and `ImageDownloadsFromCatalog`.
- Tests: `TestPolicyImageDownloadsIsTopLevel` (a reader that does not know the key lists it in UnknownKeys and reads the rest), `TestImageDownloadsFromCatalog`.
- Command: `go test ./internal/projectpolicy/ -run 'TestPolicyImageDownloads|TestImageDownloadsFromCatalog' -count=1`
- Red step: `TestImageDownloadsFromCatalog` fails to compile.
- Depends on: T1 (types).
- Commit: `projectpolicy: publish catalog downloads as image_downloads`
- Reviewer tier: opus (the credentials service re-reads the policy on every model call).

### T4: the `downloads` build step

- Acceptance:
  - `CatalogBuildSpec.Downloads []config.Download`; when non-empty, the request carries a step `downloads` after the clone and before `build` (R2); when empty, the request is byte-identical to today's.
  - Per file the step reads `mirror/<alg>/<hex>` and checks it; on a miss fetches the URL, checks it, writes the copy with `ifGenerationMatch=0`; on a mismatching copy fetches upstream, checks, uses it and prints one warning line (R4). A failed fetch or check fails the build, naming the URL.
  - It packs the checked files into a local image `fugaro-downloads` (`FROM scratch`, each at `/<file name>`).
  - The live test beside the `fugaro-checkout` one builds a Dockerfile that mounts `fugaro-downloads` (U1, Check 1170).
- Files: `internal/backend/gcp/catalog.go`, `internal/backend/gcp/catalog_downloads.go` (new), `internal/backend/gcp/catalog_downloads_test.go` (new), `internal/backend/gcp/live_test.go`.
- Interfaces: consumes T1; produces `CatalogBuildSpec.Downloads` and the step id.
- Tests: `TestCatalogRequestWithoutDownloadsUnchanged`, `TestDownloadsStepOrder`, `TestDownloadsStepRefusesBadCopy`, `TestDownloadsStepScript` (the script's checks and its `ifGenerationMatch`); live: `TestLiveCatalogDownloadsMount`.
- Command: `go test ./internal/backend/gcp/ -run 'TestCatalogRequest|TestDownloadsStep' -count=1`
- Red step: `TestDownloadsStepOrder` fails: no step `downloads`.
- Depends on: T1 (types).
- Commit: `catalog build: a downloads step reads the mirror`
- Reviewer tier: opus with an independent review (a build step that writes to the bucket and feeds the image).
- Owner-run: Check 1170, `go test -tags live ./internal/backend/gcp/ -run TestLiveCatalogDownloadsMount -count=1`, before T4 lands.

### T5: downloads in the record and the inputs

- Acceptance: the record step writes `downloads_sha256` (sha256 of the sorted `alg:hex` list, `""` for none); `imagecheck.CatalogRecordState` reads it; the check counts an entry stale when it differs; `catalogInputsHash` mixes it in only when non-empty (R6).
- Files: `internal/backend/gcp/catalog.go`, `internal/backend/gcp/catalog_record_test.go`, `internal/imagecheck/check.go`, `internal/imagecheck/check_test.go`.
- Tests: `TestCatalogInputsHashWithoutDownloads`, `TestCatalogRecordDownloads`, `TestCatalogStaleOnDownloadsChange`, `TestCatalogRecordWithoutDownloadsFieldFresh`.
- Command: `go test ./internal/backend/gcp/ -run 'TestCatalogInputsHash|TestCatalogRecord' -count=1 && go test ./internal/imagecheck/ -run TestCatalogStale -count=1`
- Red step: `TestCatalogStaleOnDownloadsChange` fails: the entry reads fresh.
- Depends on: T4 (one file, `catalog.go`, and `CatalogBuildSpec.Downloads`).
- Commit: `catalog: an entry's downloads are a build input`
- Reviewer tier: standard.

### T6: every submitter passes the downloads

- Acceptance: `fugaro image add`/`set`/`update` and the nightly check fill `CatalogBuildSpec.Downloads` from the entry (the check job from the published `image_downloads`); an end-to-end test on `gcpfake` publishes an entry with downloads and finds the step in the submitted request.
- Files: `internal/cli/image_build_catalog.go`, `internal/cli/image_check_catalog.go`, `internal/cli/image_downloads_e2e_test.go` (new).
- Tests: `TestCatalogSubmitCarriesDownloads`, `TestCatalogCheckCarriesPublishedDownloads`.
- Command: `go test ./internal/cli/ -run 'TestCatalogSubmitCarriesDownloads|TestCatalogCheckCarriesPublishedDownloads' -count=1`
- Red step: `TestCatalogSubmitCarriesDownloads` fails: the request has no `downloads` step.
- Depends on: T3 (behaviour: the check reads `image_downloads`), T5 (behaviour: the record and hash), T4 through T5.
- Commit: `catalog: builds carry the entry's downloads`
- Reviewer tier: standard.

### T7: `image add --download` and `image set`

- Acceptance:
  - `fugaro image add` takes a repeatable `--download <url>=<alg>:<hex>`; its `--dry-run --json` plan lists them.
  - `fugaro image set <name> --download ... | --no-downloads` replaces an existing entry's list in this machine's project config and makes it live (build, publish) as `image add` does; `--no-apply` and `--dry-run` as on `add`. An unknown entry is refused naming `fugaro image ls`.
  - Bad values are refused with T1's messages, before anything is written.
- Files: `internal/cli/image_catalog.go`, `internal/cli/image_set.go` (new), `internal/cli/image_set_test.go` (new), `schemas/image-add-plan.schema.json`, `website/content/cli-reference.md`.
- Tests: `TestImageAddDownload`, `TestImageSetReplacesDownloads`, `TestImageSetUnknownEntry`, and `-run Docs` for the reference.
- Command: `go test ./internal/cli/ -run 'TestImageAddDownload|TestImageSet|Docs' -count=1`
- Red step: `TestImageAddDownload` fails: unknown flag.
- Depends on: T1 (validation is behaviour the command calls).
- Commit: `image: add --download, and image set`
- Reviewer tier: standard.

### T8: `image ls --json` lists downloads

- Acceptance: `catalogEntryRow` gains `downloads: [{url, sha256|sha512, mirrored}]`, `mirrored` from one object stat each; the text listing shows `n downloads, m mirrored` per entry with downloads (R7).
- Files: `internal/cli/image_catalog.go`, `internal/cli/image_catalog_test.go`.
- Tests: `TestImageLsDownloads`.
- Command: `go test ./internal/cli/ -run TestImageLsDownloads -count=1`
- Red step: the JSON has no `downloads`.
- Depends on: T7 (one file, `image_catalog.go`).
- Commit: `image ls: an entry's downloads and their copies`
- Reviewer tier: standard.

### T9: `image prune` removes stale copies

- Acceptance: `fugaro image prune` also deletes each `mirror/` object no entry of the published catalog names, and each whose bytes do not match its name; `--dry-run` and `--json` list them; it asks nothing (D4073).
- Files: `internal/cli/image_prune.go`, `internal/cli/image_prune_test.go`.
- Tests: `TestImagePruneMirrorUnreferenced`, `TestImagePruneMirrorMismatch`, `TestImagePruneMirrorKeepsReferenced`.
- Command: `go test ./internal/cli/ -run TestImagePruneMirror -count=1`
- Red step: `TestImagePruneMirrorUnreferenced` fails: the object stays.
- Depends on: T3 (behaviour: reads `image_downloads`).
- Commit: `image prune: mirror copies nothing names`
- Reviewer tier: standard.

### T10: docs

- Acceptance: the image catalog doc (`docs/project-image-catalog/`, the registry's `docImages`) and `plugin/skills/images/SKILL.md` say how to declare downloads, the Dockerfile's `RUN --mount=from=fugaro-downloads,target=/downloads`, a local build with `docker buildx build --build-context fugaro-downloads=<dir>` (F14), `image set`, and that copies stay until `image prune` removes them.
- Files: `docs/project-image-catalog/spec.md` or its how-to sibling, `plugin/skills/images/SKILL.md`, `website/content/` page on images if it names catalog keys.
- Tests: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`, and `npm run check` in `website/` if a website page changed.
- Command: as above.
- Red step: none; doc task.
- Depends on: T6, T7 (behaviour they describe).
- Commit: `docs: mirrored downloads for catalog images`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2 |
| 1 | T3, T4, T7 |
| 2 | T5, T8, T9 |
| 3 | T6 |
| 4 | T10 |

Critical path: T1 → T4 → T5 → T6 → T10, five levels.

Edges kept:
- T3, T4, T7 → T1: interface (the types), but T1 is little more than that interface plus its validation, so a contract would be T1 again.
- T5 → T4: one file, `catalog.go`, and the spec field.
- T6 → T3, T6 → T5: behaviour; the submitters read the published key and write the record.
- T8 → T7: one file, `image_catalog.go`.
- T9 → T3: behaviour; prune reads `image_downloads`.
- T10 → T6, T7: behaviour it describes.

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`); every interface-only edge leans on T1, which is the interface.

T2 has no edge, but it must ship in the same release as T6: without the grant the `downloads` step gets a 403. Whoever cuts the release checks both are in.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/backend/gcp/catalog.go` | T4, T5 | 1, 2 |
| `internal/cli/image_catalog.go` | T7, T8 | 1, 2 |
| `internal/config/catalog.go` | T1 | 0 |
| `internal/backend/gcp/names.go` | T2 | 0 |

No level holds two writers of one file.

## Estimate

The installed `fugaro plan graph` (0.39.0) printed no estimate line for this plan: it reported the levels (5), the critical path T1 → T4 → T5 → T6 → T10, the bottleneck T1, and no refusal. Any estimate is informational and reserves no budget.

## Checks

Numbers taken: Checks 1170–1179.

- **Check 1170** (owner-run, live, before T4 lands): `go test -tags live ./internal/backend/gcp/ -run TestLiveCatalogDownloadsMount -count=1`. Settles U1: the worker's `docker build` mounts the local `fugaro-downloads` image.
- **Check 1171** (owner-run, after the release and `fugaro update`): on one catalog entry, `fugaro image set <entry> --download <url>=<alg>:<hex>`; the build log shows the fetch, `fugaro image ls --json` shows `mirrored: true`, and a second build's log shows the copy read and no upstream fetch.

## After-deploy steps

`fugaro update` (T2's release notes entry): it applies the mirror grant. Nothing else.

## Considered and declined

- A CLI-side fetch before submitting (the issue's alternative): misses the nightly check job and runs a slow upstream over a laptop (F4).
- Expiring copies by last read: drops exactly the long-idle copies a base upgrade needs (D4073).
- A contract task ahead of T1: no gain (above).
