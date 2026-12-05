// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The confirmation window's main-process module (design section 5.1 rules 11
// and 12; console V2.5.1a part 2b-1, the settings-edit plan's C3, and the seam
// `launch.ts`'s `LaunchConfirmer` names).
//
// **What this module is.** One `BrowserWindow`, built for one answer: a modal
// window loading `app://console/confirm.html` over the `app://` scheme with a
// preload of its own, showing one question's display-only fields and two
// buttons. `dialog.showMessageBox` is deliberately not used -- a native box
// cannot show a 16 KiB task scrollably, and the design names the window for
// exactly that reason.
//
// **One window, every question the console asks before it acts** (the owner's
// ruling of 2026-11-01, D1115), and **one modal for entry, diff and
// confirmation** (D2902, SU1), with a **first setup** joined to them (SW3a,
// D2904). The launch (rule 11), a settings edit (rule 12) and a setup are the
// same window, the same gate and the same keyboard: what differs is the
// *subject* -- `ConfirmSubject`, the union of a frozen launch's view, a settings
// edit's entry form, the diff that replaces it in the same window, a setup's own
// view, a models write's own view (MW1), an image write's own view (MW2), the
// fleet halt's own question (HM2), the licence editor's one field (ED2a) and the
// halt's outcome phase (D3701, which is not a question but is the same window) --
// and the gates a question carries:
// the tick a widening needs (D1109, `CONFIRM_TICK_NEEDED`, which the settings
// edit and the models write are the two of), the entry form's answer being a
// **value** rather than a yes, and a setup's yes being the go for a run whose
// answers main already holds. Two windows would have been two copies of the three properties
// below, and the copy is the one that would drift; a second window for the diff
// would have been a second question asked after a first one had already been
// answered, which is what D2902 rules out.
//
// **The three properties that make it a confirmation rather than a prompt.**
//
//   1. **Cancel is the default, and it is enforced here.** Escape, Enter and the
//      window's own close all decline; only a deliberate answer on the window's
//      own channel confirms. A renderer cannot open, close, re-focus or re-open
//      this window, and the keyboard cannot turn a cancel into a yes.
//   2. **Only this window's own top frame can answer it.** Both channels are
//      registered **once**, at startup, and each message is checked against the
//      `webContents` of an open confirmation window and that `webContents`'s own
//      `mainFrame`, **by identity and not by URL**: the dashboard document and
//      the confirmation document are served from one origin, so an origin check
//      -- or a URL check, or a check that merely compared frames -- would let the
//      dashboard answer for the operator. `ipc.ts`'s `isSenderOnDocument` is the
//      dashboard's and the picker's gate and cannot express this: it asks whether
//      a frame is on a *document*, and what this needs is whether the sender is
//      *this window*.
//   3. **A yes is refused until the window has settled.** The spawn is built
//      before the window opens, so the window can appear under the pointer a few
//      hundred milliseconds after the click that asked for it, and the second
//      click of a double-click in the dashboard lands on the confirming button
//      of a window nobody has seen yet. The delay (`CONFIRM_READY_DELAY_MS`) is
//      measured in this process from the window's own `show` and `focus` events
//      -- never by a timer in the page -- from whichever of the two came last,
//      so focus can only push an answerable window further out and is not
//      required for one to become answerable. A yes inside the delay is answered
//      with `CONFIRM_NOT_YET` and decides nothing, a re-focus starts the delay
//      over, and Cancel takes no delay at all. What the delay covers, and the
//      case it does not, is on `CONFIRM_READY_DELAY_MS` below.
//
// What the window is shown is `ConfirmSubject`, a deep-frozen copy built once by
// `confirmView`, `settingsView` or `setupView` -- never the `FrozenLaunch`,
// which carries the plan, the child's environment and the task's `Uint8Array`,
// never the dry run's raw document, which is the CLI's own bytes with no bound on
// what a later version of the CLI may hold, and never the setup's held answers,
// which are the `Uint8Array` the child is spawned with.
//
// **The other way a window goes away.** `close(id)` is the caller's, and it is
// rule 11's "an installation removed or re-chosen while the window is open closes
// the window as a cancel" (and its settings-edit half): the caller -- `index.ts`,
// which is watching the records -- names the window's own subject identity
// (`confirmSubjectID`), and the window goes away declined. It is the seam's
// second half because the window cannot know this for itself: what it was built
// from is frozen and deliberately never re-read.

import { join } from 'node:path'

import type { BrowserWindow, BrowserWindowConstructorOptions, Session } from 'electron'

import type { ConfirmSubject, LaunchConfirmer, SettingsConfirmView } from './launch'
import type { LicenceEntryView } from './launch'
import type { HaltOutcomeView } from '../shared/halt'
import { MAX_LICENCE_KEY_LENGTH } from './licence'
import type { LicenceSaveResult } from './licence-store'
import type { LicenceConfirmer } from './licenceedit'
import { licenceConfirmID, licenceKeptSentence } from './licenceedit'
import { setupConfirmID } from './setupview'
import type { ConsoleEventLike, IpcMainLike } from './ipc'
import { SENDER_REFUSAL } from './ipc'
import type { SettingsEditorAnswer, SettingsEditorConfirmer } from './settingsedit'
import { settingsConfirmID } from './settingsedit'
import type { SettingsEntryView } from './settingsview'
import { settingsConfirmAnswerable } from './settingsview'
import { imageAddConfirmID } from './imagesview'
import type { ImageAddView } from './imagesview'
import { haltConfirmID } from './halt'
import { modelsAddConfirmAnswerable, modelsAddConfirmID } from './modelsview'
import type { ModelsAddView } from './modelsview'
import type { ManageAddEntryView } from '../shared/manageadd'
import { APP_ORIGIN } from './protocol'
import {
  consoleWebPreferences,
  denyEveryPermission,
  denyPageTitleUpdate,
  installWebContentsSecurity,
} from './window'

/** ManageAddConfirmer is the Manage writes' two-phase seam (ED3), the settings
 * editor's own shape one screen over: `askAdd` opens the window on a write's
 * **entry form** and delivers the fields' values, and `settleAdd` puts the dry
 * run's diff into the same window and answers whether it took it. It is a second
 * interface rather than a widening of `SettingsEditorConfirmer` because the two
 * flows draw different subjects (`ManageAddEntryView` and `ModelsAddView` /
 * `ImageAddView`), and because a seam's types are what keep the wrong view out of
 * the wrong flow. */
export interface ManageAddConfirmer {
  askAdd(subject: ManageAddEntryView, decide: (answer: SettingsEditorAnswer) => void): void
  settleAdd(id: string, subject: ModelsAddView | ImageAddView): boolean
  close(id: string): void
}

