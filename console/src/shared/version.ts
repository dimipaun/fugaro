// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The version skew handshake (desktop-console plan Task 3.2; design section
// 7.1, D7, and the skew row of section 6.3).
//
// The console is a client of an interface it does not own: every figure it draws
// arrives as a `--json` document from a `fugaro` binary the operator installed,
// and that binary is on the operator's own release train. So the console
// carries **a set of CLI minors whose documents it has read**
// (`SUPPORTED_CLI_MINORS` below is the set itself, and is the one place the
// members are named), reads `fugaro version` at startup, and places what it read
// in these ways (design section 6.3, D7, and the owner's ruling of 2026-10-30):
//
//   * **inside the set, or any plain release above its newest member** -- it
//     proceeds, and draws nothing about versions at all. A CLI newer than this
//     console is the ordinary case of an older console: the CLI's compatibility
//     rule is that its JSON only grows (a field is added, never re-meant; a
//     field whose meaning changes gets a new name), so the decoders ignore a
//     key they do not know and draw what they do. A read that still fails to
//     decode -- a field removed or retyped -- is refused on its own screen with
//     the decoder's sentence (`shared/schema.ts`), not by this handshake;
//   * **below the set and at or above the floor, or a line that is not a plain
//     release number** -- it proceeds in a **reduced mode**: a card naming both
//     versions at the top of the window, and the views whose figures it cannot
//     vouch for are not drawn (`hidesView` below);
//   * **below a hard floor** -- it refuses, because "a dashboard that
//     misreports spend because it read a shape it did not understand is worse
//     than one that says it cannot read it" (D7). `src/main/window.ts` is where
//     that refusal is real: no dashboard window is built at all.
//
// **`fugaro version` has no `--json`, and this is the fact that settles the
// design's UNVERIFIED item 3.** `newVersionCmd` (`internal/cli/root.go`) is
// `cobra.NoArgs` with no `Flags()` at all and prints one plain line -- the
// `Version` variable, i.e. the release tag of a built binary (`0.8.1`, captured
// from a build with `.goreleaser.yaml`'s `-X .../internal/cli.Version=0.8.1`),
// or the literal `dev` for a binary built without those ldflags. So the
// handshake parses the human line, and `version.test.ts` pins that parse
// against that real output -- the same line `src/main/spawn.ts`'s
// `parseVersionLine` already guards for the binary resolver, whose grammar this
// file's parser accepts byte for byte (a test asserts the two doors agree, so a
// cosmetic change to the line cannot break one without breaking the other).
//
// **Two things this file deliberately does not carry.** The raw unparseable line
// never enters the model: a string a binary printed can be anything -- a usage
// message, a stack trace, a token a wrapper echoed -- and a model that carried
// it would put it one writer away from a screen. A line the console cannot
// parse becomes `unreadable` with the console's own sentence and a `null`
// version, and the string is dropped where it was read. And the version strings
// that *do* enter the model are drawn through `sanitizeText`, the same door
// every other string from outside the console goes through (`versionText`
// below), because a version line is a string the CLI chose.
//
// **Why the drawing is here and not in a screen.** The skew state is the
// console's own -- it is a fact about the version comparison, not about any
// document -- and `renderer/screens/spend.ts` says so: "Task 3.2 owns the skew
// state and a screen that invented its own would be two". The reduced mode's
// card at the top of the window and the refusal screen a refused console draws
// instead of a dashboard are the two presentations of that one state, and they
// live beside the comparison that produces it.
//
// This file composes the state's text and hands it to the notice card
// (`shared/notice.ts`), and it is also imported by the **main** process
// (`src/main/window.ts` runs the handshake with it), so it depends on nothing in
// `renderer/`: the card's writer is `shared/`'s own rather than
// `renderer/app.ts`'s, the string a binary chose is sanitized by the
// `versionText` reader above it rather than by `putText`, and the element shape
// it draws into is declared there as the six DOM members a drawing uses rather
// than imported from a screen. All of that is one rule: the renderer depends on
// `shared/`, and `shared/` does not depend on the renderer -- and the consequence
// for a reviewer is that the two together are audited by
// `test/unit/screen-literals.test.ts`, which reads the card's writer for the
// strings it draws and this file for the strings it composes.

import {
  renderNotice,
  type DrawnNotice,
  type NoticeDetail,
  type NoticeSpec,
} from './notice'
import { sanitizeText } from './sanitize'

/**
 * CLI_VERSION_BUILT_AGAINST is the `fugaro` version this console was **built
 * and tested against** (design section 7.1): the newest CLI release whose
 * documents the console's decoders were re-read against. It is `0.13.0`
 * because the console's struct pins (`schema.test.ts`, `spend.test.ts`,
 * `live.test.ts` and `report-dimensions.test.ts`, which read the Go sources by
 * path) pass against the `v0.13.0` tree unchanged, and no file those pins or
 * the console's other decoders read differs between `v0.13.0` and the tree this
 * console is built from. `.goreleaser.yaml` builds `Version` from the tag, so a
 * released binary prints exactly this line.
 *
 * It is a constant rather than an environment lookup on purpose: the console's
 * compatibility claim is a property of *this build* -- the shapes its decoder
 * was written against -- and a value read at runtime would make the claim about
 * the machine instead of about the code. The task that bumps it is the task
 * that re-reads the contract.
 */
export const CLI_VERSION_BUILT_AGAINST = '0.13.0'

/**
 * SUPPORTED_CLI_MINORS is the set of minors whose documents this console has
 * read, stated as minors rather than as versions because that is the
 * granularity of the promise -- the patch levels of a minor are not a
 * compatibility axis (the JSON contract is), and a console that refused `0.8.2`
 * because it was built against `0.8.1` would refuse every patch release.
 *
 * `0.7` and `0.8` are the design's original pair ("the minor it was built
 * against, plus the previous one", design section 7.1); `0.11` is V2.5.1a's
 * addition, the newest minor the launch half was written against (0.11.2 is the
 * first release to carry `--plan-task`); `0.12` and `0.13` were re-read on
 * 2026-10-30: the console's struct pins pass against both release trees, and
 * where `v0.12.1` writes less than `v0.13.0` (`leased_usd`, `compute_usd`, the
 * `digest` stage, the report's `--by mode`) the console already reads the key
 * as optional or the word as one an older CLI does not write. The gap (0.9,
 * 0.10) is honest: those releases are drawn in the reduced mode.
 *
 * **The set is not a ceiling** (the owner's ruling of 2026-10-30): a plain
 * release above its newest member answers `ok` as well (`classifyCliVersion`),
 * because the CLI's documents only grow and the decoders ignore a key they do
 * not know. The set's newest member is therefore the line between "a CLI older
 * than this console", which is reduced, and "a CLI this console reads"; and
 * `version.test.ts` holds that the newest released CLI minor
 * (`docs/release-streams.yaml`) answers `ok`, so a release cannot leave the
 * console behind without a red test.
 *
 * It is deliberately **not** `LAUNCH_CLI_FLOOR`'s minor: the set says which CLI
 * the console draws its full dashboard for, the floor says which CLI one
 * operation may be started on, and they are asked separately (`launchSupported`
 * and `classifyCliVersion`) because a launch needs one read, not a dashboard.
 */
export const SUPPORTED_CLI_MINORS: readonly string[] = Object.freeze(['0.7', '0.8', '0.11', '0.12', '0.13'])

/**
 * LAUNCH_CLI_FLOOR is the oldest CLI the launch operation may be offered to,
 * and it is the design's number: `--plan-task` is the newest flag the launch's
 * argv carries, its release is `internal/cli/recipes_skew.go`'s
 * **`planTaskSince = "0.11.2"`** (a title's `titlesSince` is `0.8.5`, and
 * `--run-id` and `--task-file` are older still), so the operation is offered
 * only to an installation whose CLI is at least that
 * (`docs/desktop-console/spec.md` §5.1 rule 11, "a CLI too old for a flag of
 * the row").
 *
 * It is a **patch-level** floor, and it is deliberately not a member of
 * `SUPPORTED_CLI_MINORS`: that set is minor-granular and reads `0.11` as a
 * whole minor, which puts `0.11.0` and `0.11.1` inside the range and still
 * below this floor. Membership in the range says which CLI the console draws
 * its full dashboard for; this constant says which CLI one operation may be
 * started on, and the two questions are asked separately (`launchSupported` and
 * `classifyCliVersion`).
 *
 * **What the floor does not cover, and why it is not a reason to raise it.** A
 * CLI between this floor and the release that first carries `base_branch` in
 * `config list --json` (the read the launch needs: it runs from the app's own
 * private, empty directory, so the CLI's own merged order would fall back to
 * `main` unseen) still answers that command -- it simply has no `base_branch`
 * key at all. That is a state the operation draws for: `installlist.ts` keeps
 * an **absent** key apart from a key that is present and empty (§6.8: absent is
 * the document's word for "an older CLI"), and `recordedBaseBranch` refuses
 * such an installation with its own sentence, "this CLI does not report base
 * branches", rather than sending its operator to a setting they have already
 * set. Raising the floor to that release instead would refuse every launch on
 * today's CLI for a reason that is not the floor's -- which flag the row may
 * carry -- and would leave the design's own floor unanswered.
 */
export const LAUNCH_CLI_FLOOR = '0.11.2'

/**
 * launchSupported answers whether one version line may be launched with, by
 * comparing it against `LAUNCH_CLI_FLOOR` at the patch level (`meetsCliFloor`,
 * below, which states why the comparison refuses what it refuses).
 *
 * A line below the floor answers `false` however close: `0.11.1` is inside the
 * supported minor `0.11` and carries no `--plan-task`.
 *
 * It is deliberately not a membership test: `0.11` is a member of
 * `SUPPORTED_CLI_MINORS` while `0.11.0` and `0.11.1` are below this floor, and
 * the members `0.7` and `0.8` are below it as well.
 */
