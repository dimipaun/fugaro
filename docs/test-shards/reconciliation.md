# Reconciliation: a workflow's test is a list of shards

Checked against `main` at cd6558874f (2026-12-11). Where this file and `spec.md` disagree, this file wins.

One capability; no capability map. It builds on `docs/command-lists` (version 2, the list form, the join), which is planned and not implemented.

## What changed from the spec

- **The shard shape lands in the release that opens version 2** (D3974). Until selection lands, a sharded `test` runs every shard in order, so nothing a reader sees is ever less than the whole suite (R1).
- **Intermediate verifies match `changed` against the change since the last passing verify**, the existing `since` scope; only the final verify uses the pull request's whole change (D3970).
- **No image check runs `test`** (F6): spec §7 needs no work.
- **`fugaro settings` shows a sharded test and never writes one** (D3972).

## Assumptions

- A1. "Intermediate verify" is every test verify that is not the run's final one: the agent's own `fugaro verify test`, the check gate's (`runGate`), the one after a rebase (`rebaseStep`) and a report run's (`verifyOnce`).
- A2. A shard's `name` is unique within its workflow, not across workflows.
- A3. "Set" for `when.env` means present in the launch's variables with a non-empty value (D3973).
- A4. "This release" for the shape is command-lists' release; selection may ship in the same release or a later one.

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| A narrower verify inside a run | Verify scopes `since`, `run`, `retry`, `failed` (`verify.Scope`, D3501), and `FUGARO_VERIFY_BASE` / `FUGARO_VERIFY_SCOPE` handed to the test command (`envWithSelection`) |
| "Only the final verify counts" | `latestVerifiedTest` (`internal/runner/outcome.go`) skips `since` and `failed` records |
| Launcher input carried to the verify | `fugaro run --verify-run/--verify-packages`: task fields, follow-up carry (`followup.go`), record `scope_filter`, report line (`verifyScopeLine`), `runs show` (docs/test-level-selection/verify-scope.md) |
| The PR's whole change | `gitops.Repo.ChangedFiles` against `origin/` + `diffBase()` (used by `promote.go`) |
| Doublestar globs | `internal/cache/key.go` (`doublestar.Glob`), validated with `doublestar.ValidatePattern` (`config.Validate`) |
| Per-suite rerun syntax | `commands.rerun_failed`, `verify.RerunCommand` |

