# Reconciliation: mirror a catalog Dockerfile's downloads

Checked against `main` at `9149a64649`, 2026-12-12. Where this file and [spec.md](spec.md) disagree, this file wins.

## Assumptions

- A1. "Catalog entry" means an entry of the project's `image_catalog` (`config.Catalog`), the one the project layer publishes and `fugaro update` and the nightly check build. A repository's own derived image is out of scope.
- A2. The downloads are build inputs only: nothing at run time reads the mirror.
- A3. "The project's bucket" is the runs bucket the installation module creates (`deploy/terraform/gcp/modules/installation/bucket.tf`).

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| `images: catalog: <name>: source: {dockerfile, path}` | `image_catalog: entries: [{name, source: {kind, repo, path, branch, context}}]` (`config.Catalog`, `config.Entry`, `config.Source`; `localcfg.Config.ImageCatalog`) |
| Named build context | `fugaro-checkout`: the checkout reaches the entry's build as a local image (`catalogCloneImage`, `internal/backend/gcp/catalog_clone.go`) |
| A build step Fugaro writes | `catalogBuildSteps` and the request's own steps (`CatalogBuildRequest`, `internal/backend/gcp/catalog.go`) |
| Prefix-scoped bucket grants | `CatalogReadCondition`, `CatalogRecordsCondition` (`internal/backend/gcp/names.go`), bound in `modules/installation/build_identity.tf` |
| Expiry by prefix | the lifecycle rules of `modules/installation/bucket.tf`, each scoped by `matches_prefix` |
| Rebuild when inputs change | `catalogInputsHash` and `imagecheck.CatalogRecordState` (definition sha256, context sha256, base epoch) |
| Removing what nothing names | `fugaro image prune` (`internal/cli/image_prune.go`), shared images only today |

## Findings

- **F1 (Wrong).** `--build-context` cannot be used: the catalog build runs the template's plain `docker build` on `gcr.io/cloud-builders/docker`, which has no buildx, and a request with the flag fails at it (`catalogCloneImage`'s comment records the failure). → D4070.
- **F2 (Wrong).** The issue's YAML shape is not the catalog's. → `downloads` is a member of `config.Entry`.
- **F3 (Rule).** The published node's `image_catalog` block decodes strictly (`projectpolicy`'s `catalogEntryMembers`, `DisallowUnknownFields`; the comment on `config.Entry.Services` records it as its own F20). A new member inside an entry would make every older reader, the credentials service included, refuse the whole policy while runs are in flight. → R1.
- **F4 (Gap).** The issue lets either the build or the CLI fetch on a miss. Builds are submitted by `fugaro update`, `fugaro image add` and the nightly check job (`SubmitCatalog` callers in `internal/cli/image_build_catalog.go` and `internal/cli/image_check_catalog.go`); a CLI-side fetch would not cover the check job and would run a slow upstream over a laptop's link. → R2.
- **F4a (Gap, from review).** The nightly check job never reads the published node: it reads `FUGARO_CATALOG_CHECK_SPEC`, which `fugaro update` renders (the struct `infra.CatalogCheckJobSpec`, written by `internal/infra/catalogcheck.go`'s `catalogCheckSpec` function, read into the struct `catalogCheckSpec` by `readCatalogJobEnv` in `internal/cli/image_check_catalog.go`; the resubmit path in `internal/cli/catalog_resubmit.go` builds the same spec). Its catalog drops `json:"-"` members. → R1a.
- **F5 (Gap).** The build identity can read the catalog definitions and write its record, nothing else in the bucket (`build_identity.tf`). It needs to read and create under `mirror/`. → R3.
- **F6 (Gap).** The catalog definitions are operator-written because a build that could write one could choose every repository's image (`CatalogReadCondition`'s comment, PIC4). A build-written mirror is safe only if no copy is trusted on its name. → R4.
- **F7 (Exists, with a gap).** No lifecycle rule matches a new `mirror/` prefix, so copies already never expire: "kept while referenced" needs no rule. The bucket is versioned, and the noncurrent-version rule's prefix list does not name `mirror/`, so a pruned copy would leave a noncurrent version forever. → R5, D4073.
- **F8 (Gap).** A change to an entry's downloads alone would not rebuild it: the record's inputs do not include them. → R6.
- **F9 (Gap).** `fugaro image ls --json` rows (`catalogEntryRow`) carry no downloads. → R7.
- **F10 (Gap).** `fugaro image add` is flags-only, and no command edits an entry. → D4071.
- **F11 (Gap).** The issue names copies by sha256 but its own example pins Kafka by sha512, the only checksum Apache publishes. → D4072.
- **F12 (Gap).** A `kind: image` entry builds nothing, so downloads on it mean nothing. → R8.
- **F13 (Gap).** The issue does not say where in the image each file lands or what makes an entry valid. → R8.
- **F14 (Gap).** With D4070 the Dockerfile is not unchanged outside Fugaro: a local build passes `--build-context fugaro-downloads=<dir>` (buildx). → documented in T10.
- **F15 (Gap).** A check job one release behind ignores the new spec field and submits a build with no `fugaro-downloads` image; the entry's mount then fails the build, loudly. It is not silent, and it converges at `fugaro update`, so no version gate (CLAUDE.md, "A writer never judges a reader's release"). The name an absent local image falls back to, `docker.io/library/fugaro-downloads`, is an official-images name no user can publish.
- **F16 (Gap).** A first fetch from a slow upstream still pays the slow download once, inside the build's 3600 s timeout (`CatalogBuildRequest`). Accepted: the issue's goal is every later build.
- **F17 (Rule, from review).** A new top-level policy key is not free for an older CLI: its launch gate (`internal/cli/launch_budget.go`), `policy show`, `project show` and `repos ls` (`refuseUnknownPolicyKeys`) refuse a node with an unknown key, and an older publisher refuses to publish over it. `image_scan_allow` already took this posture; it is limited to projects that use the feature. → R1.
- **F18 (Gap, from review).** The IAM cover (`internal/infra/tf/cover.go`) admits `roles/storage.objectViewer` for the build identity only under `CatalogReadCondition` and has no `roles/storage.objectCreator` row for it; an unclassified grant warns on every update. The grant's condition reaches Terraform through a variable, as `var.catalog_check`'s conditions do. → T2, T11.
- **F19 (Gap, from review).** The check job submits up to four builds at once (`catalogBuildsAtOnce`), so two entries naming one file race to create its copy. → R2.
- **F20 (Gap, from review).** The new grant widens what an entry's own Dockerfile could do if the build's network fence were broken (`RUN --network=host` reaching the metadata server; unproven live, docs/shared-jobs-default/contract-build-token.md): it could create a wrong-bytes object under a name a real copy needs. That is squatting, not poisoning: no build uses it (R4), and it blocks the copy until `image prune` removes it. Accepted.
- **F21 (Gap, from review).** The URL and file name reach a build script and a build context. → R8.

