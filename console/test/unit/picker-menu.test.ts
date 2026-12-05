// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The native File and Fleet menus (console-fixes December plan, AM1; D3701-D3703,
// pinned by the plan's AM1 row and its global constraints table).
//
// **What is asserted here is the template, and nothing behind it.** The halt
// item's click calls whatever handler it was given -- the same gated surface the
// IPC half uses in the shipped entry point, proven end to end by AM4 -- so this
// file holds what a unit test can hold on its own: the handler runs, the item is
// disabled where the kill view is withheld or there is no installation, and a
// throw from either door is shown rather than left as Electron's uncaught-error
// dialog over a running app.
//
// The picker door itself ("New Installation…") is the picker's own `open`, so
// this file only proves the item calls the callback it was handed; that the
// shipped callback is `open` is `index.ts`'s wiring, and the e2e tests drive it.

import { describe, expect, it, vi } from 'vitest'

import {
  ADD_PROJECT_ITEM_LABEL,
  FLEET_MENU_LABEL,
  FILE_MENU_LABEL,
  HALT_FLEET_ACCELERATOR,
  HALT_FLEET_ITEM_ID,
  HALT_FLEET_ITEM_LABEL,
  INSTALLATIONS_MENU_LABEL,
  NEW_INSTALLATION_ITEM_LABEL,
  installationsMenuTemplate,
} from '../../src/main/picker'
import type { FileMenuOptions, FleetMenuOptions } from '../../src/main/picker'
import { classifyCliVersion, unreadableCompatibility } from '../../src/shared/version'
import type { CliCompatibility } from '../../src/shared/version'

/** MenuItem is the slice of Electron's built item these cases read. */
interface MenuItem {
  readonly id?: string
  readonly label?: string
  readonly role?: string
  readonly accelerator?: string
  readonly enabled?: boolean
  readonly click?: () => void
  readonly submenu?: readonly MenuItem[]
}

/** OK is the handshake this console is built against, so nothing is withheld.
 * REDUCED is `dev`, which withholds every view including kill; REFUSED is an
 * unreadable line, whose `hidden` holds all three as well. The three are the
 * states the halt item's `enabled` rule turns on. */
const OK: CliCompatibility = classifyCliVersion('0.13.0')
const REDUCED: CliCompatibility = classifyCliVersion('dev')
const REFUSED: CliCompatibility = unreadableCompatibility('the binary did not answer')

/** template builds the menu with a Fleet and File menu, and answers its top
 * level. The picker's own callbacks are inert: these cases are about the two
 * menus D3701-D3703 add. */
function template(options: {
  readonly fleet?: FleetMenuOptions
  readonly file?: FileMenuOptions
}): readonly MenuItem[] {
  return installationsMenuTemplate({
    appName: 'Fugaro console',
    onOpen: () => undefined,
    onQuit: () => undefined,
    ...(options.fleet === undefined ? {} : { fleet: options.fleet }),
    ...(options.file === undefined ? {} : { file: options.file }),
  }) as readonly MenuItem[]
}

/** fleetMenu and fileMenu are the two top-level menus by label; a menu the entry
 * point did not hand over answers `undefined`. */
function fleetMenu(items: readonly MenuItem[]): MenuItem | undefined {
  return items.find((item) => item.label === FLEET_MENU_LABEL)
}

function fileMenu(items: readonly MenuItem[]): MenuItem | undefined {
  return items.find((item) => item.label === FILE_MENU_LABEL)
}

/** haltItem is the halt item, named by its id: a label is copy and may be
 * reworded, and this is the id the plan's red step names. */
function haltItem(items: readonly MenuItem[]): MenuItem | undefined {
  return fleetMenu(items)?.submenu?.find((item) => item.id === HALT_FLEET_ITEM_ID)
}

/** haltItemFor is the halt item for one Fleet state, which is the whole of what
 * the disabled cases vary. */
function haltItemFor(
  state: Pick<FleetMenuOptions, 'compatibility' | 'active'>,
  handler: () => unknown = () => undefined,
): MenuItem | undefined {
  return haltItem(template({ fleet: { halt: handler, refused: () => undefined, ...state } }))
}

/** fileItem is one File menu item by its label. */
function fileItem(items: readonly MenuItem[], label: string): MenuItem | undefined {
  return fileMenu(items)?.submenu?.find((item) => item.label === label)
}

