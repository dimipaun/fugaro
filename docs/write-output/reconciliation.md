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
  places), `models use`, `project binaries`, `secrets` expiry and `settings set`. Each of them but `models provider`
  writes through `applySettingsEdit` first. `publishLayer` is also called by `config publish`, `config rollback` (both
  with a reporter of their own) and update's layer routing (into a held buffer).
- **F7. No `--json` for a write-and-publish.** `models use` has no `--json`. `settings set --json` works only with
  `--dry-run` (`settingsWriteDoc`). The hook's `asJSON: true` only moves the run's writer to stderr.
- **F8. update-output leaves these commands alone.** Its S1 says "other commands keep today's lines"
  (`docs/update-output/implementation-plan.md`). Its reporter API (`report.New`, `Step`, `Done`, `Wrote`, `Log`,
  `Brief`, `QuietUnchanged`) is merged and usable here.
- **F9. Tests that pin today's lines.**
  - "confirmed by this run's own answer": `config_ownership_e2e_test.go`, `init_review_test.go`, `update_test.go`.
  - "replacing the project layer": `init_layer_stage_test.go`, `managed_owner_terminal_test.go`.
  - "copied to": `config_publish_test.go`, `report_writers_test.go`.
  - ": result": `loop_program_test.go`, `initflow/loop_test.go`.
  - "(backup at": `models_add_dryrun_test.go`.
  - "published the project layer": `config_publish_test.go`, `config_publish_managed_test.go`,
    `init_layer_stage_test.go`, `settings_access_test.go`, `setup_rigor_test.go`, `update_summaries_layer_test.go`.
  - The hook's own tests: `write_publish_test.go`.

## Decisions

| # | Question | Recommendation | Answer (2026-12-19) |
| --- | --- | --- | --- |
| D4560 | A `--json` result for a write-and-publish (W4, F7) | No new document: the details go to the invocation log | As recommended. W4's "and `--json`" is dropped |
| D4561 | The `note: this rewrites the published project layer …` line main prints today (F4) | Drop it when the command line is the consent: "✔ published, N repositories" says who is affected | As recommended |
| D4562 | What counts as loosening for a layer publish (W3, F5) | Nothing new: a layer publish prints no ⚠; the executable-key refusal and the policy's D4405 stay | As recommended |

## Resolutions

- **D4563. The hook has a reporter.** `publishAfterWrite` opens one for the calling command's door (brief, quiet on
  unchanged steps, with the invocation log) and hands it to the run with `ReportBorrowed`, as `accounts add` does.
  The preview, the "result" header and the stage table go (W5).
- **D4564. The write prints one line.** `applySettingsEdit` prints `fugaro <cmd>: <what>` once, then
  `✔ saved <path>` with the home directory as `~`. The diff prints only when the edit changes more than one key or
  removes one (W2). The backup path goes to the invocation log.
- **D4565. The publish prints one line.** The layer stage ends on `✔ published  N repositories use it from their next
  run`. `publishLayer`'s sha256 line, its diff and its generation line, the stage's own "published … (generation,
  sha256)" and `fanOutLayer`'s copies go to the log (`repLog`); a failed copy stays on screen.
- **D4566. No confirmation words.** The layer stage's `Check` drops "after your confirmation". `confirmStageWrite`
  prints nothing for a run the after-write hook opened (D4561). A run of `fugaro update` keeps its `note:` line, since
  update-output owns that screen.
- **D4567. A failure is one line (W7).** What `afterWriteOwed` prints today stays the only line after the stage's own
  failure line: what is saved, what is not live, the one command.
- **D4568. `config publish` and `config rollback` (W6)** already print through their own reporter; they lose only
  `publishLayer`'s detail lines (D4565), which go to their log.
- **D4569. The pins (W9).** A test pins 3 lines for a one-key `models use --layer project` against a fake project and
  2 lines for a failed publish.

`models use`'s `What` becomes `vision → moonshotai/kimi-k3 (project fugaro)`; other commands keep their `What`
sentences.

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether `initflow`'s applying-run preview (`l.view`) stays silent under a borrowed reporter. Settled by HR's
  test.
- U2. How `models provider` writes (no `applySettingsEdit` call found; maybe `models_write.go`). Settled by WL: it
  names the file or leaves `models provider`'s write lines as they are, saying so in the commit.
