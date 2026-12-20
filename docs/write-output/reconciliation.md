# Reconciliation: what a config-writing command prints

Checked against `origin/main` at `f4c2601b48` on 2026-12-19. Where this disagrees with [spec.md](spec.md), this wins.

## Modules

One capability: the screen of a command that writes config and then publishes it. It has two slices: the write's
own lines (`settings_write.go`) and the after-write publish (`write_publish.go`, the layer stage, `publishLayer`).
No capability map is needed.

## Assumptions

- A1. The sample is v0.43.0 output. Main has moved since: #5918 changed `confirmStageWrite` (`internal/cli/init.go`)
  so that a run with `yes` set prints one `note: <what>` line, not "⚠ CONFIRM" plus "confirmed by this run's own
  answer" (F4).
- A2. "Who picks it up" (W1) is the number of repositories the publish copied the layer to (`fanOutLayer`), which is
  what every run of them reads next.
- A3. `--layer project` and the name "project layer" stay until one-project-file's N1 renames them; this plan prints
  neither word on a successful one-key change, so it waits for nothing.

## Findings

- **F1. Where the lines come from.** Lines 1–4 print to stdout from the write: `applySettingsEdit`
  (`settings_write.go`: the bare path and diff, then "wrote … (backup at …)") and `announceSettingsWrite` (the
  `What` sentence, `modelsUseWhat` for `models use`). Every later line prints to stderr from the after-write run
  `publishAfterWrite` (`write_publish.go`), which swaps the command's stdout for stderr while it runs.
- **F2. Why the old "result" view prints (W5).** `publishAfterWrite` builds an `initRun` without a reporter
  (`r.rep` is nil), so `initflow`'s `finish` (`loop.go`) prints "fugaro X: result" and the stage table again, and the
  applying run's preview (`l.view`, `loop.go`) prints the first header and the "○ will do" row. `fugaro update`
  builds its reporter with `convergeReporter` (`report_flags.go`). `accounts add`, `apply` and `repos add` already
  hand a reporter to an `initRun` and set `ReportBorrowed` (`accounts_add_converge.go`). The hook can do the same.
- **F3. The second diff and the hashes.** `publishLayer` (`config_publish.go`) prints "replacing the project layer
  (sha256 … -> …):" and the diff again, then "recorded the published project layer's generation in … (backup at …)".
  The layer stage prints "published the project layer of … (generation, sha256) from …" (`init_layer_stage.go`), and
  `fanOutLayer` prints one "copied to builds/…" line per repository, through `layerSays` with no reporter.
- **F4. The confirmation lines (W3).** The layer stage's `Check` says "this run publishes it, after your
  confirmation" (`init_layer_stage.go`). The confirmation itself is `confirmStageWrite`: on main, with `yes` set it
  prints `note: this rewrites the published project layer …` and goes on. The hook always sets `yes`: the command
  line is the consent, and nothing is asked.
- **F5. No "loosening" for a layer publish.** No code classifies a layer change as loosening. The executable-key gate
  (`errExecutableRefused`, `init_layer_stage.go`) refuses the dangerous ones. Loosening exists only for the policy
  node (D4405).
- **F6. The commands (W6).** `runAfterWrite` is called by `accounts` cascade/craft/pool, `models provider` (three
  places), `models use`, `project binaries`, `secrets` expiry and
  `settings set`; each writes through `applySettingsEdit` first (`models provider` through `modelsEditLocal`, which
  `models add` and `models rm` also call, so the collector is set by each after-write caller, not in
  `models_write.go`). Some after-write callers also return before the hook: `settings set` with no step owed or
  `--no-apply`, `models use --layer repo`. On those paths the collected lines print as today. `applySettingsEdit` has about 20 callers in all, most
  of which never publish (`accounts alias/switch/add`, `rigor`, `engines set`, `routing`, `project profile`,
  `models add/rm`, `workspace`), and one runs inside setup and update (`writeRigor`, `init_layer_stage.go`).
  `publishLayer` is also called by `config publish` (with a reporter), `config rollback` (none) and update's layer
  routing (into a held buffer); `fanOutLayer` by those and `config rollback`. Every path of `fanOutLayer` copies for
  `len(lc.Repos) - failed` repositories, so its count needs no new return value. Writes to the policy node (`apply.WriteSteps`: pools, secrets, `models provider`)
  publish through the Policy stage, whose own diff, `note:` lines (`confirmStageWrite` in `init_policy_migrate.go`)
  and "after your confirmation" texts are separate from the layer stage's.