/** DECLINING_MANAGE_ADD_CONFIRMER is the fail-closed half of the seam, for
 * `DECLINING_CONFIRMER`'s reason: before `main` has built the window, an add
 * control that somehow arrived is declined rather than answered by nothing --
 * `askAdd` delivers the decline at once, so the flow never waits on a window
 * that will not open, and `settleAdd` answers false. */
export const DECLINING_MANAGE_ADD_CONFIRMER: ManageAddConfirmer = Object.freeze({
  askAdd: (_subject: ManageAddEntryView, decide: (answer: SettingsEditorAnswer) => void): void => {
    decide({ kind: 'declined' })
  },
  settleAdd: (): boolean => false,
  close: (): void => undefined,
})

/** HaltOutcomeConfirmer is the fleet halt's **outcome phase** (D3701): it opens
 * the same confirmation window on the line a finished halt ended with -- a halt
 * that happened, or a kill the CLI refused -- with one Close button. It is a seam
 * of its own rather than a widening of `LaunchConfirmer`, because what it opens
 * is not a question: nothing is answered and no argv is behind it, so a caller
 * cannot mistake it for a yes to be confirmed. */
export interface HaltOutcomeConfirmer {
  showOutcome(view: HaltOutcomeView): void
}

/** DECLINING_HALT_OUTCOME_CONFIRMER is the fail-closed half of that seam, for
 * `DECLINING_CONFIRMER`'s reason: before `main` has built the window there is
 * none to show an outcome in. It draws nothing rather than inventing a line, and
 * it is unreachable in practice -- a halt cannot be asked for before the window
 * exists, because its own confirm phase is declined until then. */
export const DECLINING_HALT_OUTCOME_CONFIRMER: HaltOutcomeConfirmer = Object.freeze({
  showOutcome: (_view: HaltOutcomeView): void => undefined,
})

/** ConfirmWindowSeams is what `createConfirmWindow` answers with: the launch's
 * one-question seam (`LaunchConfirmer`), the settings editor's two-phase one
 * (`SettingsEditorConfirmer`), the licence editor's one-paste one
 * (`LicenceConfirmer`), the Manage writes' two-phase one (`ManageAddConfirmer`)
 * and the fleet halt's outcome phase (`HaltOutcomeConfirmer`),
 * over **one** window (D1115, D2902, ED2a, ED3, D3701). The entry
 * point hands the one object to all five, which is what makes "one modal" a
 * property of the process rather than a promise each caller keeps; the seams
 * share `close`, so an installation that moves reaches whichever question
 * is on screen. */
export type ConfirmWindowSeams = LaunchConfirmer &
  SettingsEditorConfirmer &
  LicenceConfirmer &
  ManageAddConfirmer &
  HaltOutcomeConfirmer

/** CONFIRM_CHANNEL_PREFIX is the whole of this window's IPC surface, and it is a
 * prefix of its own: neither the dashboard's `fugaro:console/` nor the picker's
 * `fugaro:installations/` may reach these two channels, and no `confirm:` channel
 * appears on either of their preloads. */
export const CONFIRM_CHANNEL_PREFIX = 'confirm:'

/** ConfirmChannelName is the closed set of channels: two, and one method behind
 * each. */
export type ConfirmChannelName = 'fields' | 'answer'

/** confirmChannel is the only place a confirm channel is built. */
export function confirmChannel(name: ConfirmChannelName): string {
  return CONFIRM_CHANNEL_PREFIX + name
}

/** CONFIRM_ENTRY_PATH is the window's document, and CONFIRM_ENTRY_URL the URL it
 * loads. Both are this module's rather than `protocol.ts`'s -- the document and
 * the script beside it are served, `SERVED_FILES` names them (V2.5.1a part
 * 2b-2a), and this is the URL the window is opened on. Since part 2b-3b-1
 * `index.ts` wires this module into the launch, so a load that fails is the
 * cancel rather than a window nobody can see. */
export const CONFIRM_ENTRY_PATH = '/confirm.html'
export const CONFIRM_ENTRY_URL = `${APP_ORIGIN}${CONFIRM_ENTRY_PATH}`

/** CONFIRM_WINDOW_TITLE is the window's title, and the document may not take it
 * over: this module refuses the page's own `page-title-updated` beside the three
 * denials, the way `buildHardenedWindow` does for every other window, so the
 * title keeps naming what the window is. */
export const CONFIRM_WINDOW_TITLE = 'Fugaro console — confirm the launch'

/** CONFIRM_WINDOW_SIZE is the window's size, and it is larger than the picker's
 * because the task text is shown whole: the operator scrolls a 16 KiB task here,
 * and the operator reads it rather than the app summarising it. */
export const CONFIRM_WINDOW_SIZE = Object.freeze({ width: 720, height: 640 })

/** confirmPreloadPath is where the build puts this window's preload, derived from
 * the app's own root the way `pickerPreloadPath` is: `tsconfig.build.json`
 * compiles it to `dist/preload/confirm.js` beside the dashboard's and the
 * picker's, and the path is an argument rather than a constant so a unit test
 * can hold it without a build on disk. */
export function confirmPreloadPath(appPath: string): string {
  return join(appPath, 'dist', 'preload', 'confirm.js')
}

/** ConfirmAnswer is what the window's `answer` channel carries: the operator's
 * own answer to whichever question the window is asking, and it is **one
 * argument** rather than the boolean (and optional tick) it used to be, because
 * the entry form answers with a **value** (SU1, D2902). The three shapes are the
 * three things a window can be answered with, and the main process checks the
 * one it receives against the phase the window is in: a `submit` to a window
 * showing a diff, or a `yes` to one showing a form, is refused
 * (`CONFIRM_PHASE_REFUSAL`) rather than guessed at.
 *
 *   - `{ answer: 'no' }` -- the operator's way out of either question. It takes
 *     no readiness delay and no tick.
 *   - `{ answer: 'yes', ticked? }` -- a confirmation, the shape the launch and
 *     the settings diff have always answered with (`ticked` is a widening's
 *     checkbox, which the main process checks rather than trusts).
 *   - `{ answer: 'submit', value }` -- the entry form's OK: the value the
 *     operator typed, or `null` for "Reset to default", which writes no value at
 *     all (`settings unset`, A4). `value` is required and explicit, so a reset
 *     cannot be a message that merely forgot to carry one.
 *   - `{ answer: 'submit-fields', values }` -- the Manage writes' entry form's OK
 *     (ED3): **one value per field the write declared**, keyed as the operation's
 *     payload carries them. It is its own member rather than a `value` a document
 *     folds a record into, because the settings entry's single value and this
 *     form's many must not be mistaken for each other.
 *
 * The shape is strict -- an unknown member refuses the answer as
 * `CONFIRM_ANSWER_REFUSAL` -- because it is the one place a document's bytes
 * become an argv word (through `settings.editor.open`'s and the two adds' flows),
 * and a lenient reader here would be a value nobody typed.
 */
