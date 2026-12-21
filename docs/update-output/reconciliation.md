# `fugaro update` output: reconciliation

Checked against `origin/main` at `c3250f7a74` on 2026-12-18; round-1 review fixes re-checked at `ef381e1abe`. **Where this file and [spec.md](spec.md) disagree, this
file wins.** Every decision below was answered by the owner on 2026-12-18.

## Modules

The spec bundles three things that ship and are checked apart. The owner approved this map (D4440).

| Id | Owns | Depends on |
| --- | --- | --- |
| `update-bugs` | B1 (false image-build advice), B2 (the project config generation going back) | — |
| `update-speed` | P1 (the runs-in-flight check), P2 (the installation root planned three times) | — |
| `update-screen` | R1–R9: the live lines, the summary, the log, short names, warnings once, quiet nested commands, the line budget | `update-bugs` (B1 removes the advice the summary would otherwise list) |

## Assumptions

- A1. "Stage" covers both the `initflow` stages (`order` in `internal/initflow/stage.go`) and the tail steps after the
  loop (`tailStep` in `internal/cli/init_stages.go`). A person sees no difference between them.
- A2. "Agent session" is what `agentenv.Session` detects. There, `--json` is already on (D3437) and the human lines
  go to stderr. R9 keeps that: the stderr lines take the new shape, and the JSON stays as it is.
- A3. The owner's paste ends at `= Filing resolved issues` and has no closing line, although `Reporter.Summary`
  prints one (`closingLine`). Either the paste was cut or the line went missing (U2). The new summary replaces that
  line either way.
- A4. The line budget (R8) counts what one run writes to the terminal, `--verbose` off, with fakes. A real run adds
  one line per warning and per To do item.

## What the repository already has

| Spec concept | What exists |
| --- | --- |
| A spinner, redraw in place | `internal/report` (CL1): `startSpinner`, `drawRunning`, and a running block for parallel steps (D3475) |
| Colour, off when it should be | termenv (D1355), `report.NewStyle`; off with no terminal, `--no-color`, `NO_COLOR`, `TERM=dumb`, `--ascii`, `--json` |
| Glyphs | `internal/report/style.go`: ✔ done, = unchanged, – skipped, ⚠ warned, ✖ failed, ! left, ○ todo, ↳ waiting |
| A log file | `report.OpenLog`: `<state dir>/fugaro/logs/update-<UTC>-<pid>.log`, 0600, redacted, 14 days / 50 files (D1351, D1352) |
| `--verbose` | the persistent `-v` (D1353): reasons in full, never the Terraform stream (D3438) |
| A closing line | `Reporter.Summary` → `closingLine` → `summaryLine`: one line of counts and the elapsed time |
| What is left for the user | `left_for_you` in `initResult`, the `!` step end (`Step.Left`) |
| Short lines | `report.Short`: cut at 70 runes (`shortMax`) with "…" under `Options.Brief` |
| A census of message length | `TestMessagesAreLaconic` (140 characters), its allowlist only shrinks (`laconicAllowlistMax`) |
| No raw Terraform on screen | `TestNoRawTerraformOnScreen`; `Plan: N to update.` is `tf.Counts`/`tf.Brief`, plain words, not Terraform's own text |

## Findings

### update-screen

- **F1. Exists, partly (R1).** The log already holds every step's full reason. But the lines most commands print
  with `fmt.Fprintf(r.w, …)` go through `runWriter` (`internal/cli/init.go`), which writes to stdout or stderr only and
  **never into the log**. Most of the paste's noise is in those lines. R1's "full detail in the log" needs `runWriter`
  to tee into the reporter's log first.
- **F2. Gap (R1, R6).** The log's path is printed only on a failure or a left-for-you step (`Reporter.appendLogLine`).
  R6 wants it on every run.
- **F3. Exists, contradicts (R2).** Every step leaves a line today, and the no-op mark is `=` (D3474). The owner chose
  that no-op steps leave no line at all (D4441). That retires `=` from the update screen and amends D3474 for
  update. The spinner still names each step while it runs.
- **F4. Wrong (R2: "never a cut-off detail string").** `initflow.StageResult` (`internal/initflow/loop.go`) and the
  stage's `Outcome` (`internal/initflow/stage.go`) carry one text for the step's result, `Detail`, written for the
  log (plus `Repos` lines per repository). The screen shows it cut by `report.Short`, which is where "this
  stage…" comes from. Shortening it better is not enough. A stage needs a second field, a short result written for
  people. Adding `summary` to `StageResult` is additive in `--json` (the "field never changes meaning" rule holds);
  `Detail` keeps its meaning.
