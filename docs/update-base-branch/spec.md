# update: re-enrolment rewrites repos.<r>.base_branch to main

## What happened

On 0.41.2, `fugaro update` rewrote every enrolled repository's `repos.<r>.base_branch` in the local config from `master` to `main`:

```
The local config ~/.config/fugaro/projects/<project>.yaml changes:
  +         base_branch: main
  -         base_branch: master
```

It printed this once per repository (4 of 4). Every repository's default branch is `master`, the project's top-level `base_branch` is `master`, and no repository's `fugaro.yaml` writes `git.base_branch` (each names a layer profile). After the update, a launch resolves `main` from the repository entry and is cut from a branch that does not exist.

## Cause

`convergeSharedEnrolments` (`internal/cli/update_repo_records.go`) builds the spec with `infra.Repo(infra.Inputs{...})` and no `FileSetsBaseBranch`. `nil` means "the file decides" (`internal/infra/spec.go`), so `config.EffectiveBaseBranch` takes `cfg.Git.BaseBranch`, which `Resolve` filled with the default `main`. `repoEntryFrom` then writes `spec.BaseBranch` over the existing entry and ignores `existing`.

The `FileSetsBaseBranch` doc comment already warns: "a caller holding only a resolved config and a local entry that differs must pass false, or the entry is lost."

The bug was hidden until 0.41.2: on 0.41.0 and 0.41.1 these repositories were left unread (#5513, #5518), so this pass never reached them.

## Expected

The pass passes `fileSetsBaseBranch(rf)` (as `init.go`'s door does) and keeps `master`. A test covers an update where a repository's file sets no base, the local entry names a non-`main` branch, and the entry survives.

## Workaround

Restore the lines by hand after each update, or write `git.base_branch` in each repository's `fugaro.yaml` (the project layer may not hold the key).