export type ConfirmAnswer =
  | { readonly answer: 'no' }
  | { readonly answer: 'yes'; readonly ticked?: boolean }
  | { readonly answer: 'submit'; readonly value: string | null }
  | { readonly answer: 'submit-fields'; readonly values: Readonly<Record<string, string>> }

/** CONFIRM_ANSWER_REFUSAL is what a message that is not one of the three answers
 * is answered with. It carries nothing the sender supplied. */
export const CONFIRM_ANSWER_REFUSAL =
  'a confirmation is answered with a yes, a no, or the form’s own value or reset, and nothing else'

/** CONFIRM_PHASE_REFUSAL is what an answer to a question the window is not
 * asking is answered with: a `submit` for a window showing a diff (whose dry run
 * is long over), a `yes` for one showing the entry form (which has nothing to
 * confirm yet). The click decides nothing and the window stays open. */
export const CONFIRM_PHASE_REFUSAL = 'this window is not asking that question: answer it as it is drawn'

/** CONFIRM_NOT_SETTLED is what the entry form's OK is answered with when the
 * window's own flow gave up before the diff existed -- the dry run refused, the
 * read disagreed, or an installation moved under it -- so the operator is told
 * what happened rather than left looking at a form whose edit is already over.
 * The screen that asked for the window draws the flow's own sentence; this one
 * is the document's, and the window is closed behind it. */
export const CONFIRM_NOT_SETTLED = 'the edit did not reach a confirmation: nothing was written'

/** CONFIRM_TICK_NEEDED is what a yes is answered with when the window is a
 * widening whose tick is not set (D1109). It is enforced **here** and not only
 * in the document: the document is the one place a tick can be forgotten, and a
 * limit raised by a window that drew no tick is exactly what the tick exists to
 * prevent. The click decides nothing and the window stays open, like
 * `CONFIRM_NOT_YET`. */
export const CONFIRM_TICK_NEEDED = 'this confirmation raises a limit: tick the box that says so before confirming'

/** OpenSubject is every subject one confirmation window may be opened for: the
 * ten questions of `ConfirmSubject`, and the fleet halt's **outcome phase**
 * (`HaltOutcomeView`, D3701), which is not a question -- nothing is asked and
 * nothing is answered -- but is the same window, one line and one Close button.
 * It is a local union rather than a member of `ConfirmSubject` because that
 * union is the questions the window asks, and an outcome is not one. */
type OpenSubject = ConfirmSubject | HaltOutcomeView

/** confirmSubjectID is the one spelling of "which window this is", read by
 * `close`, by `settle` and by nothing else. A launch's identity is its run id,
 * which is what every caller of `close` before this task passed; both of a
 * settings edit's subjects -- the entry form and the diff that replaces it in
 * the same window -- are `settingsConfirmID(project)`, whose definition sits
 * beside the flow that opens one (`settingsedit.ts`), because that module is the
 * one that must know a project's identity without loading this one's Electron.
 * The two settings subjects sharing one identity is what makes the entry form's
 * window and the diff it settles into **one window** for a caller that only
 * knows the project. A setup's is `setupConfirmID(project)`, defined beside its
 * own view (`setupview.ts`) for the same reason: the wizard is what knows the
 * project its answers stand up, and nothing here may load the wizard's spawn
 * side to ask it. The two Manage writes' and the fleet halt's are the same
 * spelling again (`modelsAddConfirmID`, `imageAddConfirmID`, `haltConfirmID`),
 * each defined beside the flow that opens its window, and each with a prefix of
 * its own -- so a close meant for one question's window reaches that window and
 * never another question's about the same project. The licence editor's is
 * `licenceConfirmID(project)`, defined beside its own flow (`licenceedit.ts`) for
 * the same reason and with a prefix of its own for the same one: a settings
 * window and a licence window are two questions about one project, and a cancel
 * meant for either must reach neither of the other. The fleet halt's outcome
 * phase is `haltConfirmID(project)` too (D3701): it is the same window's own
 * subject, opened after the question it answers, and the two are never on screen
 * at once. */
export function confirmSubjectID(subject: OpenSubject): string {
  if (subject.kind === 'launch') return subject.runId
  if (subject.kind === 'setup') return setupConfirmID(subject.project)
  if (subject.kind === 'models-add') return modelsAddConfirmID(subject.project)
  if (subject.kind === 'models-add-entry') return modelsAddConfirmID(subject.project)
  if (subject.kind === 'image-add') return imageAddConfirmID(subject.project)
  if (subject.kind === 'image-add-entry') return imageAddConfirmID(subject.project)
  if (subject.kind === 'halt') return haltConfirmID(subject.project)
  if (subject.kind === 'halt-outcome') return haltConfirmID(subject.project)
  if (subject.kind === 'licence-entry') return licenceConfirmID(subject.project)
  return settingsConfirmID(subject.project)
}

/** widenAnswerable is the tick's one rule, for the two subjects that carry a
 * tick: a settings edit's widening and the models write's (D1109, D2903). A
 * question with no tick -- a launch, an entry form, a setup, an image write --
 * is answerable on its own, which is why this is a function over the subject
 * rather than a second `if` at the call site: a subject that grows a tick is one
 * line here and a check that cannot be forgotten in the handler. */
function widenAnswerable(subject: OpenSubject, ticked: boolean): boolean {
  if (subject.kind === 'settings') return settingsConfirmAnswerable(subject, ticked)
  if (subject.kind === 'models-add') return modelsAddConfirmAnswerable(subject, ticked)
  return true
}

/** CONFIRM_ALREADY_ANSWERED is what a second answer for one window is answered
 * with: the first valid answer is the one that decides, and a repeat decides
 * nothing more. */
export const CONFIRM_ALREADY_ANSWERED = 'this confirmation has already been answered'

/** CONFIRM_READY_DELAY_MS is how long after the window is **shown or focused** a
 * yes is still refused, and it is a guard on the one hazard a double-click
 * carries: the window is built after the records are read (`build`), so it can
 * appear under the pointer a few hundred milliseconds after the click that asked
 * for it, and the second click of a double-click in the dashboard lands on the
 * confirming button of a window nobody has seen.
 *
 * What the delay has to be longer than is the **double-click interval**, not the
 * appearance gap. An accidental second click arrives at `click + I`, where `I`
 * is the operator's own double-click setting -- a value the platform makes
 * configurable, and one Windows' own slider puts as high as 900 ms -- while a
 * window is answerable from `click + B + CONFIRM_READY_DELAY_MS`, where `B` is
 * what `build` took. The guard therefore holds only while
 * `B + CONFIRM_READY_DELAY_MS > I`: a slow `build` is *protective* and a fast one
 * is not, so at `B` = 150 ms -- a warm `config list --json` -- the window is
 * answerable 650 ms after the click, and an operator whose interval is set to
 * 900 ms still spends on a second click. Half a second is chosen as comfortably
 * longer than a deliberate click on a button the operator is reading; it is not
 * a proof, and rule 11 names the case it does not cover rather than claiming it
 * away. Closing that case is not a change this module can make on its own: the
 * click is the dashboard's, and `open` is called after `build` resolves, so a
 * delay anchored on the click rather than on the appearance would have to be
 * carried here by the launcher. */