- **F5. Gap (R2 groups).** No grouping exists: only `needs` edges and `DisplayName`. A map from each stage and tail
  step to one of six groups is new. The 27 stages and 15 tail steps (`e.tailStep(` in `init_stages.go`) all need a group. A step with no group is a test
  failure, so one added later cannot drop off the summary.
- **F6. Gap (R3).** Image references print whole in `imagesStage` (`internal/cli/init_images.go`: the "history:" lines,
  `show`'s "base: pin", `record`'s `base_images.base = …`) and in `reportCatalogBuilds`
  (`internal/cli/init_images_catalog.go`). There is no helper that shortens them.
- **F7. Gap (R4).** `initRun.warn` (`internal/cli/init.go`) does no dedupe. The Bitbucket-token warnings print three
  times because `retireGitCopies` (`internal/cli/update_retire_copies.go`) runs at each of the three plans of the
  installation root (P2).
- **F8. Gap (R5).** `printProjectHeader` (`internal/cli/project.go`) prints once per config load. Update calls it
  from `init.go`, and loads the config again through `loadInitConfig` and `loadRepoConfig` (both in `init.go`, the
  latter for the checkout stage) and in the nested `image refresh`, hence four headers. The nested refresh prints its own step headings (`"step 2, base:"`,
  `internal/cli/image_refresh.go`) and `"fugaro image refresh of %s is done"`. `printStep` (`update_check.go`)
  prints the plugin's and checkout's `"<name>: done: …"` lines.
