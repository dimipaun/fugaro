# H0: the runtime cache uses the root the run's storage token reaches

Owner: Dimi Paun. Written 2026-12-11. The hotfix D3970 names, outside the plan; it carries F1, F16 and F25 ([reconciliation.md](reconciliation.md)). It merges before T3 ([implementation-plan.md](implementation-plan.md), "Before this plan: H0").

## The bug

`cache.ObjectKey` (`internal/cache/key.go:317`) names an archive `cache/<slug>/<workflow>/<key>.tar.zst`. On the token route (`OpenRunBucket`, `internal/runner/runner.go:1040`) the run's token reaches only `identitywire.StoragePrefixes(slug)`: `runs/`, `locks/`, `tokens/` and `cache2/` (`StorageCacheRoot`, `internal/identitywire/runscope.go:248`). GCS refuses every restore and every write-back. The runner logs "cache restore failed" and "cache write-back failed", and no run has a cache (F1).

## The roots

| How the bucket opens | Where | Root |
| --- | --- | --- |
| On the run's storage token | `runner.go:1040` | `cache2/` (`identitywire.StorageCacheRoot`) |
| No ticket, job's own account | `runner.go:981-983` | `cache/` |
| Service has no storage route, job's own account | `runner.go:1033-1036` | `cache/` |
| Local run (`--task-file`), the caller's credentials | `internal/cli/exec.go:188` | `cache/` |

The job's own account is granted `runs/`, `cache/` and `locks/` (`deploy/terraform/gcp/modules/project/sa.tf:20`), not `cache2/`. So moving every path to `cache2/` would break caches that work today (F16, F25).

## Build

1. `cache.Store` gains `Root string`. An empty value means `cache/`. `Restore`, `Save` (`internal/cache/cache.go:57`, `:121`) and the timeout warning (`internal/runner/lockcache.go:305`) name the object through one function of the store, so all three name the same object.
2. `OpenRunBucket` decides the root once, where it picks the route. It hands the root back the way it hands back the claimed identity: an out-pointer on `RunBucketConfig`, next to `Claimed` and `Nonce`. It sets `cache2/` only on the token route.
3. `internal/cli/exec.go` passes that root into a new `runner.Deps` field. `run.cacheStore()` (`lockcache.go:199`) copies it into `Store.Root`. Nothing infers the route a second time.
4. `ObjectKey`'s callers that build a store with no root keep `cache/`: the cache tests, `internal/runner/lockcache_test.go`, and the `live` test in `internal/backend/gcp/live_test.go`.

## Tests

- In `internal/cache`, a store with `Root: "cache2/"` restores and saves under `cache2/`, and a store with no `Root` still uses `cache/`, so the existing tests pass unchanged.
- In `internal/runner`, one test per route pins the root: the token route gives `cache2/`, no ticket gives `cache/`, and no storage route gives `cache/`.
- A test asserts that the slug the storage boundary is built from (`r.slug` in `OpenRunBucket`) equals the slug the cache uses (`r.d.Store.Slug()`). If they differ, the token reaches one path and the cache writes to another.
- The token-route test fails against today's code.

## Out of scope

- Anything beyond the root: no fallback, no rollover, no `warm` (T1–T11).
- Terraform, IAM grants and `.github/workflows/`. No new dependency.
- Moving old archives. On token-route installations, the archives under `cache/` are orphaned. The bucket's age rule removes them (`cache_age_days`, 180 days by default, `modules/installation/bucket.tf:61`). The PR body says so.

## Done

- `go build ./... && gofmt -l . && go vet ./...` are clean.
- `go test ./internal/cache/ -count=1` passes.
- `go test ./internal/runner/ -run 'Cache|OpenRunBucket|Storage' -count=1` passes. The full runner package takes about 25 minutes, so only these tests run.
- The PR says whether a patch release is wanted. It does not cut one.