export function launchSupported(version: string): boolean {
  return meetsCliFloor(version, LAUNCH_CLI_FLOOR)
}

/**
 * BUDGET_COMPUTE_CLI_FLOOR is the oldest CLI the Spend screen's caps read may
 * ask for a repository's compute dollars, by passing `budget show --compute`.
 *
 * The flag is newer than the operation: `0.13.0` is the release that ships it
 * (`internal/cli/budget.go`'s `newBudgetShowCmd`, and `compute_usd` on each
 * `showRepo`); `v0.12.1` answers the flag with an unknown-flag error.
 *
 * It is a patch-level floor rather than a range membership for the reason
 * `LAUNCH_CLI_FLOOR` is: `0.12.1` passes that floor and is below this one, so
 * the question a caller asks before passing `--compute` is this constant's, and
 * neither `SUPPORTED_CLI_MINORS` nor `classifyCliVersion` answers it.
 *
 * It is asked only where the flag would be passed, and this console has exactly
 * one such place: the Spend screen's caps read. Nothing else asks, because
 * every other caller of `budget show` -- the rail and the Projects screen --
 * would pay for the runs-bucket listing the flag costs and draw none of it.
 */
export const BUDGET_COMPUTE_CLI_FLOOR = '0.13.0'

/**
 * budgetComputeSupported answers whether one version line may be asked for
 * `budget show --compute`, by comparing it against `BUDGET_COMPUTE_CLI_FLOOR`
 * at the patch level.
 *
 * **No caller asks it yet.** The caller is `showBudget({})` in
 * `src/renderer/entry.ts`, so no spawn passes `--compute` until that call is
 * flipped behind this predicate. The caps read is withheld in every
 * compatibility mode that is not `ok` (`REDUCED_VIEW_OPERATIONS.caps`,
 * `src/main/ipc.ts`), and a CLI at this floor now answers `ok`, so flipping the
 * caller is the one step left; the predicate is covered by `version.test.ts`
 * at, below and above the floor so that the run which flips it asks this rule
 * rather than writing its own comparison.
 */
export function budgetComputeSupported(version: string): boolean {
  return meetsReadFloor(version, BUDGET_COMPUTE_CLI_FLOOR)
}

/**
 * RUNS_LIST_PAGE_CLI_FLOOR is the oldest CLI the Coordinator's job list may ask
 * for a page from, by passing `runs ls --limit=N` and `--after=RUN-ID`.
 *
 * Both words are newer than the operation, and **one of them changed meaning**:
 * `0.16.0` is the release that carries #1545, where `--limit` cuts what is
 * *printed* after the sort, and `--after` becomes a cursor on the row's own
 * `run_id`. In the 0.15 line `--after` is an unknown flag the command refuses
 * outright, and `--limit` means "read only the newest N" -- so its document's
 * `totals` are the page's and not the window's, and a screen that drew them
 * under "the window holds" would draw the page's count as the window's. That is
 * the one wrong number this section could draw, which is why the floor is asked
 * before either word goes out rather than after a refusal comes back.
 *
 * It is a patch-level floor rather than a range membership for the reason the
 * two above are: `0.15.2` is inside a minor this console reads and is below this
 * one, so `SUPPORTED_CLI_MINORS` and `classifyCliVersion` cannot answer it.
 */
export const RUNS_LIST_PAGE_CLI_FLOOR = '0.16.0'

/**
 * runsListPageSupported answers whether one version line may be asked for a page
 * of the run list, by comparing it against `RUNS_LIST_PAGE_CLI_FLOOR` at the
 * patch level. The caller is `showCoordinator`'s job list in
 * `src/renderer/entry.ts`: below the floor the section draws the console's own
 * sentence naming the version it needs and spawns nothing, because a `--after`
 * the CLI refuses is a read whose failure the operator cannot act on and a
 * `--limit` whose `totals` are the page's is a figure this screen must not draw.
 */
export function runsListPageSupported(version: string): boolean {
  return meetsReadFloor(version, RUNS_LIST_PAGE_CLI_FLOOR)
}

/**
 * RUNS_LIST_OLDER_CLI_FLOOR is the release that first carries the run index the
 * `--after` cursor reads (the indexed-reads spec's IR1), and it is **not**
 * `RUNS_LIST_PAGE_CLI_FLOOR` above: the two words and the cursor are 0.16.0's,
 * but a 0.16.0 CLI pages the window it was given.
 *
 * **That is the whole reason this floor exists.** `runs ls --since 24h --after
 * <run id>` below the floor is answered from the window's own rows, so a page
 * asked past the oldest run on screen has nothing after it to hand back: the
 * read comes back empty -- or, for the first release carrying the cursor,
 * refused -- and the Live list's "Load older" would be a control that can only
 * say there is no older history on an installation that has years of it. At or
 * above the floor the cursor is a position in the index, which is what makes a
 * page past the window a page at all.
 *
 * **No release carries the index yet, so the constant is `null`**: the same
 * state `PLAN_STATUS_NO_MERGES_CLI_FLOOR` is in, and its rules -- a floor is a
 * claim about a release that exists, a guessed version is a control drawn on a
 * promise, and the release that ships the index sets this constant to its own
 * version in a one-line pull request, a release step rather than a task of the
 * plan.
 */
export const RUNS_LIST_OLDER_CLI_FLOOR: string | null = null

/**
 * runsListOlderSupported answers whether one version line may be asked for a
 * page of the run list **past the window it was given**, by comparing the line
 * against `RUNS_LIST_OLDER_CLI_FLOOR` at the patch level.
 *
 * **Its caller is the Live list's "Load older"** (`src/renderer/entry.ts`, the
 * plan's IR7): below the floor the control is not drawn at all, because an
 * `--after` the CLI cannot answer past its window is a press whose answer is a
 * refusal and a section that says "no older runs" about a history that is there.
 * The Live list itself is drawn either way -- the window is the day's runs, and
 * that read has no floor.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * release will take can be tested (the shape `planStatusNoMergesSupported` has):
 * with the constant unset every version is refused, which is the state this
 * console is in until a release carries the index (`version.test.ts` drives
 * both).
 */
export function runsListOlderSupported(
  version: string,
  floor: string | null = RUNS_LIST_OLDER_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsReadFloor(version, floor)
}

/**
 * RUNS_SUMMARY_CLI_FLOOR is the oldest CLI that has the jobs-free totals read at
 * all, `runs summary --json` (contract §6.17).
 *
 * **It is not a flag's floor, it is the command's.** `runs summary` landed after
 * v0.15.0, so a 0.15.x CLI has no such verb and answers `unknown command "summary"`
 * -- a failure the operator can do nothing about and one a screen would draw as a
 * broken project. The floor is therefore asked before the read is offered at all,
 * the way each of the three floors above it is asked before what it gates goes
 * out -- a launch for `LAUNCH_CLI_FLOOR`, a flag for the other two -- and a
 * console below it draws the section as unavailable with the version it needs
 * rather than spawning a child that cannot answer.
 *
 * It is a patch-level floor rather than a range membership for the reason the
 * three floors above it are: `0.15.2` is inside a minor this console reads and
 * is below this one, so `SUPPORTED_CLI_MINORS` and `classifyCliVersion` cannot
 * answer it.
 */
export const RUNS_SUMMARY_CLI_FLOOR = '0.16.0'

/**
 * runsSummarySupported answers whether one version line may be asked for the
 * jobs-free totals read, by comparing it against `RUNS_SUMMARY_CLI_FLOOR` at the
 * patch level.
 *
 * **Its caller is the Coordinator's fleet strip.** `showCoordinator` in
 * `src/renderer/entry.ts` asks it before the window's read goes out, below the
 * floor the strip draws the console's own sentence naming the version it needs
 * and spawns nothing -- the same shape `runsListPageSupported`'s job list has
 * one panel lower. It is asked once per visit, with the tab's other gates, so no
 * `runs summary` this console makes is made against a CLI that cannot answer it.
 */
export function runsSummarySupported(version: string): boolean {
  return meetsReadFloor(version, RUNS_SUMMARY_CLI_FLOOR)
}

/**
 * MODELS_LIST_CLI_FLOOR is the oldest CLI that has the models read at all,
 * `models ls --json` (contract §6.18).
 *
 * **It is the command's floor and not a flag's**, exactly as
 * `RUNS_SUMMARY_CLI_FLOOR` above is: `models ls` landed after v0.15.0 (#1553),
 * so a 0.15.x CLI has no such word at all and answers `unknown command "ls"`
 * for it -- a failure the operator can do nothing about and one a screen would
 * draw as a broken project. The floor is therefore asked before the read is
 * offered, and a console below it draws the section as unavailable with the
 * version it needs rather than spawning a child that cannot answer.
 *
 * It is a patch-level floor rather than a range membership for the reason the
 * four floors above it are: `0.15.2` is inside a minor this console reads and
 * is below this one, so `SUPPORTED_CLI_MINORS` and `classifyCliVersion` cannot
 * answer it.
 */
export const MODELS_LIST_CLI_FLOOR = '0.16.0'

/**
 * modelsListSupported answers whether one version line may be asked for the
 * project's models read, by comparing it against `MODELS_LIST_CLI_FLOOR` at the
 * patch level.
 *
 * **Its caller is the Project tab's models panel.** `showProjects` in
 * `src/renderer/entry.ts` asks it before the panel's read goes out, below the
 * floor the panel draws the console's own sentence naming the version it needs
 * and spawns nothing -- the same shape `runsSummarySupported`'s fleet strip has
 * one tab over. It is asked once per visit, with the tab's other gates, so no
 * `models ls` this console makes is made against a CLI that cannot answer it.
 */