- **F9. Gap (R6).** The update has no summary of what happened, by group. `left_for_you` covers steps the user must
  take, but not a restart the plugin asks for (`"restart running Claude Code sessions"` is only in the plugin
  stage's detail) or advice a warning gave earlier in the run.
- **F10. Gap (R7).** The catalog rebuild shows one spinner line for 16 minutes. The spinner already shows the time
  elapsed. What it lacks is n/N and the entry being built.
- **F11. Gap (R8).** No test pins update's whole screen. The partial pins are `TestTailStepsPrintLines`,
  `TestUpdateTailStepWarned`, `TestNoRawTerraformOnScreen`, `TestUpdateConfigWriteIsOneLineAndNoBackupLine`.
- **F12. Gap.** Before the loop starts, update prints lines from five places with no step around them:
  `initRun.pinConfig` ("config pinned", called from `init.go` before the engine exists), the catalog guard,
  `removeUnnamedForgeDefaults`, `jobModelLines`/`jobModelSwitch` (both called from `init_policy_migrate.go`),
  `removeRetiredLocalProfileKeys`. Folding them into a Preflight step would need state in `init.go` and
  `init_stages.go` that three other tasks write. Not needed: under D4448 the info lines among them go to the log
  only, and the warnings stay on screen, once (D4449). The catalog guard's line goes with B1.
- **F13. Rule (R9).** G11 (cli-output-console-graph) says an agent sees the same default view, and D3437 puts an
  agent on `--json`. R9 agrees with both. No change.

### update-bugs

- **F14. Wrong (B1).** The catalog guard (`catalogGuard.copyBehind`, `internal/cli/update_catalog_guard.go`) warns
  `run fugaro image build <entry>` when the entry's build record (`SourceCommit`) is behind its branch.
  The rebuild itself goes through `runCatalogResubmit` (`internal/cli/image_build_catalog_resubmit.go`) and
  `catalogResubmitter.Resubmit` (`internal/cli/catalog_resubmit.go`), the resubmitter the nightly check shares: it builds `rec.SourceCommit` (`internal/cli/image_check_catalog.go`) from the
  definition copy in the runs bucket (and, for a context entry, the staged context), and reads no repository. So the
  rebuild builds **the recorded commit** (the paste's `go@9f94d55`; `catalogBuiltAt` only labels that line). After update,
  the entry is still behind and the advice is still a second command, which breaks the update HARD RULE. The nightly
  check (`internal/cli/image_check_catalog.go`) also builds `rec.SourceCommit`, so nothing ever catches the branch
  up. Answered by D4442 (amended after review): when update rebuilds an entry anyway, it takes a fresh copy of the
  definition and context at the branch head and builds that, through a commit override in the shared resubmitter.
  A fresh copy is what `image build` already takes, through the forge rather than a checkout:
  `writeCatalogDockerfile` (`internal/cli/catalog_copy.go`) reads through `gitprov.Opener` and stages a context
  entry's commit and hash. B1 calls it from update. Two things change with it: `image_build_catalog.go` states that
  "no path under fugaro update writes a definition at all (O1)", which B1 makes untrue, so that comment and its O1
  are amended; and the copy must be composed with the bake plan the current copy carries, or the copy's checkout
  stage drops and every job on the image clones at start. The repositories an entry bakes in stay at their recorded
  commits: the owner's answer covers the entry's own branch. `builds/catalog/` is outside a launcher's write grant,
  so an update that may not write the copy keeps the recorded commit and shows the info line.
  **Security consequence, accepted by the owner:** today only a person's `image build` chooses the commit a catalog
  image is built from; after B1 an update does too, including one an agent runs. The build still passes
  `admitCatalogResubmit` (the project-admin gate, and the managed gate's judgement on a managed project), so it is
  open to whoever may already run a resubmit, not to any agent.
- **F15. Wrong (B2): a real regression, not a reversed diff.** `lineDiff` (`internal/cli/init.go`) prints `+` for
  the new line and `-` for the old one. The write put back the generation pinned at the start (`…244632`) over this
  run's own publish (`…054950`, about 29 hours later as a GCS microsecond timestamp). `recordProjectConfig`
  (`internal/cli/projectcfg_publish.go`) records a publish on the `*localcfg.Config` it is given and in the file.
  `(*initRun).writeConfig` and `(*imagesStage).record` publish through a copy (`next`), as do the other
  `publishSharedConfig` call sites (`init.go`, `init_compute.go`), so the engine's `e.lc` keeps the old generation.
  `writeLocalConfig` (`init.go`) then writes the whole file from a stale copy (`next.Marshal()`) and puts the old
  number back. The next
  publish then merges against an older base. Which writer printed this diff is U1.

### update-speed

- **F16. Gap (P1).** `announceRunsInFlight` (`internal/cli/update_in_flight.go`) runs `readRunsInFlight` one call
  after another: the `agents` registry, then `pauseFigures` (`internal/cli/runs_prstate.go`). That walks every pause
  node, reads a GCS record for each, and for each pause past its time lists the repository's runs and reads each
  task. Nothing runs in parallel, and the GCS reads have no timeout of their own. A project with many old pauses pays
  for each one on every update (U3).
- **F17. Rule (P2).** D3477 allows "once, and once more" for the installation root and declined a stage-order
  refactor. This run planned it three times: `install`, `installCatalogCheck`, and the credentials-service stage each
  render `terraform.tfvars.json` again from a spec an earlier stage moved (`initRun.rootUnchanged`, `installRoot`).
  Answered by D4443: the notice goes to the log now, and one render before the first plan is a separate later task.
  Amended 2026-12-20 (owner): P2b plans the root twice on a version change, not once: the credentials image still
  moves after the policy node (ruling of 2026-11-10); the base pin and the services' URLs move into the first plan.

## Decisions

| # | Question | Recommendation | Answer (2026-12-18) |
| --- | --- | --- | --- |
| D4440 | Split the spec into modules? | Three: `update-bugs`, `update-speed`, `update-screen`, so the fixes can ship as a hotfix | Three modules, as recommended |
| D4441 | What prints live? | Only steps that changed, warned, failed or left something; a no-op step leaves no line; the summary has one line per group and "· N other steps, nothing to change". Retires `=` on the update screen (amends D3474 for update) | As recommended |
| D4442 | B1: what update does with an entry whose branch moved | When update rebuilds the entry anyway (the base changed), it builds the branch head, as `image build` would. When it would not rebuild, the summary shows "go: N commits behind its branch" as info, with no command in it | As recommended. **Amended after review (2026-12-18):** the premise "at no extra cost, as `image build` would" was wrong (F14): the rebuild reuses the nightly resubmitter, which builds the recorded commit from a stored copy. Asked again, the owner chose **"keep, no fence"** (**not the recommendation**, which fenced agent sessions to the managed gate): update takes a fresh copy of the definition and context at the head and builds it, in any session. The info line names the two commits (`go: built at 9f94d55, its branch is at 625e272`), since a count needs a compare call per provider |
| D4443 | P2: the three plans | The re-plan notice and the per-plan counts go to the log only now; rendering the installation root's inputs once, before the first plan, is a separate later task (P2b) | As recommended |
| D4444 | R8's line budget | ≤12 lines for a repeat update with nothing to change, ≤25 for a version change, plus one per warning and per To do item | As recommended. **Amended after review:** the lines the HARD RULE requires while runs are in flight (the count, and one per step that can still reach a run, `update_in_flight.go`) are also outside the budget; the test runs with none in flight. **Confirmed by the owner on 2026-12-18** (O2 closed). **Amended 2026-12-21:** the two rules that fence the summary block (reviewer feedback) are also outside the budget, confirmed by the owner |

## Resolutions

These have one defensible answer each, so they are stated rather than asked.

- **D4445. A short result per stage.** `StageResult` and `Outcome` gain `summary` (a short sentence written for
  people, at most 60 characters) and `todo` (lines for the summary's To do list). The screen shows `summary`; a step
  that sets none shows its name and duration, **never** `Short(Detail)`. Steps whose result matters on a version
  change get a written summary (S3a–S3d), the tail steps included (`tailStep` in `init_stages.go` draws its own line
  and records no `StageResult` today; it gains a summary and To do lines the summary block reads). The rules,
  project, login-unit and image-map-retire stages (`init_rules_stage.go`, `init_project.go`, `update_unit_stage.go`,
  `repo_images_retire.go`) deliberately fall back to their name. `Detail` keeps its meaning
  for the log and `--json`. Additive only, so no format version moves.
- **D4446. Six groups.** Preflight, Infrastructure, Images, Credentials & policy, Repositories, This machine. Each
  stage and tail step names its group in one map in `internal/initflow`; a test fails on a step with none.
- **D4447. The summary block** replaces `closingLine` for update: a header (`fugaro update 0.42.2 → 0.43.0 · <project>
  (<GCP project>) · <elapsed> · <n> runs in flight`), one line per group that did something (glyph, group, its steps'
  summaries joined), one dim line for the rest, a numbered **To do** list, and `Log: <path>`. The To do list is built
  at the end from `left_for_you`, the steps' `needs-you` states and every step's `todo` (the plugin's restart is
  one). Advice an earlier
  line gave counts only if it is still true at the end. A failed run keeps today's "Rerun … to resume at …" line
  (G3) above the summary.
- **D4448. Every line reaches the log.** `runWriter` tees into the reporter's log, and so do the lines `r.notes()`
  and `r.progress()` write; lines written before the reporter opens are held and written to it, through the same
  redaction, when it does. On the update screen an `r.w` line moves to the log only, unless it is a warning, a
  prompt, a CONFIRM line, a left-for-you block or a "stopped at … fix:" line (G1), a line of a step that failed (G8:
  an agent with a read-only home cannot read the log), or one of the in-flight lines the HARD RULE requires.
- **D4449. A warning prints once.** `initRun.warn` keys on the text. A repeat adds to a count shown as `(×3)` when the
  step ends; it still lands in `res.Warnings` (so `--json` and a tail step's "warned" state are unchanged). Every warning on the update screen says what to do, or ends "no action needed".
- **D4450. One project header per process.** `printProjectHeader` prints at most once; a nested command run inside
  update writes its own lines to the log and hands back one result.
- **D4451. Short image names on screen**: `<name> <tag> @<7 hex of the digest>`; the full reference goes to the log.
- **D4452. Catalog progress.** The rebuild's running line shows `n/N <entry>` and the time elapsed.
- **D4453. B2's fix.** A write of the local config never puts back a generation older than the one on disk:
  `publishSharedConfig` records the new generation into the engine's own config as well as the copy it was given,
  and `writeLocalConfig` keeps the newer of the on-disk and in-memory `project_config_generation`. A test publishes, runs a later writer from the stale copy, and reads the newer
  generation back.
- **D4454. P1's fix.** The pause walk reads its records with at most 8 at once, and every GCS read in it takes the
  30-second timeout the RTDB calls already have. The step's line names the count it read when it takes over 10s.

## Open items

- O3. Closed 2026-12-19: the owner asked for D4454's second sentence ("the step's line names the count it read when it
  takes over 10s") to be built; task P1b carries it.
- O2. Closed 2026-12-18: the owner confirmed D4444's amendment.
- O1. The nightly check still builds the recorded commit (F14). D4442 only covers the rebuilds update does. Whether
  the nightly job should follow the branch is a separate decision, not in this spec. It is **not** planned here.

## UNVERIFIED

- U1. Which writer put the old generation back (F15). Candidates: the `next := *lc` sites in `init.go`
  (`writeRepoConfig`), `update_routing_migrate.go`, `init_firebase.go`, `init_new_machine.go`. Settled by B2 (#5934): the
  floor covers every writer, so none is named; the fix (D4453) did not depend on knowing which.
- U2. Whether the owner's run printed a closing line (A3). Settled by the owner's next update, or the log of
  2026-12-18 12:58Z.
- U3. How many pause nodes the owner's project holds (F16). Settled by Check 1411.
- U4. The writer `jobModelLines` uses (F12). Settled in task S6a: if it is not `r.w`, S6a routes it.
- U5. Whether `catalog.Resolve` reads a context entry whole for every provider (F14). Settled by B1a's tests per
  provider fake.
