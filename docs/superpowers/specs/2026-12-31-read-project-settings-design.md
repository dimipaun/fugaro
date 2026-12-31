# Read the project's repo settings with no local config (#7657)

## Why

On a new operator's machine, `fugaro validate` rejects a correct `fugaro.yaml` and a launch says "cannot tell the git provider". Both read only the cached repo settings when no project config is selected, and a new machine has no cache. A copy older than 7 days fails the same way.

## Behaviour

- **Every command that needs the repo settings reads the bucket first**, with or without a local config: launches, `runs ls --repo`, `validate`, `doctor` and the rest. The bucket is the one `fugaro.yaml`'s `gcp_project` names, as `config show` already does.
- **`--offline` still never connects.**
- **The cache keeps its one use:** the bucket cannot be reached, and the copy is at most 7 days old. Every successful read renews it.
- **When the settings cannot be read, that is the one problem reported**, with its cause and the fix. Fields and templates the settings may supply are not reported as missing from the file. A wrong value written in the file still is.
- **A file that needs nothing from the settings** still passes, with today's warning.
- **A launch and `runs ls` give the same cause**, not "cannot tell the git provider".

`validate` with no sign-in, before and after:

```
git.provider: must be one of github, bitbucket
```
```
project settings: could not be read, no Google sign-in: run gcloud auth application-default login
```

No access says to ask an admin for a role. No network says to try again. A failed read stays exit code 1 in `validate`, and `--json` keeps its fields.

## Approaches

1. **Drop the exception that skips the bucket with no local config** (picked by the owner, 2026-12-31). One rule for every command. `validate` with no network or sign-in may wait up to the existing 15-second limit.
2. **Only launches and `runs ls` read the bucket.** `validate` still fails on a correct file.
3. **`project join` fills the cache.** Misses a person who only clones, and the copy still expires.

## How

- `internal/cli/layer_resolve.go`, `readLayer`: remove `lc == nil && o.Lenient` forcing offline, and the note that goes with it.
- `resolveFugaroYAML`: when the layer is unknown, replace the problems only a layer can settle with the one problem. `internal/config` marks them with `CodeNeedsLayer`, which today covers templates and workflows but not a missing `git.provider` or `git.base_branch`.
- `internal/cli/cloud.go`, `repoSlug`: say the checkout's own problem when it has one. The other places that print "cannot tell the git provider" do the same.
- One command reads the bucket once: the per-command cache already does this, and must hold with no local config.

## Safety

A checkout's file now chooses which bucket `validate` reads. The read goes to Google with the person's own sign-in, nothing is written there, and nothing read is executed by these commands. `config show` already does it.

## Also changes

Decision L16 and spec section 7 in `docs/layered-config/`, `docs/repo-settings.md`, and the tests that pin the old rule.

## Tests

From an empty config and cache, and from an 8-day-old copy, with published settings that give the provider: `validate` passes, and a launch and `runs ls --repo` find the provider. With no sign-in, no access and no network: one problem, the right fix, and no file field blamed. `--offline` opens no bucket.
