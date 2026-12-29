// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The entry cannot be imported here (no Expo), so it is read, as
// `src/share/wiring.test.js` does: each piece below, missing, leaves the paired
// projects unread, undrawn or out of a sign-out with every other test green.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const ENTRY = readFileSync(new URL('../../index.js', import.meta.url), 'utf8');

const PIECES = [
  'createPairedProjects({ identities, list: new PairedListStore({ port: keychain }), projectStore, deviceKey, fetch })',
  "onProjects: (id) => startup.guard('opening the paired project', () => paired.paired(id))(),",
  'projects: projects.all,',
  'forgetProjects: projects.clear,',
  'onChanged: () => refreshPaired(),',
  'createProjects({ identities, projects, onAdd: () => pairing.signIn(), onSignInAgain: pairing.signInAgain })',
  'useEffect(() => {\n        refreshPaired();\n      }, []);',
  'projectsScreen.home(state, scheme), pairingScreen.home(scheme)',
  'createElement(ProjectPage, { state: projectsState })',
  'usePage: pairingPages.usePage,',
  'useEmpty: pairingPages.useEmpty,',
];
const missing = (source) => PIECES.filter((piece) => !source.includes(piece));

test('the entry reads the paired projects at a start and draws them', () => {
  assert.deepEqual(missing(ENTRY), []);
  for (const piece of PIECES) assert.deepEqual(missing(ENTRY.replace(piece, '')), [piece]);
});
