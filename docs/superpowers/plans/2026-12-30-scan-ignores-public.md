# The commit scan ignores what is already public: plan

**Goal:** a redacted value that is already public no longer stops checkpoints, early publishing, pauses or the saved bundle.
**Spec:** [the design](../specs/2026-12-30-scan-ignores-public-design.md). Owner approved it, 2026-12-30.
**Architecture:** `gitops` answers which strings a commit holds; one runner function scans, and on a hit drops the public forms and scans again. Both scan callers use it.

**Constraints:** no secret in argv, a log or an error; every failure keeps today's stop; messages under about 140 characters; targeted tests only.

**Review focus:** a form inside a longer one (`mave`, `maven`); a planted git setting (`grep.column`, a replace ref) changing the lookup; a secret registered after the first lookup; a multi-line secret with one public line; a file name with unusual characters.

## Task 1: which strings a commit holds

**Files:** `internal/gitops/rejected.go`, `internal/gitops/rejected_test.go`.

**Produces:** `func (r *Repo) FormsIn(ctx context.Context, commit string, forms []string) ([]string, error)`: the forms found in a file or a path of `commit`. Forms with a newline are never returned. `commit` must be a full SHA, else an error.

- [ ] Failing tests: `TestFormsIn` (in a file, in a path only, in a binary file, absent, `mave` with `maven`, multi-line, a path with a space and a non-ASCII letter), `TestFormsInRefusesARef` (`origin/main`), `TestFormsInObeysNoPlantedSetting` (`grep.column`, `grep.lineNumber`, `color.ui=always`, a replace ref for the commit), `TestFormsInErrorHoldsNoForm` (an unknown SHA).
- [ ] `FormsIn`: under `trueHistory` and `withHistory`, `git grep -h -o -a -F --no-color --no-line-number --no-column --no-recurse-submodules -f - <commit>` with the forms on stdin (exit 1 is "none"), then `git ls-tree -r -z --full-tree --name-only <commit>`. A form is held when either output contains it.
- [ ] `go test ./internal/gitops/ -run 'TestFormsIn|TestScan' -count=1` passes. Commit.

## Task 2: the runner's scan

**Files:** new `internal/runner/scanwork.go`; `checkpoint.go`, `refused.go`, `runner.go`, `workflowsecrets.go`, `publish_early.go` in `internal/runner`; `docs/git-providers.md`; tests in `checkpoint_test.go`, `refused_test.go`, `publish_early_test.go`, `suspend_test.go`.

**Consumes:** `FormsIn`; `redact.Forms`, `redact.ReplaceAll`.

**Produces:**
- `func (r *run) scanForSecrets(ctx context.Context, since, until string) (scan gitops.WorkScan, name string, err error)`. `until` empty means HEAD. `name` is the variable whose value was hit, or empty.
- `func (r *run) addNamedSecret(name, value string)`: `addSecret`, and the name kept beside the value under `secMu`.

- [ ] Failing tests, each with the value mounted through `SecretEnvsVar`:
  - `TestCheckpointIgnoresAPublicValue`: `fugaro`; the launcher's name under `git.author: launcher`; a word in a base file; a word in a base path. Each is pushed mid-stage, with no `no more checkpoint pushes` line.
  - `TestCheckpointStopsOnANewSecretBesideAPublicOne`: stops; the log has the new secret's variable and neither value.
  - `TestCheckpointStopsOnThePrivateLineOfAMixedSecret`: `fugaro` on one line, a password on the next; a commit with the password stops.
  - `TestCheckpointStopsWhenTheLookupFails`: a seam makes `FormsIn` fail; a base word stops, as today.
  - `TestBundleIsSavedWithAPublicValue`, `TestEarlyPublishWithAPublicValue`, `TestSuspendWithAPublicValue`: `fugaro` as the secret; the bundle is stored, the publication is built, the run ends paused.
- [ ] `scanForSecrets`: scan with all forms; on a hit, drop the public ones and scan again. Own text is `gitops.IdentityFor(r.identity)`, `r.stampAuthor`, `stampTrailers` for the implement and fix models, and `r.rec.Branch`. Keep each form found public for the rest of the run, so a later push looks up only new ones; never keep a failure. Bound the lookup at one minute.
- [ ] `checkpointClean` and `saveWork` call it and name the variable. `addNamedSecret` replaces `addSecret` in `addMountedSecrets`, `keepWorkflowSecret`, `fetchEarlySecrets` and the declared-secrets loop.
- [ ] `docs/git-providers.md`: one clause each in the checkpoint and the refused-push passages.
- [ ] Run the new tests with `TestCheckpoint*`, `TestBundle*`, `TestEarlyPublishRefused*` and `TestSuspendRefuses*`, once with `-race`; then `go test ./internal/cli/ -run Docs -count=1`, build, vet, gofmt. Commit.