export const CONFIRM_READY_DELAY_MS = 500

/** CONFIRM_NOT_YET is what a yes that arrives before the window has settled is
 * answered with. The click decides nothing and is **not** a decline: the window
 * stays open on its frozen launch, so the operator's next click -- by then looking
 * at the window -- is the one that counts. Cancel takes no such delay. */
export const CONFIRM_NOT_YET = 'the confirmation window is not ready for an answer yet'

/** ConfirmWindowDeps is everything the confirmation window is built from, and it
 * is injected for the reason every other window's dependencies are: the unit test
 * drives all of this under plain Node. */
export interface ConfirmWindowDeps {
  readonly BrowserWindow: new (options: BrowserWindowConstructorOptions) => BrowserWindow
  readonly ipcMain: IpcMainLike
  /** parent is the dashboard window when there is one, so this window is modal
   * over it rather than over the desktop. A console with no dashboard -- the
   * refusal screen, a startup that has not opened one yet -- passes none. */
  readonly parent: () => BrowserWindow | null
  /** the app's own root, from which `confirmPreloadPath` derives the preload. */
  readonly appPath: string
  /** the document this window loads, which is `CONFIRM_ENTRY_URL` in the shipped
   * app and an argument here so a test can read which URL was loaded. */
  readonly entryUrl: string
  /** now is the clock the readiness delay is measured on, and it is a dependency
   * for the reason `LaunchDeps.now` is: a unit test advances it rather than
   * waiting half a second, and the shipped default is a **monotonic** reading
   * rather than the wall clock, so a machine whose clock is moved cannot make an
   * appeared window answerable sooner than the delay allows. */
  readonly now?: () => number
  /** session is the Electron `Session` the confirmation window is built on **and**
   * has its permissions denied on: `confirmOptions` sets it as the window's
   * `webPreferences.session`, so the denial and the window name the same session.
   *
   * It must be the session the `app://` handler serves, which is
   * `session.defaultSession` -- `protocol.handle` registers the scheme there and
   * nowhere else. A window built on a partition issues its
   * `app://console/confirm.html` request in that partition, where nothing
   * answers, so the document fails to load and there is no window to confirm
   * anything: every launch is declined.
   *
   * It is a dependency rather than a read of `session.defaultSession` on purpose:
   * the confirmation window denies every permission on its own session (defence
   * in depth), so it does not rely on the request and check handlers the
   * dashboard installs on `session.defaultSession`. Part 2b-3 passes the real
   * session at the entry point. */
  readonly session: Session
}

/** confirmOptions is the confirmation window's construction options: the
 * dashboard's own hardened `consoleWebPreferences()` with **two** additions, its
 * preload and the `session` it is built on, and the modality that makes it a
 * window the dashboard waits behind. There is no relaxation here and none to
 * make.
 *
 * `session` is set here rather than left to Electron's default because the
 * window's permission denial in `createConfirmWindow` is installed on that same
 * session: without it the window would be built on `session.defaultSession`
 * while the denial landed on the caller's session. Setting it is what makes
 * "the confirm window denies every permission on its own session" true of the
 * window rather than of the dependency. */
export function confirmOptions(
  preloadPath: string,
  parent: BrowserWindow | null,
  session: Session,
): BrowserWindowConstructorOptions {
  return {
    width: CONFIRM_WINDOW_SIZE.width,
    height: CONFIRM_WINDOW_SIZE.height,
    show: false,
    title: CONFIRM_WINDOW_TITLE,
    modal: true,
    // Absent rather than `null` when there is no dashboard: Electron reads a
    // `parent` it cannot resolve as an error, and a console with no window open
    // still has to be able to ask.
    ...(parent === null ? {} : { parent }),
    webPreferences: { ...consoleWebPreferences(), preload: preloadPath, session },
  }
}

/** ConfirmState is where one open window is: `asking` is a question put and not
 * yet answered, `submitted` is an entry form whose OK has arrived and whose flow
 * is running the dry run (the window stays open on the form, and it is the one
 * state in which a `no` closes the window without deciding anything new), and
 * `answered` is a window that has decided and is on its way out. */
type ConfirmState = 'asking' | 'submitted' | 'answered'

/** AnswerReply is what the `answer` channel answers with, and it is the shape
 * the preload's `isConfirmReply` narrows. A submit's is **held** until the flow
 * has settled the window or given up on it, so the document learns the outcome
 * of its OK rather than having to ask again and race a dry run. */
type AnswerReply = { readonly ok: true; readonly data: unknown } | { readonly ok: false; readonly reason: string }

/** ConfirmEntry is one open window: the subject it may read, the `decide` its
 * answers resolve, and where it is in the two questions it may ask. It lives
 * until the window is gone.
 *
 * `contents` is the window's own `webContents`, **read once while the window is
 * alive and kept here**. Electron's `BrowserWindow.webContents` getter throws
 * once the window is destroyed, and `closed` fires after that: a `closed`
 * listener that read the getter again would throw before it could delete the
 * entry or decide, leaving the launch unsettled -- and the run id, the
 * installation's in-flight reservation and one of the app-wide slots held -- for
 * the life of the process. The map is keyed by this same value, so a window that
 * is gone is reachable by neither channel.
 *
 * `subject` is mutable for one reason and one only: `settle` puts the dry run's
 * diff into the window the entry form is still open in (D2902's one modal), and
 * the subject is what both the document reads and the gates below read. Nothing
 * else ever changes it, and the frozen subject it is replaced with was built by
 * `settingsView` before the flow asked for it. */
