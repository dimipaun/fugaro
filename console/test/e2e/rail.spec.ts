// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The installation rail and its issue view, in the real window (owner's design
// ruling of 2026-10-25): the console never shows a picker screen; every
// installation the CLI lists is a row in the rail, readable or not; a row the
// console cannot read carries a warning mark and opens its issue in the main
// area -- one plain sentence first, the CLI's own text behind a disclosure.
//
// The projects are invented (`aurora`, `orbit`), and the CLI is the stub
// (`test/fixtures/bin/fugaro`): a seeded override names it, so rule 4 resolves
// it first whatever the machine has installed.

import { join } from 'node:path'

import { expect, test } from '@playwright/test'
import type { ElectronApplication, Page } from '@playwright/test'

import { NEW_INSTALLATION_ITEM_LABEL, PICKER_ENTRY_URL } from '../../src/main/picker'
import { APP_ENTRY_URL } from '../../src/main/protocol'
import { CLI_VERSION_BUILT_AGAINST } from '../../src/shared/version'
import { installCliStub } from '../support/cliStub'
import type { CliStub } from '../support/cliStub'
import { launchConsole } from '../support/launch'

const consoleDir = join(__dirname, '..', '..')

/** openPickerFromFileMenu clicks the File menu's "New Installation…" -- the door
 * the switcher's foot used to carry (D3703, AM5) -- and answers the picker's
 * page. */
async function openPickerFromFileMenu(app: ElectronApplication): Promise<Page> {
  const opened = app.waitForEvent('window')
  const clicked = await app.evaluate(({ Menu }, label) => {
    for (const top of Menu.getApplicationMenu()?.items ?? []) {
      for (const item of top.submenu?.items ?? []) {
        if (item.label === label) {
          item.click()
          return true
        }
      }
    }
    return false
  }, NEW_INSTALLATION_ITEM_LABEL)
  expect(clicked, `the application menu has no ${NEW_INSTALLATION_ITEM_LABEL} item`).toBe(true)
  const picker = await opened
  await picker.waitForLoadState('domcontentloaded')
  return picker
}

const AURORA_ID = '0123456789abcdef'
const ORBIT_ID = 'fedcba9876543210'

/** ORBIT_LINE is the stub's own warning line for a config it could not read
 * (`seedInstallationsList`'s `unreadable:` prefix). */
const ORBIT_LINE = '/Users/owner/.config/fugaro/projects/orbit.yaml could not be read: permission denied'

