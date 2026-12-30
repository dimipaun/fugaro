// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.

// The app entry's share wiring (mobile identity and pairing plan, Task X3;
// D2788). `receive.js` is pure and `receive.test.js` drives it with a fake
// payload; this file is what makes the other half a fact -- that a share from
// another app really reaches the composer. The entry cannot be imported here
// (no Expo on this machine, Global Constraint 10), so it is read: the app must
// import the receiver's door, use the plugin's hook, and call `receive` with
// what the hook hands over. The checker is controlled on a mutated source
// first, so a green run says it could have failed.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const ENTRY = readFileSync(new URL('../../index.js', import.meta.url), 'utf8');

// The comments come out first: this file's own prose and `receive.js`'s discuss
// the mailbox and the hook, and a mention in prose is not an import (the same
// `code()` shape `src/boundary.test.js` uses, and the same limitation: it is
// not a parser).
const code = (text) => text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1');

/** What the wiring must do, as a predicate a planted source can fail. */
function wired(text) {
  const src = code(text);
  return {
    receiver: /import\s*\{[^}]*\bcreateShareReceiver\b[^}]*\}\s*from\s*'\.\/src\/share\/index\.js'/.test(src),
    hook: /import\s*\{[^}]*\buseShareIntent\b[^}]*\}\s*from\s*'expo-share-intent'/.test(src),
    composer: /createComposer\s*\(/.test(src),
    overComposer: /createShareReceiver\s*\(\s*\{\s*composer\s*\}\s*\)/.test(src),
    receive: /shareReceiver\.receive\s*\(\s*shareIntent\s*\)/.test(src),
    // `resetShareIntent` in the list loads the share again on every render, which hangs the app.
    once: /\}, \[hasShareIntent, shareIntent\]\);/.test(src),
    // The shell calls it on every screen (`src/app/root.test.js`), so a share that comes in the demo is not missed.
    drawn: /createRoot\(\{[^]*?\buseShared,/.test(src),
    // The hook needs a subscribe that returns its teardown. `composer.subscribe`
    // answers C2's `{ok, unsubscribe}`, so handing it to `useSyncExternalStore`
    // straight would return the wrong thing and leak the listener past every
    // unmount -- the door must be `subscribeDraft`, and it must return the
    // composer's `unsubscribe`.
    subscribeDoor: /useSyncExternalStore\(\s*subscribeDraft\s*,\s*composer\.text\s*\)/.test(src),
    // #7318: the plugin's hook reads a link only when it is the share extension's
    // own, and the gate has judged the link before the hook sees it. Android's
    // half ignores links, so it stays on there.
    gate: /const \{ url \} = useEvent\(linking, 'onURLReceived', [^;]*;\s*const \{[^}]*\} = useShareIntent\(\{\s*resetOnBackground: false,\s*disabled: Platform\.OS === 'ios' && !isShareLink\(url\),?\s*\}\)/.test(src),
    unsubscribe: /subscribed\.ok === true \? subscribed\.unsubscribe/.test(src),
  };
}

test('the entry wires the plugin hook to the receiver over one composer', () => {
  const check = wired(ENTRY);
  assert.deepEqual(
    Object.entries(check).filter(([, ok]) => !ok).map(([name]) => name),
    [],
    'every half of the share wiring is in mobile/index.js',
  );
});

test('the checker is controlled: a source missing the hook is caught', () => {
  // The positive control: the same text with the one line that reaches the
  // module removed must come back unwired, so the case above cannot pass on a
  // checker that matches anything.
  const planted = ENTRY.replace("import { useShareIntent } from 'expo-share-intent';", '');
  assert.equal(wired(planted).hook, false);
  assert.equal(wired(ENTRY).hook, true);
  assert.equal(wired(ENTRY.replace('[hasShareIntent, shareIntent]', '[hasShareIntent, shareIntent, resetShareIntent]')).once, false);
  assert.equal(wired(ENTRY.replace('!isShareLink(url)', 'false')).gate, false);
  assert.equal(wired(ENTRY.replace('shareReceiver.receive(shareIntent)', 'noop()')).receive, false);
  // The teardown must be the door's, not `composer.subscribe` itself, and the
  // door must return the composer's `unsubscribe` rather than the wrapper.
  assert.equal(wired(ENTRY).subscribeDoor, true);
  assert.equal(wired(ENTRY).unsubscribe, true);
  assert.equal(
    wired(ENTRY.replace(
      'useSyncExternalStore(subscribeDraft, composer.text)',
      'useSyncExternalStore(composer.subscribe, composer.text)',
    )).subscribeDoor,
    false,
  );
  assert.equal(
    wired(ENTRY.replace('subscribed.ok === true ? subscribed.unsubscribe', 'subscribed')).unsubscribe,
    false,
  );
});

test('the share path sends nothing', () => {
  // `receive` loads the composer; the send is `src/mailbox`'s client and is not
  // reachable from here. The composer is X2's store, and the only entry call it
  // gets is a render of its current draft -- no `.send(` anywhere in the file.
  assert.equal(/\.send\s*\(/.test(code(ENTRY)), false, 'the entry calls no send');
});