export function modelsListSupported(version: string): boolean {
  return meetsReadFloor(version, MODELS_LIST_CLI_FLOOR)
}

/**
 * SEATS_CLI_FLOOR is the oldest CLI that has the seat estimate at all,
 * `fugaro seats --json` (the subscriptions plan's S4.1 read and S4.2 panel,
 * D439).
 *
 * **It is the command's floor and not a flag's**, exactly as
 * `MODELS_LIST_CLI_FLOOR` above is: `fugaro seats` landed in v0.21.0
 * (`docs/releases/v0.21.0.md`), so a CLI older than that has no such word at all
 * and answers `unknown command "seats"` for it -- a failure the operator can do
 * nothing about and one the Project tab would draw as a broken estimate. The
 * floor is therefore asked before the read is offered, and a console below it
 * draws the panel as unavailable with the version it needs rather than spawning
 * a child that cannot answer.
 *
 * It is a patch-level floor rather than a range membership for the reason the
 * five floors above it are: every line above `SUPPORTED_CLI_MINORS`' newest
 * member is `ok` -- `0.20.9` is read as a CLI this console may ask, and it is
 * below this floor -- so `classifyCliVersion` cannot answer it.
 */
export const SEATS_CLI_FLOOR = '0.21.0'

/**
 * seatsSupported answers whether one version line may be asked for the Project
 * tab's seat estimate, by comparing it against `SEATS_CLI_FLOOR` at the patch
 * level.
 *
 * **Its caller is the Project tab's seats panel.** `showProjects` in
 * `src/renderer/entry.ts` asks it before the panel's read goes out, below the
 * floor the panel draws the console's own sentence naming the version it needs
 * and spawns nothing -- the shape `modelsListSupported`'s panel has beside it. It
 * is asked once per visit, with the tab's other gates, so no `seats` this console
 * makes is made against a CLI that cannot answer it.
 */
export function seatsSupported(version: string): boolean {
  return meetsReadFloor(version, SEATS_CLI_FLOOR)
}

/**
 * LICENCE_KEY_CLI_FLOOR is the oldest CLI that **takes the licence key back out
 * of its own environment** -- the step that keeps the key from the programs the
 * CLI itself starts (`ee/licence/store.go`'s `TakeEnvironmentKey`, which
 * `licence.Open` calls; `docs/licensing/licence-key.md`, "Storage and hand-off
 * (F41)").
 *
 * **No release carries that step yet, so the constant is `null` and this console
 * hands a key to no child at all.** The registration point that calls the
 * removal is the feature's own task's (`ee/register`'s package comment says so),
 * and a floor is a claim about a release that exists: a version this console
 * guessed at would be a key handed to a CLI that does not remove it, and a key
 * in that CLI's environment is a key **every program it starts** inherits -- git,
 * the tools `doctor` resolves with `LookPath`, `gcloud`, and `claude -p` in a run
 * (`src/main/spawn.ts`'s `LICENCE_KEY_VAR` states the leak). Unset is therefore
 * the safe direction and the only honest one: nothing is handed over until a
 * release can take it back.
 *
 * It is a floor and not a switch, so the release that lands the removal names
 * itself here and every older CLI keeps getting nothing -- the same patch-level
 * comparison the six floors above use.
 *
 * **`spawn.test.ts` holds this constant and `PRODUCTION_KEYRING` together**: a
 * console that can keep a key while no CLI can take it back is the leak, so a
 * test fails until the two move in the same change.
 */
export const LICENCE_KEY_CLI_FLOOR: string | null = null

/**
 * MODELS_ADD_CLI_FLOOR is the oldest CLI whose `models add` takes **`--no-apply`**
 * -- the word that says *write this and run none of its follow-up steps*
 * (D1565), which is the word the console's own write passes -- **and** whose
 * `--dry-run --json` prints the plan document the confirmation window draws
 * (`schemas/models-add-plan.schema.json`, MD1). It is the release the whole
 * models write waits for: below it, `fugaro models add` either has no
 * `--no-apply` (so the write would run its follow-up steps behind the operator's
 * back) or no document for the window to show.
 *
 * **It is `null` until that release exists**, which is this console's state
 * today: the row is inert rather than absent -- it is on the surface, its argv
 * is built and refused like every other row's, and `modelsAddSupported` answers
 * false for every version, so the screen shows the command's Copy-command
 * instead of the action (R9's floor, and the shape every AL row has). The task
 * that ships MD1's release sets this string in the same change, and no other
 * change may.
 */
export const MODELS_ADD_CLI_FLOOR: string | null = null

/**
 * modelsAddSupported answers whether one version line may be shown the models
 * write's action at all, by comparing it against `MODELS_ADD_CLI_FLOOR` at the
 * patch level.
 *
 * **Its caller is the renderer's**, through the compatibility facts the main
 * process already publishes: a version below the floor is a CLI whose
 * `models add` cannot be driven the way the row drives it, so the Manage view
 * shows the Copy-command and no button. The main-process half of the same fact
 * is `src/main/modelsadd.ts`'s own `refuseBelowFloor`, which refuses a plan
 * from a renderer that asked anyway -- the two read one constant, so a screen
 * and the process behind it cannot disagree.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * release will take can be tested: with the constant unset, every version is
 * refused, which is the state this console is in until MD1's release lands
 * (`version.test.ts` drives both).
 */
export function modelsAddSupported(
  version: string,
  floor: string | null = MODELS_ADD_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsCliFloor(version, floor)
}

/**
 * IMAGE_ADD_CLI_FLOOR is the oldest CLI whose `image add` takes **`--no-apply`**
 * -- the word that says *write this and run none of its follow-up steps*
 * (D1565), which is the word the console's own write passes -- **and** whose
 * `--dry-run --json` prints the plan document the confirmation window draws
 * (`schemas/image-add-plan.schema.json`, MD2). It is the release the whole image
 * write waits for: below it, `fugaro image add` either has no `--no-apply` (so
 * the write would **build an image and redeploy a repository** behind the
 * operator's back, which is the one step of this surface that bills by itself) or
 * no document for the window to show.
 *
 * **It is `null` until that release exists**, which is this console's state
 * today: the row is inert rather than absent -- it is on the surface, its argv is
 * built and refused like every other row's, and `imageAddSupported` answers false
 * for every version, so the screen shows the command's Copy-command instead of
 * the action (R9's floor, and the shape every AL row has). The task that ships
 * MD2's release sets this string in the same change, and no other change may.
 */
export const IMAGE_ADD_CLI_FLOOR: string | null = null

/**
 * imageAddSupported answers whether one version line may be shown the image
 * write's action at all, by comparing it against `IMAGE_ADD_CLI_FLOOR` at the
 * patch level.
 *
 * **Its caller is the renderer's**, through the compatibility facts the main
 * process already publishes: a version below the floor is a CLI whose
 * `image add` cannot be driven the way the row drives it, so the Manage view
 * shows the Copy-command and no button. The main-process half of the same fact is
 * `src/main/imageadd.ts`'s own `refuseBelowFloor`, which refuses a plan from a
 * renderer that asked anyway -- the two read one constant, so a screen and the
 * process behind it cannot disagree.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * release will take can be tested: with the constant unset, every version is
 * refused, which is the state this console is in until MD2's release lands
 * (`version.test.ts` drives both).
 */
export function imageAddSupported(
  version: string,
  floor: string | null = IMAGE_ADD_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsCliFloor(version, floor)
}

/**
 * licenceKeySupported answers whether one version line may be handed the
 * installation's licence key, by comparing it against `LICENCE_KEY_CLI_FLOOR`.
 *
 * **Its callers are the two places the key reaches a plan** -- `CliSource`'s
 * `#plan` (`src/source/cli.ts`) and the launch's own context
 * (`src/main/launch.ts`) -- and they ask it before the store is read, so a CLI
 * that would pass the key on is handed nothing rather than handed one and
 * trusted.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * release will take can be tested: with the constant unset, every version is
 * refused, which is the state this console is in until a release carries the
 * removal (`version.test.ts` drives both).
 */
export function licenceKeySupported(
  version: string,
  floor: string | null = LICENCE_KEY_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsCliFloor(version, floor)
}

/**
 * NO_APPLY_CLI_FLOOR is the oldest CLI whose `settings set` and `settings unset`
 * register **`--no-apply`** -- the word that says *save this and run none of its
 * follow-up steps* (the composite-commands plan's D1565, D1572). The console's
 * settings write passes it as the second phase word, so that the change it wrote
 * is the local half and what it owes is read back from `apply.pending` rather
 * than run behind the settings window.
 *
 * **0.26.0 is the first release that carries the flag**: `settings set` and
 * `settings unset` register it with the composite-commands plan's AP5 and AP6,
 * and every older CLI answers it with `unknown flag: --no-apply` and fails the
 * whole write. The console therefore asks the resolved binary's own version
 * (`noApplySupported`) and passes the word only at or above this floor; an older
 * CLI is spawned without it, which is the behaviour of every release before.
 *
 * It is a floor and not a switch, so every older CLI keeps getting no word --
 * the same patch-level comparison the seven floors above use, and the fourth
 * constant beside them that is unset while nothing can answer it
 * (`LICENCE_KEY_CLI_FLOOR`). `docs_desktop_console_test.go`'s own pin holds the
 * two halves together: a command of this tree that registers `--no-apply` fails
 * that test until this constant names the release, and the gate that reads it
 * has to stay.
 */
export const NO_APPLY_CLI_FLOOR: string | null = '0.26.0'

/**
 * noApplySupported answers whether one version line may be handed `--no-apply`,
 * by comparing it against `NO_APPLY_CLI_FLOOR` at the patch level.
 *
 * **Its caller is `CliSource`'s `#plan`** (`src/source/cli.ts`), the one place
 * every settings edit's argv is built -- the dry run's plan and the write's
 * alike, so the argv the window draws and the argv the child is started with
 * are decided by the same answer. It asks the resolved binary's own version
 * line, and `argvFor` emits the word only for a plan that carries the answer
 * (`SETTINGS_EDIT_PHASE_WORDS`), so nothing a renderer sends can turn it on.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * release will take can be tested: with the constant unset, every version is
 * refused (`version.test.ts` drives both).
 */
