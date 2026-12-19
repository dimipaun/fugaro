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
  places, through `modelsEditLocal`, `models_write.go`), `models use`, `project binaries`, `secrets` expiry and
  `settings set`; each writes through `applySettingsEdit` first. `applySettingsEdit` has about 20 callers in all, most
  of which never publish (`accounts alias/switch/add`, `rigor`, `engines set`, `routing`, `project profile`,
  `models add/rm`, `workspace`), and one runs inside setup and update (`writeRigor`, `init_layer_stage.go`).
  `publishLayer` is also called by `config publish` (with a reporter), `config rollback` (none) and update's layer
  routing (into a held buffer). Writes to the policy node (`apply.WriteSteps`: pools, secrets, `models provider`)
  publish through the Policy stage, whose own diff, `note:` lines (`confirmStageWrite` in `init_policy_migrate.go`)
  and "after your confirmation" texts are separate from the layer stage's.
- **F6a. The invocation log.** Opening a reporter discards the invocation log (`openReporter` →
  `discardInvocationLog`, `report_invocation_sink.go`), and nothing writes into that log but the tee of root stdout.
  So a write's detail lines cannot go to the invocation log once the hook opens its reporter; they must go to the
  reporter's own log.
- **F6b. A widening shows its diff.** `applySettingsEdit` prints the diff because a widening's reader reads it
  (D1552, D1555, the ruling of 2026-11-01); `TestSettingsSetWideningWithYesWritesAndShowsTheDiff` pins it.
- **F7. No `--json` for a write-and-publish.** `models use` has no `--json`. `settings set --json` works only with
  `--dry-run` (`settingsWriteDoc`). The hook's `asJSON: true` only moves the run's writer to stderr.
- **F8. update-output leaves these commands alone.** Its S1 says "other commands keep today's lines"
  (`docs/update-output/implementation-plan.md`). Its reporter API (`report.New`, `Step`, `Done`, `Wrote`, `Log`,
  `Brief`, `QuietUnchanged`) is merged and usable here.
- **F9. Tests that pin today's lines on the paths this plan changes.**
  - The write's bare path, diff and "wrote … (backup at": `settings_set_test.go`, `models_provider_test.go`,
    `accounts_craft_test.go`, `accounts_pool_test.go` (the after-write callers); the other callers' tests are left
    alone because their lines do not change.
  - "confirmed by this run's own answer" on the hook's path: `config_ownership_e2e_test.go`.
  - "copied to": `config_publish_test.go`, `report_writers_test.go` (as `TestConfigPublish*`).
  - The hook's own tests: `write_publish_test.go` (`TestAfterWrite*`).
  - The ": result" pins (`loop_program_test.go`, `initflow/loop_test.go`) test setup and update with no reporter and
    are not touched.

## Decisions

| # | Question | Recommendation | Answer (2026-12-19) |
| --- | --- | --- | --- |
| D4560 | A `--json` result for a write-and-publish (W4, F7) | No new document: the details go to the invocation log | As recommended. W4's "and `--json`" is dropped |
| D4561 | The `note: this rewrites the published project layer …` line main prints today (F4) | Drop it when the command line is the consent: "✔ published, N repositories" says who is affected | As recommended |
| D4562 | What counts as loosening for a layer publish (W3, F5) | Nothing new: a layer publish prints no ⚠; the executable-key refusal and the policy's D4405 stay | As recommended |

## Resolutions

Every change below applies to a write that goes on to publish, and to `config publish`. `fugaro update`, setup and
every other caller of the shared code print what they print today: update-output owns update's screen.

- **D4563. The hook has a reporter.** `publishAfterWrite` opens one with `reporterFor` for the calling command's door
  (brief, quiet on unchanged steps), hands it to the run with `ReportBorrowed`, as `accounts add` does, and closes it,
  printing nothing more on success. The preview, the "result" header and the stage table go (W5). `initOptions`
  gains `afterWrite`, set by the hook alone, which the stages read (D4566).
- **D4564. The write prints two lines.** An after-write caller hands `applySettingsEdit` a collector for its detail
  lines (as `DryRun.collect` does for documents): the bare path, the diff and the "wrote … (backup at …)" line go
  into it, and the screen gets the `What` and `✔ saved <path>`, with `~` for the home directory and the style
  `questionStyle` resolves (colour, `NO_COLOR`, `--ascii`). The diff stays on screen for a widening (F6b) and for an
  edit that changes more than one key or deletes one, counted by keys, not diff lines. The hook writes the collected
  lines first into its reporter's log (F6a); when no stage is owed they print as today. A caller that passes no
  collector prints as today.
- **D4565. The publish prints one line.** Under `afterWrite`, the layer stage gives `publishLayer` and `fanOutLayer`
  its reporter's log, not the screen, and ends on `published, N repositories read it at their next run`, where N is
  the repositories `fanOutLayer` copied the layer for (this machine's list of the project's repositories, whose
  provider resolved). With none it says `published`. A failed copy is one line on screen with the count. `config
  publish` sends `publishLayer`'s detail lines to its reporter's log.
- **D4566. No confirmation words.** Under `afterWrite`, `layerStage.confirmWrite` prints no `note:` line (D4561), and
  the Policy stage's own `confirmStageWrite` notes are skipped the same way. The shared `confirmStageWrite` is not
  changed. The "after your confirmation" `Check` texts are shown only in the preview, which the hook no longer prints.
- **D4567. A failure.** The stage's failure line and `afterWriteOwed`'s sentence stay: what is saved, what is not
  live, the one command.
- **D4568. `config rollback`** has no reporter and keeps its lines; it is a recovery command and out of W6.
- **D4569. The pins (W9).** A test pins 3 lines for a one-key `models use --layer project` against a fake project,
  and 4 for a failed publish (the `What`, `✔ saved`, the stage's failure line, `afterWriteOwed`'s sentence).

`models use`'s `What` becomes `vision → moonshotai/kimi-k3 (project fugaro)`; other commands keep their `What`
sentences. The published line is the reporter's step row for the stage, under the stage's own name; the spec's
sample is illustrative.

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether `initflow`'s applying-run preview (`l.view`) stays silent under a borrowed reporter. Settled by HR's
  test.