- **F6a. The invocation log.** Opening a reporter discards the invocation log (`openReporter` →
  `discardInvocationLog`, `report_invocation_sink.go`), and nothing writes into that log but the tee of root stdout.
  So a write's detail lines cannot go to the invocation log once the hook opens its reporter; they must go to the
  reporter's own log.
- **F6b. Lines that must stay on screen.** `publishLayer` prints the executable-key banner
  (`executableChangesBanner`) and the merge-conflict refusal (`layerConflictsRefusal`) to the same writer as its
  diff, and the stage's refusal says "(shown above)". The Policy stage prints a loosening's diff and its why
  (`looseningWhy`), in `Plan` and in `policyMigrationConfirm`. These are the real warnings W3 keeps.
- **F6c. A failure under a reporter.** `Step.Failed` prints the step line, an `Error:` line and the log path, and
  `loop.finish` adds `stopped at X; fix: …` for a borrowed reporter; then `afterWriteOwed`'s sentence follows. Making
  that shorter is `initflow`'s and update-output's, not this plan's.
- **F6d. The hook's preview goes to the log** once `r.rep` and `r.repLog` are set as `accountsAddRunStages` sets them
  (`accountWriter` sends it to the reporter's detail). `reporterFor` sets neither `Brief` nor `QuietUnchanged`; the
  hook needs an opener that does (`report_flags.go`). `Reporter.Summary` prints a closing line whenever a step ran,
  so the hook closes the sink without calling it.
- **F6e. A widening shows its diff.** `applySettingsEdit` prints the diff because a widening's reader reads it
  (D1552, D1555, the ruling of 2026-11-01); `TestSettingsSetWideningWithYesWritesAndShowsTheDiff` pins it.
- **F7. No `--json` for a write-and-publish.** `models use` has no `--json`. `settings set --json` works only with
  `--dry-run` (`settingsWriteDoc`). The hook's `asJSON: true` only moves the run's writer to stderr.
- **F8. update-output leaves these commands alone.** Its S1 says "other commands keep today's lines"
  (`docs/update-output/implementation-plan.md`). Its reporter API (`report.New`, `Step`, `Done`, `Wrote`, `Log`,
  `Brief`, `QuietUnchanged`) is merged and usable here.
- **F9. Tests that pin today's lines on the paths this plan changes.**
  - The write's diff on the after-write callers: `settings_set_test.go`.
  - "copied to", "published the project layer": `config_publish_test.go`, `report_writers_test.go`,
    `init_layer_stage_test.go`.
  - The hook's own tests: `write_publish_test.go` (`TestAfterWrite*`).
  - The ": result" pins (`loop_program_test.go`, `initflow/loop_test.go`) test setup and update with no reporter and
    are not touched; `config_ownership_e2e_test.go` only bounds the number of banners and is not touched.

## Decisions

| # | Question | Recommendation | Answer (2026-12-19) |
| --- | --- | --- | --- |
| D4560 | A `--json` result for a write-and-publish (W4, F7) | No new document: the details go to a log | As recommended. W4's "and `--json`" is dropped; the log is the hook's reporter's (F6a) |
| D4561 | The `note: this rewrites the published project layer …` line main prints today (F4) | Drop it when the command line is the consent: "✔ published, N repositories" says who is affected | As recommended |
| D4562 | What counts as loosening for a layer publish (W3, F5) | Nothing new: a layer publish prints no ⚠; the executable-key refusal and the policy's D4405 stay | As recommended |

## Resolutions

Every change below applies to a write that goes on to publish, and to `config publish`. `fugaro update`, setup and
every other caller of the shared code print what they print today: update-output owns update's screen.

- **D4563. The hook has a reporter.** `publishAfterWrite` opens one for the calling command's door, brief and quiet on
  unchanged steps (a new opener in `report_flags.go`), sets `r.rep` and `r.repLog` and `ReportBorrowed` as
  `accountsAddRunStages` does, and closes it, printing nothing more on success (F6d). The preview, the "result" header and the stage table go (W5). `initOptions`
  gains `afterWrite`, set by the hook alone, which the stages read (D4566).
- **D4564. The write prints two lines.** An after-write caller hands `applySettingsEdit` a collector for its detail
  lines (as `DryRun.collect` does for documents): the bare path, the diff and the "wrote … (backup at …)" line go
  into it, and the screen gets the `What` and `✔ saved <path>`, with `~` for the home directory and the style
  `questionStyle` resolves (colour, `NO_COLOR`, `--ascii`). The diff stays on screen for a widening (F6e) and for an
  edit that changes more than one key or deletes one, counted by keys, not diff lines. The hook writes the collected
  lines first into its reporter's log (F6a); on every path that opens no reporter (no stage owed, no installation, an
  unmanaged project, the lock, the options) they print as today. A refusal inside `applySettingsEdit` prints as today.
  A caller that passes no collector prints as today; a caller that collects and then does not reach the hook prints
  the lines itself (F6).