export function noApplySupported(
  version: string,
  floor: string | null = NO_APPLY_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsCliFloor(version, floor)
}

/**
 * WHOAMI_CLI_FLOOR is the oldest CLI that has **`user ls --me --json`**, the
 * caller's own role (WH1 of the console-improvements plan; D2907). It is the
 * read role gating is built on: `renderer/gating.ts` asks it once at startup so
 * a control the caller's role cannot use is drawn disabled with the role it
 * needs, rather than refused after the click.
 *
 * **No release carries the flag yet, so the constant is `null` and this console
 * asks no CLI for its role at all.** `user ls --me` is on `main` and in no tag;
 * a floor is a claim about a release that exists, and a version this console
 * guessed at would be a `--me` handed to a CLI that answers `unknown flag:
 * --me` and fails the whole read. Unset is the safe direction and the only
 * honest one: with no answer, `can` allows every action, every write control
 * keeps the sentence it has always drawn, and the CLI's own refusal is what the
 * operator reads after the click (`gating.ts`, D2907's "no answer" case).
 *
 * It is a floor and not a switch, so the release that ships `--me` names itself
 * here and every older CLI keeps being asked nothing -- the same patch-level
 * comparison the eight floors above use. The allow-list row `whoami` (AL of the
 * same plan) names the same release, and this constant is what the renderer
 * reads before that row is ever reached.
 */
export const WHOAMI_CLI_FLOOR: string | null = null

/**
 * whoamiSupported answers whether one version line may be asked for the
 * caller's own role, by comparing it against `WHOAMI_CLI_FLOOR` at the patch
 * level.
 *
 * **Its caller is `readGate`** (`src/renderer/gating.ts`), the one place the
 * role read is planned, and it asks the version the startup handshake already
 * read rather than spawning a probe of its own -- so the read is one child at
 * most, and only for a CLI whose own row can answer it.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * release will take can be tested: with the constant unset, every version is
 * refused (`gating.test.ts` drives both).
 */
export function whoamiSupported(
  version: string,
  floor: string | null = WHOAMI_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsReadFloor(version, floor)
}

/**
 * meetsCliFloor is the patch-level comparison the **write and licence** floors
 * are asked by, so a rule learned on one of them cannot be missing from the
 * others. The read-only floors ask `meetsReadFloor` instead (D3714, below), and
 * the two share `atOrAboveFloor` so they cannot drift. It is exported for the
 * readers of the desktop-console improvements plan's six new operations
 * (`src/source/new-reads.ts`), whose one floor constant per read arrives with
 * the rows themselves: the table asks this comparison directly until then,
 * rather than carrying a second copy of it.
 *
 * The order of the tests is the rule, and each refusal is on the safe side of a
 * spend. An unreadable line, a `dev` build and a prerelease are all `false`: the
 * first two cannot be placed at all, and `parseCliVersion` deliberately does not
 * compare a prerelease tail (`0.11.2-rc.1` is read as `0.11.2`), so accepting
 * one here would act on a release that has not happened. A line at or above the
 * floor -- including a build-metadata tail, which is the same release -- answers
 * `true`, and a line below it answers `false` however close.
 */
export function meetsCliFloor(version: string, floorLine: string): boolean {
  const parsed = parseCliVersion(version)
  const floor = parseCliVersion(floorLine)
  if (!parsed.ok || parsed.version.kind !== 'release') return false
  if (!floor.ok || floor.version.kind !== 'release') return false
  const [core = ''] = parsed.version.raw.replace(/^v/, '').split('+')
  if (core.includes('-')) return false
  return atOrAboveFloor(parsed.version, floor.version)
}

/** atOrAboveFloor is the patch-level comparison `meetsCliFloor` and
 * `meetsReadFloor` share, so the two cannot drift: major first, then minor, then
 * patch, each a strict `>` until the last one, which includes the floor. */
function atOrAboveFloor(
  version: { readonly major: number; readonly minor: number; readonly patch: number },
  floor: { readonly major: number; readonly minor: number; readonly patch: number },
): boolean {
  if (version.major !== floor.major) return version.major > floor.major
  if (version.minor !== floor.minor) return version.minor > floor.minor
  return version.patch >= floor.patch
}

/**
 * READ_FLOOR_WARNING is the one line a **read floor** emits when it admits a
 * version it cannot place (`dev`, or a line the console could not read). It
 * names no version, because there is none to name, and it is the console's own
 * sentence: the CLI printed `dev` or something the console dropped.
 */
export const READ_FLOOR_WARNING =
  'fugaro: this version cannot be placed (dev or unreadable), so the read-only floors are admitted'

/** warnedReadFloor is the once-per-session latch behind READ_FLOOR_WARNING: the
 * first read floor to meet an unplaceable version warns, and every later one is
 * silent, so a dashboard that reads four floors does not print four lines. */
let warnedReadFloor = false

/** warnReadFloorOnce emits READ_FLOOR_WARNING at most once per session. */
function warnReadFloorOnce(): void {
  if (warnedReadFloor) return
  warnedReadFloor = true
  console.warn(READ_FLOOR_WARNING)
}

/**
 * meetsReadFloor is `meetsCliFloor`'s counterpart for the **read-only** floors
 * (D3714 as amended): a read may be offered a version `meetsCliFloor` refuses to
 * place, because a read that goes wrong is a screen saying so while a write or a
 * spend that goes wrong cannot be taken back. It is the whole of the admission,
 * so `meetsCliFloor` and its write and licence callers stay exactly as they are.
 *
 * Three answers, and the first two are the admission. A prerelease or a
 * git-describe line (`0.34.0-rc.1`, `v0.33.1-12-gabc`) is admitted when the
 * **core it carries** meets the floor: `parseCliVersion` already reads that core
 * (`0.34.0` and `0.33.1` above), and a build nobody has released is close enough
 * for a read the operator can act on. A `dev` build or a line the console cannot
 * read at all is admitted with `READ_FLOOR_WARNING`, once per session -- the
 * "Unknown is not older" rule (CLAUDE.md), which says an unplaced version is
 * carried on with a warning and never refused. A line whose core is below the
 * floor is still refused, however close: the admission is about placement, not
 * about age.
 */
export function meetsReadFloor(version: string, floorLine: string): boolean {
  const parsed = parseCliVersion(version)
  const floor = parseCliVersion(floorLine)
  if (!floor.ok || floor.version.kind !== 'release') return false
  if (!parsed.ok || parsed.version.kind === 'dev') {
    warnReadFloorOnce()
    return true
  }
  return atOrAboveFloor(parsed.version, floor.version)
}

/**
 * CLI_HARD_FLOOR_VERSION is the version below which the console refuses (D7).
 * It is one minor below the oldest supported one, which is the smallest floor
 * the design's table can have: everything inside `SUPPORTED_CLI_MINORS` (and
 * every plain release above it) is supported, everything between the floor and
 * the set that is not a member is the degraded band, and everything below the
 * floor is the refusal. `version.test.ts` holds that
 * relationship -- a floor that drifted into the range, or a range that grew
 * past the floor, fails a named test.
 */
export const CLI_HARD_FLOOR_VERSION = '0.6.0'

/**
 * RUNS_STREAM_CLI_FLOOR, SPEND_STREAM_CLI_FLOOR and BUDGET_STREAM_CLI_FLOOR are
 * the oldest CLIs that carry `runs ls --stream`, `report --stream` and
 * `budget show --stream`: the three live reads of the console improvements plan
 * (RS1, RS3, RS4, D2906's widening).
 *
 * **No release carries these flags yet, so each is `null`** and the console
 * spawns none of the three today (the idiom `LICENCE_KEY_CLI_FLOOR`,
 * `NO_APPLY_CLI_FLOOR` and `WHOAMI_CLI_FLOOR` follow). A floor is a claim about
 * a release that exists, and a version this file guessed at would be a
 * `--stream` handed to a CLI that answers `unknown flag: --stream` and fails the
 * whole read. Unset is the safe direction and the only honest one.
 *
 * They are **one constant per read and not one for the set**, because the three
 * flags arrive with three different CLI tasks (RS1 in `internal/cli`, RS3 in
 * `ee/report`, RS4 in `budget`) and a release may carry one without the others.
 * The release that ships them sets each to its own version in a one-line pull
 * request -- a release step and not a task of the plan.
 */
export const RUNS_STREAM_CLI_FLOOR: string | null = null
export const SPEND_STREAM_CLI_FLOOR: string | null = null
export const BUDGET_STREAM_CLI_FLOOR: string | null = null

/**
 * SETUP_CLI_FLOOR is the oldest CLI that carries `setup --answers-file` and
 * `setup --events` (ST1/ST2, D2904): the two words the first-run wizard's plan
 * and apply are built from. It is one constant for both rows because they are
 * one release and one command -- `setup --plan-only` and `setup` are the same
 * binary's two argvs -- and no CLI answers either word before it.
 *
 * `null` until that release names itself, which is where the wizard stands
 * today: the two rows exist in the allow-list and the handler behind each
 * refuses in the wizard's own words (`SETUP_FLOOR_UNSET`), so no child is
 * spawned for either.
 */
export const SETUP_CLI_FLOOR: string | null = null

