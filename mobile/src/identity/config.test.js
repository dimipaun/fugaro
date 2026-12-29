// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The identity project's public values (mobile plan, S1).

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { API_KEY_PATTERN, IDENTITY_API_KEY_VARIABLE } from '../../app.config.js';

test('the service and the project are the ones every project pins', async () => {
  const { IDENTITY_SERVICE } = await import('./config.js');
  const pins = readFileSync(new URL('../../../internal/assertion/pinned.go', import.meta.url), 'utf8');
  assert.ok(pins.includes(`"${IDENTITY_SERVICE.url}/.well-known/keyset.jws"`));
  assert.ok(pins.includes(`"https://securetoken.google.com/${IDENTITY_SERVICE.projectId}"`));
});

test('the API key is the committed one, and the variable overrides it', async () => {
  const saved = process.env[IDENTITY_API_KEY_VARIABLE];
  try {
    delete process.env[IDENTITY_API_KEY_VARIABLE];
    assert.match((await import('./config.js?unset')).IDENTITY_SERVICE.apiKey, API_KEY_PATTERN);
    process.env[IDENTITY_API_KEY_VARIABLE] = '';
    assert.match((await import('./config.js?empty')).IDENTITY_SERVICE.apiKey, API_KEY_PATTERN);
    process.env[IDENTITY_API_KEY_VARIABLE] = 'synthetic';
    assert.equal((await import('./config.js?set')).IDENTITY_SERVICE.apiKey, 'synthetic');
  } finally {
    if (saved === undefined) delete process.env[IDENTITY_API_KEY_VARIABLE];
    else process.env[IDENTITY_API_KEY_VARIABLE] = saved;
  }
  // Metro inlines only the literal spelling, so a computed read is undefined on a phone.
  const source = readFileSync(new URL('./config.js', import.meta.url), 'utf8');
  assert.ok(source.includes(`process.env.${IDENTITY_API_KEY_VARIABLE}`));
});
