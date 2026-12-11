# Cache: fallback on a miss, a rollover period, and a warm gate

Owner: Dimi Paun. Written 2026-12-11 from issues #5263 and #5264, each quoted verbatim below.

## Issue #5263: cache: restore the newest archive on a key miss, and an optional rollover period in the key

## What

Two additions to a workflow's `cache` entries, both keeping archives immutable and content-addressed:

1. **Fallback on a miss.** When no archive exists for the exact key, restore the newest archive of the same entry (same workflow, same `paths`, base image and toolchain), then write back under the new key as today. Like GitHub Actions' `restore-keys`.
2. **A period in the key.** An optional `rollover` (for example `week` or `month`) mixed into the key hash, so a cache is rebuilt on that schedule even when its key files have not changed.

```yaml
    cache:
      - key: ["**/pom.xml"]
        paths: [~/.m2/repository]
        rollover: week
```

## Why

- An archive is never rewritten once its key exists, which is right (no races, no poisoning by a later run). But a one-line change to a key file today means a full cold start: every dependency downloaded again, not just the new one. With (1) the run starts from the previous archive and fetches only the difference.
- Dependency drift the key files do not show (a republished Maven `SNAPSHOT`, a version range resolving higher) is downloaded again by every run while the old archive lives. (2) bounds that to one period, with no per-run checksum of the cache.

## Rejected alternative

Overwriting the archive whenever its content changes, detected by a checksum. Maven rewrites `maven-metadata-*.xml`, `_remote.repositories` and `*.lastUpdated` on every run, so it would re-upload every time; last writer wins between parallel runs; any run, including one on an abandoned branch, would replace what every later run restores; and a restore-then-add cache only grows.

## Notes

- The object name is the bare key hash (`cache/<repo>/<workflow>/<hash>.tar.zst`, `internal/cache/key.go` `KeyOf`), so (1) needs a way to find "the same entry": for example an entry ID (hash of `paths`, base, toolchain) stored as object metadata or as a name prefix, newest by custom time.
- (1) widens what a run may restore: today an archive reaches only runs whose key files hash the same. Worth deciding whether a fallback may restore an archive written by any run, or only one written from the base branch's tree.
- `rollover` changes only the key hash input (`fugaro-cache-v1` header in `KeyOf`); the bucket's 30-day unread expiry removes the old periods.


## Issue #5264: cache: an optional warm command per entry gates its write-back

## What

An optional `warm` command on a workflow's cache entry: it only fetches what the cache holds, runs after the restore, and the entry is written back only if it exited 0.

```yaml
    cache:
      - key: [requirements.txt]
        paths: [~/.cache/pip]
        warm: pip download --quiet --require-hashes -r requirements.txt -d /tmp/wheels
      - key: ["**/pom.xml"]
        paths: [~/.m2/repository]
        warm: mvn -q dependency:go-offline
```

Without `warm`, nothing changes.

## Why

Today write-back runs for every run that is not cancelled (`internal/runner/lockcache.go`, `writeback`), whatever its outcome. That is right for the common case: a run that fails on tests or review has resolved its dependencies, and iterating on a fix is when a warm cache matters most. But an archive is immutable per key and read on every run, so it never expires: one written after a broken resolution (a registry timeout, a truncated jar) stays until a key file changes, and every run pays for it.

Gating on the outcome is too coarse either way:

- "the run succeeded" (Bitbucket Pipelines' rule) throws away good caches whenever a test fails;
- "the `build` command passed" misses a repository whose dependencies are fetched in `test` (a venv created and filled by the test command).

The gate belongs to the cache entry itself: did fetching what it holds succeed.

## Notes

- `warm` gates the write only; it does not limit what is archived. Dependencies a tool discovers later (Maven plugins `go-offline` misses) are still fetched by the build and still saved.
- On a hit it is near-free (everything is local); on a miss it does the download the build would have done anyway.
- It runs with the workflow's secrets and environment, as `build` does (a private registry needs them).
- A failing `warm` should warn and carry on, never fail the run: the build still fetches what it needs.
- Complements #5263 (fallback on a miss, `rollover`), which bounds how long a bad archive can live; `warm` keeps one from being written.

