# cache: restore an entry only when a shard that uses it runs

## Problem

Test shards (#5265) run only for the paths a pull request changed, but caches are restored all at once at bootstrap (`restoreCaches`, `internal/runner/lockcache.go`), one entry after another, before any stage runs.

Take a monorepo of several front-end apps, each with its own `package-lock.json` and a shard per app. One shared npm cache does not work: after a lockfile bump, the first run tests one app, writes back an archive holding only that app's packages, and archives are immutable per key, so every other app stays uncached until the next bump. The working layout is one cache entry per app (`npm_config_cache=~/.npm-<app>` in the shard, keyed on that app's lockfile):

```yaml
      test:
        - name: app-a
          when: { changed: ["apps/app-a/**"] }
          run:
            - cd apps/app-a
            - export npm_config_cache=~/.npm-app-a
            - npm ci --prefer-offline
            - npm test
    cache:
      - key: [apps/app-a/package-lock.json]
        paths: [~/.npm-app-a]
      # one entry per app
```

But then every run restores every app's archive (a few hundred MB each) to test one app, inside the restore bound of `min(10m, total/6)`.

## Proposal

A cache entry may name the shards that use it:

```yaml
    cache:
      - key: [apps/app-a/package-lock.json]
        paths: [~/.npm-app-a]
        shards: [app-a]
```

- An entry with `shards` is restored lazily: just before the first command of one of its shards runs (a verify, or the agent's own run of that shard), not at bootstrap. At bootstrap a new run has no change yet, so the shards the final verify will select are not known then.
- It is written back only if it was restored or one of its shards ran. Write-back is otherwise unchanged (immutable, never empty).
- An entry without `shards` behaves as today.
- `validate` refuses a name that is not one of the workflow's shards.

Related: #5263 (fallback on a miss, which also fixes the shared-cache case) and #5264 (`warm`).