- **D4565. The publish prints one line.** `publishLayer` gains a form that takes a screen and a log: its sha256 line,
  diff and generation line, `writeMergedLayer`'s "merged … (backup at …)" line and `mirrorPublished`'s success line
  (`config_mirror.go`) go to the log; the executable-key banner, the conflict refusal, a mirror's warning and the
  "already has this exact layer" notes stay on screen (F6b). `fanOutLayer` gains a second form with a log writer; the
  old forms stay for `config rollback`, update's routing and the stage without `afterWrite`.
  Under `afterWrite` the layer stage uses it, sends `fanOutLayer`'s copies and its own "published … (generation,
  sha256)" and "adopts" lines to the log, says `N copies failed; see <log>` when one fails, and ends on `published, N repositories read it at their next run`, where N
  is `len(lc.Repos) - failed`; with none it says `published`; a failed copy is one line with the count. `config
  publish` uses the same form, and its own step line drops the bucket path, generation and sha256 to the log.
  `lockDoor`'s conditional lines stay on screen.
- **D4566. No confirmation words.** Under `afterWrite`, `layerStage.confirmWrite` prints no `note:` line (D4561), and
  the Policy stage's `note:` lines are skipped the same way (its `confirmStageWrite` calls, the direct `note:` in
  `policyMigrationConfirm`, and `confirmOwnWrite`'s note when nobody is at the session), and its diff goes to the log, in `Plan` and
  in `policyMigrationConfirm`, except a loosening's diff and why, which stay (F6b). The shared `confirmStageWrite` is not
  changed. The "after your confirmation" `Check` texts are shown only in the preview, which the hook no longer prints.
- **D4567. A failure.** The reporter's failure block (F6c) and `afterWriteOwed`'s sentence stay: what is saved, what
  is not live, the one command. No stage table and no "result" header.
- **D4568. `config rollback`** has no reporter and keeps its lines; it is a recovery command and out of W6.
- **D4569. The pins (W9).** A test pins 3 lines for a one-key `models use --layer project` against a fake project,
  and, for a failed publish, the `What`, `✔ saved`, the reporter's failure block and `afterWriteOwed`'s sentence with
  no stage table; every line under 140 characters.
- **D4590. `config publish` says how many repositories read it (owner, 2026-12-19).** LP moved the per-repository
  copy lines to the log, and LS and PS give the count only to the layer stage under `afterWrite`, so a successful
  `config publish` said only `published the project layer of <name>`. Task CP ends that step on `, N repositories read
  it` (N = repositories - failed copies; singular for 1, no clause for 0); a failed copy stays on screen. Numbered after
  D4589, the end of docs/grade-engines' block.

`models use`'s `What` becomes `vision → moonshotai/kimi-k3` (A3 holds: no layer name), which also changes the agent
refusal that quotes it; other commands keep their `What` sentences. The published line is the reporter's step row for the stage, under the stage's own name; the spec's
sample is illustrative.

## Open tensions and items

None.

## UNVERIFIED

None: U1 (the preview under a borrowed reporter) is answered by F6d.