/**
 * SETUP_BUDGET_CLI_FLOOR is the oldest CLI that **accepts a lone `budget` in the
 * answers file** the first-run wizard writes: the monthly budget alert the
 * wizard's own question answers (D2210), which `setupAnswerQuestions`
 * (`internal/cli/setup_answers.go`) reads as an optional member of 1 to
 * 10,000,000, and which the console sends **without `budget_currency`** (D2211
 * leaves the currency to the CLI's USD default).
 *
 * **`0.29.0` is the release that carries that**, and the member alone is not
 * enough to be sent: `budget` has been in the file since 0.28.0
 * (`setup_answers.go:82` at `v0.28.0`, and still at `v0.28.2`), and no release
 * refuses it by name. What 0.28.x does with it is stop: nothing writes the
 * currency the document left out, so the amount reaches the run's own trio rule
 * (`init.go`'s `check`, "a budget needs --budget (more than 0) and
 * --budget-currency together") and the whole setup -- the plan the wizard holds
 * as much as the apply -- ends there. 0.29.0 is the first release whose reading
 * writes the member the document left out back with the default it was checked
 * against (`setup_answers.go:206`), which is what makes an amount on its own an
 * answer. So this floor is about a **half-answered pair**, not about a member an
 * older CLI cannot decode: dropping it to the release that first carried
 * `budget` would refuse every 0.28.x setup this console would otherwise plan.
 *
 * Below the floor the console asks the question and sends nothing, and the
 * CLI's own default records the amount -- which is what the field says it will
 * do. The release that first carries a **retyped or removed** member would be a
 * new constant, not a moved one: this one answers for the amount without its
 * currency only.
 */
export const SETUP_BUDGET_CLI_FLOOR: string | null = '0.29.0'

/**
 * setupBudgetSupported answers whether one version line may be sent the
 * wizard's `budget` answer, by comparing the line against
 * `SETUP_BUDGET_CLI_FLOOR` at the patch level.
 *
 * **Its caller is the wizard's own plan** (`src/main/wizardrun.ts`,
 * `createSetupWizard`): the answers are gated **before** they are serialised,
 * so the bytes the child reads, the bytes the digest is taken of and the
 * answers the confirmation window shows are one document -- a `budget` a CLI
 * below the floor would stop on is dropped from all three rather than from the
 * wire alone.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * later release takes can be tested; a `null` floor refuses every version, the
 * idiom `licenceKeySupported` and `noApplySupported` follow.
 */
export function setupBudgetSupported(
  version: string,
  floor: string | null = SETUP_BUDGET_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsCliFloor(version, floor)
}

/**
 * IMAGE_CATALOG_CLI_FLOOR and RECIPES_CLI_FLOOR are the oldest CLIs that carry
 * `image ls --json` and `recipes ls --json`: the Code tab's two reads (the
 * console improvements plan's AL).
 *
 * **Both are `null` for the same reason the three feeds above are**: the two
 * commands are on this tree (`internal/cli/image_catalog.go`,
 * `internal/cli/recipes.go`) and **no release carries them yet**, so a floor
 * naming a version would hand a flag to a CLI that answers `unknown flag:
 * --json` and fails the whole read. The plan states the rule for exactly this
 * shape of row -- a floor constant set before the CLI release carries the flag
 * is a `null` until it does -- and a release sets each to its own version in a
 * one-line pull request, which is a release step and not a task of the plan.
 */
export const IMAGE_CATALOG_CLI_FLOOR: string | null = null
export const RECIPES_CLI_FLOOR: string | null = null

/**
 * ORCHESTRATOR_MAP_CLI_FLOOR is the oldest CLI that carries **`orchestrator map
 * --json`** -- the one document the Coordinator tab draws: the project's active
 * orchestrators, the connections between them and the coordinator's own
 * heartbeat (the console-fixes plan's CG7a; D3221, and the contract
 * `docs/console-fixes/contract-orchestrators.md` for the shape).
 *
 * **`0.29.0` is the release that wires the command in**, and that is why the
 * floor is not the release that first carried its file. The command is
 * registered from `ee/` (`ee/orchestrator/cli/map.go`), the way `ee/graph/cli`
 * registers `graph`, so only a build with the `ee` tag has it: the file has been
 * in the tree since `v0.28.0` (#3584), but a command that is present and not
 * registered is one no binary answers, and the registration that makes
 * `fugaro orchestrator map` a command at all is `0.29.0`'s (#3923). A CLI below
 * the floor answers `unknown command` for the read, so the tab names the CLI it
 * needs rather than handing a child a command that does not exist.
 *
 * **It is one floor for two facts, deliberately** (F40). The first is the read
 * above. The second is the graph scope grammar's **named orchestrator id**:
 * `src/main/ipc.ts`'s `GRAPH_SCOPE_RE` admits
 * `orchestrator:<project>~<name>`, C-ORCH's own id rule -- the one the CLI's
 * `graph.ParseScope` reads (the plan's CG8) -- and `MAX_GRAPH_SCOPE_LENGTH` is
 * the longest id that rule admits. Both sit behind this floor, because a console
 * that admitted a named scope would spawn a child an older CLI refuses; and the
 * two are one release's, since the release that first carries `orchestrator map
 * --json` is the one that first names an orchestrator with a `~` at all.
 *
 * It is a floor and not a switch, so every older CLI keeps being answered what
 * it can read -- the same patch-level comparison the floors above use.
 */
export const ORCHESTRATOR_MAP_CLI_FLOOR: string | null = '0.29.0'

/**
 * orchestratorMapSupported answers whether one version line may be asked for
 * `orchestrator map --json` -- and, with it, whether it may be handed a **named
 * orchestrator scope** -- by comparing the line against
 * `ORCHESTRATOR_MAP_CLI_FLOOR` at the patch level.
 *
 * **Its callers are the two places a named orchestrator enters this console.**
 * The Coordinator tab (`src/renderer/entry.ts`, the plan's CG7b) asks it before
 * the map read, and names the CLI it needs when the answer is no rather than
 * spawning a child that cannot answer. `CliSource`'s bound-source scope guard
 * (`src/source/cli.ts`) asks it for a scope whose id carries C-ORCH's separator,
 * and refuses that scope with `NO_NAMED_SCOPE` below the floor -- before a
 * binary is probed and before any word of an argv is built -- so F40's widening
 * is behind the floor rather than merely beside it. The map read itself is
 * refused at the source with `orchestratorMapFloorRefusal`, `CliSource`'s
 * `orchestratorMap` handler asking this floor before `resolve`; a binary at or
 * above the floor that refuses the read's own argv (`unknown flag: --json`) is
 * refused with `NO_ORCHESTRATOR_MAP_BUILD` instead, because that build carries
 * no `ee`.
 *
 * `floor` is the constant by default and an argument only so that the branch a
 * later release takes can be tested: a `null` floor refuses every version,
 * which is the shape `setupBudgetSupported` has (`version.test.ts` drives both).
 */
export function orchestratorMapSupported(
  version: string,
  floor: string | null = ORCHESTRATOR_MAP_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsReadFloor(version, floor)
}

/**
 * PLAN_STATUS_NO_MERGES_CLI_FLOOR is the release that first carries `plan
 * status --no-merges` (D3217 as amended, the indexed-reads spec): the flag the
 * Graph's first paint passes so the canvas is drawn without waiting for the
 * merge lookups. Below the floor the read is the single `plan status --json
 * --all` it has always been -- the node set is the same either way, and only the
 * merge state of a task whose run recorded a ready pull request differs -- so an
 * installation on an older CLI gets today's drawing rather than a child that
 * answers `unknown flag: --no-merges`.
 *
 * **`v0.28.0` carries the flag** (`internal/cli/plan_status.go`, `git tag
 * --contains`), so the constant names it: an installation at or above that
 * release gets the flag on its first paint, and one below it keeps the single
 * read. `floors-release.mjs` reads this constant and the table beside it, and
 * names any other floor still `null` whose registration is in the tree -- the
 * release cut lists those, nothing more (CF2, D3539).
 */
export const PLAN_STATUS_NO_MERGES_CLI_FLOOR: string | null = '0.28.0'

/**
 * planStatusNoMergesSupported answers whether one version line may be asked for
 * `plan status --json --all --no-merges`, by comparing the line against
 * `PLAN_STATUS_NO_MERGES_CLI_FLOOR` at the patch level.
 *
 * **Its callers are the two places the flag could reach a child.** The Graph tab
 * (`src/renderer/entry.ts`, the plan's IR4) asks it before the canvas read and
 * passes the flag only when the answer is yes; `CliSource`'s `planStatus`
 * handler (`src/source/cli.ts`) refuses a `noMerges` argument below the floor
 * with `NO_PLAN_NO_MERGES`, before a binary is probed and before any word of an
 * argv is built -- so the flag is behind the floor rather than merely beside it.
 *
 * `floor` is the constant by default and an argument only so that both branches
 * can be tested: a `null` floor refuses every version, and a named one is
 * `meetsReadFloor`'s comparison (`version.test.ts` drives both).
 */
export function planStatusNoMergesSupported(
  version: string,
  floor: string | null = PLAN_STATUS_NO_MERGES_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsReadFloor(version, floor)
}

/**
 * PLAN_STATUS_WINDOW_CLI_FLOOR is the release that first carries the plan
 * window's four words -- `plan status --window --json`, and the paged read's
 * `--expand <plan>`, `--node <node>` and `--page <token>` (C-WINDOW's contract,
 * D3533/D3534). Below the floor the read is the single `plan status --json
 * --all` the console has always asked for: the gated canvas is not drawn at
 * all, so there is no document to be short of, and an installation on an older
 * CLI gets today's drawing rather than a child that answers `unknown flag:
 * --window`.
 *
 * **`0.32.0` is the release that carries it**: `internal/cli/plan_status.go`
 * registers the four words (`--window`, `--expand`, `--node`, `--page`), and
 * `git tag --contains` puts the first release carrying them at v0.32.0, so the
 * constant names it and the Graph's first paint reads the window on every
 * installation at or above that release. The value is pinned as read and in the
 * module's own text (`version.test.ts`), so a release that moves it is a line a
 * reviewer reads.
 *
 * The claim is **not** the window's alone: the four words arrive together in one
 * read, so one constant answers for all of them rather than one per word.
 */
