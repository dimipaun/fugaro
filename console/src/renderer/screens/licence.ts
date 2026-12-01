// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The licence key, as a section of the Project tab: what the verifier makes of
// the key the installation already holds, and the Edit control that opens the
// window a renewed key is pasted into (the subscriptions plan's S2.7; the design
// is `docs/licensing/licence-key.md`, whose "Storage and hand-off (F41)" table
// is the row this screen exists for; the Edit pattern is D3536).
//
// **The console's row of F41's table is a store of its own on the machine, one
// per installation, and the operator's route into it is the dialog.** This
// module reads the store back: `licence.read` answers what the *verifier* sees
// of the key the active installation holds -- the state and the claim set, or
// the sentence that refuses it -- and `licence.editor.open` opens the
// confirmation window whose one secret field a key is pasted into. The key never
// crosses this module and never reaches the renderer's IPC: it travels from the
// window's own top frame to the store, which verifies it before anything is kept
// (`src/main/licence-store.ts`, S2.4's verifier).
//
// **The key itself is never drawn, and never comes back.** The read carries no
// key text: it answers a state and a claim set. So this screen has nothing to
// redact and nothing to copy -- what an operator reads here is a tier, an
// organisation, a seat count and two days, which is exactly what the design says
// a key *is* (`docs/licensing/licence-key.md`, "the claim set").
//
// **No link, and no host of this project's own.** The screen carries no anchor,
// no URL and no "where to buy one" sentence: console code names no host of the
// project's own (the plan's own rule for this task), and the two operations
// behind this section read the console's own store and open its own window
// rather than reaching anything. An installation with no key is a state and not
// an error (`docs/lapse-read-only/spec.md` section 2), so the section offers the
// Edit control and says nothing about an address.
//
// **The screen is never gated, and this module knows nothing about a lapse.**
// "The key screen in particular is never gated" is that design's rule for it --
// a state a user cannot walk out of is a state that traps them -- so the section
// draws whatever state the verifier answers (`valid`, `grace`, `expired` or none
// at all) and keeps the Edit control in every one of them: the dialog is what
// walks an installation out of a lapse.
//
// Nothing here touches an element outside the host it is handed, reads a
// document's field without checking its type, or draws a string that did not
// come from `putText` or from one of this file's own constants.

import { sanitizeRefusal } from '../../shared/sanitize'
import type { TextClass } from '../../shared/sanitize'
import { putText } from '../app'
import type { ElementLike } from '../app'
import { REFUSAL_UNREADABLE } from './degraded'

/** ScreenElement and ScreenFactory are the drawing surface, declared here as
 * every screen declares its own: the entry's `DomScreenFactory` is assignable to
 * it, and so is the test document's. */
export interface ScreenElement extends ElementLike {
  readonly tag: string
  append(child: ScreenElement): void
  childNodes(): readonly ScreenElement[]
}

export interface ScreenFactory {
  create(tag: string): ScreenElement
}

// ---------------------------------------------------------------------------
// The section's own vocabulary.
// ---------------------------------------------------------------------------

/** LICENCE_CLASS is the panel itself, and it carries the `projects-` prefix
 * because the tab it lands in is the Project tab: the theme's hook selector is
 * keyed by the screen a panel belongs to. */
export const LICENCE_CLASS = 'projects-licence'

export const LICENCE_TITLE_CLASS = 'projects-licence-title'
export const LICENCE_STATE_CLASS = 'projects-licence-state'
export const LICENCE_SOURCE_CLASS = 'projects-licence-source'
export const LICENCE_WORD_CLASS = 'projects-licence-word'
export const LICENCE_BECAUSE_CLASS = 'projects-licence-because'
export const LICENCE_CLAIMS_CLASS = 'projects-licence-claims'
export const LICENCE_TERM_CLASS = 'projects-licence-term'
export const LICENCE_VALUE_CLASS = 'projects-licence-value'
export const LICENCE_EDIT_CLASS = 'projects-licence-edit'

/** LICENCE_OPERATION and LICENCE_EDITOR_OPERATION are the two operations this
 * section draws, in the surface's own spellings (`src/main/ipc.ts`, S2.7):
 * `licence.read` is the panel's own read, and `licence.editor.open` is the
 * window the Edit control opens (D3549). Both are rows of that table whose
 * `command` is `null`: the console keeps the key itself, so there is no argv for
 * a key to be in -- which is S2.1's hand-off read from this side, and the "never
 * in argv" case the store's own test asserts one layer down. */
