// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The licence editor: the flow behind `licence.editor.open` (the
// console-fixes-late-nov plan's ED2a, D3549, F14, F33).
//
// **What this module is.** One paste of one key, in one window: the confirmation
// window is opened on a `LicenceEntryView`, the operator types the key into its
// one secret field, and OK hands the text to this process's own store
// (`licence-store.ts`, `save`), which verifies it and keeps it or refuses it and
// changes nothing. The verdict -- the verifier's own sentence for a key that does
// not hold up, or the state the kept key answers -- comes back to the same
// window and is drawn under the field, so the operator corrects a mistyped paste
// where they typed it. A refused key leaves the window open **on the field** and
// a kept one leaves it open **on the verdict** -- the decision is given once, and
// what takes such a window away is the operator closing it.
//
// **The key never crosses the renderer's IPC** (D3549). It travels only from the
// confirm window's own top frame to this process, which is where `save` is
// called; `licence.save` is gone from the surface, so no dashboard document can
// carry a key at all. The window's own bound on the text is the one the decode
// used to hold (`MAX_LICENCE_KEY_LENGTH`, now checked on the answer path in
// `confirm.ts`).
//
// **It answers in every mode**, like the key screen it replaces
// (`docs/lapse-read-only/spec.md`): it is the lapse's way out, so it is on no
// reduced view and carries no `refusedAfterLapse` -- the operator has to be able
// to reach the field that takes a renewal exactly when nothing else works.

import type { LicenceReply, LicenceSaveResult } from './licence-store'
import type { LicenceEntryView } from './launch'
import type { SettingsEditorAnswer } from './settingsedit'

/**
 * LICENCE_CONFIRM_PREFIX and licenceConfirmID are the licence window's own
 * identity, and they live here rather than in `confirm.ts` so that this module --
 * which the window's module imports -- stays free of Electron: nothing here reads
 * a window, and the project is the whole of what the two modules share.
 *
 * The prefix is its own so that a close meant for one question's window reaches
 * that window and never another question's about the same project
 * (`settingsConfirmID`'s reason).
 */
export const LICENCE_CONFIRM_PREFIX = 'licence:'

/** licenceConfirmID is the identity of the window one installation's key opens. */
export function licenceConfirmID(project: string): string {
  return LICENCE_CONFIRM_PREFIX + project
}

/** LICENCE_EDITOR_CANCELLED is this module's sentence for a paste the operator
 * did not finish: the window was answered no, closed, or the installation moved
 * while it was open. It never says the verifier refused anything. */
export const LICENCE_EDITOR_CANCELLED = 'the licence key was not changed: nothing was written'

/** LICENCE_EDITOR_BUSY is the refusal for a second paste of the same
 * installation while one window is already open: two windows would be two writes
 * of one store the second of which is built on a key the first has not kept. */
export const LICENCE_EDITOR_BUSY =
  'a licence key for this installation is already open: answer that window before starting a second'

/** LICENCE_EDITOR_UNBUILT is what a paste meets before `main` has built the
 * confirmation window. `DECLINED_UNBUILT`'s sentence for this question, and a
 * state of this process rather than one an operator reads. */
export const LICENCE_EDITOR_UNBUILT = 'the licence editor is not built yet'

/**
 * LICENCE_KEPT_WORDS is the verdict for a key the store took, in this console's
 * own words: **the state the licence is now in**, because "kept" is a mechanism
 * where an operator's question is what their licence reads as, and the window has
 * no read of its own to answer that with.
 *
 * The states are the reply's own five. Two of them cannot arrive here -- a
 * store refuses a paste rather than keeping a key it cannot verify, so neither
 * `none` nor `refused` follows a successful save -- and they are spelled anyway,
 * because a table with holes would be a verdict this module left to a caller to
 * guess at.
 */
const LICENCE_KEPT_WORDS: Readonly<Record<LicenceReply['state'], string>> = Object.freeze({
  none: 'the key was kept and this installation now holds one',
  valid: 'the key was kept and the licence is valid',
  grace: 'the key was kept; the licence is in its grace period',
  expired: 'the key was kept, but the licence has already expired',
  refused: 'the key was kept, but the console cannot read its own licence record',
})

/** licenceKeptSentence is that verdict for the reply one save answered with. */
export function licenceKeptSentence(reply: LicenceReply): string {
  return LICENCE_KEPT_WORDS[reply.state]
}

/** LicenceEditorOutcome is what `licence.editor.open` answers the screen with: a
 * sentence and whether the key was kept. The kept case is the store's own state
 * sentence; every other case is this module's or the verifier's. */
export interface LicenceEditorOutcome {
  readonly ok: boolean
  readonly sentence: string
}

/** refused is the one spelling of an outcome that kept nothing. */
function refused(sentence: string): LicenceEditorOutcome {
  return Object.freeze({ ok: false, sentence })
}

