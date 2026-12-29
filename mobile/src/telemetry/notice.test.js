// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the app says of its crash reports, held to the page that says all of it
// (mobile plan, Task P7.2; D124, D731). The About page shows one short text and
// links the privacy page, so this file holds three things together: the short
// text's claims, the page's clauses that make each of them true, and the reporters
// the app ships. None of the three can move alone.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';

import { URL_REFUSAL } from '../../../shared/url/index.js';
import { CRASH_NOTICE, PRIVACY_URL, privacyLink } from './notice.js';

const SOURCE = readFileSync(join(import.meta.dirname, 'notice.js'), 'utf8');

/** The page the app links, read from the tree: what this file checks is its wording. */
const PAGE_SOURCE = readFileSync(
  join(import.meta.dirname, '..', '..', '..', 'website', 'src', 'pages', 'privacy.astro'),
  'utf8',
);

/** What the short text claims, and the page's own clauses that make it true. */
const CLAIMS = [
  ['send crash reports to Fugaro', ['to a Firebase project the Fugaro project operates, and not to your own', 'crashes, through Firebase Crashlytics']],
  ['so we can fix them', ['The reports are read to find and fix crashes, and for nothing else']],
  ['They never contain your messages, project data or keys', ['Never sent in a report: the contents of any message, anything from your installation or its mailbox, your credentials and your keys']],
  ['Your project’s admin can turn them off', ['The switch is the project\'s own published policy', 'nothing is sent before the app has read it']],
];

/** What the short text leaves to the page, which a reader must find there. */
const ONLY_ON_THE_PAGE = [
  'A crash report holds the crash\'s logs, diagnostics and app performance data',
  'an app-instance identifier of its own, and that travels with the report',
  'The app carries no advertising identifier',
];

const PACKAGE = JSON.parse(
  readFileSync(join(import.meta.dirname, '..', '..', 'package.json'), 'utf8'),
);

/**
 * The Firebase packages that report, and the words the page owes each
 * one's product. `@react-native-firebase/app` is the core and reports nothing,
 * so it is named here as the exception rather than left to look like a gap.
 */
const REPORTING_PACKAGES = Object.freeze({
  '@react-native-firebase/crashlytics': 'Firebase Crashlytics',
});
const CORE_PACKAGE = '@react-native-firebase/app';

/**
 * The Firebase packages the app carries that are **neither the core nor a
 * reporter**, and what each one is. The scan below refuses a
 * `@react-native-firebase` package it cannot classify, so a package the app
 * adds is a decision taken here rather than a silent pass, and this list is
 * where "carried, and not a report about the reader" gets written down.
 *
 * **`messaging` is FCM**, P5.2.8's package: it delivers an alert the phone asked
 * for, and what the app sends through it is not its registration
 * (`docs/mobile/design/push-notifications.md` §3.3, §3.5 (b)). The device token
 * FCM mints goes to **a relay the publisher operates**, which answers the token
 * the app registers -- and that registration is a mailbox message signed for
 * the pairing and written to the installation's own project (the owner's Q7
 * answer of 2026-11-21, §9). What a push disclosure would have to say is that
 * document's §9 and the owner's Q8 answer, and where it went is SECURITY.md's
 * push section rather than the privacy page.
 */
const NON_REPORTING_PACKAGES = Object.freeze({
  '@react-native-firebase/messaging': 'Firebase Cloud Messaging',
});

/** The tags that end a paragraph or a block, which is where the page's prose is
 * cut: everything else is emphasis and line wrapping. */
const BLOCK_END = /<\/(?:p|div|li|ul|ol|h[1-6]|section|table|tr)>|<(?:br|hr)\s*\/?>/gi;

/** What a reader sees, read as one line per block: the page's markup and line
 * wrapping are not its wording, so a clause reads the same whether the page
 * holds it in one line or five, and whether it is plain or emphasised -- the two
 * reporter names are `<strong>` in the page, and the app has no markup at all,
 * so an app that had to spell the page's tags would be quoting the file rather
 * than the page. The block ends are kept as line breaks so that a clause can
 * only ever match inside one paragraph: the page's paragraphs separate subjects
 * (what the reports hold, what is never sent), and a reading that ran them
 * together could accept a sentence the page never says as one.
 */
