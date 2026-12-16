# Spec: a workflow's build is optional, or a list of shards

Owner, 2026-12-15. From issue #5667 and the owner's answer the same day: both of the issue's options.

## Goal

A workflow's `commands.build` may be left out, or written as a list of named shards with the shape `commands.test` already takes (docs/test-shards). A monorepo then builds only the parts a change touches, and no repository needs a placeholder such as `build: ["true"]`.

```yaml
version: 2
workflows:
  default:
    commands:
      build:
        - name: admin
          when:
            changed: ["apps/admin/**", "libs/**"]
          run:
            - npm ci --prefix apps/admin
            - npm run --prefix apps/admin build
        - name: shop
          when:
            changed: ["apps/shop/**", "libs/**"]
          run:
            - npm ci --prefix apps/shop
            - npm run --prefix apps/shop build
      test:
        - name: admin
          when:
            changed: ["apps/admin/**", "libs/**"]
          run: [npm test --prefix apps/admin]
  docs-only:
    commands:
      test: [make docs-check]   # no build
```

## Why

`commands.build` is required, and only `test` takes shards. In a monorepo of several apps, each with its own install and build, a real `build` builds every app on every verify: several `npm ci` and `ng build` runs for a one-line change in one app, paid again in each fix round. The test shards already compile the changed app, so such repositories write `build: ["true"]`, which reads as a check and isn't one.

## Scope

1. **Optional build.** A workflow may leave `commands.build` out, or set it to an empty list. A verify then runs no build step and says so: `fugaro verify build` succeeds with one line naming why, the record says no build is configured, and the report and the pull request's status section say "no build" rather than "passed". `fugaro config validate` notes it in one line, and doesn't warn. A project-layer profile's `commands.build` is optional too.
2. **Build shards.** In `fugaro.yaml` version 2, `commands.build` takes the same shapes as `test`: a list of lines, or a list of shards (mappings), never a mix. A shard has `name`, `run` and `when` with test shards' rules. `reports` and `rerun_failed` belong to test and are refused on a build shard. Names are unique among a workflow's build shards; a build shard and a test shard may share a name.
3. **Conditions and selection.** The same as test shards: `when.changed` against the pull request's whole change for the final verify and the `since` change for intermediate ones, `when.env` against the launcher's `--env` variables, and a shard without `when` always runs. The final verify runs every shard that matches and the agent can't remove one. The agent may narrow an intermediate build with `fugaro verify build --shard a,b`.
4. **Nothing selected.** When no build shard is selected at the final verify (a change outside every shard's paths), the build step runs nothing, as in CI, and the pull request may still end ready. The report says no build shard was selected.
5. **Order and failure.** Build shards run in sequence, and a failing shard doesn't stop the next. The build fails when any shard failed, and then the test step is skipped, as it is after a failing build today. The record has each shard's result.
6. **Reporting.** The verify record, `fugaro runs show`, the run's report and the pull request's status section name each build shard that ran and why (path, variable, always, picked), and each one skipped, as for test shards.
7. **Image checks.** The checks that run `fugaro verify build` (the local image smoke, the catalog checks) run every build shard. With no build configured, they skip the build and say so.
8. **Docs.** The schema, the `setup` skill (which turns a CI pipeline's per-path builds into build shards, and leaves `build` out when CI has no build of its own), `docs/` and the website show both forms.

## Constraints

- `fugaro update` is the whole upgrade (CLAUDE.md hard rule). Both forms are opt-in: a file that sets `build` as today changes nothing.
- Order across binaries: a file without `build`, or with build shards, must not reach a reader that would refuse it or run a wrong build, the same readers test-shards' reconciliation found (F2). A sharded `build` carries a fallback string that runs every shard, as `test` does (test-shards R1), so a reader that ignores shards never builds less. The reconciliation finds what enforces the order for a missing `build`.
- A field never changes meaning: the verify record, `runs show --json` and the report gain fields. A record with no build keeps the build result's existing meaning and says why in a new field.
- Runs in flight are untouched. No prompt anywhere (no-prompt-policy).
- CI on the pull request stays the merge gate.

## Out of scope

- Shards for `lint`, `fix` or other commands.
- Making `test` optional.
- Running shards in parallel.
- Sharing one shard list between build and test.