export const PLAN_STATUS_WINDOW_CLI_FLOOR: string | null = '0.32.0'

/**
 * planStatusWindowSupported answers whether one version line may be asked for
 * the plan window, by comparing the line against
 * `PLAN_STATUS_WINDOW_CLI_FLOOR` at the patch level.
 *
 * **Its caller is `CliSource`'s `planStatus` handler** (`src/source/cli.ts`),
 * which refuses any payload naming one of the four window words below the floor
 * with `NO_PLAN_WINDOW`, before `resolve` and before any word of an argv is
 * built -- so the words are behind the floor rather than beside it. The
 * renderer's own side asks the same floor before it draws the gated canvas
 * (I-WINDOW), so a console whose CLI is below the floor makes the plain read and
 * says what it is waiting for instead of spawning a child into a refusal.
 *
 * `floor` is the constant by default and an argument only so that both branches
 * can be tested: a `null` floor refuses every version, and a named one is
 * `meetsReadFloor`'s comparison (`version.test.ts` drives both).
 */
export function planStatusWindowSupported(
  version: string,
  floor: string | null = PLAN_STATUS_WINDOW_CLI_FLOOR,
): boolean {
  if (floor === null) return false
  return meetsReadFloor(version, floor)
}

/**
 * CONSOLE_CLI_UPGRADE_COMMAND is the fix line an *old* CLI's banner offers. It
 * is the CLI's own constant rather than one this file invented:
 * `internal/updatecheck/updatecheck.go`'s `BrewCommand`, which is the command
 * the CLI's own version nag prints ("fugaro %s is available (you have %s): %s").
 * The console prints it and runs nothing -- upgrading a binary is the
 * operator's act, not the app's, exactly as `FUGARO_INSTALL_COMMAND` is on the
 * absent-binary screen (`src/source/cli.ts`).
 */
export const CONSOLE_CLI_UPGRADE_COMMAND = 'brew upgrade dimipaun/tap/fugaro'

/**
 * ReducedView is a view whose figures a reduced-mode console does not draw.
 *
 * The list is closed, and it is the *spend* half of the console by design
 * rather than by taste: D7's reason for degrading at all is "a dashboard that
 * misreports spend because it read a shape it did not understand is worse than
 * one that says it cannot read it", so what a reduced mode withholds is every
 * figure that is money or a limit on money -- the Spend screen's series and
 * totals (`report --json`), the caps (`budget show --json`, and the cap bars the
 * Live screen draws from the same fields), and the kill/resume affordances,
 * which are cap state and are already absent whenever the caps are not readable
 * (design section 6.3). The run list, the stages, the ages and the deadlines are
 * fields `watch` has carried since long before this range and stay.
 */
export type ReducedView = 'spend' | 'caps' | 'kill'

/** REDUCED_VIEWS is the closed list, in the order the card draws it. */
export const REDUCED_VIEWS: readonly ReducedView[] = Object.freeze(['spend', 'caps', 'kill'])

/**
 * HIDDEN_VIEW_WORDS is the console's own word for each withheld view: a screen
 * asks `hidesView` and draws this word, so there is one vocabulary for the list
 * rather than one per screen.
 */
export const HIDDEN_VIEW_WORDS: Readonly<Record<ReducedView, string>> = Object.freeze({
  spend: 'the spend screen: its series and totals',
  caps: 'the caps: every limit and its bars',
  kill: 'the kill and resume controls',
})

// ---------------------------------------------------------------------------
// The parse.
// ---------------------------------------------------------------------------

/**
 * CliVersion is a version line the console read and understood. `kind: 'dev'` is
 * the line a binary built without the release ldflags prints
 * (`internal/cli/root.go`: `var Version = "dev"`), and it is a *recognised* line
 * that no comparison can place -- which is a different fact from an unreadable
 * one, and `classifyCliVersion` treats it as such.
 */
export type CliVersion =
  | {
      readonly kind: 'release'
      readonly raw: string
      readonly major: number
      readonly minor: number
      readonly patch: number
    }
  | { readonly kind: 'dev'; readonly raw: string }

/** CliVersionParse is the parse's two outcomes: a version, or why not. */
export type CliVersionParse =
  | { readonly ok: true; readonly version: CliVersion }
  | { readonly ok: false; readonly reason: string }

/**
 * VERSION_LINE_RE is the grammar `src/main/spawn.ts`'s `parseVersionLine`
 * already accepts, and it is deliberately the same one: an optional `v`, a
 * dotted numeric core, and an optional prerelease/build tail. Anything else --
 * an empty line, a usage message, a stack trace -- is not a version, and the
 * console refuses to guess at one.
 */
/** MAX_VERSION_COMPONENT_DIGITS bounds each dotted component: nine digits is
 * always an exact integer, and no real release needs more. */
const MAX_VERSION_COMPONENT_DIGITS = 9

const VERSION_LINE_RE = /^v?\d+(?:\.\d+)*(?:[-+][0-9A-Za-z.-]+)?$/

/**
 * parseCliVersion reads `fugaro version`'s output: one line, trimmed, exactly as
 * the command writes it (`fmt.Fprintln`, so the line ends with a newline and a
 * blank-line-tolerant reader is the same reader). A second non-empty line is a
 * refusal, not a first line to take: a binary that answered with two lines
 * answered with something this console does not understand.
 *
 * The prerelease tail is **not** compared: `0.9.0-rc.1` is placed by
 * `major.minor.patch` like `0.9.0`, because the console orders no prereleases
 * and a comparison it invented would be a claim about the CLI's own scheme.
 * What it does not do is *drop* the tail: `raw` keeps the line as it was
 * printed, and that is what a screen draws.
 */
export function parseCliVersion(text: string): CliVersionParse {
  const lines = text.split('\n').filter((line) => line.trim() !== '')
  if (lines.length === 0) return { ok: false, reason: 'the binary printed no version line' }
  if (lines.length > 1) {
    return { ok: false, reason: 'the binary printed more than one line for its version' }
  }
  const raw = (lines[0] ?? '').trim()
  if (raw.length > 200) return { ok: false, reason: 'the version line is implausibly long' }
  if (raw === 'dev') return { ok: true, version: { kind: 'dev', raw } }
  if (!VERSION_LINE_RE.test(raw)) {
    // The line itself is **not** in the reason: it is a string the binary chose,
    // and the reason is drawn on a screen.
    return { ok: false, reason: 'the binary printed a line that is not a version' }
  }
  const numeric = raw.replace(/^v/, '').split(/[-+]/)[0] ?? ''
  const digits = numeric.split('.')
  // A component past MAX_VERSION_COMPONENT_DIGITS is not a number `parseInt`
  // can hold exactly, and a comparison against a rounded float would place a
  // line it cannot read. Fail closed: the line is unreadable.
  if (digits.some((part) => part.length > MAX_VERSION_COMPONENT_DIGITS)) {
    return { ok: false, reason: 'the binary printed a version number too long to read' }
  }
  const parts = digits.map((part) => Number.parseInt(part, 10))
  const [major, minor, patch] = parts
  if (major === undefined || minor === undefined) {
    return { ok: false, reason: 'the binary printed a version with no minor number' }
  }
  return {
    ok: true,
    version: { kind: 'release', raw, major, minor, patch: patch ?? 0 },
  }
}

// ---------------------------------------------------------------------------
// The comparison.
// ---------------------------------------------------------------------------

/**
 * CliSkewName is *why* the compatibility is what it is. Seven names, one per
 * way the console can place a version line, and each is a closed value so a
 * screen or a test can branch on it without matching prose.
 */
export type CliSkewName =
  /** a member of the supported set: the console proceeds and says nothing about
   * versions */
  | 'supported'
  /** a plain release newer than the newest member: the console is the older
   * one, and proceeds exactly as for a member (the owner's ruling of 2026-10-30) */
  | 'newer'
  /** older than the newest member, not one, and at or above the floor: a card,
   * and the spend views held back */
  | 'older'
  /** a line at or above the floor that is not a plain release number -- a
   * prerelease or build tail, a leading zero, a missing patch: the same */
  | 'irregular'
  /** below the floor: the console refuses to draw a dashboard */
  | 'below-floor'
  /** a line the console understands and cannot place (`dev`) */
  | 'unplaceable'
  /** a line the console could not read at all, or a read that failed */
  | 'unreadable'

/** CliCompatibilityMode is what the console does about it, which is the whole
 * point of the handshake: one of the three outcomes design section 6.3 lists. */
export type CliCompatibilityMode =
  /** proceed */
  | 'ok'
  /** proceed with a card naming both versions, without the views withheld */
  | 'reduced'
  /** draw no dashboard */
  | 'refused'

/**
 * CliCompatibility is the handshake's outcome: the mode, why, both versions, and
 * the facts a screen needs to say any of it. It is a value rather than a
 * sentence so that `src/main/window.ts` can gate on `mode`, a screen can gate on
 * `hidesView`, and a test can assert the boundary without matching the prose.
 */
export interface CliCompatibility {
  readonly mode: CliCompatibilityMode
  readonly skew: CliSkewName
  /**
   * `cliVersion` is the version line **as the CLI printed it** (`0.8.1`,
   * `v0.8.1`, `dev`), or `null` when the console could not read one. It is
   * never the unparsed text: an unreadable line is dropped, not carried.
   */
  readonly cliVersion: string | null
  /** the version this console was built and tested against */
  readonly consoleVersion: string
  /** the supported range, as minors */
  readonly supported: readonly string[]
  /** the oldest version the console will read at all */
  readonly floor: string
  /** every view withheld in this mode, in `REDUCED_VIEWS`' order */
  readonly hidden: readonly ReducedView[]
  /**
   * `because` is present only when the console could not read a version line at
   * all, and it is the console's own sentence for why (a spawn that failed, a
   * read that failed). It never holds the child's output -- see
   * `unreadableCompatibility`.
   */
  readonly because?: string
}