## Resolutions

- **R1.** `Entry.Downloads` is `json:"-"`, like `Services`. The publisher writes a top-level `image_downloads` key (entry name → list), added to the known top-level keys beside `image_services` and `image_scan_allow`, and **omits it when no entry has downloads**, so a project that does not use the feature publishes the node it publishes today (F17). The machine's own reading of the published catalog (`publishedCatalog`, `internal/cli/image_catalog.go`) reattaches the downloads as it does `ScanAllow`, and so does every other seed of this machine's config from the node (`scanAllowCatalog`, `internal/cli/image_allow.go`, which reattaches `Services` and `ScanAllow` today): a seed that dropped them would publish an `image_downloads` without them (round-2 review). The publisher keeps the node's `image_downloads` when this machine's config writes no catalog, as it keeps `image_services` and `image_scan_allow` (`project_cmd.go`, `lc.ImageCatalog != nil`). The policy decoder reads `image_downloads` for its shape only and never refuses the node over it: the credentials service decodes the node on every model call, and an R8 limit a later release loosens must not stop runs on a service one release behind (round-3 review). A value of the wrong shape is dropped with a warning. R8 is enforced by the writers and by the build request (R2).
- **R1a.** The two structs, `infra.CatalogCheckJobSpec` and `internal/cli`'s `catalogCheckSpec`, gain `image_downloads`, filled the way `ImageScanAllow` is (F4a).
- **R2.** The build fetches. A Fugaro-written step `downloads`, placed after the clone and before `build` in `catalogBuildSteps`, runs per file: read `mirror/<alg>/<hex>`, verify; on a miss fetch the URL, verify, write the copy with `ifGenerationMatch=0`; then pack the verified files into the local image `fugaro-downloads` (`FROM scratch`, each file at `/<basename>`). The build request refuses a download R8 refuses before it submits. The URL and checksum reach the step through its env only. The step's bearer token goes to `storage.googleapis.com` only: the upstream fetch sends no `Authorization` header and no credential config, with `curl --proto =https --proto-redir =https` (round-3 review; the identity is the shared registry's writer, so a token sent to a URL an agent can set would let it poison every catalog image); it stages in a directory of its own outside the checkout, and the hash it checks is of the very file it packs. A `412` on the create means another build wrote the copy first and counts as success (F19). A `403` fails the build naming `fugaro update` as the fix (the grant is not applied yet); it does not fall back to upstream. A file whose fetch or check fails fails the build, naming the URL. An entry with no downloads gets no step, and the step is the request's own, never the template's (`images/derived/cloudbuild.yaml`), so `TemplateSalt` moves for no entry.
- **R3.** A new conditioned grant on the build identity: `roles/storage.objectViewer` and `roles/storage.objectCreator` on `mirror/` (a condition helper beside `CatalogReadCondition`). No delete, so no overwrite. Applied by `fugaro update`'s Terraform.
- **R4.** The checksum comes from the published policy (operator-written), never from the build. The `downloads` step checks every byte it reads, copy or upstream, before it enters `fugaro-downloads`. A copy that does not match is not used: the step fetches upstream, checks, uses that, and prints one warning line; it cannot replace the bad copy (R3), `fugaro image prune` removes it (D4073).
- **R5.** Add `mirror/` to the noncurrent-version rule's `matches_prefix` in `bucket.tf`.
- **R6.** The record gains `downloads_sha256` (sha256 of the sorted `alg:hex` list, `""` for none), a new field name, and `imagecheck.CatalogInputs` gains the entry's current digest; the check counts an entry stale when the two differ, so a record written before the field (`""`) is fresh for an entry with no downloads. That comparison is what rebuilds; `catalogInputsHash` is only a label (D3469), and mixes the digest in only when non-empty. The retry back-off's `imagecheck.CatalogInputsFingerprint` carries the digest too (`omitempty`, so an existing `check.json` stays equal for an entry with no downloads), so a downloads-only change after a failed build is retried (round-2 review).
- **R7.** `catalogEntryRow` gains `downloads: [{url, sha256 | sha512, mirrored}]`, `mirrored` read with one object stat each: a copy exists, not that it is verified (builds verify it). Additive.
- **R8.** Validation, where the catalog is validated today (the project config's load in `internal/localcfg` and `image add`) and in `image set`: downloads only on `dockerfile` and `inline` entries; each URL `https`, with no userinfo, no query, and no whitespace, quote or `$`; exactly one of `sha256` (64 hex) or `sha512` (128 hex); the file name is the URL's last path segment, matching `[A-Za-z0-9][A-Za-z0-9._+-]*`, not `Dockerfile`, unique within the entry; at most 32 downloads.
- **R9.** `image set` follows `image add`'s posture: a coding agent's session may run it (D3425). On a machine with no local catalog it seeds one from the node through `scanAllowCatalog`, as `image allow` does. The mirror part of `image prune` follows `prune`'s own. `image prune` fails closed: if the node cannot be read, it deletes nothing under `mirror/`.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4070 | How do the mirrored files reach the Dockerfile? | A local image `fugaro-downloads` the `downloads` step builds; the Dockerfile uses `RUN --mount=from=fugaro-downloads,target=/downloads`. Same as `fugaro-checkout`; no credential or URL reaches the image, the file is never a layer. Alternatives: buildx in the shared build step (every image's build changes); a signed URL as a build arg (signBlob grant, URL in image history). | 2026-12-12: the recommendation. The owner first asked why the build cannot read the bucket object directly: a Dockerfile step has no credential by design, and the step copies the object to the worker at bucket speed. |
| D4071 | How does an operator set an entry's downloads? | A repeatable `--download <url>=<alg>:<hex>` on `fugaro image add`; change a list by `image rm` and `image add`. | 2026-12-12: not the recommendation: the flag on `image add` **and** a new `fugaro image set <name>` that changes an existing entry's downloads in place (`--download` replaces the list, `--no-downloads` clears it), publishing and rebuilding as `image add` does. |
| D4072 | Which checksums may pin a download? | `sha256` or `sha512`; the copy is `mirror/<alg>/<hex>`. | 2026-12-12: the recommendation. |
| D4073 | What removes a copy no entry names? | `fugaro image prune` also deletes `mirror/` copies no published catalog entry names, and any copy whose bytes do not match its name; `--dry-run` lists them. Asks nothing. | 2026-12-12: the recommendation. |
| D4074 | (O1) Prune finds a mismatching copy only by reading it, over the operator's link. | Plain `image prune` deletes copies no entry names (a listing, no reads); `--verify` also reads every copy and deletes mismatching ones. | 2026-12-12: the recommendation. |
| D4075 | (O2) A size cap per download? | None: the worker's disk and the 3600 s build timeout bound a build, and the entries are the owner's own. | 2026-12-12: the recommendation. |
| D4076 | (O3) Prune can delete a copy a build is reading. | Accept and document: prune removes only copies no entry names, so such a build is of a removed entry; the next build refetches. | 2026-12-12: the recommendation. |
| D4077 | (O4) Confirm live that create-without-delete cannot overwrite a copy on the versioned bucket? | Add it to Check 1171. | 2026-12-12: not the recommendation: trust GCS's documented semantics; the `412` branch is unit-tested only (T4). |

## Open tensions

None.

## Open items

None: O1–O4, raised by the review rounds, are D4074–D4077.

## UNVERIFIED

- **U1.** That `RUN --mount=from=<local image>` resolves the image from the daemon's own store under the template's `docker build` with `DOCKER_BUILDKIT=1`, as `COPY --from=fugaro-checkout` does. Settled by Check 1170 (owner-run, live), before T4 lands: it passed on 2026-12-16 (Cloud Build a6ec7788, the worker mounts the local image).