export const LICENCE_OPERATION = 'licence.read'
export const LICENCE_EDITOR_OPERATION = 'licence.editor.open'

/** LICENCE_SOURCE is what the panel names as its source, the way every panel of
 * this console names its own (design section 6.2). There is no command line to
 * name -- the two operations above spawn nothing -- so it names the store
 * instead, in this console's own words. */
export const LICENCE_SOURCE = 'the console’s own licence store'

/** LICENCE_TITLE is the panel's heading, the console's own words. */
export const LICENCE_TITLE = 'Licence key'

/** LICENCE_BUSY is the section's mark while its read is out. */
export const LICENCE_BUSY = 'Reading the licence key…'

/** LICENCE_EDIT_WORD is the Edit control's word: it opens the confirmation
 * window a renewed key is pasted into (`licence.editor.open`). Nothing here says
 * where a key comes from -- the section names no address (the plan's own rule
 * for this task). */
export const LICENCE_EDIT_WORD = 'Edit'

/** LICENCE_NO_KEY_WORD is what an installation with no key is drawn as. It is a
 * real state and not an error: a console newly installed as a subscription build
 * has none, and an installation that has never been given a key is not broken. */
export const LICENCE_NO_KEY_WORD = 'no key'

/** LICENCE_REFUSED_WORD is the state of an installation that **holds a key
 * nothing verifies**: a file written by something other than this console, or a
 * key whose id this build does not hold. It is drawn as a state rather than as
 * an absent key, because the two ask different things of the operator -- this
 * one wants a working key pasted over it. */
export const LICENCE_REFUSED_WORD = 'refused'

/** LICENCE_STATE_WORDS are the verifier's three states in this console's own
 * words (S2.1's states). A state word outside this table is not drawn as itself:
 * it is a document this build does not read, which is the shape refusal below,
 * so a fourth state a later CLI grew is a sentence rather than a word an
 * operator would have to interpret. */
export const LICENCE_STATE_WORDS: Readonly<Record<string, string>> = Object.freeze({
  valid: 'valid',
  grace: 'in grace',
  expired: 'expired',
})

/** LICENCE_TERMS are the claim set's fields in this console's words, in the
 * order they are drawn. They are the five a reader of a key needs, plus the
 * feature list when the document carries one; a field the document leaves out
 * draws no row at all rather than an empty cell. */
export const LICENCE_ORGANISATION_TERM = 'Organisation'
export const LICENCE_TIER_TERM = 'Tier'
export const LICENCE_SEATS_TERM = 'Seats'
export const LICENCE_ISSUED_TERM = 'Issued'
export const LICENCE_EXPIRES_TERM = 'Expires'
export const LICENCE_FEATURES_TERM = 'Features'

/** LICENCE_SHAPE_BECAUSE is the refusal for an answer that arrived and is not
 * the shape this section reads: a decoder that guessed would be a decoder that
 * draws a member out of a reply that does not mean it (reconciliation section
 * 5). */
export const LICENCE_SHAPE_BECAUSE =
  'the console answered something that is not a licence state: no state word and no claim set, so none of it is drawn here'

/** LICENCE_ABSENT_BECAUSE is the refusal for a read that produced nothing at
 * all: the bridge itself answered `null`, which is what a member that is missing
 * or that failed to answer looks like from here. */
export const LICENCE_ABSENT_BECAUSE =
  'the console’s own store did not answer, so what this installation holds is not known here'

/**
 * LicenceClaim is one drawn line of the claim set: the term in this console's
 * words, the value as the answer carried it, and the class the value is drawn
 * through. The class travels on the row because the values are not one kind of
 * string -- an organisation is free text (`sentence`: a domain, a name, or an
 * order's id), while a tier, a seat count, a day and the feature list are the
 * CLI's short rendered fields (`label`) -- and `putText` is the only door a
 * document's string has onto this screen.
 *
 * **An organisation is drawn as the claim set holds it, a domain included.**
 * `sentence` runs the free-text rules, and since D3213 (2026-11-21) those are
 * credential-only, so `acme.com` is drawn `acme.com` -- the key's own claim and
 * not a marker. No other class can be asked instead -- every other member of
 * `TEXT_CLASSES` is a validating class with a grammar of its own, and the
 * verifier checks no grammar on this value at all (`src/main/licence.ts`: a
 * string, and not empty) -- and the design states the consequence where it
 * describes this section. The row is drawn either way: what a domain costs is
 * nothing, and the fact that a key is installed is never in doubt.
 */
