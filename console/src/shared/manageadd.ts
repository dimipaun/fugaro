// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
//
// The model and image add forms' own shape and rules (the console-fixes-late-nov
// plan's ED3, D3536, F15).
//
// **Why this module sits in `src/shared/` and not beside a kind.** The two forms
// are drawn by the confirmation window, whose document is built in the main
// process but rendered in the sandboxed renderer, and this module imports
// neither: nothing here reads a window, a file or a clock. The field lists are
// the one definition both halves agree on -- `main/modelsadd.ts` and
// `main/imageadd.ts` build the entry view from them, and
// `renderer/manage/kinds/models.ts` and `.../images.ts` name the same constants
// in their WriteAction -- so a field added to a write is added in one place.

/** ManageAddField is one value a Manage write's entry form collects, before any
 * child exists: the key the operation's own payload carries it under (`id`,
 * `route`, `priceIn`), and the console's own label for the field. Every one of
 * them is text the operator types, so there is no class here and nothing to
 * sanitize.
 *
 * `required` is what the window's OK is drawn on: a required field that is empty
 * leaves OK disabled, and an optional one that is empty sends no member at all
 * rather than an empty string. It is the client pre-check R5 asks for and never
 * the decision -- the CLI refuses what it refuses, and its sentence is what the
 * operator reads.
 */
export interface ManageAddField {
  readonly key: string
  readonly label: string
  readonly required: boolean
}

/** MODELS_ADD_FIELDS is `models add`'s four values, keyed as `models.add.plan`'s
 * payload carries them and labelled as the CLI names them. The two rates are
 * optional: a model the built-in catalog already prices needs neither, and the
 * CLI refuses a half-given pair with its own sentence -- which is why the form
 * does not pair them itself. */
export const MODELS_ADD_FIELDS: readonly ManageAddField[] = Object.freeze([
  { key: 'id', label: 'Model ID', required: true },
  { key: 'route', label: 'Route', required: true },
  { key: 'priceIn', label: 'Input $/M', required: false },
  { key: 'priceOut', label: 'Output $/M', required: false },
])

/** IMAGE_ADD_FIELDS is `image add`'s four values. The tags and the description
 * are optional -- an entry that covers no repository's needs lists none, and
 * `image ls` prints an entry with no description the same way. The definition is
 * `owner/name:path` and nothing else: `--inline` writes executable content from
 * a renderer's text and `--image` names an image that already exists, and neither
 * is a word this console may send. */
export const IMAGE_ADD_FIELDS: readonly ManageAddField[] = Object.freeze([
  { key: 'name', label: 'Entry name', required: true },
  { key: 'dockerfile', label: 'Built from (owner/name:path)', required: true },
  { key: 'tags', label: 'Tags', required: false },
  { key: 'description', label: 'Description', required: false },
])

/** MANAGE_ADD_ENTRY_TITLE and the two write words are the entry window's heading,
 * one per write, in the console's own words: what the fields below are for. */
export const MODELS_ADD_ENTRY_TITLE = 'Add a model'
export const IMAGE_ADD_ENTRY_TITLE = 'Add an image entry'

/** MANAGE_ADD_REQUIRED is what an empty required field is refused with, which is
 * the window's own pre-check for OK and never the CLI's sentence: what is
 * missing here is a value, and the CLI's reader never sees one. */
export const MANAGE_ADD_REQUIRED = 'this value is needed'

/**
 * ManageAddEntryView is the whole of what the confirmation window is shown
 * **before** the dry run: the write's heading and the fields the operator fills
 * in. It is the models/image half of the entry subject the settings editor
 * already uses (`src/shared/settingsentry.ts`), and it carries the same three
 * facts the window needs and nothing about the CLI: which write it is (the
 * heading), which installation it lands in (so an installation that moves closes
 * the window), and the fields.
 */
interface ManageAddEntryFacts {
  readonly project: string
  readonly title: string
  readonly fields: readonly ManageAddField[]
}

/** ManageAddEntryView is a **discriminated union** of the two writes' entry
 * subjects rather than one interface with a two-word `kind`: the window narrows
 * on the tag, and a union member whose tag is itself a union would not narrow --
 * which is what a screen branching on `kind` needs it to do. */
export type ManageAddEntryView =
  /** which write's window this is: the two are one window with two subjects, and
   * the discriminant is what the window's identity (`confirmSubjectID`) and the
   * diff that replaces it (`settle`) are matched by. */
  | (ManageAddEntryFacts & { readonly kind: 'models-add-entry' })
  | (ManageAddEntryFacts & { readonly kind: 'image-add-entry' })

/**
 * manageAddEntryError is why OK is disabled for what has been typed, or null
 * when it is enabled. It is a pure function of the field list and the values, so
 * the window that draws the button and the test that pins "OK is disabled until
 * every required field is filled" read the same rule without a window.
 *
 * It is a **pre-check for the button** and never the decision -- a value it
 * passes still reaches the CLI, whose own reader refuses what it refuses, and the
 * dry run is the authority at OK. An optional field left empty is always fine:
 * it sends no member at all, which is a different message from an empty one.
 */
export function manageAddEntryError(
  fields: readonly ManageAddField[],
  values: Readonly<Record<string, string>>,
): string | null {
  for (const field of fields) {
    if (!field.required) continue
    if ((values[field.key] ?? '').trim() === '') return MANAGE_ADD_REQUIRED
  }
  return null
}
