# Implementation plan: mirror a catalog Dockerfile's downloads

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-12):
- The files reach the Dockerfile as the local image `fugaro-downloads`, mounted with `RUN --mount=from=fugaro-downloads,target=/downloads` (D4070).
- `fugaro image add --download` sets them, and a new `fugaro image set <name>` changes them in place (D4071).
- A download is pinned by `sha256` or `sha512`; its copy is `mirror/<alg>/<hex>` (D4072).
- `fugaro image prune` removes copies no published entry names, and with `--verify` also copies whose bytes do not match (D4073, D4074). No size cap (D4075); a copy pruned under a running build is accepted (D4076); create-without-delete is trusted not to overwrite (D4077).

## Conventions

- `CLAUDE.md`, `.claude/rules/terraform.md` (T2, T11) and `.claude/rules/tests.md` apply:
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
- A project with no downloads publishes the node it publishes today: no `image_downloads` key (F17, R1). Pinned by T3's `TestPublishOmitsEmptyImageDownloads`.
- An older reader of the policy reads every other member with `image_downloads` present (F3, R1). Pinned by T3's `TestPolicyImageDownloadsIsTopLevel`.
- `image prune` deletes nothing under `mirror/` when the node cannot be read (R9). Pinned by T9's `TestImagePruneMirrorFailsClosed`.
- The build identity holds no delete under `mirror/` (R3). Pinned by T2's Terraform test.

## Tasks

### T1: the `downloads` member and its validation

- Acceptance:
  - `config.Download` is `{URL, SHA256, SHA512}`; `config.Entry.Downloads []Download` is `yaml:"downloads,omitempty" json:"-"` (R1).
  - `Download.Key()` answers `mirror/<alg>/<hex>`; `Download.FileName()` the URL's last path segment.
  - Validation is R8's, at the catalog's existing validation; each refusal names the entry and the fix.
  - The settings registry has rows for `image_catalog.entries.*.downloads.*.url`, `.sha256`, `.sha512`; `schemas/settings.schema.json` describes them; the registry figure (`cfmRegistryRows`) and the docs that count it move with them.
- Files: `internal/config/catalog.go`, `internal/config/catalog_downloads_test.go` (new), `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/docs_config_management_test.go`, `docs/config-management/README.md`, `docs/config-management/reconciliation.md`, `docs/config-ownership/audit.md`. Eight: the last five are one row set and one figure, and split they leave `main` red (fence-egress E1 is the same shape).
- Interfaces: produces `config.Download`, `Entry.Downloads`, `Key`, `FileName`.
- Tests: `TestCatalogDownloads*` (each R8 rule, including a URL with userinfo and a file name `..`), the existing `TestRegistryCoversEveryConfigField`, and the Docs census.
- Command: `go test ./internal/config/ -run TestCatalogDownloads -count=1 && go test ./internal/settings/ -run TestRegistry -count=1 && go test ./schemas/ -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestCatalogDownloadsOnImageEntryRefused` fails: the member is an unknown key.
- Depends on: none.
- Commit: `config: a catalog entry's downloads`
- Reviewer tier: standard.

### T2: the mirror condition, its cover and its carrier

- Acceptance:
  - A condition helper for `mirror/` beside `CatalogReadCondition` in `internal/backend/gcp/names.go`.
  - `internal/infra/tf/cover.go` classifies the build identity's `roles/storage.objectViewer` and `roles/storage.objectCreator` under that condition and no other new grant.
  - The installation's Terraform input that carries the catalog conditions (`internal/infra/catalogcheck.go`) carries the mirror condition and its title.
- Files: `internal/backend/gcp/names.go`, `internal/infra/tf/cover.go`, `internal/infra/tf/cover_grants_test.go`, `internal/infra/catalogcheck.go`, `internal/infra/catalogcheck_test.go`.
- Tests: `TestMirrorCondition`, `TestCoverBuildIdentityMirrorGrant`, `TestCatalogCheckVarsCarryMirrorCondition`.
- Command: `go test ./internal/backend/gcp/ -run TestMirrorCondition -count=1 && go test ./internal/infra/tf/ -run TestCoverBuildIdentityMirror -count=1 && go test ./internal/infra/ -run TestCatalogCheckVarsCarryMirror -count=1`
- Red step: `TestCoverBuildIdentityMirrorGrant` fails: the grant is unclassified.
- Depends on: none.
- Commit: `infra: the mirror condition and its cover`
- Reviewer tier: opus with an independent review (IAM).