export interface LicenceClaim {
  readonly term: string
  readonly value: string
  readonly textClass: TextClass
}

/**
 * LicenceModel is the section's model: the word for the state the verifier
 * answered, the sentence beside it when there is one, the claim rows, and
 * whether the Edit control is offered.
 *
 * `because` is the reason **as it will be drawn**: `buildLicence` puts it
 * through `sanitizeRefusal` (`drawnRefusal`) before it is stored, so the drawing
 * writes a sentence this console produced and never an answer's own string.
 *
 * `accepts` is false in exactly one case -- a read that could not be made at
 * all. An installation with no key takes a renewed one through the dialog, and
 * so does one whose key does not verify: both are states an operator walks out
 * of by opening it, which is what "the key screen is never gated" means for this
 * section.
 */
export interface LicenceModel {
  readonly drawn: 'answer' | 'unavailable'
  readonly word: string
  readonly because: string | null
  readonly claims: readonly LicenceClaim[]
  readonly accepts: boolean
}

/** LicenceInputs is what the section is built from: the answer **as it
 * arrived** and the console's own sentence for a read that was refused. The
 * answer is read here rather than decoded elsewhere, because the section reads
 * its own reply -- it checks the state word and the members it draws, and
 * answers a refusal rather than claims it cannot vouch for. */
export interface LicenceInputs {
  readonly raw: unknown
  readonly because: string | null
}

/**
 * LicenceDrawn is what the drawing answers: the panel and the one control the
 * entry needs a handle on -- the Edit button that opens the dialog
 * (`licence.editor.open`, D3536). It is null where the read did not answer at
 * all, because a console that cannot keep a key must not offer a control that
 * could only ever refuse.
 */
export interface LicenceDrawn {
  readonly root: ScreenElement
  readonly edit: ScreenElement | null
}

/** objectAt is a value that is a JSON object, or null. */
function objectAt(raw: unknown): Record<string, unknown> | null {
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return null
  return raw as Record<string, unknown>
}

/** textAt is a value that is a JSON string, or null. */
function textAt(raw: unknown): string | null {
  return typeof raw === 'string' ? raw : null
}

/**
 * drawnRefusal is a reason as a screen may draw it: `sanitizeRefusal` and
 * nothing else, which is the one treatment of a sentence this console did not
 * compose (design section 6.3, `src/shared/sanitize.ts`). The verifier's
 * refusals come from the same CLI the other sections read refusals from, so they
 * take the same door: the free-text rules that used to draw
 * `roles/datastore.viewer` as `[redacted]` and eat the remedy went with D3213
 * (2026-11-21), while the credential rules still redact a key a child echoed. A
 * sentence too long for the console to read is
 * `REFUSAL_UNREADABLE` (`./degraded`, the console's one word for it) rather than
 * a cell the operator reads as the refusal.
 */
function drawnRefusal(because: string): string {
  const drawn = sanitizeRefusal(because, 'the reason this section has to draw')
  return drawn.ok ? drawn.text : REFUSAL_UNREADABLE
}

/** dayOf is a Unix second as the day it falls on, in UTC, or null when the
 * member is not a whole second. A claim set's two days are seconds since the
 * epoch and a screen that drew the number would draw a figure nobody reads; a
 * member that is not a number is no day at all rather than `Invalid Date` drawn
 * as a word. */
function dayOf(raw: unknown): string | null {
  if (typeof raw !== 'number' || !Number.isFinite(raw)) return null
  const at = new Date(raw * 1000)
  if (Number.isNaN(at.getTime())) return null
  return at.toISOString().slice(0, 10)
}

/** claimRows is the claim set as rows, in the order the terms are declared.
 * **Only members the answer actually carries are drawn**: a claim set with no
 * `features` draws no features row, and a row with no value would say the key
 * grants nothing. */
