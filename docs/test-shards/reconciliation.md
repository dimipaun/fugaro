# Reconciliation: a workflow's test is a list of shards

Checked against `main` at cd6558874f (2026-12-11). Where this file and `spec.md` disagree, this file wins.

One capability; no capability map. It builds on `docs/command-lists` (version 2, the list form, the join), which is planned and not implemented.

## What changed from the spec

- **The whole plan ships in the release that opens version 2** (D3974, D3978). Inside it, a sharded `test` also has a fallback string that runs every shard, so a reader that ignores shards never runs less (R1).
- **Intermediate verifies match `changed` against the change since the last passing verify**, the existing `since` scope; only the final verify uses the pull request's whole change (D3970).
- **The final verify and the readiness it decides are the runner's, not the agent's** (D3977, D3980, D3981):
  - the base is a SHA the runner resolves at bootstrap, and the final verify's command is handed it in `FUGARO_VERIFY_BASE`;
  - the runner hands the final verify its settings from memory, not from the file the agent can rewrite;
  - readiness counts only the test records the runner's own final verify made, held in memory, not the record files the agent can write.

  That closes holes that exist today for every run, sharded or not.
- **No image check runs `test`** (F6): spec §7 needs no work.
- **`fugaro settings` shows a sharded test and never writes one** (D3972).

## Assumptions

- A1. "Intermediate verify" is every test verify that is not final: the agent's own `fugaro verify test`, the check gate's (`runGate`) and the one after a rebase (`rebaseStep`). A report run's `verifyOnce` is final (`digest.go`, `reports_commit.go` pass `final=true`).
- A2. A shard's `name` is unique within its workflow, not across workflows.
- A3. "Set" for `when.env` means present in the launch's variables with a non-empty value (D3973).

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| A narrower verify inside a run | Verify scopes `since`, `run`, `retry`, `failed` (`verify.Scope`, D3501), and `FUGARO_VERIFY_BASE` / `FUGARO_VERIFY_SCOPE` handed to the test command (`envWithSelection`) |
| "Only the final verify counts" | `latestVerifiedTest` (`internal/runner/outcome.go`) skips `since` and `failed` records |
| Launcher input carried to the verify | `fugaro run --verify-run/--verify-packages`: task fields, follow-up carry (`followup.go`), the orchestrator's field classification (`orchestrator_launcher.go`), record `scope_filter`, report line (`verifyScopeLine`), `runs show` (docs/test-level-selection/verify-scope.md) |
| A base the agent can't move | `securityBase()` (`internal/runner/security.go`): the follow-up's `baseSHA` or the run's start SHA |
| The PR's whole change | `gitops.Repo.ChangedFiles`, which takes a ref or a SHA |
| Reserved variable names | `config.ReservedEnvPrefixes`, `config.ReservedEnvNames` (`validate.go`) |
| Doublestar globs | `internal/cache/key.go` (`doublestar.Glob`), validated with `doublestar.ValidatePattern` (`config.Validate`) |
| Per-suite rerun syntax | `commands.rerun_failed`, `verify.RerunCommand` |

