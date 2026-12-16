# Reconciliation: the Dockerfile at the checkout's HEAD

Amends `spec.md` (issue #5698, as filed). Where this disagrees with the spec, this wins. Checked against `origin/main` at 0d4d58694e on 2026-12-16.

One capability: one read moves to another commit. No capability map.

## Assumptions

- A1. "That case" is exactly `catalogTarget.pinsTheCheckoutHead()`: `fugaro image build <entry>` in the entry's own checkout, no `--ref`, no context, not a prebuilt image. Every other build already reads the Dockerfile at the commit it pins (`catalogTarget.commit` returns `src.Commit`).
- A2. Only `fugaro image build` is affected. `fugaro update` and the nightly check rebuild from the copy and the commit already in the bucket (`catalogResubmitInputs`), so they never read a branch head for the build.
- A3. Nothing a run, a record or `--json` carries changes shape.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The checkout-HEAD pin | `catalogTarget.pinsTheCheckoutHead`, `catalogTarget.commit` (returns the checkout's HEAD), read by `runImageBuildCatalog` with `gitRead(... "rev-parse", "HEAD")` |
| The Dockerfile copy | `writeCatalogDockerfile` (`internal/cli/catalog_copy.go`) through `catalog.Resolve` with `t.source()` |
| The ref the copy is read at | `catalogTarget.source()`: the entry, with `--ref` pinned as `Source.Branch`; otherwise the definition's own branch, or the default branch |
| A pushed HEAD | `refuseUnpushedCommit`, before the copy |

## Findings

- **F1 (Exists, confirmed).** The mismatch is real as the issue reads it. In the checkout-HEAD case `source()` leaves `Source.Branch` as the definition wrote it, so `catalog.Resolve` reads the Dockerfile at that branch's head (`resolveRef`), while `commit()` returns the checkout's HEAD and drops `src.Commit`. The clone, the revision label and the record say HEAD; the copy is another commit's file.
- **F2 (Gap, amended after review).** A Dockerfile entry is built only from its own repository (`catalogEntryGuardOf` refuses another's), so `Source.Repo` is the checkout's repository and HEAD is one of its commits. `refuseUnpushedCommit` refuses a HEAD the remote definitely lacks, but lets the build go on when the remote cannot be read (`commitOnRemote` answers not known; `TestCatalogBuildProceedsWhenTheRemoteCannotBeRead`). After the fix an unpushed HEAD in that case fails at the copy (the provider's commit or file read), naming the entry, instead of in the billed build at the clone. Earlier and cheaper; T1 pins it.
- **F3 (Exists).** The read path already takes a commit as its ref. `validSource` holds `Source.Branch` to `config.ValidBranchName`, whose pattern admits a 40-hex sha; the GitHub provider's `Commit` reads `commits/{ref}`; the Bitbucket provider's `Commit` sends 7–64 hex through `commitHash`; `Contents` is already read at a commit. So pinning `Source.Branch` to HEAD in `source()` is the whole read change, with no new parameter on `catalog.Resolve`.
- **F4 (Gap).** A definition may name its own branch (`Source.Branch`). In this case the checkout's HEAD already wins for the clone; after the fix it wins for the Dockerfile too (D4341).
- **F5 (Exists).** Nothing else moves. The secret refusal (`refuseCredentialIn`) names the ref it read, so it now names the sha. The bake condition (`t.own() && t.ref == "" && t.checkoutCfg() != nil`) does not read `Source.Branch`, the bake stage copies from the clone (already HEAD), and `commit()` keeps returning HEAD, which now equals `src.Commit`.
- **F6 (Exists).** The copy's later readers stay consistent. A rebuild by `update` or the nightly check reads the copy and the record's commit (`catalogResubmitInputs`), which after the fix are one commit's. `catalogGuard.copyBehind` warns when the branch head differs from the record's commit, which a HEAD build already triggers today; unchanged.
- **F7 (Gap).** An inline entry built in its own checkout is also `pinsTheCheckoutHead`, but its definition is its own bytes and `catalog.Resolve` reads no branch for it. Unaffected; the fix applies to a Dockerfile source only.
- **F8 (Rule).** image-build-source B1 (approved, not yet merged) writes `internal/cli/image_build_catalog.go` and, in this case, prints the checkout's own branch in its source line (its F7). The fix must not make that line print a sha where it named a branch (`TestImageBuildSourceLineCheckoutHead`). The one task here runs after B1 merges (one file).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4340 | How do the clone and the Dockerfile copy agree in the checkout-HEAD case? (F1) | Read the Dockerfile at the checkout's HEAD, what the issue expects. Alternatives: refuse when HEAD differs from the branch head (blocks building a feature branch's Dockerfile from its checkout); pin the build to the branch head (reverses the checkout-HEAD pin) | **As recommended** (2026-12-16): the issue's expected behaviour, and one small change |
| D4341 | (resolution) A definition that names its own branch (F4) | The checkout's HEAD wins, as it already does for the clone | resolution |
| D4342 | (resolution) Does the build print anything new? | No: image-build-source B1's source line already names the commit built | resolution |

## Open tensions and items

None.

## UNVERIFIED

- U1. The mismatch was read in the code, not run (the issue says so). T1's red test reproduces it hermetically; settled by that test.
- U2. The Bitbucket provider's commit read is unverified against the live API (its own comment). A live `image build` on a Bitbucket entry settles it; the owner can run it after the release.