interface ConfirmEntry {
  subject: OpenSubject
  readonly decide: (answer: SettingsEditorAnswer) => void
  readonly window: BrowserWindow
  readonly contents: BrowserWindow['webContents']
  state: ConfirmState
  /** licenceSave is the licence editor's one dependency: the store's `save` for
   * the installation this window was opened on, reached from the window's own
   * answer path and from nowhere else. It is null for every other subject -- only
   * a `licence-entry` window may write a key -- which is what makes "the key never
   * crosses the renderer's IPC" (D3549) a property of this entry rather than of
   * the flow that opened it. */
  readonly licenceSave: ((key: string) => LicenceSaveResult) | null
  /** pending is a submit's answer, held until the window settles or goes away:
   * the document's `answer({answer:'submit'})` does not resolve while the dry
   * run is in flight, so what it draws afterwards is the diff the flow really
   * put in the window. A window that never settles answers it refused, which is
   * what makes an operator's Cancel during a dry run reach the document at all. */
  pending: ((reply: AnswerReply) => void) | null
  /** readyAt is the instant from which an answer that moves the edit on is
   * answerable: `CONFIRM_READY_DELAY_MS` after the window was last shown,
   * focused, or settled. It starts at infinity, so a window that has not
   * appeared is a window whose yes is refused until it has -- the state a
   * document can only reach by loading and being shown, and never by waiting.
   *
   * Infinity is also what this entry holds if Electron emits **neither** event
   * for this window, and then every yes to it is refused and nothing can be
   * launched from it. That is fail-closed: the cost is a window nobody can
   * confirm rather than a run nobody confirmed. That both events arrive is
   * Electron's documented behaviour for a window that is put on screen and given
   * focus, asserted in the tests rather than observed on a real window, which is
   * why rule 11 names it among the things V2.5.1c must confirm. */
  readyAt: number
}

/**
 * createConfirmWindow builds the confirmer `launch.ts`'s seam expects.
 *
 * The two channels are registered **once, here** -- before any window exists --
 * because that is what makes the gate a check rather than a list: what the
 * handler reads is the open windows' own `webContents`, so a window that has
 * never been opened has nothing to reach with, and a window that is gone is gone
 * from the map as well as from the screen.
 */