test.describe('the installation rail, in the real window', () => {
  let stub: CliStub

  test.afterEach(() => {
    stub?.remove()
  })

  test('lists every installation, marks the unreadable one, and opens its issue in the main area', async () => {
    stub = installCliStub(CLI_VERSION_BUILT_AGAINST)
    stub.seedInstallationsList(['aurora', 'unreadable:orbit'])
    stub.seedInstallations([{ id: AURORA_ID, project: 'aurora', binaryPath: join(stub.dir, 'fugaro') }], AURORA_ID)
    const app = await launchConsole({ args: stub.launchArgs(consoleDir), env: stub.env })
    try {
      const page = await app.firstWindow()
      await page.waitForLoadState('domcontentloaded')
      expect(page.url()).toBe(APP_ENTRY_URL)

      const rail = page.locator('aside.console-rail')
      const rows = rail.locator('button.console-rail-row')
      await expect(rows).toHaveCount(2)
      await expect(rail.locator('span.console-rail-name')).toHaveText(['aurora', 'orbit'])
      // The readable one is open and selected; the other is idle.
      await expect(rows.nth(0)).toHaveAttribute('aria-selected', 'true')
      await expect(rows.nth(1).locator('span.console-rail-state')).toHaveAttribute('data-state', 'idle')

      // The mark: a glyph with an accessible name, on the unreadable row alone.
      // The rail is the switcher's menu since the header replaced it (2026-10-28),
      // and a folded menu's rows are out of the accessibility tree.
      await page.locator('button.console-switcher-button').click()
      await expect(rows.nth(0).locator('span.console-rail-warning')).toHaveCount(0)
      const mark = rows.nth(1).locator('span.console-rail-warning')
      await expect(mark).toHaveText('⚠')
      await expect(mark).toHaveAttribute('role', 'img')
      await expect(page.getByRole('img', { name: /^warning: edit .*orbit\.yaml: permission denied/ })).toHaveCount(1)

      // No picker window opened by itself: the dashboard is the only window.
      expect(app.windows()).toHaveLength(1)

      await rows.nth(1).click()
      const issue = page.locator('div.console-panel section.installation-issue')
      await expect(issue).toHaveCount(1)
      await expect(issue.locator('h1.installation-issue-headline')).toHaveText('orbit')
      await expect(issue.locator('p.installation-issue-sentence')).toHaveText(
        'edit /Users/owner/.config/fugaro/projects/orbit.yaml: permission denied. Then run fugaro doctor --project orbit.',
      )
      await expect(issue.locator('code.installation-issue-command')).toHaveText('fugaro doctor --project orbit')
      // The CLI's own text is behind the disclosure, closed until asked for.
      const details = issue.locator('details.installation-issue-details')
      await expect(details.locator('pre.installation-issue-lines')).toBeHidden()
      await details.locator('summary.installation-issue-summary').click()
      await expect(details.locator('pre.installation-issue-lines')).toHaveText(ORBIT_LINE)
      // No banner: the issue is the main area, and nothing is drawn above it.
      await expect(page.locator('section.console-skew')).toHaveCount(0)
      await expect(rows.nth(1)).toHaveAttribute('aria-selected', 'true')

      // The nav leads back to the dashboard.
      await page.locator('nav.console-views button[data-view="live"]').click()
      await expect(issue).toHaveCount(0)
      await expect(rows.nth(0)).toHaveAttribute('aria-selected', 'true')

      // The switcher's foot carries no add door (D3703, AM5): the File menu's
      // "New Installation…" is the one way to add one, and it opens the picker.
      await page.locator('button.console-switcher-button').click()
      await expect(rail.locator('button.console-rail-add')).toHaveCount(0)
      const picker = await openPickerFromFileMenu(app)
      expect(picker.url()).toBe(PICKER_ENTRY_URL)
    } finally {
      await app.close()
    }
  })

  test('opens on the issue when no installation can be read, keeps the remembered choice, and reads nothing', async () => {
    stub = installCliStub(CLI_VERSION_BUILT_AGAINST)
    stub.seedInstallationsList(['unreadable:orbit'])
    stub.seedInstallations([{ id: ORBIT_ID, project: 'orbit', binaryPath: join(stub.dir, 'fugaro') }], ORBIT_ID)
    const app = await launchConsole({ args: stub.launchArgs(consoleDir), env: stub.env })
    try {
      const page = await app.firstWindow()
      await page.waitForLoadState('domcontentloaded')
      expect(page.url()).toBe(APP_ENTRY_URL)
      const issue = page.locator('div.console-panel section.installation-issue')
      await expect(issue).toHaveCount(1)
      await expect(issue.locator('h1.installation-issue-headline')).toHaveText('orbit')
      // The remembered row is saved, so the issue view can remove it.
      await expect(issue.locator('button.installation-issue-remove')).toHaveText('Remove from this console')
      await expect(page.locator('aside.console-rail span.console-rail-warning')).toHaveCount(1)
      // Nothing was read for a console that cannot read its installation: the
      // Live screen was never drawn.
      await expect(page.locator('div.console-panel section.live')).toHaveCount(0)
    } finally {
      await app.close()
    }
  })

  test('with no installation at all, draws the onboarding and an empty rail with no add door', async () => {
    stub = installCliStub(CLI_VERSION_BUILT_AGAINST)
    const app = await launchConsole({ args: stub.launchArgs(consoleDir), env: stub.env })
    try {
      const page = await app.firstWindow()
      await page.waitForLoadState('domcontentloaded')
      expect(page.url()).toBe(APP_ENTRY_URL)
      const onboarding = page.locator('div.console-panel section.installation-onboarding')
      await expect(onboarding.locator('h1.installation-onboarding-title')).toHaveText('Set up your first installation')
      // The wizard, and not the command line (SW3b, D2904): the six questions
      // are drawn and the operator is asked for no secret here.
      await expect(onboarding.locator('section.console-wizard')).toHaveCount(1)
      await expect(onboarding.locator('div.console-wizard-question')).toHaveCount(6)
      await expect(onboarding.locator('code.installation-onboarding-command')).toHaveCount(0)
      // No Live refusal in its place.
      await expect(page.locator('div.console-panel section.console-unavailable')).toHaveCount(0)
      const rail = page.locator('aside.console-rail')
      await expect(rail.locator('button.console-rail-row')).toHaveCount(0)
      await page.locator('button.console-switcher-button').click()
      await expect(rail.locator('p.console-rail-empty')).toBeVisible()
      // No add door in the foot (D3703, AM5): the File menu's "New
      // Installation…" opens the picker instead.
      await expect(rail.locator('button.console-rail-add')).toHaveCount(0)
      const picker = await openPickerFromFileMenu(app)
      expect(picker.url()).toBe(PICKER_ENTRY_URL)
    } finally {
      await app.close()
    }
  })

  test('removing the open installation opens the next readable one at once, through its own handshake', async () => {
    stub = installCliStub(CLI_VERSION_BUILT_AGAINST)
    // `aurora` is the console's own record, remembered and stale (readable, with
    // a warning); the CLI lists `orbit`. Removing `aurora` leaves `orbit`.
    stub.seedInstallationsList(
      ['orbit'],
      ["aurora's shared config was last checked 83h2m41s ago, over the 24h0m0s the reader refreshes it within"],
    )
    stub.seedInstallations(
      [
        { id: AURORA_ID, project: 'aurora', binaryPath: join(stub.dir, 'fugaro') },
        { id: ORBIT_ID, project: 'orbit', binaryPath: join(stub.dir, 'fugaro') },
      ],
      AURORA_ID,
    )
    const app = await launchConsole({ args: stub.launchArgs(consoleDir), env: stub.env })
    try {
      const page = await app.firstWindow()
      await page.waitForLoadState('domcontentloaded')
      const rows = page.locator('aside.console-rail button.console-rail-row')
      // The CLI's rows first, then the console's own records it did not list.
      await expect(page.locator('aside.console-rail span.console-rail-name')).toHaveText(['orbit', 'aurora'])
      await expect(rows.nth(1)).toHaveAttribute('aria-selected', 'true')
      await page.locator('button.console-switcher-button').click()
      await rows.nth(1).click()
      const issue = page.locator('div.console-panel section.installation-issue')
      await expect(issue.locator('p.installation-issue-sentence')).toContainText('fugaro doctor --project aurora')
      const reopened = app.waitForEvent('window')
      await issue.locator('button.installation-issue-remove').click()
      const next = await reopened
      await next.waitForLoadState('domcontentloaded')
      expect(next.url()).toBe(APP_ENTRY_URL)
      await expect(next.locator('aside.console-rail span.console-rail-name')).toHaveText(['orbit'])
      await expect(next.locator('aside.console-rail button.console-rail-row')).toHaveAttribute('aria-selected', 'true')
      await expect(next.locator('section.console-installation p.installation-project')).toContainText('orbit')
      await expect.poll(() => app.windows().filter((window) => !window.isClosed()).length).toBe(1)
    } finally {
      await app.close()
    }
  })
})