- **F1 (Gap).** Every reader after the loader takes `commands.test` as one string (command-lists F6): `verify.Settings.Test`, `image/local.go`'s `localSelftestSpec`, `Profile.HasExecutable`, `executableKeyValues`, `config.Validate`'s non-empty rule, `config.Check`'s `./script` check.
- **F2 (Gap).** Command-lists F2's readers (the credentials service's `config.RepoOf`, Cloud Build's render, the orchestrator daemon) decode `fugaro.yaml` and the layer at the installation's release. A release whose version 2 decodes `test` as strings only would refuse a version-2 file or layer holding shard mappings. Hence D3974 and D3978.
- **F3 (Gap).** `fugaro verify` gets everything from the settings file the runner writes (`verify.Settings`, `workflow.json`). It has no base: the `run` scope passes `FUGARO_VERIFY_BASE` empty. Matching `changed` needs a base in the settings.
- **F4 (Exists).** The agent already runs `fugaro verify test` itself (`prompts.go`'s build rule), so `--shard` on that command is the channel; the issue's `.fugaro/shards` file isn't needed.
- **F5 (Gap).** `latestVerifiedTest` accepts any clean-tree `run` or `retry` record on the final commit. It skips only `since` and `failed` records, so a `run`, `retry` or unscoped record counts. A pick run with `--final` would pass it with a narrowed selection, so a pick is refused with `--final` and recorded so the rule skips it.
- **F6 (Wrong).** Spec §7: no image check runs `test`. The local smoke runs `fugaro verify build` only (`verifyBuild`, `selftest.go`), Cloud Build's derived smoke sets `SkipVerify`, and the catalog smoke has no checkout.
- **F7 (Gap).** `Record.Failed` is a flat list of test IDs that `runs show`, `diagnose`, the report and `compareRerun` read. Prefixing an ID with its shard would change the field's meaning (CLAUDE.md); per-shard lists go in a new field.
- **F8 (Gap).** `timeouts.verify` bounds one verify command (`Settings.TimeoutS`). With shards it bounds the whole verify, so its meaning holds.
- **F9 (Gap).** A workflow secret's `env` is set in the job for every verify, so matching `when.env` against the job's environment would make such a shard always run. Hence D3973: launcher variables only.
- **F10 (Gap).** `task.Parse` decodes with `DisallowUnknownFields`, and `upgradeToStamp` (`internal/cli/exec.go`) returns early with no stored stamp, so a runner older than its launcher can refuse a task carrying `shard_env` at bootstrap. D3975: no launch gate.
- **F11 (Gap).** `settings` treats `workflows.*.commands.test` and `layer.profiles.*.commands.test` as `TypeString` (`internal/settings/meta_workflows.go`, `internal/settings/meta_layer.go`), and the console's editor round-trips that value. Hence D3972.
- **F12 (Rule).** The agent's prompt (`prompts.go`) and the plugin skills change: by the owner's agent routing, both are reviewed by the security reviewer.
- **F13 (Gap).** The `--executable-changes` gate (`executableKeyValues`, `config_publish.go`; `config.ExecutableKeys`, `scope.go`) reads the workflow's `rerun_failed` but would not see a shard's own `rerun_failed`, which is shell too. R1's string covers each shard's `run`; a change to `when` alone adds no executable.
- **F14 (Wrong, found in review).** The spec's "the agent cannot remove a shard from the final verify" doesn't hold as first planned:
  - `origin/<base>` is a ref in the agent's checkout (`docs/design/v1.md` calls those refs agent-writable). Moving it to `HEAD` empties the change, selects nothing, and the run ends ready.
  - `finalVerify` reads its settings from `workflow.json` (`LoadSettings`), a 0644 file the agent can rewrite. That is true today for `test` itself (`docs/artifact-runs/implementation-plan.md` P13), and the final verify's rerun takes its previous record from the same directory (`lastTest`).
  - Readiness reads the verify records from the state dir (`verify.Records` in `verifiedHead`, `prflow.go`, and before `Decide`). `writeRecord` numbers a new record after the files present, so a record the agent writes (`verify/9999.json`, passed, scope `run`, clean, on the final commit) makes any run ready, whatever the runner's final verify recorded (found in review round 2).
  - `finalVerify` is skipped when the budget is exhausted (`runner.go`), so the agent's own `--final` record then decides.
  - The final verify hands `FUGARO_VERIFY_BASE` empty, and a command that picks its own tests then falls back to `origin/<base>`.

  Hence D3977, D3980 and D3981.
- **F15 (Gap, found in review).** `lastPassingHead` would take a passing picked record as the base of the next `since` verify, so shards the agent didn't pick would be skipped from then on.
- **F16 (Gap, found in review).** On the final verify, `compareRerun(prev.Failed, …)` keeps a test failed when it is absent from the new results. A failure from a picked shard the final verify doesn't select would fail every later final verify.
- **F17 (Gap, found in review).** Three places require the workflow's `rerun_failed`: `rerunCommand`, `retryAfterFailure` (`verify.go`) and `finalVerify`'s rerun (`gate.go`). A shard's own `rerun_failed` must work without it.
- **F18 (Gap, found in review).** A new task field must be classified in `orchestrator_launcher.go` (its test enumerates every field), compared in a `--run-id` repeat (`followup.go`), refused on a review recipe as the verify scope is, and validated in `task.Validate`, since a stored task is untrusted data.
- **F19 (Gap, found in review).** Command-lists' join carries `cd` and `export` across items, so one shard's `cd` in R1's fallback string would move the next shard.
- **F21 (Gap, found in review).** `securityBase()` falls back to `workBase()`, which is a follow-up's own start (its delta, against spec §2) or, with none, the ref `origin/<base>`. The base the selection needs is the base branch's commit, which bootstrap already resolves for a follow-up (`repo.CommitOf` on `refs/remotes/origin/` + `diffBase()`, before the agent starts). A change that can't be read (no merge base, a shallow history the agent wrote) needs a rule.
- **F22 (Gap, found in review).** `gitops.Repo.ChangedFiles` already passes `--no-replace-objects -z --no-renames --no-ext-diff --no-textconv`, but it reads the checkout's `.git/config`, which the agent can write: with `diff.ignoreSubmodules=all`, a submodule path drops out of `--name-only`. The workflow guard is hardened against the same (`docs/design/v1.md`).
- **F25 (Gap, found in review round 3).** `ChangedFiles` diffs `since...HEAD`, so git computes the merge base at the moment of the call, from the agent's object store. A forged `.git/objects/info/commit-graph` or graft that gives the base commit `HEAD` as a parent makes the merge base `HEAD`, the change empty, and the run ready with no shard run. A `.git/shallow` only fails closed.
- **F26 (Gap, found in review round 3).** Two more places read the record files, besides `Decide`'s caller (`runner.go`) and `verifiedHead`: `testsLine` (`report.go`) prints "Tests: passed" from the run record's verify list, and `pushedPart` (`prflow.go`) marks the branch "verified" in the pull request's status section. `shadow.go` calls `Decide` on the files too.
- **F27 (Gap, found in review round 3).** `verifiedHead` (`prflow.go`) picks the commit an early draft carries at a stage boundary. Mid-run only the agent's own `--final` makes a record it accepts, so counting runner records alone there would make the early verified push unreachable. It opens a draft and never marks one ready.
- **F28 (Gap, found in review round 3).** `task.Validate` can't see the workflow's secrets, so the secret-name refusal of R6 holds only at launch; a task written another way could shadow a secret's variable for the shard commands.
- **F23 (Gap, found in review).** `schemas/result.schema.json`'s verify item is `additionalProperties: false`, and `schemas/task.schema.json` describes the task: both gain the new fields.
- **F24 (Gap, found in review).** `redactRecords` (`runner.go`) redacts each record string the agent can influence, and the report renders record text through `inlineText` (as S3 did for `scope_filter`). Shard names, per-shard failed IDs and `shard_env` are agent-influenced text too.
- **F20 (Rule, found in review).** Command-lists tasks write files this plan writes: its T3 (both schemas), T5 (settings), T8 (the skills, `docs/project-layer.md`, the website) and T9 (`gcp-live-checklist.md`). Neither plan said so.

## Resolutions

- **R1. The shape and its fallback string.** In version 2, `test` is a list whose items are all strings (lines) or all mappings (shards); a mix is refused. `Commands` gains `Shards []Shard`. When shards are set, the loader also sets `Test` to every shard's `run`, each joined by command-lists' join and wrapped in a subshell `( … )`, the subshells joined in order by the same join, so the string stops at the first failing shard and exits with its status (F19). A reader that never learns shards runs the whole suite.
- **R2. Validation.** `name` matches `^[A-Za-z0-9_-]{1,40}$`, unique in the workflow; `run` follows command-lists' item rule; `when.changed` and `when.env` are non-empty lists when present; each glob passes `doublestar.ValidatePattern`; each variable is a POSIX name outside the reserved set (D3973 amended); `reports` and `rerun_failed` take the workflow keys' rules. `config.Check`'s `./script` check reads every shard's items. The executable gate gains each shard's `rerun_failed` (F13).
- **R3. Selection.** Computed in `internal/verify` from the shards, a base SHA and the launch's variables.
  - The base is the merge base of the base branch's commit and the head the run starts on, both resolved by bootstrap before the agent starts (F21, F25), never a ref. `changed` is a two-tree diff from that commit to `HEAD`, with `ChangedFiles`' flags plus `--ignore-submodules=none` (F22). If the agent merges a newer base in, the change only grows.
  - Fail closed: an unresolved base or a change that can't be read selects every shard, and the record says why.
  - Final verify (`run` scope): `changed` against the base, plus shards without `when`, plus shards a variable selects. A pick is refused.
  - Other verifies with no pick (`since` scope): the same, with `changed` against the change since the last passing head, or the base when there is none (D3970). `lastPassingHead` skips picked records (F15).
  - `failed` and `retry` scopes: each failing shard re-runs its failures with its own `rerun_failed`, else the workflow's, else the whole shard (F17). A shard that failed naming no test runs whole. A rerun of a picked verify is itself picked, and `--rerun-failed` refuses a verify that timed out.
  - A pick (`--shard`): exactly the named shards.
  - Each shard runs with `FUGARO_VERIFY_BASE` and `FUGARO_VERIFY_SCOPE` plus the launch's variables. On the final verify, `FUGARO_VERIFY_BASE` is the base SHA, sharded or not (D3981).
- **R4. Running.** Shards run in sequence; a failing shard doesn't stop the next (D3971). The verify passes when every shard that ran passed. Nothing selected: nothing runs, and the record passes with the selection "no shard selected". `timeouts.verify` bounds the whole verify. Each shard reads its own reports, fresh since its own start. On the final verify, flaky and failed are compared per shard, over the shards that ran (F16).
- **R5. The record.** `verify.Record` gains `shards` (name, ran or skipped, why: `changed`, `env`, `always`, `picked`; exit code, passed, failed IDs), `picked` and `shard_env` (the launch's variables as `NAME=VALUE`). `Failed` stays the flat list of every shard's failures (F7). `latestVerifiedTest` skips a picked record (F5).
- **R6. `--env`.** `fugaro run --env NAME=VALUE`, repeatable, into a task field `shard_env` (a name→value map).
  - A follow-up keeps its chain's map unless it names its own, and a `--run-id` repeat compares it (F18).
  - Refused, naming the cause: a malformed pair; a name in the reserved set (D3973 amended); a name a workflow secret uses; any `--env` on a review recipe. `task.Validate` refuses all but the secret clash, which it can't see; bootstrap refuses that one (F28).
  - Any other name is accepted, and the record and report name every variable set (D3976).
  - The values reach the shards' commands only, never the agent's process environment, build or lint. They sit in the task and in the verify settings in plain text, and the flag's help says they are not secrets.
  - No launch gate on the runner's release (D3975).
- **R7. The agent's pick.** `fugaro verify test --shard a,b`: refused with `--final` or `--rerun-failed`, on a workflow without shards, and for an unknown name (listing the workflow's shards). The build rule in `prompts.go` names the shards and `--shard` when the workflow has shards.
- **R8. The final verify and readiness come from memory** (D3977, D3980).
  - The runner passes the settings it resolved at bootstrap (`test`, `rerun_failed`, shards, base, variables) to its final verify and that verify's reruns through `verify.Options`, instead of reading `workflow.json` back; a rerun takes its previous record from what the runner holds.
  - Readiness (`Decide`'s records, in `runner.go` and `shadow.go`) counts only the test records the runner's own verifies returned in this process. The runner marks those records `runner: true` when it uploads them, whatever a file says; `testsLine` and `pushedPart` count only marked records (F26). The agent's records stay on disk for the report and `runs show`, and never make a run ready.
  - `verifiedHead` keeps reading the files: it only picks the commit an early draft carries, and the outcome is decided at the end (F27).
  - A run whose runner made no final verify (its budget was exhausted) is not ready, and its reason says so.
  - The agent's own `fugaro verify --final` still reads the file; its record informs the agent only.
- **R8b. Agent-influenced record text** (F24): shard names, per-shard failed IDs and `shard_env` join `redactRecords`, and the report renders them through `inlineText`.
- **R9. Settings (D3972).** A sharded `commands.test` is shown as JSON text; `settings set` on it is refused, naming `fugaro.yaml`. Metadata types stay `TypeString`. The console shows the CLI's refusal as it is (D3979).
- **R10. Reporting.** The report (beside `verifyScopeLine`), the pull request's status section, `runs show` and `diagnose` list each shard per verify with its reason, the skipped ones, and the launch's variables; "no shard selected" when none ran.
- **R11. Docs.** The schemas, the `setup` skill (a CI pipeline's per-path checks become shards), the `working` skill, `docs/` and the website show the shard form.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3970 | What does `changed` match on an intermediate verify the agent did not narrow? | The change since the last passing verify; the final verify uses the whole PR | **As recommended.** Owner, 2026-12-11: a fix round re-runs only the shards it touched. Not the spec's whole-PR rule for intermediates. |
| D3971 | Does a failing shard stop the later ones? | No: every selected shard runs | **As recommended.** Owner, 2026-12-11. |
| D3972 | What do `settings` and the console do with a sharded test? | Show it as JSON; refuse `set`, naming `fugaro.yaml` | **As recommended.** Owner, 2026-12-11. |
| D3973 | Which names may `--env` set, and what does `when.env` match? | Refuse `FUGARO_*`, `PATH`, `HOME`, `LD_*` and secret names; match launcher variables only | **As recommended**, owner, 2026-12-11. **Amended after review**, owner, 2026-12-11: the reserved set also takes `config.ReservedEnvPrefixes` and `ReservedEnvNames` (`GOFLAGS`, `GIT_*`, `NODE_OPTIONS`, the proxy variables …), since `--env GOFLAGS=-run=^$` would pass an always shard with zero tests. |
| D3974 | How do this plan and command-lists line up across binaries (F2)? | The shard shape lands in the release that opens version 2 | **As recommended.** Owner, 2026-12-11. Widened by D3978. |
| D3975 | If a runner can predate its launcher (F10), is `--env` gated at launch? | Gate it, as `verifyScopeSince` does | **No gate**, owner, 2026-12-11: not the recommendation. Such a launch fails at bootstrap. |
| D3976 | Which names may `--env` set beyond the reserved set? | Only names some shard's `when.env` lists | **Any, recorded**, owner, 2026-12-11: not the recommendation. The record and report name every variable set. |
| D3977 | Close the final verify's agent-writable inputs in this plan (F14)? | Yes: base SHA from bootstrap, settings from memory, in T4 | **As recommended.** Owner, 2026-12-11. |
| D3978 | Which release do T3–T12 target? | Command-lists' release | **As recommended.** Owner, 2026-12-11. |
| D3979 | If the console doesn't show `settings set`'s refusal well? | Accept the CLI's text; no console task | **As recommended.** Owner, 2026-12-11. |
| D3980 | Readiness reads agent-writable record files (F14, found in review round 2). Close it in this plan? | Yes, in T4: readiness counts only the runner's own records, held in memory; reruns take their previous record from memory | **As recommended.** Owner, 2026-12-11. A run whose budget left no runner final verify is therefore not ready (R8). |
| D3981 | Hand the final verify's command the base SHA in `FUGARO_VERIFY_BASE`? | Yes, for every workflow, sharded or not | **As recommended.** Owner, 2026-12-11. Empty no longer reaches a final verify; a command that ignores the variable is unaffected. |

Earlier answers that shaped the spec (owner, 2026-12-11): shards in `fugaro.yaml` version 2 beside the list form; `env` conditions set by `fugaro run --env`, as the issue proposes (not the recommendation, which was naming shards); the agent's pick through `fugaro verify test --shard`; the issue's final-verify rule.

No task is approved: owner, 2026-12-11, "not yet".

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- U1. Whether the console's settings editor shows `settings set`'s refusal for a sharded test. D3979 accepts either outcome; T8 records what it finds.