function claimRows(claims: Record<string, unknown>): readonly LicenceClaim[] {
  const rows: LicenceClaim[] = []
  const organisation = textAt(claims['organisation'])
  if (organisation !== null) {
    rows.push({ term: LICENCE_ORGANISATION_TERM, value: organisation, textClass: 'sentence' })
  }
  const tier = textAt(claims['tier'])
  if (tier !== null) rows.push({ term: LICENCE_TIER_TERM, value: tier, textClass: 'label' })
  const seats = claims['seats']
  if (typeof seats === 'number' && Number.isFinite(seats)) {
    rows.push({ term: LICENCE_SEATS_TERM, value: String(seats), textClass: 'label' })
  }
  const issued = dayOf(claims['issued'])
  if (issued !== null) rows.push({ term: LICENCE_ISSUED_TERM, value: issued, textClass: 'label' })
  const expires = dayOf(claims['expires'])
  if (expires !== null) rows.push({ term: LICENCE_EXPIRES_TERM, value: expires, textClass: 'label' })
  const features = claims['features']
  if (Array.isArray(features)) {
    const named = features.filter((one): one is string => typeof one === 'string')
    if (named.length > 0) {
      rows.push({ term: LICENCE_FEATURES_TERM, value: named.join(', '), textClass: 'label' })
    }
  }
  return rows
}

/**
 * buildLicence turns the read's own answer into this section's model.
 *
 * **Three rules are decided here and nowhere else.**
 *
 *   - **a state word this build does not know withholds everything**, rather
 *     than drawing the word itself: the verifier's states are a closed set
 *     (`LICENCE_STATE_WORDS`), and a fourth one a later CLI grew is a reply this
 *     build does not read -- drawn as itself it would be a word an operator has
 *     to interpret, and drawn with claims it would be this console vouching for
 *     a state it does not understand.
 *   - **a key that does not verify is a state and not an absent key**
 *     (`LICENCE_REFUSED_WORD`): the installation holds something and nothing
 *     verifies it, which is a different fact from holding nothing, and the
 *     answer's own sentence is drawn beside it. The Edit control stays, because
 *     the way out of this state is a renewed key through the dialog.
 *   - **a read that could not be made offers no Edit** (`accepts`): the console
 *     refused to answer -- the one case being a machine where it may not keep its
 *     records at all (`refusedLicenceStore`, `src/main/licence-store.ts`) -- and
 *     a control that could only ever refuse would be a control that lied.
 *
 * It touches no element, so every one of those is testable in plain Node.
 */
export function buildLicence(inputs: LicenceInputs): LicenceModel {
  if (inputs.because !== null) {
    return {
      drawn: 'unavailable',
      word: '',
      because: drawnRefusal(inputs.because),
      claims: [],
      accepts: false,
    }
  }
  const answer = objectAt(inputs.raw)
  if (answer === null) {
    return {
      drawn: 'unavailable',
      word: '',
      because: drawnRefusal(LICENCE_ABSENT_BECAUSE),
      claims: [],
      accepts: false,
    }
  }
  const state = textAt(answer['state'])
  if (state === 'none') {
    return { drawn: 'answer', word: LICENCE_NO_KEY_WORD, because: null, claims: [], accepts: true }
  }
  if (state === 'refused') {
    const reason = textAt(answer['reason'])
    return {
      drawn: 'answer',
      word: LICENCE_REFUSED_WORD,
      because: drawnRefusal(reason ?? LICENCE_SHAPE_BECAUSE),
      claims: [],
      accepts: true,
    }
  }
  const word = state === null ? undefined : LICENCE_STATE_WORDS[state]
  const claims = objectAt(answer['claims'])
  if (word === undefined || claims === null) {
    return {
      drawn: 'unavailable',
      word: '',
      because: drawnRefusal(LICENCE_SHAPE_BECAUSE),
      claims: [],
      accepts: false,
    }
  }
  return { drawn: 'answer', word, because: null, claims: claimRows(claims), accepts: true }
}

/** make is one element of a class, in the shape every screen of this console
 * declares it: variadic, so a call site passes this file's own class constants
 * and nothing else. */
function make(factory: ScreenFactory, tag: string, ...classes: string[]): ScreenElement {
  const element = factory.create(tag)
  if (classes.length > 0) element.setAttribute('class', classes.join(' '))
  return element
}

/** literal writes one of this file's own words. An answer's string never reaches
 * it: those go through `putText` (`../app.ts`) or through `drawnRefusal`. */
function literal(element: ScreenElement, text: string): ScreenElement {
  element.textContent = text
  return element
}

/** claimLine is one row of the claim set: the term in this file's own words and
 * the value through `putText` with the class the row declares. */
