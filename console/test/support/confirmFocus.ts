// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.

import type { ElectronApplication } from '@playwright/test'

import { CONFIRM_ENTRY_URL } from '../../src/main/confirm'

/** focusConfirm gives the confirmation window the `focus` an operator's click
 * would. macOS sends neither `show` nor `focus` to a window of an inactive app
 * that other windows cover, as parallel workers' windows do, and Playwright's
 * click activates nothing: without this the readiness delay never starts and
 * every yes is refused. A window that really has the focus is left alone. */
export async function focusConfirm(app: ElectronApplication): Promise<void> {
  await app.evaluate(({ BrowserWindow }, url) => {
    const confirm = BrowserWindow.getAllWindows().find((window) => window.webContents.getURL() === url)
    if (confirm !== undefined && !confirm.isFocused()) confirm.emit('focus')
  }, CONFIRM_ENTRY_URL)
}
