// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The accounts screen's one door (mobile sign-in plan, task S4): the controller
// (`controller.js`) and the tree it is drawn as (`screen.js`).
//
// `src/accounts/` is something else: D114's installations. The accounts here
// are the signed-in identities of `src/identity/` (D2790).

export { ACCOUNT_STATES, NOTICES, accountTitles, createAccounts } from './controller.js';
export { ACCOUNTS_SCREEN, createAccountsScreen } from './screen.js';