function claimLine(factory: ScreenFactory, claim: LicenceClaim, list: ScreenElement): void {
  const term = make(factory, 'dt', LICENCE_TERM_CLASS)
  literal(term, claim.term)
  list.append(term)
  const value = make(factory, 'dd', LICENCE_VALUE_CLASS)
  putText(value, claim.value, claim.textClass, `the licence key’s ${claim.term.toLowerCase()}`)
  list.append(value)
}

/** claimList is the claim set, or no element at all when the answer carried no
 * claim this screen can draw: an empty list would draw a heading over nothing. */
function claimList(factory: ScreenFactory, model: LicenceModel): ScreenElement | null {
  if (model.claims.length === 0) return null
  const list = make(factory, 'dl', LICENCE_CLAIMS_CLASS)
  for (const claim of model.claims) claimLine(factory, claim, list)
  return list
}

/**
 * licenceEdit is the section's one control: a real `button` whose press the
 * entry binds to `licence.editor.open` (`LicenceDrawn.edit`, D3536). It carries
 * the operation on itself (`data-operation`), so a reader of the markup -- or a
 * test -- can see which dialog the press opens, the way every other section's
 * `data-operation` names its own read.
 *
 * It binds nothing here: the entry is the only place holding the bridge and the
 * section's lifecycle. There is no box in this file at all -- the key is typed
 * into the confirmation window's own secret field, from that window's top frame
 * to the store, so no `<input>` and no key text ever lives in the renderer.
 */
function licenceEdit(factory: ScreenFactory): ScreenElement {
  const edit = make(factory, 'button', LICENCE_EDIT_CLASS)
  edit.setAttribute('type', 'button')
  edit.setAttribute('data-operation', LICENCE_EDITOR_OPERATION)
  literal(edit, LICENCE_EDIT_WORD)
  return edit
}

/**
 * renderLicence draws the whole section -- the panel's own name, whether the
 * read landed, what it names as its source, the state the verifier answered, the
 * sentence beside it when there is one, the claim set when there is one, and the
 * Edit control -- and answers the one control the wiring needs.
 *
 * **The Edit control is drawn only when the model accepts a key** (`buildLicence`):
 * a console whose store refused to answer offers no control that could only
 * refuse.
 */
export function renderLicence(factory: ScreenFactory, model: LicenceModel): LicenceDrawn {
  const root = make(factory, 'section', LICENCE_CLASS)
  root.setAttribute('data-operation', LICENCE_OPERATION)
  const title = make(factory, 'h2', LICENCE_TITLE_CLASS)
  literal(title, LICENCE_TITLE)
  root.append(title)
  const state = make(factory, 'span', LICENCE_STATE_CLASS)
  literal(state, model.drawn === 'answer' ? 'read' : 'not read')
  root.append(state)
  const source = make(factory, 'span', LICENCE_SOURCE_CLASS)
  literal(source, LICENCE_SOURCE)
  root.append(source)
  if (model.drawn === 'answer') {
    const word = make(factory, 'p', LICENCE_WORD_CLASS)
    literal(word, model.word)
    root.append(word)
  }
  if (model.because !== null) {
    // The reason is drawn, not paraphrased: `buildLicence` already put it
    // through `sanitizeRefusal` (`drawnRefusal`), so this is a sentence this
    // console produced.
    const because = make(factory, 'p', LICENCE_BECAUSE_CLASS)
    literal(because, model.because)
    root.append(because)
  }
  const claims = claimList(factory, model)
  if (claims !== null) root.append(claims)
  if (!model.accepts) return { root, edit: null }
  const edit = licenceEdit(factory)
  root.append(edit)
  return { root, edit }
}

/**
 * fillLicence draws the section into the host the tab gave it, and it is one
 * read's filler: `licence.read` lands apart from the tab's other reads, so this
 * panel is drawn the moment its answer arrives and nothing waits for another.
 *
 * It appends to the host and not to a slot inside itself: the mark of a read
 * that is still out belongs to the entry, in a slot of its own beside this
 * section (`renderBusy`, `../section.ts`), which is what keeps one read's mark
 * from taking another read's content down.
 */
export function fillLicence(
  factory: ScreenFactory,
  model: LicenceModel,
  host: ScreenElement,
): LicenceDrawn {
  const drawn = renderLicence(factory, model)
  host.append(drawn.root)
  return drawn
}