/**
 * compareMinors orders two `major.minor` strings: negative when the first is
 * older, zero when they are the same minor, positive when it is newer. It is
 * written out rather than reached for through a dependency because the console
 * carries no semver library -- the console's own package.json dependencies are
 * a deliberate short list -- and because a `major.minor` pair is two integers,
 * not a version to be parsed.
 */
export function compareMinors(a: string, b: string): number {
  const left = a.split('.').map((part) => Number.parseInt(part, 10))
  const right = b.split('.').map((part) => Number.parseInt(part, 10))
  const leftMajor = left[0] ?? 0
  const rightMajor = right[0] ?? 0
  if (leftMajor !== rightMajor) return leftMajor < rightMajor ? -1 : 1
  const leftMinor = left[1] ?? 0
  const rightMinor = right[1] ?? 0
  if (leftMinor === rightMinor) return 0
  return leftMinor < rightMinor ? -1 : 1
}

/**
 * PLAIN_RELEASE_RE is the only shape a line may have to answer `ok`: an
 * optional `v` and exactly `major.minor.patch`, each a number with no leading
 * zero, and no tail of any kind. It is narrower than `VERSION_LINE_RE` on
 * purpose. A released binary prints exactly this (`.goreleaser.yaml`'s
 * `{{ .Version }}`), and an open-ended `ok` -- every release above the set --
 * must not also open to `0.14.0-evil`, `0.14.0+x` or `00.14.0`, which
 * `parseCliVersion` reads (it keeps the console's two version doors in step
 * with `spawn.ts`) but no release prints.
 */
