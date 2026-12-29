// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Fugaro's identity project, as the app addresses it (mobile plan, S1). All
// three values are public.

export const IDENTITY_SERVICE = Object.freeze({
  /** The service `internal/assertion/pinned.go` pins the key set of. */
  url: 'https://fugaro-identity-nbpo4min6a-ul.a.run.app',
  projectId: 'fugaro-identity',
  /**
   * The project's Firebase web API key. The variable overrides it, and
   * `app.config.js` checks its shape. Metro inlines this exact spelling, so it
   * is never read through a computed name.
   */
  apiKey: process.env.EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY || 'AIzaSyB8ttXjM-x2y0v1BREgshqmXfudNfKNEn4',
});