export function createConfirmWindow(deps: ConfirmWindowDeps): ConfirmWindowSeams {
  const entries = new Map<object, ConfirmEntry>()
  const now = deps.now ?? ((): number => performance.now())

  /** entryFor is the whole gate: the message's sender is the `webContents` of an
   * open window, and the frame that sent it is that `webContents`'s own
   * `mainFrame`. Every read is inside the `try` because Electron's getters on a
   * destroyed frame *throw*, and a gate that let that escape would answer a
   * rejected invoke instead of a refusal. */
  function entryFor(event: ConsoleEventLike | null | undefined): ConfirmEntry | null {
    try {
      if (event === null || event === undefined) return null
      const frame = event.senderFrame
      const sender = event.sender
      if (frame === null || frame === undefined) return null
      if (sender === null || sender === undefined) return null
      const entry = entries.get(sender)
      if (entry === undefined) return null
      return sender.mainFrame === frame ? entry : null
    } catch {
      return null
    }
  }

  /** readAnswer reads the channel's one argument **strictly**: one of the three
   * answers and no member the shape does not carry. It answers null for anything
   * else, which the handler refuses as `CONFIRM_ANSWER_REFUSAL`. A `submit` must
   * carry `value` explicitly -- a null that means "Reset to default" and a
   * message that merely forgot the member are different facts, and only one of
   * them is a reset. */
  function readAnswer(raw: unknown): ConfirmAnswer | null {
    if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return null
    const record = raw as Record<string, unknown>
    const names = Object.keys(record)
    switch (record['answer']) {
      case 'no':
        return names.length === 1 ? { answer: 'no' } : null
      case 'yes': {
        const ticked = record['ticked']
        if (ticked !== undefined && typeof ticked !== 'boolean') return null
        if (names.some((name) => name !== 'answer' && name !== 'ticked')) return null
        return ticked === undefined ? { answer: 'yes' } : { answer: 'yes', ticked }
      }
      case 'submit': {
        const value = record['value']
        if (value !== null && typeof value !== 'string') return null
        if (names.some((name) => name !== 'answer' && name !== 'value')) return null
        return { answer: 'submit', value }
      }
      case 'submit-fields': {
        const values = record['values']
        if (values === null || typeof values !== 'object' || Array.isArray(values)) return null
        const read: Record<string, string> = {}
        for (const [key, entry] of Object.entries(values as Record<string, unknown>)) {
          if (typeof entry !== 'string') return null
          read[key] = entry
        }
        if (names.some((name) => name !== 'answer' && name !== 'values')) return null
        return { answer: 'submit-fields', values: read }
      }
      default:
        return null
    }
  }

  /** phaseTakes is whether the question the window is **currently** asking is
   * answered this way (D2902's one window asks two questions in turn): the entry
   * form takes a submit, a launch or a diff or a setup takes a yes, and every
   * phase takes a no. It is a check rather than a guess because the two
   * questions have different consequences -- a yes spawns the write's argv, a
   * submit only starts a dry run -- and because the subject the window holds is
   * what says which one is on screen. */
  function phaseTakes(subject: OpenSubject, answer: ConfirmAnswer): boolean {
    if (answer.answer === 'no') return true
    // The fleet halt's outcome phase asks nothing (D3701): the window states a
    // line and offers one Close, and the Close is the `no` above. A yes or a
    // submit to it is refused rather than guessed at.
    if (subject.kind === 'halt-outcome') return false
    // The licence editor is answered with a **submit** too (ED2a), and for the
    // entry form's reason: what it carries is the text the operator typed, not a
    // yes. It is its own line rather than a second condition on the one above
    // because the two submits mean different things -- a value the dry run reads,
    // and a credential the store verifies -- and the answer path below tells them
    // apart by the subject it is answering.
    if (subject.kind === 'settings-entry') return answer.answer === 'submit'
    if (subject.kind === 'licence-entry') return answer.answer === 'submit'
    // The Manage writes' entry forms are answered with a submit-fields (ED3):
    // one value per field the write declared, which the flow holds to each
    // field's own grammar at the door (ED2a's settings edit does the same for
    // its one value). A submit with a single `value` is not this form's answer.
    if (subject.kind === 'models-add-entry' || subject.kind === 'image-add-entry') {
      return answer.answer === 'submit-fields'
    }
    // Every other subject -- a launch, a diff, a setup (SW3a), a models write
    // (MW1), an image write (MW2), the fleet halt (HM2) -- is answered with a yes
    // and nothing else, written per subject rather than as the entry form's
    // complement. The biconditional this replaces
    // (`(kind === 'settings-entry') === (answer === 'submit')`) refuses the same
    // answers for these six subjects, so this is not a fix to it: what the
    // spelling buys is a rule that reads one line per subject, which is what a
    // further subject, or one that takes both a yes and a submit, needs and what a
    // complement cannot say.
    return answer.answer === 'yes'
  }

  /** settleReply delivers a form's held answer, at most once: the window answers
   * the document's OK when its own flow has put the diff in it (`settle`) or when
   * the window goes away first, so the document never waits on a reply that will
   * not come. */
  function settleReply(entry: ConfirmEntry, reply: AnswerReply): void {
    const waiting = entry.pending
    entry.pending = null
    if (waiting !== null) waiting(reply)
  }

  /** finish is the one path to a terminal answer, and the decision it carries is
   * given at most once per window: an answer already given is not given again.
   *
   * The close that follows it is not a cancel, and it happens **whether or not**
   * the decision was already given: the licence editor is the one window that
   * stays open on its answer (ED2a -- the verdict is drawn under the field the
   * key was pasted into, and the operator reads it there), so Escape, the close
   * box and its own Close reach here with the decision already made and still
   * have to take the window off the screen. Without that, an answered licence
   * window would be one nothing could close at all.
   *
   * A window that is already gone is not closed again: `close()` on a destroyed
   * window throws, and the path that reaches here with one is the `closed`
   * listener's. */
  function finish(entry: ConfirmEntry, answer: SettingsEditorAnswer): void {
    if (entry.state !== 'answered') {
      entry.state = 'answered'
      settleReply(entry, { ok: false, reason: CONFIRM_NOT_SETTLED })
      entry.decide(answer)
    }
    if (!entry.window.isDestroyed()) entry.window.close()
  }

  /** takeBack is the operator's Cancel on a form whose OK is already with the
   * flow: that window has delivered its submit, so nothing more is delivered to
   * the flow (its own `settle` finds no window and the edit is cancelled with
   * nothing written), and the document's held answer is refused so it can draw
   * the sentence. It is rule 11's "cancel is the default" applied to the one
   * state the operator would otherwise be stuck in for the length of a dry
   * run. */
  function takeBack(entry: ConfirmEntry): AnswerReply {
    entry.state = 'answered'
    settleReply(entry, { ok: false, reason: CONFIRM_NOT_SETTLED })
    if (!entry.window.isDestroyed()) entry.window.close()
    return { ok: true, data: { answered: true } }
  }

  /**
   * licenceAnswer is the licence editor's OK (ED2a), and it is the one answer in
   * this module that reaches a **store** rather than a flow: the text the operator
   * pasted goes to the store's own `save` for the installation this window was
   * opened on, and what comes back is drawn under the field it was pasted into.
   *
   * **This is the door the key arrives at, and the bound is here** (D3549). While
   * `licence.save` was an operation the text crossed the renderer's IPC as its
   * `licenceKey` argument, and the decode held the length bound (`ipc.ts`); with
   * that operation gone the only path a key has is this one, from the confirmation
   * document's own top frame, and the bound moved with it. What is **not** repeated
   * here is the format: whether the three parts decode, whether the id is one this
   * build holds and whether the signature covers the payload are the verifier's
   * (`licence.ts`), and its sentence is the one the operator reads -- a second
   * grammar here would be a second copy of the format to drift from the first.
   *
   * The trim is the decode's own, and so is its reason: a key pasted out of a
   * mail or a document arrives with whitespace around it, and what is measured and
   * saved is the **trimmed** text, so what is verified, stored and handed to a
   * child is one spelling of the key.
   *
   * A refused key is answered as a refusal and the window **stays open on the same
   * field**: the operator reads the verifier's sentence where they pasted and
   * their next try is the one that counts. A kept key decides the flow with
   * `kept`, answers the document with the state it is now in, and leaves the
   * window on the verdict -- the decision is given once and the window goes away
   * when the operator closes it.
   */
  function licenceAnswer(entry: ConfirmEntry, value: string | null): AnswerReply {
    const save = entry.licenceSave
    // A licence window with no store behind it is a window this process did not
    // build (the seam's `licence` is the only way to set one), so this is a
    // refusal and never a write of nothing.
    if (save === null) return { ok: false, reason: CONFIRM_ANSWER_REFUSAL }
    const pasted = (value ?? '').trim()
    if (pasted.length > MAX_LICENCE_KEY_LENGTH) {
      return { ok: false, reason: `the key is longer than ${String(MAX_LICENCE_KEY_LENGTH)} characters` }
    }
    if (pasted === '') return { ok: false, reason: 'paste the key before keeping it' }
    const saved = save(pasted)
    if (!saved.ok) return { ok: false, reason: saved.reason }
    const sentence = licenceKeptSentence(saved.reply)
    entry.state = 'answered'
    entry.decide({ kind: 'kept', sentence })
    return { ok: true, data: { kept: true, sentence } }
  }

  deps.ipcMain.handle(confirmChannel('fields'), (event) => {
    const entry = entryFor(event)
    if (entry === null) return { ok: false, reason: SENDER_REFUSAL }
    return { ok: true, data: entry.subject }
  })

  deps.ipcMain.handle(confirmChannel('answer'), (event, raw) => {
    const entry = entryFor(event)
    if (entry === null) return { ok: false, reason: SENDER_REFUSAL }
    const answer = readAnswer(raw)
    if (answer === null) return { ok: false, reason: CONFIRM_ANSWER_REFUSAL }
    if (entry.state === 'answered') {
      // An answered window is on its way out, and one of them is still on
      // screen: the licence editor keeps its window open on the verdict it drew
      // (ED2a), so the no its Close button sends is what takes it away. Every
      // other answer to an answered window decides nothing more.
      if (entry.subject.kind === 'licence-entry' && answer.answer === 'no') {
        if (!entry.window.isDestroyed()) entry.window.close()
        return { ok: true, data: { answered: true } }
      }
      return { ok: false, reason: CONFIRM_ALREADY_ANSWERED }
    }
    // A form whose OK has arrived is not answered again while its own flow runs
    // the dry run: what the operator can still do is take it back, and that
    // closes the window without the flow being told anything new.
    if (entry.state === 'submitted') {
      if (answer.answer !== 'no') return { ok: false, reason: CONFIRM_ALREADY_ANSWERED }
      return takeBack(entry)
    }
    if (!phaseTakes(entry.subject, answer)) return { ok: false, reason: CONFIRM_PHASE_REFUSAL }
    // The readiness delay is on the answers that move the edit on -- a yes and a
    // submit -- and never on a no. A no is the window's own way out and is
    // answered at the instant it is clicked, delay or no delay: what the delay
    // protects is a spend, and an operator who wants out of a window that just
    // appeared under their pointer must never have to wait for it.
    if (answer.answer !== 'no' && now() < entry.readyAt) return { ok: false, reason: CONFIRM_NOT_YET }
    // The widening's tick, on the yes alone and for the delay's reason: a no is
    // the way out and needs no tick. It is checked here rather than only in the
    // document because a document that forgot to draw the tick would otherwise
    // raise a limit on one click -- the tick is D1109's own answer to a stray
    // click, and the main process is where it can be enforced whatever the
    // document does.
    if (answer.answer === 'yes' && !widenAnswerable(entry.subject, answer.ticked === true)) {
      return { ok: false, reason: CONFIRM_TICK_NEEDED }
    }
    if (answer.answer === 'submit-fields') {
      // The Manage write's entry form's OK (ED3): the values are held and handed
      // to the write's own flow, exactly as the settings form's one value is --
      // the window stays on the form until the flow settles it on the dry run's
      // diff or gives up.
      entry.state = 'submitted'
      return new Promise<AnswerReply>((resolve) => {
        entry.pending = resolve
        entry.decide({ kind: 'submitted-fields', values: answer.values })
      })
    }
    if (answer.answer === 'submit') {
      // The licence editor's OK is the one submit that reaches a **store** rather
      // than a flow, and it is answered here rather than held: the verdict is
      // what the operator is waiting for under the field (ED2a).
      if (entry.subject.kind === 'licence-entry') return licenceAnswer(entry, answer.value)
      // The window **stays open on the form** and the answer is held: the flow
      // it is handed to runs the dry run and then either settles this same
      // window on the diff (`settle`, which resolves this promise ok) or gives
      // up (`close`, which resolves it refused). Holding it is what makes the
      // document's one read of `fields()` after its OK show the dry run's own
      // diff rather than a form the flow has not reached yet.
      entry.state = 'submitted'
      return new Promise<AnswerReply>((resolve) => {
        entry.pending = resolve
        entry.decide({ kind: 'submitted', value: answer.value })
      })
    }
    finish(entry, answer.answer === 'yes' ? { kind: 'confirmed' } : { kind: 'declined' })
    return { ok: true, data: { answered: true } }
  })

  // Every permission is denied on this window's own session, once, here at
  // creation rather than per `open`: the denial is a property of the session the
  // window is built on, so it is in place before the first window exists and a
  // second window reuses it. It is not `buildHardenedWindow`'s call because that
  // path creates its own window and its own load, and this module reads the
  // window's `webContents` once and attaches listeners of its own between
  // construction and the load (see `open`).
  denyEveryPermission(deps.session)

  /**
   * openWindow builds the window, installs every gate on it and returns: it is
   * the one implementation behind both of the seams below, because the launch's
   * one question and the settings editor's two are the **same window**
   * (D1115, D2902). `decide` is this process's own delivery -- what the launch
   * adapter and the settings flow each wrap -- and it is called with the answer
   * the window's gates let through and with nothing else.
   */
  function openWindow(
    subject: OpenSubject,
    decide: (answer: SettingsEditorAnswer) => void,
    licenceSave: ((key: string) => LicenceSaveResult) | null = null,
  ): void {
      const window = new deps.BrowserWindow(
        confirmOptions(confirmPreloadPath(deps.appPath), deps.parent(), deps.session),
      )
      // Read the window's `webContents` once, here, while it is alive: every
      // listener below (and the `closed` one especially) has to be able to name
      // it after the window is destroyed, and the getter throws by then.
      const contents = window.webContents
      const entry: ConfirmEntry = {
        subject,
        decide,
        window,
        contents,
        state: 'asking',
        licenceSave,
        pending: null,
        readyAt: Number.POSITIVE_INFINITY,
      }
      entries.set(contents, entry)

      // The readiness delay is measured here, from the two events that mean the
      // window is on screen and in front: `show` fires when it is put on screen
      // and `focus` when it takes the keyboard -- including when the operator
      // comes back to it, which starts the delay over. The delay runs from
      // whichever of the two came last, so a window that is shown and never
      // focused still becomes answerable: focus is not required to answer, and
      // requiring it would make a window Electron never focuses one that no
      // answer can ever reach (see `readyAt`). It is deliberately not a timer in
      // the page: the page is the document whose late arrival is the hazard, and
      // a document shown late, or never shown, must not be able to time its own
      // answerability.
      const startDelay = (): void => {
        entry.readyAt = now() + CONFIRM_READY_DELAY_MS
      }
      window.on('show', startDelay)
      window.on('focus', startDelay)

      // The three denials every window of this app gets: no navigation, no
      // popup and no `<webview>`, on this window's own `webContents`.
      installWebContentsSecurity(contents)

      // And the title stays this process's: Electron applies a page's `<title>`
      // over the one the window was constructed with, and this window's title
      // says which window it is.
      window.on('page-title-updated', (event) => {
        denyPageTitleUpdate(event)
      })

      // Cancel is the default, and this is where it is enforced: Enter and
      // Escape are the window's own two ways out, both declined, whatever
      // modifiers they carry. Only a click on the window's own confirming
      // button -- which arrives as `answer({answer:'yes'})` on the channel above
      // -- confirms, and only a deliberate click on the form's OK starts a dry
      // run. A key press during a dry run is the cancel every other one is, and
      // the flow finds no window to settle.
      contents.on('before-input-event', (event, input) => {
        if (input.type !== 'keyDown') return
        if (input.key !== 'Enter' && input.key !== 'Escape') return
        event.preventDefault()
        finish(entry, { kind: 'declined' })
      })

      // The served root answers a path it does not hold with a **404 text
      // response**, and `loadURL` *resolves* on that: a console packaged without
      // the document would show the operator `no such file in the bundle` in a
      // window that never cancels. So the navigation's own status is read here,
      // from the status Electron reports for the response the handler returned.
      // A code that is not a number -- Electron's `-1`, for a response code it
      // could not read -- is not a refusal: a document that loaded must not be
      // cancelled by a check that could not tell.
      contents.on('did-navigate', (_event, _url, code) => {
        if (typeof code === 'number' && code >= 400) finish(entry, { kind: 'declined' })
      })

      // `closed` is every path by which the window goes away -- the operator's
      // close box, a parent that closed, a decision above -- and a window that
      // went away without an answer is the operator declining. `contents` rather
      // than `window.webContents`: the window is destroyed by the time this runs,
      // and the getter would throw before either line below it.
      window.on('closed', () => {
        entries.delete(contents)
        finish(entry, { kind: 'declined' })
      })

      window.once('ready-to-show', () => {
        // A window already decided and closed does not get to show itself: the
        // 404 above can arrive before the first paint.
        if (entry.state === 'answered') return
        window.show()
      })

      // A load that **rejects** -- a scheme that was never registered, an aborted
      // navigation, a window destroyed under it -- is a cancel rather than a
      // window left open: `show` is on `ready-to-show`, so a load that failed
      // that way would leave a window nobody can see and nobody can close,
      // holding this launch's run id and its installation's slot for the life of
      // the process. The 404 is not this path; it is the `did-navigate` check
      // above.
      void window.loadURL(deps.entryUrl).catch(() => {
        finish(entry, { kind: 'declined' })
      })
  }

  return Object.freeze({
    open(subject: ConfirmSubject, decide: (yes: boolean, reason?: string) => void): void {
      // The launch's seam is one yes-or-no, and a launch window is only ever
      // answered with one: a `submit` to it is refused above
      // (`CONFIRM_PHASE_REFUSAL`), so `confirmed` is the only answer that means
      // yes here. The launch passes no reason of its own -- a decline the
      // operator made is the cancel sentence -- which is the seam's own contract.
      openWindow(subject, (answer) => {
        decide(answer.kind === 'confirmed')
      })
    },

    /**
     * ask is the settings editor's first phase (D2902): the window opens on the
     * entry form, and `decide` is delivered the form's own answer -- the value or
     * the reset the operator typed, or the decline. The window stays open on the
     * form until the flow that called this either settles it on the dry run's
     * diff (`settle`) or closes it.
     */
    ask(subject: SettingsEntryView, decide: (answer: SettingsEditorAnswer) => void): void {
      openWindow(subject, decide)
    },

    /**
     * askAdd is the Manage write's first phase (ED3), and it is `ask` one screen
     * over: the window opens on the write's entry form -- the write's heading and
     * the fields the operator fills in -- and `decide` is delivered the form's
     * values or the decline. The window stays open on the form until the write's
     * own flow settles it on the dry run's diff (`settleAdd`) or closes it.
     */
    askAdd(subject: ManageAddEntryView, decide: (answer: SettingsEditorAnswer) => void): void {
      openWindow(subject, decide)
    },

    /**
     * showOutcome is the fleet halt's outcome phase (D3701): the same window,
     * opened on the line a finished halt ended with -- a halt that happened, or a
     * kill the CLI refused -- and one Close button. It is opened by
     * `main/halt.ts`'s factory through `HaltDeps.showOutcome`, so a halt asked for
     * from the native menu (which draws no line of its own) is still reported.
     *
     * Nothing is answered here: the Close is the `no` that takes the window away,
     * and `phaseTakes` refuses every other answer to it. The `decide` is a no-op
     * for the same reason -- there is no flow waiting on this window -- and it is
     * passed rather than left out because `openWindow` is one path for every
     * subject.
     */
    showOutcome(view: HaltOutcomeView): void {
      openWindow(view, () => undefined)
    },

    /**
     * licence is the licence editor's one question (ED2a): the window opens on
     * the key's own view -- the project, and the one secret field -- and `decide`
     * is delivered `kept` once the store has taken the key and `declined` on every
     * other way out.
     *
     * **`save` is this process's, and it is the whole of why the key never crosses
     * the renderer's IPC** (D3549): the flow hands it in, the window calls it from
     * its own answer path with the text its own top frame sent, and the document
     * that typed the key is answered with a sentence rather than with anything it
     * could read a key back out of. A window opened without one refuses every
     * submit (`licenceAnswer`), because a lane with no store is not a lane this
     * window may invent.
     */
    licence(
      subject: LicenceEntryView,
      save: (key: string) => LicenceSaveResult,
      decide: (answer: SettingsEditorAnswer) => void,
    ): void {
      openWindow(subject, decide, save)
    },

    /**
     * settle is the settings editor's second phase, and it is what makes D2902's
     * one modal true: the **same** window that took the value is given the dry
     * run's diff, so the operator reads the diff, the two layers and the exact
     * argv where they typed, without a second window and without a second answer
     * being asked for in another one.
     *
     * It answers whether the window took it, and false is what tells the flow to
     * cancel the edit rather than write: the window is gone (the operator
     * declined or closed it), or its OK is still with the flow and it is not a
     * form -- a window that has already been settled included, so one edit
     * settles once. The document reads the diff through the same `fields()` it
     * read the form through: the reply this delivers is what tells it to.
     *
     * The readiness delay **restarts here**, and that is not a second rule but
     * the first one applied to the question that just appeared: the confirming
     * button is drawn into a window that is already open, under the pointer that
     * has just clicked OK, so the second click of one double-click would land on
     * the button that appeared where the first one was. A yes still waits
     * `CONFIRM_READY_DELAY_MS` after the question was put, which is what rule 12
     * asks for; a no still waits for nothing.
     */
    settle(id: string, subject: SettingsConfirmView): boolean {
      for (const entry of entries.values()) {
        if (confirmSubjectID(entry.subject) !== id) continue
        if (entry.state !== 'submitted' || entry.subject.kind !== 'settings-entry') return false
        if (subject.project !== entry.subject.project) return false
        entry.subject = subject
        entry.state = 'asking'
        entry.readyAt = now() + CONFIRM_READY_DELAY_MS
        settleReply(entry, { ok: true, data: { settled: true } })
        return true
      }
      return false
    },

    /**
     * settleAdd is the Manage write's second phase (ED3), `settle` one screen
     * over: the **same** window that took the fields is given the dry run's diff,
     * so the operator reads the claim (or the entry), the steps the write saves
     * and the exact argv where they typed. It answers whether the window took it,
     * and false is what tells the write's flow to cancel rather than write.
     *
     * The guard is the settings settle's with the two subject pairs of the
     * Manage writes: a started form of the matching write, in the same
     * installation, and the diff's project the form's own -- so a models diff can
     * never settle an image form.
     */
    settleAdd(id: string, subject: ModelsAddView | ImageAddView): boolean {
      const wanted =
        subject.kind === 'models-add'
          ? 'models-add-entry'
          : subject.kind === 'image-add'
            ? 'image-add-entry'
            : null
      if (wanted === null) return false
      for (const entry of entries.values()) {
        if (confirmSubjectID(entry.subject) !== id) continue
        if (entry.state !== 'submitted' || entry.subject.kind !== wanted) return false
        if (subject.project !== entry.subject.project) return false
        entry.subject = subject
        entry.state = 'asking'
        entry.readyAt = now() + CONFIRM_READY_DELAY_MS
        settleReply(entry, { ok: true, data: { settled: true } })
        return true
      }
      return false
    },

    /**
     * close is rule 11's "an installation removed or re-chosen while the window is
     * open closes the window as a cancel", and its settings-edit half: the caller
     * names the window's own subject identity (`confirmSubjectID`) -- a run id for
     * a launch, `settingsConfirmID(project)` for an edit -- and the window goes
     * away declined, with no reason of its own -- the operator answered nothing,
     * so the sentence is the cancel sentence.
     *
     * An id with no window open is **not** a cancel and nothing here decides: an
     * answer that has already arrived and a window that never opened are both
     * states where the caller is settled or on its way to being settled, and a
     * close that decided anyway would be a second decision on a spent subject.
     * The settings flow calls it for the window it opened on the way out of every
     * path, which is also how a form whose dry run refused is taken off the
     * screen.
     */
    close(id: string): void {
      for (const entry of entries.values()) {
        if (confirmSubjectID(entry.subject) !== id) continue
        finish(entry, { kind: 'declined' })
        return
      }
    },
  })
}