describe('the Fleet menu', () => {
  it('calls the handler it is given', () => {
    // The entry point hands it the surface's gated `fleet.halt`, so the menu and
    // IPC pass one gate (D3701); what this case holds is that the click reaches
    // it at all, and with no argument a renderer could have chosen.
    const halt = vi.fn()
    const item = haltItemFor({ compatibility: OK, active: true }, halt)
    expect(item, HALT_FLEET_ITEM_ID).toBeDefined()
    item?.click?.()
    expect(halt).toHaveBeenCalledTimes(1)
    expect(halt.mock.calls).toEqual([[]])
  })

  it('is disabled in reduced mode, refused mode and with no installation', () => {
    // D3701's three states: the kill view withheld (`hidesView` is `true` for
    // the refused mode too) and no installation to halt. The enabled state is
    // asserted beside them so a rule that disabled everything could not pass.
    expect(haltItemFor({ compatibility: REDUCED, active: true })?.enabled).toBe(false)
    expect(haltItemFor({ compatibility: REFUSED, active: true })?.enabled).toBe(false)
    expect(haltItemFor({ compatibility: OK, active: false })?.enabled).toBe(false)
    expect(haltItemFor({ compatibility: OK, active: true })?.enabled).toBe(true)
  })

  it('shows a thrown refusal', async () => {
    // A gate refusal is a throw, and the gated handler is async, so it can also
    // arrive as a rejected promise. Both are shown and neither reaches Electron
    // as an uncaught error.
    const shown: string[] = []
    const refused = (message: string): void => {
      shown.push(message)
    }
    const state = { compatibility: OK, active: true, refused } as const

    const sync = haltItem(
      template({
        fleet: {
          ...state,
          halt: () => {
            throw new Error('this console withholds that view for the fugaro it is driving')
          },
        },
      }),
    )
    expect(() => sync?.click?.()).not.toThrow()
    expect(shown).toEqual(['this console withholds that view for the fugaro it is driving'])

    shown.length = 0
    const async = haltItem(
      template({
        fleet: { ...state, halt: () => Promise.reject(new Error('the licence key has lapsed')) },
      }),
    )
    async?.click?.()
    expect(shown).toEqual([])
    await new Promise<void>((resolve) => {
      setTimeout(resolve, 0)
    })
    expect(shown).toEqual(['the licence key has lapsed'])
  })

  it('carries a three-modifier accelerator', () => {
    // The shortcut cannot be pressed by accident (D3702): three modifiers, and
    // `CmdOrCtrl` so the same template serves macOS, Windows and Linux. A press
    // only opens the confirmation window, which still needs a click on Halt.
    const item = haltItemFor({ compatibility: OK, active: true })
    expect(item?.label).toBe(HALT_FLEET_ITEM_LABEL)
    expect(HALT_FLEET_ITEM_LABEL).toBe('Halt Fleet…')
    expect(HALT_FLEET_ACCELERATOR).toBe('CmdOrCtrl+Alt+Shift+H')
    expect(item?.accelerator).toBe(HALT_FLEET_ACCELERATOR)
  })

  it('is absent when the entry point hands over no Fleet menu', () => {
    // A picker built without the shipped surface (another unit test's) carries no
    // Fleet menu, which is what keeps the older app-menu assertions unchanged.
    expect(fleetMenu(template({}))).toBeUndefined()
  })
})

describe('the File menu', () => {
  it('calls onAddProject and shows its refusal', () => {
    // main's door answers a sentence when the console has nowhere to draw the
    // wizard (`addProjectRefusal`), and the item shows it; `undefined` is the
    // ordinary answer and shows nothing.
    const shown: string[] = []
    const onAddProject = vi.fn(() => 'this console is still reading its fugaro: try again in a moment')
    const items = template({
      file: { onNewInstallation: () => undefined, onAddProject, refused: (m) => shown.push(m) },
    })
    fileItem(items, ADD_PROJECT_ITEM_LABEL)?.click?.()
    expect(onAddProject).toHaveBeenCalledTimes(1)
    expect(shown).toEqual(['this console is still reading its fugaro: try again in a moment'])

    const quiet = template({
      file: { onNewInstallation: () => undefined, onAddProject: () => undefined, refused: (m) => shown.push(m) },
    })
    fileItem(quiet, ADD_PROJECT_ITEM_LABEL)?.click?.()
    expect(shown).toHaveLength(1)
  })

  it('carries New Installation…, which opens the picker', () => {
    const onNewInstallation = vi.fn()
    const items = template({
      file: { onNewInstallation, onAddProject: () => undefined, refused: () => undefined },
    })
    expect(FILE_MENU_LABEL).toBe('File')
    expect(fileMenu(items)?.submenu?.map((item) => item.label)).toEqual([
      NEW_INSTALLATION_ITEM_LABEL,
      ADD_PROJECT_ITEM_LABEL,
    ])
    expect(NEW_INSTALLATION_ITEM_LABEL).toBe('New Installation…')
    expect(ADD_PROJECT_ITEM_LABEL).toBe('Add Project…')
    fileItem(items, NEW_INSTALLATION_ITEM_LABEL)?.click?.()
    expect(onNewInstallation).toHaveBeenCalledTimes(1)
  })

  it('is absent when the entry point hands over no File menu', () => {
    expect(fileMenu(template({}))).toBeUndefined()
  })
})

describe('the app menu', () => {
  it('still carries Installations… as its own door, beside the new menus', () => {
    // D3703 adds the File menu; it does not remove the app menu's item, which the
    // e2e helpers and the older unit tests still name.
    const items = template({
      fleet: { halt: () => undefined, compatibility: OK, active: true, refused: () => undefined },
      file: { onNewInstallation: () => undefined, onAddProject: () => undefined, refused: () => undefined },
    })
    expect(INSTALLATIONS_MENU_LABEL).toBe('Installations…')
    expect(items[0]?.submenu?.some((item) => item.label === INSTALLATIONS_MENU_LABEL)).toBe(true)
    expect(items.slice(-2).map((item) => item.role)).toEqual(['editMenu', 'windowMenu'])
  })
})