const PLAIN_RELEASE_RE = /^v?(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/

/** minorOf is a version string's `major.minor`, which is the range's own unit. */
function minorOf(version: string): string {
  const parsed = parseCliVersion(version)
  if (!parsed.ok || parsed.version.kind !== 'release') {
    throw new Error(`the console's own version constant is not a release version: ${version}`)
  }
  return `${String(parsed.version.major)}.${String(parsed.version.minor)}`
}

/**
 * classifyCliVersion places a version line in the supported range. It is a pure
 * function of the string, the range and the floor -- no clock, no environment --
 * so every boundary is a test rather than an observation.
 *
 * The order of the tests is the rule. An unreadable line is refused before
 * anything is compared: a console that fell through to "treat it as supported"
 * would drive a binary it cannot identify, which design section 3.4 rule 4
 * already forbids for the *binary resolver* ("refuses to run a binary it cannot
 * identify") and which is worse here, because the consequence is a figure rather
 * than a message.
 */
export function classifyCliVersion(text: string): CliCompatibility {
  const parsed = parseCliVersion(text)
  if (!parsed.ok) return compatibility('refused', 'unreadable', null, [...REDUCED_VIEWS])
  if (parsed.version.kind === 'dev') {
    // A `dev` build is the operator's own working copy: newer than any release
    // by construction, and unplaceable by comparison. It proceeds in the reduced
    // mode rather than being refused, because refusing would block the one
    // person who is building the CLI and the console together -- and it is not
    // silently trusted either.
    return compatibility('reduced', 'unplaceable', parsed.version.raw, [...REDUCED_VIEWS])
  }
  const { raw } = parsed.version
  const floor = minorOf(CLI_HARD_FLOOR_VERSION)
  const inRange = minorOf(raw)
  // The comparison is on `major.minor` pairs, which is the range's own unit: the
  // patch level is not an axis of the JSON contract, and a console that placed
  // `0.8.2` differently from `0.8.1` would refuse every patch release.
  if (compareMinors(inRange, floor) < 0) {
    return compatibility('refused', 'below-floor', raw, [...REDUCED_VIEWS])
  }
  // Every `ok` below is open to a plain release only: the answer above the set
  // is open-ended, so the shape of the line is the whole of what keeps a
  // prerelease, a build tail or a zero-padded number from riding it.
  if (!PLAIN_RELEASE_RE.test(raw)) return compatibility('reduced', 'irregular', raw, [...REDUCED_VIEWS])
  // The set is a *set of minors*, not a comparison against one: the previous
  // minor is supported exactly as the built one is, and a console that reduced a
  // CLI it promised to support would be the set constant lying.
  if (SUPPORTED_CLI_MINORS.includes(inRange)) return compatibility('ok', 'supported', raw, [])
  if (compareMinors(inRange, newestSupportedMinor()) > 0) return compatibility('ok', 'newer', raw, [])
  return compatibility('reduced', 'older', raw, [...REDUCED_VIEWS])
}

/** newestSupportedMinor is the set's highest member, by `compareMinors` rather
 * than by position, so the order the set is written in is not a rule. */
function newestSupportedMinor(): string {
  return SUPPORTED_CLI_MINORS.reduce((newest, minor) => (compareMinors(minor, newest) > 0 ? minor : newest))
}

/**
 * unreadableCompatibility is the outcome when the console could not read a
 * version line at all -- a spawn that failed, or a read that failed. `because`
 * is the console's own sentence (the reasons `src/main/spawn.ts` produces are
 * the console's words, never the child's output); the version is `null` and the
 * mode is the refusal, because a console that cannot say which CLI it is driving
 * cannot vouch for a single figure on the dashboard.
 */
export function unreadableCompatibility(because: string): CliCompatibility {
  return { ...compatibility('refused', 'unreadable', null, [...REDUCED_VIEWS]), because }
}

/** compatibility builds the value, so every branch above has one shape. */
function compatibility(
  mode: CliCompatibilityMode,
  skew: CliSkewName,
  cliVersion: string | null,
  hidden: readonly ReducedView[],
): CliCompatibility {
  return {
    mode,
    skew,
    cliVersion,
    consoleVersion: CLI_VERSION_BUILT_AGAINST,
    supported: SUPPORTED_CLI_MINORS,
    floor: CLI_HARD_FLOOR_VERSION,
    hidden,
  }
}

/**
 * hidesView is the one question a screen asks of the handshake: may I draw this
 * view's figures? It is a function rather than a field per screen so that the
 * three withheld views are decided in one place, and it answers `true` for the
 * refusal as well -- a refused console draws no dashboard, so it draws none of
 * these either.
 */
export function hidesView(compatibility: CliCompatibility, view: ReducedView): boolean {
  return compatibility.hidden.includes(view)
}

// ---------------------------------------------------------------------------
// The two drawings.
// ---------------------------------------------------------------------------

/** SkewTheme is the theme the state is drawn for. It is the same two words as
 * `renderer/screens/live.ts`'s `LIVE_THEMES`, declared locally so this module
 * imports nothing from the renderer but the writers. */
export type SkewTheme = 'light' | 'dark'

/**
 * SkewElement is what this file draws into: the three DOM members
 * `renderer/app.ts`'s writers use, plus `tag` and `append`. It is declared
 * structurally rather than imported, so `shared/` depends on no screen --
 * `renderer/screens/degraded.ts` makes the mirror-image choice from the other
 * side -- and it is the same shape as `ScreenElement`, so a screen hands its own
 * elements to `renderVersionSkew` without a conversion.
 */
export interface SkewElement {
  textContent: string | null
  setAttribute(name: string, value: string): void
  getAttribute(name: string): string | null
  removeAttribute(name: string): void
  readonly tag: string
  append(child: SkewElement): void
}

/** SkewFactory is where elements come from. */
export interface SkewFactory {
  create(tag: string): SkewElement
}

/**
 * SKEW_HEADLINES is the console's own heading per mode. A reduced console is
 * still a console, so its heading says what is going on; a refused one says what
 * it refused to do.
 */
export const SKEW_HEADLINES: Readonly<Record<CliCompatibilityMode, string>> = Object.freeze({
  ok: 'the fugaro this console is driving is one it was built against',
  reduced: 'fugaro version skew: reduced mode',
  refused: 'this fugaro is not one this console will read',
})

/**
 * NOTICE_REASONS is the one plain sentence the card opens with, per drawn skew:
 * what is wrong and what the operator does about it, in the console's own words
 * and with no version number, range or jargon in it. The technical text -- the
 * range this console reads, the version the binary reported, the upgrade command
 * -- is what the card's details hold (`skewSentence` carries it), so the sentence
 * a reader sees first is a sentence, not a specification.
 *
 * The record is keyed by the skew **name** and not by the mode: the two modes are
 * drawn from five skews, and a name added to `CliSkewName` -- a sixth way a
 * version can be wrong -- is a compile error here until it has a sentence of its
 * own, which is the whole reason this is a typed record rather than a lookup.
 */
export const NOTICE_REASONS: Readonly<
  Record<Exclude<CliSkewName, 'supported' | 'newer'>, string>
> = Object.freeze({
  older:
    'This fugaro is older than the versions this console fully reads, so spend, caps and the kill controls are hidden until you upgrade fugaro.',
  irregular:
    'This fugaro reports a version that is not a plain release number, so spend, caps and the kill controls are hidden until you run a released fugaro.',
  unplaceable:
    'This is a development build of fugaro, so spend, caps and the kill controls are hidden because the console cannot vouch for them.',
  'below-floor': 'This fugaro is too old for this console to read, so upgrade fugaro to see the dashboard.',
  unreadable: 'The console could not tell which fugaro it is driving, so it shows no dashboard.',
})

/**
 * skewSentence is the card's sentence, in the console's own words, and it is
 * deliberately **without the CLI's text**: the console's own constants are the
 * only versions it composes into a sentence, and the version the CLI reported is
 * drawn in its own fact row (`versionCell`). That way the line a binary printed
 * is never concatenated into prose this file wrote, and the sentence is the same
 * string whatever the binary said.
 */
/**
 * RANGE_PHRASE is the half-sentence every mode's sentence carries: what this
 * console was built against, and what it therefore reads. One fragment rather
 * than six hand-written copies, so no mode can be written without saying which
 * versions are in question -- which is the design's own requirement that the
 * notice name both versions.
 */
const RANGE_PHRASE = `this console was built against ${CLI_VERSION_BUILT_AGAINST} and reads ${SUPPORTED_CLI_MINORS.join(', ')} and every later release`

export function skewSentence(compatibility: CliCompatibility): string {
  switch (compatibility.skew) {
    case 'supported':
      return `this fugaro is one of the versions ${RANGE_PHRASE}`
    case 'newer':
      return (
        `this console is older than the fugaro it is driving: ${RANGE_PHRASE}. It shows what it can read: a ` +
        'field this fugaro added is ignored, and a screen whose read no longer decodes says so on that screen; ' +
        'update the console to see what this fugaro added'
      )
    case 'older':
      return (
        `the fugaro this console is driving is older than the versions ${RANGE_PHRASE}; upgrade it with ` +
        `${CONSOLE_CLI_UPGRADE_COMMAND}. It is running in a reduced mode and will not draw a figure it cannot ` +
        'vouch for'
      )
    case 'irregular':
      return (
        `the fugaro this console is driving reports a version that is not a plain release number, so it cannot ` +
        `be placed: ${RANGE_PHRASE}. It is running in a reduced mode and will not draw a figure it cannot ` +
        'vouch for; a released fugaro prints its version as major.minor.patch'
      )
    case 'below-floor':
      return (
        `the fugaro this console is driving is older than ${CLI_HARD_FLOOR_VERSION}, the oldest version this ` +
        `console will read: ${RANGE_PHRASE}. Upgrade it with ${CONSOLE_CLI_UPGRADE_COMMAND}. The console ` +
        'draws no dashboard at all, because a dashboard that misreports spend is worse than one that says it ' +
        'cannot read this fugaro'
      )
    case 'unplaceable':
      return (
        `the fugaro this console is driving reports a version it cannot place in the range ${RANGE_PHRASE}: ` +
        'a dev build, which is newer than any release by construction. It is running in a reduced mode and ' +
        'will not draw a figure it cannot vouch for'
      )
    case 'unreadable':
      return `the console could not read which fugaro it is driving, so it will not draw a dashboard it cannot vouch for: ${RANGE_PHRASE}`
  }
}

/**
 * UNREADABLE_VERSION is what a version cell draws when there is no version to
 * draw: the line was unreadable, or `sanitizeText` refused the one that was
 * read. It is the console's own sentence, and it is deliberately the same
 * sentence in both cases -- from a screen's side "the console could not read a
 * version" is one fact, and two spellings of it would be two things to keep in
 * step.
 */
export const UNREADABLE_VERSION = 'a version line the console could not read'

/**
 * versionText is the text a version cell draws, and it is the one door a string
 * the binary chose goes through: `sanitizeText` with the `'label'` class --
 * the same class `renderer/app.ts`'s `putText` uses, so the version line is held
 * to the same rules as every other label -- and the console's own sentence when
 * it is refused. It returns text rather than writing an element, so the card
 * that draws it (`shared/notice.ts`) is the only writer and this file has no
 * place a slot is assigned at all.
 *
 * The refused case is not drawn as `n/a` with the reason in a tooltip, which is
 * what `putText` does: a version line the console will not draw is not a value
 * with an explanation, it is the same "no version" the unreadable line is, and
 * the sentence says so on screen where an operator will see it.
 */
function versionText(raw: string, field: string): string {
  const result = sanitizeText(raw, 'label', field)
  return result.ok ? result.text : UNREADABLE_VERSION
}

/**
 * versionCell is the text a version row draws: `null` (the unreadable case) is
 * the console's own sentence, because there is no value to draw and an `n/a`
 * with a title nobody can see would be less than the truth, and a version there
 * is goes through `versionText` -- it is a string a binary chose.
 */
function versionCell(version: string | null, field: string): string {
  return version === null ? UNREADABLE_VERSION : versionText(version, field)
}

/**
 * noticeReason is the one plain sentence the card opens with. The five drawn
 * skews each have their own (`NOTICE_REASONS`); the two that are not drawn -- a
 * supported and a newer CLI -- say the `ok` headline, because a console that
 * reads what it is driving has no reason to give.
 */
function noticeReason(compatibility: CliCompatibility): string {
  if (compatibility.skew === 'supported' || compatibility.skew === 'newer') {
    return SKEW_HEADLINES.ok
  }
  return NOTICE_REASONS[compatibility.skew]
}

/**
 * skewNoticeSpec is the handshake's state as a notice: the same card in both
 * modes, differing in what the reader needs from it. The reduced mode is a
 * console that still works, so its card folds the technical text away
 * (`'toggle'`) and can be dismissed; the refused mode is the whole document, so
 * its title is the document's one `h1` and its details are drawn open -- the
 * range and the version line are what the operator acts on, and folding them
 * behind a button on the only screen there is would hide the reason there is no
 * dashboard.
 *
 * The `console-skew` class is what the stylesheets and the specs reach the skew
 * notice by, and the per-row classes are the hooks the tests read: `skew-sentence`
 * holds the sentence, `skew-because` the reader's reason, and `data-hidden` marks
 * every view the mode withholds -- so a test asserts the withheld views by name
 * rather than by reading the sentence.
 */
function skewNoticeSpec(compatibility: CliCompatibility): NoticeSpec {
  const details: NoticeDetail[] = [
    { label: 'what happened', text: skewSentence(compatibility), classes: ['skew-sentence'] },
  ]
  // Why the console could not read a version, when its reader said: a reader's
  // reason is what `runVersionHandshake` kept from `probeVersion` (rule 4's
  // search, a spawn that failed, a deadline), and a screen that says only "it
  // could not read one" leaves the operator with nothing to act on. It reaches
  // the sink through `unreadableReason`, which is where `sanitizeText` runs, and
  // when the reader kept no reason at all the row is not created rather than
  // drawn empty, so there is no blank cell to misread.
  const because = unreadableReason(compatibility)
  if (because !== null) details.push({ label: 'why', text: because, classes: ['skew-because'] })
  details.push({
    label: 'this console reads',
    labelClasses: ['skew-console-label'],
    text: versionCell(compatibility.consoleVersion, 'the console version'),
    classes: ['notice-version', 'skew-console-version'],
  })
  details.push({
    label: 'the fugaro it is driving reports',
    labelClasses: ['skew-cli-label'],
    text: versionCell(compatibility.cliVersion, 'the CLI version'),
    classes: ['notice-version', 'skew-cli-version'],
  })
  if (compatibility.mode !== 'ok') {
    details.push({
      label: 'withheld',
      classes: ['skew-hidden-views'],
      list: compatibility.hidden.map((view) => ({
        text: HIDDEN_VIEW_WORDS[view],
        classes: ['skew-hidden'],
        attributes: { 'data-hidden': view },
      })),
    })
  }
  const refused = compatibility.mode === 'refused'
  return {
    severity: 'warning',
    dismissible: compatibility.mode === 'reduced',
    heading: refused ? 'h1' : 'h2',
    disclosure: refused ? 'expanded' : 'toggle',
    title: SKEW_HEADLINES[compatibility.mode],
    titleClasses: ['skew-headline'],
    reason: noticeReason(compatibility),
    reasonClasses: ['skew-reason'],
    details,
    classes: ['console-skew'],
  }
}

/**
 * renderVersionSkew draws the handshake's state: the card a reduced console puts
 * at the top of the window, and the whole document a refused console draws
 * instead of a dashboard.
 *
 * It hands back the drawn notice rather than the root -- a caller that mounts it
 * (`renderer/app.ts`) needs the root, and the entry that wires the disclosure and
 * the dismissal needs the toggle, the dismiss button and the title they move
 * focus to.
 *
 * `data-mode` and `data-skew` are the machine-readable form of both and
 * `data-theme` is the theme; the root carries `console-skew` and **not** `live`:
 * a refused console draws no dashboard, and the absence of that root is how a
 * spec says so.
 */
export function renderVersionSkew(
  factory: SkewFactory,
  compatibility: CliCompatibility,
  theme: SkewTheme,
): DrawnNotice {
  const notice = renderNotice(factory, skewNoticeSpec(compatibility))
  const root = notice.root
  root.setAttribute('data-theme', theme)
  root.setAttribute('data-mode', compatibility.mode)
  root.setAttribute('data-skew', compatibility.skew)
  return notice
}

/**
 * unreadableReason is the console's own sentence for a compatibility that came
 * from a failed read, when one was kept, and `renderVersionSkew` draws it as the
 * card's own `why` row (`dd.skew-because`, under the sentence) -- the reader's
 * reason is why the
 * operator sees a reduced or refused console at all, and "it could not read a
 * version" without it is a screen with nothing to act on.
 *
 * A caller that built the value with `classifyCliVersion` has none, and `null` is
 * that answer, so the caller creates no element.
 *
 * The class is `sentence`, which is the console's free-text door: a token shape
 * inside the reason is **redacted in place** by `sanitizeText` (a reader's
 * reason is a sentence a program wrote, and dropping the whole sentence because
 * part of it looked like a key would hide the failure it is describing). It is
 * sanitized here rather than at the call site so that the one door a reader's
 * sentence goes through is this function's.
 */
export function unreadableReason(compatibility: CliCompatibility): string | null {
  const because = compatibility.because
  if (typeof because !== 'string') return null
  const drawn = sanitizeText(because, 'sentence', 'the handshake reason')
  return drawn.ok ? drawn.text : null
}
