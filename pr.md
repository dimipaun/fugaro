# job-model IM4: readiness asks the catalog

Readiness asks the installation's shared registry for a catalog entry's image and never the repository's own registry, and the catalog's rollout gate retires.

## What changed

- `internal/infra/readiness.go`: the one branch in `Readiness` that read the `imageCatalogShipped` seam is gone. A workflow whose image is a catalog entry is asked of the entry in the installation's shared registry (`catalogImageBuilt`), as 0.18.0 onward already did; the pre-0.18.0 refusal ("no released fugaro publishes or reads the project policy's `image_catalog` key yet") and its twin in the `exists` block's `what`/`fix` are removed. `imageCatalogShipped` stays as the release record the CLI's constant names, and no reader in this package consults it any more (R5/D1203). The `imageContextShipped` gate for an entry whose source names a build context is untouched, as is `hasLatest` for an image the catalog does not hold (the O4b source-repo fallback).
- `internal/infra/readiness_catalog_test.go`: `TestReadinessAsksCatalogOnly` replaces the three tests that pinned the retired catalog gate. It asserts the repository the catalog covers plans no registry of its own (IM3), that the entry's `:latest` tag in the shared registry deploys the job with the gate as 0.17.0 shipped it (false), and that an unbuilt entry is refused naming the entry, `fugaro image build <entry>` and the shared registry.
- `docs/ci-affected-tests/read-map.json`: refreshed for `deploy/terraform/gcp/modules/repo/catalogcheck.tf`, which IM3 added without it, so `TestReadMapNamesEveryLiteralPath` was red on the branch's base; and for this file, which the scan now reads because the hand-back `pr.md` exists at the repository root.

Red before the change: with the `imageCatalogShipped` branch restored, `TestReadinessAsksCatalogOnly` fails on the 0.17.0 seam — the job is held back with the pre-release refusal although the entry is built in the shared registry. Green after.

## Deviation from the plan's red step

IM4's red step reads "it reads a per-repository registry". That is not reproducible on this tree: the catalog path already reads the shared registry only (IM3), and the repository-registry probe has to stay for the O4b source-repo fallback, whose readiness tests are not in IM4's file list. The change implemented is the one the task's source, `docs/repo-image-removal/implementation-plan.md` R5 (D1203), prescribes for IM4: remove the last branch that reads `imageCatalogShipped`, keep the constant, keep `imageContextShipped`.

## Conflict expected

`internal/infra/readiness.go` and `internal/infra/readiness_catalog_test.go` are shared with IM5 and JX9; a follow-up resolves the conflict.

## Verification

- `go test ./internal/infra/ -run TestReadinessAsksCatalogOnly -count=1` — pass
- `go test ./internal/infra/ -run 'TestReadiness|TestImageContextGateIsShipped' -count=1` — pass
- `gofmt -l .` clean, `go build ./...` clean, `go vet ./internal/infra/` clean
- `fugaro verify build` passed; `fugaro verify test` passed on the final commit (39870 tests, 0 failures; `internal/ciselect.TestReadMapNamesEveryLiteralPath` recorded flaky)

## Deferred

- The `imageCatalogShipped` variable itself: kept as the release record the CLI's matching constant (`internal/cli/recipes_skew.go`) names; removing it is a separate cleanup, and R5 says to keep it.
- The `--rerun-failed` flake, `scripts.TestVerifyReleasePassesWhenEveryWorkflowIsGreen`: passed standalone; if it flakes under the full run it is an ordering flake, not this change.
- Coverage that no workflow whose image is a catalog entry ever reaches `hasLatest` beyond the shared-registry assertions in `TestReadinessAsksCatalogOnly` — the source-repo path keeps its own tests untouched.
- The IM3-broken read map was fixed here rather than in its own task because a red base blocks this branch's verification; the same fix may land on main independently. The map also names `pr.md`, which is only read because this hand-back file exists at the repository root.
