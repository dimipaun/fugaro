# Implementation plan: the Dockerfile at the checkout's HEAD

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** The task needs the owner's explicit go. Answers that shaped the plan:
- D4340: the Dockerfile is read at the checkout's HEAD (T1).
- D4341, D4342 are resolutions: HEAD wins over a definition's own branch; no new output line.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: add tests to the existing `image_build_catalog_test.go`, which carries its `//fugaro:labels`.
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only (`internal/gcpfake`, `internal/testutil`, `t.TempDir()`); no secret-shaped literal.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`. **Ask first:** a new parameter on `catalog.Resolve` or `writeCatalogDockerfile` (F3 says none is needed). **Never:** a `.github/workflows` edit, a live cloud action by an agent, a change to what `--ref` or a context entry reads.
- Rigor is `pro` (`rigor.default` unset). The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- Only the checkout-HEAD case of a Dockerfile source moves (A1, F7): `TestImageBuildCatalogAtAPinnedRef` and the context-entry tests stay green; T1's `TestCatalogBuildInlineEntryInItsCheckoutIsUnchanged` pins the inline case.
- The commit the build pins and records stays the checkout's HEAD (F5): the existing `TestCatalogBuildProceedsWhenTheRemoteHasTheCommit` stays green.
- image-build-source B1's source line keeps naming the checkout's branch, not a sha (F8): the B1 test that pins it stays green.

## Tasks

### T1: the copy reads the Dockerfile at the checkout's HEAD
- Acceptance: in the checkout-HEAD case (`pinsTheCheckoutHead`) of a Dockerfile source, the copy in the bucket holds the Dockerfile at the checkout's HEAD, and the copy's resolved commit equals the commit the build pins, even when the definition's branch head is another commit.
- Files: `internal/cli/image_build_catalog.go` (`catalogTarget.source`, and whatever carries the HEAD it reads to it), `internal/cli/image_build_catalog_test.go`.
- Interfaces: consumes the HEAD `runImageBuildCatalog` already reads; produces no new type, field or flag.
- Tests: `TestCatalogBuildReadsTheDockerfileAtTheCheckoutHead` (a provider whose branch head and the checkout's HEAD hold different Dockerfiles; the copy and the read ref are HEAD's), `TestCatalogBuildInlineEntryInItsCheckoutIsUnchanged`, plus the existing `TestImageBuildCatalogAtAPinnedRef`, `TestCatalogBuildProceedsWhenTheRemoteHasTheCommit`, `TestCatalogBuildRefusesACommitOnlyInTheCheckout`.
- Command: `go test ./internal/cli/ -run 'TestCatalogBuildReadsTheDockerfileAtTheCheckoutHead|TestCatalogBuildInlineEntryInItsCheckoutIsUnchanged|TestImageBuildCatalogAtAPinnedRef|TestCatalogBuild|TestImageBuildSource' -count=1`
- Red step: `TestCatalogBuildReadsTheDockerfileAtTheCheckoutHead` fails on `main`: the copy holds the branch head's bytes.
- Depends on: image-build-source B1, merged (one file, `image_build_catalog.go`; F8).
- Commit: `fix(image build): read the Dockerfile at the checkout's HEAD (#5698)`
- Reviewer tier: standard.

## Parallel execution

One task, one level. No edge inside the plan, so nothing for the decoupling pass to break. The one ordering is outside it: T1 after image-build-source B1, because both write `image_build_catalog.go` (a file, not an interface).

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/image_build_catalog.go`, `image_build_catalog_test.go` | T1 (and image-build-source B1 before it) |

## Checks the plan takes

None. Numbers reserved: D4340–D4349 (D4340–D4342 used), Checks 1310–1319 (none used). U2 is an ordinary owner run after the release, not a numbered check.

## After-deploy steps

None. `brew upgrade` carries the fix; `image build` runs on the owner's machine.

## Considered and declined

- Refusing the build when HEAD differs from the branch head (D4340).
- Pinning the build to the branch head (D4340).
- A commit parameter on `catalog.Resolve` (F3: `Source.Branch` already takes a sha).