- **F1 (Gap).** Every reader after the loader takes `commands.test` as one string (command-lists F6): `verify.Settings.Test`, `image/local.go`'s `localSelftestSpec`, `Profile.HasExecutable`, `executableKeyValues`, `config.Validate`'s non-empty rule, `config.Check`'s `./script` check. A sharded test has no single string unless the loader makes one.
- **F2 (Gap).** Command-lists F2's readers (the credentials service's `config.RepoOf`, Cloud Build's render, the orchestrator daemon) decode `fugaro.yaml` at the installation's release. A release whose version 2 decodes `test` as a list of strings would refuse a version-2 file that holds shard mappings. Hence D3974.
- **F3 (Gap).** `fugaro verify` runs in the agent's process and gets everything from the settings file the runner writes (`verify.Settings`, `workflow.json`). It has no base branch: the `run` scope passes `FUGARO_VERIFY_BASE` empty and leaves the base to the command. Matching `changed` needs the base ref in the settings.
- **F4 (Exists).** The agent already runs `fugaro verify test` itself (`prompts.go`'s build rule), so `--shard` on that command is the channel; the issue's `.fugaro/shards` file isn't needed (owner, spec).
- **F5 (Gap).** `latestVerifiedTest` accepts any clean-tree `run` or `retry` record on the final commit. An agent's `--shard` pick run with `--final` would pass that rule with a narrowed selection. The pick must be refused with `--final` and recorded so the rule skips it.
- **F6 (Wrong).** Spec §7: no image check runs `test`. The local smoke (`SelftestSpec`) runs `fugaro verify build` only (`verifyBuild`, `selftest.go`), Cloud Build's derived smoke sets `SkipVerify`, and the catalog smoke checks the runtime contract with no checkout. Nothing to change.
- **F7 (Gap).** `Record.Failed` is a flat list of test IDs that `runs show`, `diagnose`, the report and the next verify's `compareRerun` read. Prefixing an ID with its shard would change the field's meaning (CLAUDE.md); per-shard lists go in a new field.
- **F8 (Gap).** `timeouts.verify` bounds one verify command (`Settings.TimeoutS`). With shards it bounds the whole verify, all shards together, so its meaning holds.
- **F9 (Gap).** A workflow secret's `env` (`config.Secret.Env`) is set in the job for every verify, so matching `when.env` against the job's environment would make such a shard always run. Hence D3973: launcher variables only.
- **F10 (Gap).** `task.Parse` decodes with `DisallowUnknownFields`. The verify-scope fields came with a launch gate on the image's runner (`verifyScopeSince`, `run_verify_scope.go`); command-lists R6 says the runner now upgrades itself to the launcher's release first (`upgradeToStamp`, `internal/cli/exec.go`). See U1.
- **F11 (Gap).** `settings` reads and writes `workflows.*.commands.test` and `layer.profiles.*.commands.test` as `TypeString` (`meta_workflows.go`, `meta_layer.go`), and the console's editor round-trips that value. Hence D3972.
- **F12 (Rule).** The agent's prompt (`prompts.go`) and the `setup` skill change: by the owner's agent routing, both are reviewed by the security reviewer.
- **F13 (Gap).** `config_publish.go`'s `executableKeyValues` feeds the `--executable-changes` gate from `Commands.Test`. With R1's joined string, any change to a shard's `run` changes that value; a change to `when` alone adds no executable and needs no gate.

## Resolutions

- **R1. The shape and its fallback string.** In version 2, `test` is a list whose items are all strings (lines, command-lists' form) or all mappings (shards); a mix is refused. `Commands` gains `Shards []Shard`. When shards are set, the loader also sets `Test` to every shard's `run` joined in order with command-lists' join. Every reader of F1 that never learns shards runs the whole suite, never less.
- **R2. Validation.** `name` matches `^[A-Za-z0-9_-]+$`, unique in the workflow; `run` follows command-lists' item rule; `when.changed` and `when.env` are non-empty lists when present, each glob valid by `doublestar.ValidatePattern`, each variable a POSIX name outside D3973's reserved set; `reports` and `rerun_failed` take the workflow keys' rules. `config.Check`'s `./script` check reads every shard's items.
- **R3. Selection.** Computed in `internal/verify` from new settings fields: the shards, the base ref (`origin/` + `diffBase()`, F3) and the launch's variables.
  - Final verify (`run` scope): `changed` against the base ref, plus shards without `when`, plus shards a variable selects. A pick is refused here.
  - Other verifies with no pick (`since` scope): the same, with `changed` against the change since the last passing head (`lastPassingHead`), or the base ref when there is none (D3970).
  - `failed` scope: each failing shard re-runs its failures with its own `rerun_failed` (or the workflow's), or whole when it has none.
  - A pick (`--shard`): exactly the named shards.
  - Each shard runs with `FUGARO_VERIFY_BASE` and `FUGARO_VERIFY_SCOPE` as today, plus the launch's variables.
- **R4. Running.** Shards run in sequence; a failing shard doesn't stop the next (D3971). The verify passes when every shard that ran passed. Nothing selected: nothing runs, and the record passes with the selection "no shard selected". `timeouts.verify` bounds the whole verify (F8). Each shard reads its own reports, fresh since its own start.
- **R5. The record.** `verify.Record` gains `shards` (name, ran or skipped, why: `changed`, `env`, `always`, `picked`; exit code, passed, failed IDs) and `picked`. `Failed` stays the flat list of every shard's failures (F7). `latestVerifiedTest` skips a `picked` record (F5). Fields are added; none changes.
- **R6. `--env`.** `fugaro run --env NAME=VALUE`, repeatable, into a task field `shard_env` (a name→value map). A follow-up keeps its chain's map unless it names its own (`followup.go`, as `verify_run`). Refused: a malformed pair, a name in D3973's set or a name one of the workflow's secrets uses, each naming the clash. The values reach only shard commands (never the agent, build or lint), are stored in the task in plain text, and the flag's help says they are not secrets.
- **R7. The agent's pick.** `fugaro verify test --shard a,b`: refused with `--final` or `--rerun-failed`, on a workflow without shards, and for an unknown name (listing the workflow's shards). The build rule in `prompts.go` names the shards and `--shard` when the workflow has shards.
- **R8. Settings (D3972).** A sharded `commands.test` is shown as JSON text; `settings set` on it is refused, naming `fugaro.yaml`. Metadata types stay `TypeString`.
- **R9. Reporting.** The report (beside `verifyScopeLine`), the pull request's status section, `runs show` and `diagnose` list each shard per verify with its reason, and the skipped ones; "no shard selected" when none ran.
- **R10. Docs.** The schemas, the `setup` skill (a CI pipeline's per-path checks become shards), `docs/` and the website show the shard form.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3970 | What does `changed` match on an intermediate verify the agent did not narrow? | The change since the last passing verify (the `since` scope); the final verify uses the whole PR | **As recommended.** Owner, 2026-12-11: a fix round re-runs only the shards it touched. Not the spec's whole-PR rule for intermediates. |
| D3971 | Does a failing shard stop the later ones? | No: every selected shard runs | **As recommended.** Owner, 2026-12-11: all failures in one round, as CI shows them. |
| D3972 | What do `settings` and the console do with a sharded test? | Show it as JSON; refuse `set`, naming `fugaro.yaml` | **As recommended.** Owner, 2026-12-11: no new writer. |
| D3973 | Which names may `--env` set, and what does `when.env` match? | Refuse `FUGARO_*`, `PATH`, `HOME`, `LD_*` and secret names; match launcher variables only | **As recommended.** Owner, 2026-12-11. |
| D3974 | How do this plan and command-lists line up across binaries (F2)? | The shard shape lands in the same release as command-lists' version 2; running shards may follow | **As recommended.** Owner, 2026-12-11. |

Earlier answers that shaped the spec (owner, 2026-12-11): shards in `fugaro.yaml` version 2 beside the list form; `env` conditions set by `fugaro run --env`, as the issue proposes (not the recommendation, which was naming shards); the agent's pick through `fugaro verify test --shard`; the issue's final-verify rule.

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- U1. Whether a task carrying `shard_env` can reach a runner older than its launcher (F10): `upgradeToStamp` returns early with no stored stamp. T4 settles it from `exec.go` and `run_verify_scope.go`, and adds a launch gate like `verifyScopeSince` only if one can.
- U2. Whether the console's settings editor shows `settings set`'s refusal text for a sharded test. T7 settles it from `console/src` and records it in its PR.
