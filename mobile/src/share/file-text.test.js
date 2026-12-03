// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The share route's file reader (mobile identity and pairing plan, Task X3;
// D2788).
//
// `readFileText` is the one place a shared file's bytes are read, through React
// Native's built-in `fetch` (`file-text.js` says why, and `src/boundary.test.js`
// names the file on its network allow-list on purpose). The device's own fetch
// is not here, so it is stubbed -- the same way `src/identity/providers.test.js`
// and `src/demo/safety.test.js` drive theirs. The two answers `receive` acts on
// are the ones asserted: a URI to its text, and a URI that cannot be read to
// `null`, never a throw.

import assert from 'node:assert/strict';
import test from 'node:test';

import { readFileText } from './file-text.js';

test('readFileText reads a file URI, and answers null when it cannot', async () => {
  const real = globalThis.fetch;
  try {
    globalThis.fetch = async (uri) => ({ text: async () => `content of ${uri}` });
    assert.equal(await readFileText('file:///tmp/spec.md'), 'content of file:///tmp/spec.md');

    // A read that fails -- the file moved -- is `null`, not a throw: the
    // receiver names the file rather than dropping the share.
    globalThis.fetch = async () => {
      throw new Error('the file is gone');
    };
    assert.equal(await readFileText('file:///tmp/gone.md'), null);
  } finally {
    globalThis.fetch = real;
  }
});

test('a value that is not a file URI is nothing to read, and opens nothing', async () => {
  const real = globalThis.fetch;
  let called = 0;
  globalThis.fetch = async () => {
    called += 1;
    return { text: async () => 'x' };
  };
  try {
    for (const bad of ['', undefined, null, 42, { uri: 'file:///tmp/x' }]) {
      assert.equal(await readFileText(bad), null, `${String(bad)} is nothing to read`);
    }
    assert.equal(called, 0, 'no fetch is made for a value that is not a URI');
  } finally {
    globalThis.fetch = real;
  }
});
