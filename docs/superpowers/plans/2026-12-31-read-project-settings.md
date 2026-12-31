# Read Project Settings Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A new operator's `validate`, launch and `runs ls` read the project's repo settings with no local config and no cache.

**Architecture:** `readLayer` stops forcing the cache when no project config is selected. When the settings stay unknown, one problem replaces every problem they could settle, and the launch path repeats that problem.

**Tech Stack:** Go, `internal/cli`, `internal/config`, the blobx fakes.

**Spec:** `docs/superpowers/specs/2026-12-31-read-project-settings-design.md`

## Global Constraints

- Messages: one line, under 140 characters, the cause and the fix.
- `--offline` opens no bucket. A present but invalid object still fails every reader.
- Cache use unchanged: bucket unreachable, at most 7 days old. A 403 never falls back to it.
- JSON fields are not removed or retyped. Exit codes do not change.
- Tests are hermetic: no test may reach a real bucket now that a nil config reads one.

## Review Focus

- A machine with no Google sign-in: one problem naming `gcloud auth application-default login`, not a 15-second hang per read.
- No access (403), with a fresh cached copy: refused, and the copy is not used.
- A file with a wrong `git.provider` value and unreadable settings: both problems are reported.
- A complete file and unreadable settings: valid, with a warning.
- A file with no `gcp_project`: no bucket is opened.

### Task 1: Read the bucket with no config, and report one problem

**Files:** `internal/cli/layer_resolve.go`, `internal/config/resolve.go`, `internal/config/validate.go`; tests in `internal/cli/layer_resolve_test.go`, `internal/config/resolve_test.go`.

**Produces:** `const layerProblemPath = "project settings"` in `internal/cli`; every problem only a layer can settle has `Code == config.CodeNeedsLayer`.

- [ ] Write failing tests `TestFindLayerReadsTheBucketWithNoConfig` (empty cache, and a copy 8 days old: `Layer != nil`, the cache renewed), `TestUnknownLayerIsTheOneProblem` (no sign-in, 403, unreachable: exactly one problem, `Path == "project settings"`, each with its own fix) and `TestAWrongValueSurvivesAnUnknownLayer`. Add a case each for the last three Review Focus lines.
- [ ] Run them and see them fail: `go test ./internal/cli ./internal/config -run 'TestFindLayerReads|TestUnknownLayer|TestAWrongValue' -count=1`.
- [ ] In `readLayer`, `offline := o.Offline`; delete the note's "no project config is selected" branch.
- [ ] Mark a **missing** `git.provider` or `git.base_branch` with `CodeNeedsLayer` when no layer applied and the file has `gcp_project`. A written wrong value is not marked. Check `scope.go` for which keys a layer may supply; mark no other.
- [ ] In `resolveFugaroYAML`, when `fl.Unknown`, replace the marked problems with one. Fixes: no sign-in, `run gcloud auth application-default login`; no access, `ask an admin for a role in GCP_PROJECT`; unreachable, `check the network and try again`; `--offline`, `run it without --offline`.
- [ ] Update the tests that pinned the old rule, including `TestFindLayerOfflineNoteNamesItsTrueReason` and `TestOfflineCommandsNeverFetchTheSharedConfig` (it must still fetch no shared config). Run them and the new ones, commit.

### Task 2: The launch path gives the same cause

**Files:** `internal/cli/cloud.go` (`repoSlug`), `internal/cli/reviewverify.go`, `internal/cli/repo_images_migrate.go`; `docs/layered-config/spec.md` section 7, `docs/layered-config/implementation-plan.md` L16, `docs/repo-settings.md`; the plugin skills only if one states the old rule.

**Consumes:** `layerProblemPath`, `checkoutParse(ctx, repo) (*config.Config, []config.Problem)`.

- [ ] Write failing tests from an empty config and cache, with published settings that give the provider: `TestLaunchFindsTheProviderWithNoLocalConfig` and `TestRunsLsRepoFindsTheProviderWithNoLocalConfig`. With unreadable settings, `TestNoProviderNamesTheUnreadSettings`: the error holds "project settings" and not "cannot tell the git provider".
- [ ] When no provider is found and the checkout's problems include `layerProblemPath`, return that problem's message as the user error. Otherwise keep today's text. Put it in one helper that all three places call.
- [ ] Test that one launch reads the settings object once with no local config.
- [ ] Bring the docs in line, run `go test ./internal/cli -run Docs -count=1`, commit.