function flattened(text) {
  return text
    .split(BLOCK_END)
    .map((block) => block
      .replace(/<[^>]*>/g, ' ')
      .replace(/\s+/g, ' ')
      .replace(/ ([,.;:])/g, '$1')
      .trim())
    .join('\n');
}

/** Whether a clause is on one of the lines of a text read this way. */
function carriesLine(text, clause) {
  return flattened(text).split('\n').some((line) => line.includes(clause));
}

const pageCarries = (clause) => carriesLine(PAGE_SOURCE, clause);

/** The members of the collection switches, as a scan can see them. */
const SWITCHES = ['setAnalyticsCollectionEnabled(', 'setCrashlyticsCollectionEnabled('];

/** Every collection switch a piece of text carries, as a list. */
function switchesIn(text) {
  return SWITCHES.filter((call) => text.includes(call));
}

test('the text claims what the page says, and the page says the rest', () => {
  assert.equal(pageCarries('the app never sends anything to anyone'), false, 'the reading can refuse a clause');
  let left = CRASH_NOTICE;
  for (const [claim, clauses] of CLAIMS) {
    assert.ok(CRASH_NOTICE.includes(claim), claim);
    left = left.replace(claim, '');
    for (const clause of clauses) assert.ok(pageCarries(clause), `the privacy page no longer says ${JSON.stringify(clause)}, which ${JSON.stringify(claim)} rests on`);
  }
  assert.equal(left, 'The app can  . . .', 'every claim of the text is on the list above');
  for (const clause of ONLY_ON_THE_PAGE) assert.ok(pageCarries(clause), clause);
});

test('the page names every reporter the app ships, and none it does not', () => {
  const firebase = Object.keys(PACKAGE.dependencies).filter((name) => name.startsWith('@react-native-firebase/'));
  assert.ok(firebase.length > 0);
  for (const pkg of firebase) {
    assert.ok(
      pkg === CORE_PACKAGE || Object.hasOwn(REPORTING_PACKAGES, pkg) !== Object.hasOwn(NON_REPORTING_PACKAGES, pkg),
      `${pkg} is not classified: say in REPORTING_PACKAGES what the page has to name, or in NON_REPORTING_PACKAGES why it owes nothing`,
    );
  }
  for (const [pkg, product] of Object.entries(REPORTING_PACKAGES)) assert.equal(pageCarries(product), firebase.includes(pkg), product);
  // D731 dropped it from the app.
  assert.equal(firebase.includes('@react-native-firebase/analytics'), false);
});

test('the module holds one URL, and it is the privacy page', () => {
  assert.equal(PRIVACY_URL, 'https://fugaro.dev/privacy/');
  // One URL, and no second one to disagree with it: the module is the app's
  // only source for a link that leaves it.
  assert.deepEqual(SOURCE.match(/https?:\/\/[^\s'"`)]+/g) ?? [], [PRIVACY_URL]);
});

test('the page opens through the validator, for its own host and no other', () => {
  assert.deepEqual(privacyLink(), { openable: true, url: PRIVACY_URL, refusal: null });
  assert.equal(privacyLink([]).refusal, URL_REFUSAL.ALLOW_LIST_EMPTY);
  for (const list of [['github.com'], ['fugaro.dev.example'], ['example.com', 'evil.example']]) {
    assert.deepEqual(privacyLink(list), { openable: false, url: PRIVACY_URL, refusal: URL_REFUSAL.HOST_NOT_ALLOWED });
  }
});

test('the module carries no call that sets collection state', () => {
  // The control first: the scan must flag a planted call, or the green run
  // below would mean nothing. It is asserted against the call names rather
  // than against a pattern, because these are the two names that exist.
  assert.deepEqual(
    switchesIn('await analytics().setAnalyticsCollectionEnabled(false);'),
    ['setAnalyticsCollectionEnabled('],
  );
  assert.deepEqual(
    switchesIn('crashlytics().setCrashlyticsCollectionEnabled(true);'),
    ['setCrashlyticsCollectionEnabled('],
  );
  // Neither belongs in this file: D731 drops Analytics outright, and the one
  // `setCrashlyticsCollectionEnabled(` call site the ruling allows is T3.1's
  // `crash.js`, which reads the project's `settings` node. A statement is not a
  // switch, and this module has to be able to pass its own scan.
  assert.deepEqual(switchesIn(SOURCE), [], 'the module this task writes carries no collection call');
});
