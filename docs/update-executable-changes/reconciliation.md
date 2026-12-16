# Reconciliation: the layer stage's executable-changes refusal

Amends `spec.md` (issue #5779, as filed). Where this disagrees with the spec, this wins. Checked against `origin/main` at df0f8e9225 on 2026-12-16.

One capability: one refusal's wording and where its lines are kept. No capability map.

## Assumptions

- A1. "The layer stage" is `layerStage.publish` (`internal/cli/init_layer_stage.go`), which `fugaro setup`, `fugaro update`, `fugaro apply` and the steps a `fugaro settings set --layer project` write runs afterwards all reach, each passing `executable` false. The fix covers every one: the new sentence is right for all of them. Today a `settings set ... --executable-changes` write saves the file, then the chained stage refuses and sends the owner to `fugaro apply`, which asks for the flag they already gave (amended after review).
- A2. "The update's log" is the converge's run log, the sink `convergeReporter` opens (`r.repLog`), not the terminal.
- A3. The gate itself stays: an executable change still needs the owner's `--executable-changes` (D3455). Only the remedy the refusal names and the log change.
- A4. Nothing a run, a record or `--json` carries changes shape.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The refusal | `publishLayer` (`internal/cli/config_publish.go`), shared by `config publish`, `config rollback`, the layer stage and the routing migration (`update_layer_routing.go`, which passes `executable` true) |
| update with no flag | By design: the stage's header says "`fugaro update` has no --executable-changes, exactly as the door that owns that flag is the one that takes it" |
| The command that takes the flag | `fugaro config publish [FILE] --executable-changes`; FILE defaults to the one local layer file, the file the layer stage publishes |
| "Rerun fugaro update" | The reporter's own footer: `Failed in … Rerun fugaro update to resume at layer.` (`internal/report/report.go`) |
| Run output kept in the log | `loggedOut(w, sink)` (`internal/cli/report_flags.go`), already used by other converge steps (`update_in_flight.go`, `budget_stops.go`, `init_identity.go`) |

## Findings

- **F1 (Exists, confirmed).** The refusal is wrong for the layer stage exactly as the issue reads. The stage calls `publishLayer(..., false, ...)` and `publishLayer` always ends its refusal with "run again with --executable-changes", which `fugaro update` rejects as an unknown flag. The other callers pass the flag through (`config publish`, `config rollback`) or pass true (`update_layer_routing.go`), so the sentence is right for them.
- **F2 (Exists).** `fugaro config publish --executable-changes`, with no FILE, publishes the same file the stage reads (`localcfg.LayerFile`, read through the same `readLayerFile`), and through the same `publishLayer`, which records the generation in the local config (`layerGenerationRecord`). A following `fugaro update` then finds the file and the object equal and the record current: its layer stage has nothing to do. So naming that command is a complete remedy with no new step, except on the installation F8 names (amended after review).
- **F3 (Rule).** The refusal must stay under about 140 characters (`CLAUDE.md`). "then `fugaro update`" is not needed in it: the reporter's footer already says "Rerun fugaro update to resume at layer." The sentence for the stage is: `nothing was published: commands or image steps change (shown above); review them, then run fugaro config publish --executable-changes` (133 characters, with `selfCommand()` for the program name).
- **F4 (Gap, confirmed).** The banner, the diff and the changed keys never reach the update's log. The stage writes through `s.e.r.w`, a `runWriter`, which writes to the terminal only; the log gets only the reporter's step lines and the error. So "shown above" points to nothing in the log. `publish` handing `publishLayer` `loggedOut(s.e.r.w, s.e.r.repLog)` keeps everything the stage printed in the log beside the terminal, the pattern the other converge steps use. The log sink already carries the run's redaction (`e.redaction()`), and the stage's lines are what the terminal already shows.
- **F5 (Exists).** An agent's session never meets this refusal: the stage applies nothing there (`TestUpdateLayerStageAppliesNothingInAnAgentSession`), and `config publish --executable-changes` refuses an agent (D3455). The remedy names a step the owner takes at their own terminal, which is where an executable change is made.
- **F6 (Exists).** `TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag` already pins the refusal but asserts only that it contains `--executable-changes`, which the wrong sentence also passes. It is tightened, not replaced.
- **F7 (Rule).** `docs/project-layer.md` describes the gate as `config publish`'s and does not say what `update` does with an executable change. One sentence there says it. Its section 8 also says the flag "only gates `fugaro config publish`", which the stage already contradicts; that sentence is corrected too (amended after review).
- **F8 (Gap, found in review).** On an installation whose runs bucket is not `fugaro-runs-<gcp project>` (`setup --runs-bucket`), `config publish` refuses every publish (`projectRecipesNote`, `recipes_resolve.go`), while the layer stage still publishes there (`recordReadURL`). There the named command dead-ends, and an executable change has no door at all. That is true today and T1 does not change it; follow-up issue #5783 closes it (D4363).
- **F9 (Gap, found in review).** `config publish` asks `settingsAccessGate` (admin at project scope where the installation has roles); the layer stage asks nothing of the kind. An operator who is not a project admin can publish a non-executable layer edit through `update` but cannot run the remedy D4360 names. T1 changes neither side. Follow-up issue #5784 decides whether the stage asks the same gate (D4364).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4360 | How does the layer stage's refusal get a flag the owner can use? (F1) | Name the command that has it: `fugaro config publish --executable-changes`, then the footer's rerun of `fugaro update` (F2, F3). Alternative: give `fugaro update` the flag and pass it to the stage, which also needs the agent refusal (D3455), the managed gate's terms (D1015(e)), help, docs and the plugin skills | **As recommended** (2026-12-16): a one-line change, and the flag stays on the one door that owns it |
| D4361 | (resolution) Does the update log keep the banner and diff? (F4) | Yes, through `loggedOut`, as the issue asks | resolution |
| D4362 | (resolution) Does the refusal still stop the update? | Yes, unchanged: the stage fails, the footer names the rerun, and `checkout` (which needs `layer`) waits | resolution |
| D4363 | F8: a non-default runs bucket has no door for an executable layer change | File a follow-up issue; keep this spec to #5779. Alternatives: a T2 here (touches the recipes check, wider than the layer); accept it as a documented limit | **As recommended** (2026-12-16): rare, pre-existing, and kept out of this small fix |
| D4364 | F9: the layer stage publishes without the admin check `config publish` asks | File a follow-up issue; an access-control change gets its own spec. Alternatives: leave it as an open item; accept and document the difference | **As recommended** (2026-12-16) |

## Open tensions and items

1. F8: filed as #5783 (D4363).
2. F9: filed as #5784 (D4364).

## UNVERIFIED

- U1. The issue's run was on 0.42.1 and was not reproduced here; the code read matches it. T1's tests reproduce both halves hermetically.