### T11: the mirror grant and its lifecycle

- Acceptance:
  - `modules/installation/build_identity.tf` binds `roles/storage.objectViewer` and `roles/storage.objectCreator` on T2's condition, and nothing else (R3).
  - The header comment of `build_identity.tf`, which lists every grant the identity holds, names the new one.
  - `bucket.tf`'s noncurrent-version rule names `mirror/` (R5), its comment on that prefix list says why, and the tftest that pins that list moves with it.
  - The golden plans are regenerated (`scripts/gen-golden-plans.sh`).
  - The next release's notes, `### For operators`: run `fugaro update` (it applies the grant).
- Files: `deploy/terraform/gcp/modules/installation/build_identity.tf`, `deploy/terraform/gcp/modules/installation/bucket.tf`, `deploy/terraform/gcp/modules/installation/variables.tf` and the root's, `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`, the golden plans, the next `docs/releases/vX.Y.Z.md`.
- Tests: the tftest's new run on the grant's roles and condition, and its noncurrent-prefix run.
- Command: `terraform fmt -check -recursive deploy/terraform && terraform -chdir=deploy/terraform/gcp/roots/installation init -backend=false && terraform -chdir=deploy/terraform/gcp/roots/installation test && go test -tags terraform ./internal/infra/... -count=1` (as CI's terraform job runs it)
- Red step: the tftest run fails: no binding names the mirror condition.
- Depends on: T2 (the variable's value is what T2's renderer writes).
- Commit: `installation: the build identity reads and creates mirror copies`
- Reviewer tier: opus with an independent review (IAM).

### T3: publish `image_downloads`

- Acceptance: the publisher writes a top-level `image_downloads` (entry name → downloads) derived from the catalog, as `ImageServicesFromCatalog` does for services, and omits it when no entry has downloads; a config that writes no catalog keeps the node's `image_downloads`; update's policy diff counts it; `image_downloads` is a known top-level key; the decoder reads it for its shape only, drops a wrong shape with a warning and never refuses the node over it (R1); the reader answers an entry's downloads from it, and a node without it reads as none.
- Files: `internal/projectpolicy/policy.go`, `internal/projectpolicy/policy_downloads_test.go` (new), `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/cli/publish_downloads_test.go` (new, labelled).
- Interfaces: consumes T1's types; produces `Policy.ImageDownloads` and `ImageDownloadsFromCatalog`.
- Tests: `TestPolicyImageDownloadsIsTopLevel`, `TestImageDownloadsFromCatalog`, `TestPolicyImageDownloadsShapeOnly` (an item R8 would refuse still decodes; a wrong shape is dropped and the node still reads), `TestPublishOmitsEmptyImageDownloads`, `TestPublishKeepsNodeImageDownloads`, `TestUpdateDiffSeesImageDownloads`.
- Command: `go test ./internal/projectpolicy/ -run 'TestPolicyImageDownloads|TestImageDownloadsFromCatalog' -count=1 && go test ./internal/cli/ -run 'TestPublishOmitsEmptyImageDownloads|TestPublishKeepsNodeImageDownloads|TestUpdateDiffSeesImageDownloads' -count=1`
- Red step: `TestImageDownloadsFromCatalog` fails to compile.
- Depends on: T1 (types).
- Commit: `projectpolicy: publish catalog downloads as image_downloads`
- Reviewer tier: opus (the credentials service re-reads the policy on every model call).

### T4: the `downloads` build step

- Acceptance:
  - `CatalogBuildSpec.Downloads []config.Download`; when non-empty, the request carries its own step `downloads` after the clone and before `build` (R2); when empty, the request is what it is today, and the template is untouched.
  - `CatalogBuildSpec`'s check refuses a download R8 refuses.
  - The step does what R2 and R4 say: the bearer token only to `storage.googleapis.com`, an upstream fetch with no credential and `--proto =https --proto-redir =https`, env-only inputs, its own staging directory, the hash of the packed file, `ifGenerationMatch=0` with `412` as success, a mismatching copy replaced by a checked upstream fetch and one warning, a `403` naming `fugaro update`.
  - It packs the checked files into a local image `fugaro-downloads` (`FROM scratch`, each at `/<file name>`).
  - The live test beside the `fugaro-checkout` one builds a Dockerfile that mounts `fugaro-downloads` (U1, Check 1170).
- Files: `internal/backend/gcp/catalog.go`, `internal/backend/gcp/catalog_downloads.go` (new), `internal/backend/gcp/catalog_downloads_test.go` (new), `internal/backend/gcp/live_test.go`.
- Interfaces: consumes T1; produces `CatalogBuildSpec.Downloads` and the step id.
- Tests: `TestCatalogRequestWithoutDownloadsUnchanged`, `TestDownloadsStepOrder`, `TestDownloadsStepRefusesBadCopy`, `TestDownloadsStepScript` (its checks, `ifGenerationMatch`, the `412` and `403` branches, env-only inputs, no `Authorization` or credential config on the upstream fetch, the `--proto` flags), `TestCatalogRequestRefusesBadDownload`; live: `TestLiveCatalogDownloadsMount`.
- Command: `go test ./internal/backend/gcp/ -run 'TestCatalogRequest|TestDownloadsStep|TestTemplateSalt' -count=1`
- Red step: `TestDownloadsStepOrder` fails: no step `downloads`.
- Depends on: T1 (types).
- Commit: `catalog build: a downloads step reads the mirror`
- Reviewer tier: opus with an independent review (a build step that writes to the bucket and feeds the image).
- Owner-run: Check 1170, `go test -tags live ./internal/backend/gcp/ -run TestLiveCatalogDownloadsMount -count=1`, before T4 lands.

### T5: downloads in the record and the staleness check

- Acceptance: R6. The record step writes `downloads_sha256`; `imagecheck.CatalogRecordState` reads it; `imagecheck.CatalogInputs` carries the entry's current digest; the check counts an entry stale when they differ; a record without the field is fresh for an entry with no downloads; `catalogInputsHash` mixes the digest in only when non-empty; `CatalogInputsFingerprint` gains `downloads_sha256,omitempty` and a stale entry names a new `ReasonDownloads`.
- Files: `internal/backend/gcp/catalog.go`, `internal/backend/gcp/catalog_record_test.go`, `internal/imagecheck/check.go`, `internal/imagecheck/check_test.go`.
- Tests: `TestCatalogInputsHashWithoutDownloads`, `TestCatalogRecordDownloads` (gcp); `TestCatalogStaleOnDownloadsChange`, `TestCatalogStaleRecordWithoutDownloadsFieldFresh`, `TestCatalogStaleRetriesAfterDownloadsChange` (imagecheck: a downloads-only change after a failed build is retried, and an old `check.json` stays equal for an entry with no downloads).
- Command: `go test ./internal/backend/gcp/ -run 'TestCatalogInputsHash|TestCatalogRecord' -count=1 && go test ./internal/imagecheck/ -run TestCatalogStale -count=1`
- Red step: `TestCatalogStaleOnDownloadsChange` fails: the entry reads fresh.
- Depends on: T4 (one file, `catalog.go`, and `CatalogBuildSpec.Downloads`).
- Commit: `catalog: an entry's downloads are a build input`
- Reviewer tier: standard.

### T6: every submitter passes the downloads

- Acceptance: `CatalogCheckJobSpec` and `catalogCheckSpec` carry `image_downloads` (R1a); `fugaro image add`/`set`/`update`, the nightly check and its resubmit path fill `CatalogBuildSpec.Downloads` and `CatalogInputs`' digest from the entry; an end-to-end test on `gcpfake` from a catalog with downloads finds the step in the submitted request and the digest in the check's inputs.
- Files: `internal/infra/catalogcheck.go`, `internal/cli/image_check_catalog.go`, `internal/cli/catalog_resubmit.go`, `internal/cli/image_build_catalog.go`, `internal/cli/image_downloads_e2e_test.go` (new, labelled), `internal/cli/catalog_check_spec_test.go`. Six: the spec's two halves and its round-trip test move together.
- Tests: `TestCatalogSubmitCarriesDownloads`, `TestCatalogCheckCarriesDownloads`, `TestCatalogResubmitCarriesDownloads`, and the existing `TestCatalogCheckSpecRoundTripsThroughItsReader` with downloads in its fixture.
- Command: `go test ./internal/cli/ -run 'TestCatalogSubmitCarriesDownloads|TestCatalogCheckCarriesDownloads|TestCatalogResubmitCarriesDownloads|TestCatalogCheckSpec' -count=1 && go test ./internal/infra/ -run TestCatalogCheck -count=1`
- Red step: `TestCatalogSubmitCarriesDownloads` fails: the request has no `downloads` step.
- Depends on: T3 (behaviour: the published key), T5 (behaviour: record and inputs), T11 (behaviour: without the grant every step gets a `403`), T8 (behaviour: update and resubmit read the catalog through `publishedCatalog`), T2 (one file, `catalogcheck.go`).
- Commit: `catalog: builds carry the entry's downloads`
- Reviewer tier: standard.

### T7: `image add --download` and `image set`

- Acceptance:
  - `fugaro image add` takes a repeatable `--download <url>=<alg>:<hex>`; its `--dry-run --json` plan lists them.
  - `fugaro image set <name> --download ... | --no-downloads` replaces an existing entry's list in this machine's project config and makes it live (build, publish) as `image add` does; `--no-apply` and `--dry-run` as on `add`; an agent's session may run it, and on a machine with no local catalog it seeds one from the node through `scanAllowCatalog`, as `image allow` does (R9). An unknown entry is refused naming `fugaro image ls`.
  - Bad values are refused with T1's messages, before anything is written.
- Files: `internal/cli/image_catalog.go`, `internal/cli/image.go` (registers the command), `internal/cli/image_set.go` (new), `internal/cli/image_set_test.go` (new, labelled), `schemas/image-add-plan.schema.json`, `website/content/cli-reference.md` (generated by `go run ./ee/clidoc`). Six: the registration is one line.
- Tests: `TestImageAddDownload`, `TestImageSetReplacesDownloads`, `TestImageSetUnknownEntry`, the clidoc test, and `-run Docs`.
- Command: `go test ./internal/cli/ -run 'TestImageAddDownload|TestImageSet|Docs' -count=1 && go test ./ee/clidoc/ -count=1 && (cd website && npm run check)`
- Red step: `TestImageAddDownload` fails: unknown flag.
- Depends on: T1 (validation is behaviour the command calls).
- Commit: `image: add --download, and image set`
- Reviewer tier: standard.

### T8: the published catalog and `image ls --json`

- Acceptance: `publishedCatalog` and `scanAllowCatalog` reattach the node's `image_downloads` to its entries, as they do `ScanAllow` and `Services` (R1), so `image allow`, `image add` and `image set` on a machine with no local catalog keep every entry's downloads; `catalogEntryRow` gains `downloads: [{url, sha256|sha512, mirrored}]` (R7); the text listing shows `n downloads, m mirrored` per entry with downloads.
- Files: `internal/cli/image_catalog.go`, `internal/cli/image_catalog_test.go`, `internal/cli/image_allow.go`, `internal/cli/image_allow_downloads_test.go` (new, labelled).
- Tests: `TestPublishedCatalogReattachesDownloads`, `TestImageAllowKeepsDownloads`, `TestImageSetKeepsOtherEntriesDownloads`, `TestImageLsDownloads`.
- Command: `go test ./internal/cli/ -run 'TestPublishedCatalogReattachesDownloads|TestImageAllowKeepsDownloads|TestImageSetKeepsOtherEntriesDownloads|TestImageLsDownloads' -count=1`
- Red step: the JSON has no `downloads`.
- Depends on: T7 (one file, `image_catalog.go`), T3 (behaviour: reads `image_downloads`).
- Commit: `image ls: an entry's downloads and their copies`
- Reviewer tier: standard.

### T9: `image prune` removes stale copies

- Acceptance: D4073, D4074 and R9. `fugaro image prune` also deletes each `mirror/` object no entry of the published node names, from a listing alone; with `--verify` it also reads each copy and deletes each whose bytes do not match its name; it deletes nothing under `mirror/` when the node cannot be read; `--dry-run` and `--json` list them; it asks nothing.
- Files: `internal/cli/image_prune.go`, `internal/cli/image_prune_test.go`.
- Tests: `TestImagePruneMirrorUnreferenced`, `TestImagePruneMirrorReadsNothingWithoutVerify`, `TestImagePruneMirrorMismatch` (with `--verify`), `TestImagePruneMirrorKeepsReferenced`, `TestImagePruneMirrorFailsClosed`.
- Command: `go test ./internal/cli/ -run TestImagePruneMirror -count=1`
- Red step: `TestImagePruneMirrorUnreferenced` fails: the object stays.
- Depends on: T3 (behaviour: reads `image_downloads`).
- Commit: `image prune: mirror copies nothing names`
- Reviewer tier: standard.

### T10: docs

- Acceptance: the image catalog folder's index (`docs/project-image-catalog/README.md`; the registry's `docImages` row points at its `spec.md`, which stays as written) and `plugin/skills/images/SKILL.md` say how to declare downloads, the Dockerfile's `RUN --mount=from=fugaro-downloads,target=/downloads`, a local build with `docker buildx build --build-context fugaro-downloads=<dir>` (F14), `image set`, that copies stay until `image prune` removes them (`--verify` for mismatching ones), and that a build of an entry removed while it runs can lose its copy to a prune (D4076).
- Files: `docs/project-image-catalog/README.md`, `plugin/skills/images/SKILL.md`. No website page names catalog keys beyond the generated `cli-reference.md` (T7).
- Tests: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`.
- Command: as above.
- Red step: none; doc task.
- Depends on: T6, T7 (behaviour they describe).
- Commit: `docs: mirrored downloads for catalog images`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2 |
| 1 | T3, T4, T7, T11 |
| 2 | T5, T8, T9 |
| 3 | T6 |
| 4 | T10 |

Critical path: five levels, T1 → T3 → T8 → T6 → T10 as the graph read reports it; T1 → T4 → T5 → T6 → T10 is as long.

Edges kept:
- T3, T4 → T1: interface (the types), but T1 is little more than that interface plus its validation, so a contract would be T1 again.
- T7 → T1: behaviour; the command calls T1's validation.
- T11 → T2: the Terraform variable's value is what T2 renders; a contract would be T2's one helper.
- T5 → T4: one file, `catalog.go`, and the spec field.
- T6 → T3, T5, T8, T11: behaviour (the published key, the record and inputs, `publishedCatalog`, the grant); T6 → T2: one file, `catalogcheck.go`.
- T8 → T7: one file, `image_catalog.go`; T8 → T3: behaviour.
- T9 → T3: behaviour; prune reads `image_downloads`.
- T10 → T6, T7: behaviour it describes.

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`); every interface-only edge leans on T1 or T2, which are the interface.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/backend/gcp/catalog.go` | T4, T5 | 1, 2 |
| `internal/cli/image_catalog.go` | T7, T8 | 1, 2 |
| `internal/infra/catalogcheck.go` | T2, T6 | 0, 3 |
| `internal/cli/image_allow.go` | T8 | 2 |
| `internal/config/catalog.go`, `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/docs_config_management_test.go`, `docs/config-ownership/audit.md` | T1; fence-egress E1; cache-fallback-warm T1 | across plans; the registry figure moves by each plan's rows, whichever merges second rebases |
| `internal/projectpolicy/policy.go`, `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go` | T3; fence-egress E2 | across plans; whichever merges second rebases |

No level holds two writers of one file.

## Estimate

The installed `fugaro plan graph` (0.39.0) printed no estimate line for this plan: it reported the levels (5), the critical path T1 → T3 → T8 → T6 → T10, the bottleneck T1, and no refusal. Any estimate is informational and reserves no budget.

## Checks

Numbers taken: Checks 1170–1179.

- **Check 1170** (owner-run, live, before T4 lands): `go test -tags live ./internal/backend/gcp/ -run TestLiveCatalogDownloadsMount -count=1`. Settles U1: the worker's `docker build` mounts the local `fugaro-downloads` image.
- **Check 1171** (owner-run, after the release and `fugaro update`): on one catalog entry, `fugaro image set <entry> --download <url>=<alg>:<hex>`; the build log shows the fetch, `fugaro image ls --json` shows `mirrored: true`, and a second build's log shows the copy read and no upstream fetch.

## After-deploy steps

`fugaro update` (T11's release notes entry): it applies the mirror grant. Nothing else.

## Considered and declined

- A CLI-side fetch before submitting (the issue's alternative): misses the nightly check job and runs a slow upstream over a laptop (F4).
- Expiring copies by last read: drops exactly the long-idle copies a base upgrade needs (D4073).
- A contract task ahead of T1: no gain (above).