/**
 * LicenceConfirmer is the seam `createConfirmWindow` fills for this flow: one
 * question, one phase. `licence` opens the window on the key's own view and is
 * handed the `save` this flow wants the window to call on OK -- so the store is
 * reached from the window's own answer path, and never from a value a renderer
 * sent -- and a `decide` the window calls once, with `kept` on a key the store
 * took and `declined` on every other way out. `close` is the seam's second half,
 * unchanged: an installation removed or re-chosen while the window is open closes
 * it as a cancel.
 */
export interface LicenceConfirmer {
  licence(
    subject: LicenceEntryView,
    save: (key: string) => LicenceSaveResult,
    decide: (answer: SettingsEditorAnswer) => void,
  ): void
  close(id: string): void
}

/** LicenceEditorDeps is everything the flow is built from. */
export interface LicenceEditorDeps {
  /** project is the active installation, read at open time: the key is kept for
   * the installation this console is driving and for no other. */
  readonly project: () => string
  /** save verifies a pasted key and keeps it, or refuses it and changes nothing.
   * It is `licence-store.ts`'s own `save`, bound to the active project and to the
   * clock at the call site (`src/main/index.ts`). */
  readonly save: (project: string, key: string) => LicenceSaveResult
  readonly confirmer: LicenceConfirmer
}

/** LicenceEditorRunner is what the entry point wires the operation to. */
export interface LicenceEditorRunner {
  open(): Promise<LicenceEditorOutcome>
  /** cancelFor is D1115's "an installation change cancels the window", reached
   * from the two places the rail learns an installation moved. */
  cancelFor(project: string): void
}

/**
 * createLicenceEditor builds the flow over its dependencies. The one map is its
 * whole state: the installations whose **paste is in flight**, which is what
 * makes `LICENCE_EDITOR_BUSY` true of a second open.
 *
 * A paste that was kept leaves its window on screen with the verdict under the
 * field, and the map does not hold it (the paste is over, and the key is in the
 * store). So the flow closes a project's earlier window on its way into a new
 * one, and at most one licence window per installation is ever open -- the
 * window's own `close` taking an id with nothing open as the no-op it already is.
 */
export function createLicenceEditor(deps: LicenceEditorDeps): LicenceEditorRunner {
  const editing = new Set<string>()

  async function open(): Promise<LicenceEditorOutcome> {
    const project = deps.project()
    if (editing.has(project)) return refused(LICENCE_EDITOR_BUSY)
    editing.add(project)
    const id = licenceConfirmID(project)
    let kept = false
    // The window an earlier paste of this installation left on its verdict goes
    // away here, so this paste's window takes its place rather than sitting
    // beside it. An id with no window open is not a close of anything.
    deps.confirmer.close(id)
    try {
      const subject: LicenceEntryView = Object.freeze({ kind: 'licence-entry' as const, project })
      const answer = await new Promise<SettingsEditorAnswer>((resolve) => {
        let decided = false
        const settle = (value: SettingsEditorAnswer): void => {
          if (decided) return
          decided = true
          resolve(value)
        }
        try {
          deps.confirmer.licence(subject, (key) => deps.save(project, key), settle)
        } catch {
          // A confirmer that throws is a window that did not open: the paste
          // declines rather than waiting for an answer nothing will give.
          settle({ kind: 'declined' })
        }
      })
      if (answer.kind === 'kept') {
        kept = true
        return Object.freeze({ ok: true, sentence: answer.sentence })
      }
      return refused(LICENCE_EDITOR_CANCELLED)
    } finally {
      // A kept key's window **stays** where the verdict was drawn: the operator
      // reads it under the field they pasted into and closes it themselves (the
      // document turns its button into a Close on that answer). Every other way
      // out has already taken the window away -- a no, a close, a cancel -- so
      // the close here is the no-op the window's own `close` makes of an id with
      // nothing open.
      if (!kept) deps.confirmer.close(id)
      editing.delete(project)
    }
  }

  return Object.freeze({
    open,
    cancelFor(project: string): void {
      // Unconditional, and not gated on the map above: a kept key's window is
      // still on screen when this arrives, and it is an installation the
      // operator has just left. The close of an id with nothing open decides
      // nothing and closes nothing.
      deps.confirmer.close(licenceConfirmID(project))
    },
  })
}

/**
 * DECLINING_LICENCE_EDITOR is the fail-closed default: the runner this process
 * starts with, before `main` has built anything, over no store and no window.
 * Every open is declined with `LICENCE_EDITOR_UNBUILT` and every cancel is
 * nothing, so there is no state for an operation that arrives too early to touch.
 */
export const DECLINING_LICENCE_EDITOR: LicenceEditorRunner = Object.freeze({
  open: (): Promise<LicenceEditorOutcome> => Promise.resolve(refused(LICENCE_EDITOR_UNBUILT)),
  cancelFor: (): void => undefined,
})
