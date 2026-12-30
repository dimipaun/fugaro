// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The front agent's spend sentence, held to the page it quotes (mobile plan,
// Task P5.4.8; D116).
//
// **What this file is for.** D116's disclosure is a fixed sentence, and a fixed
// sentence is worth nothing if it can drift from the page a reader can check.
// So the clauses the sentence is made of are asserted against both sides at
// once: the statement carries the clause, and the live privacy page carries it
// too. A page that moves a clause fails here rather than leaving the app
// quoting a page that no longer says this -- the same rule
// `../telemetry/notice.js` and its test apply to the report statement, and the
// Red step the task names.
//
// **Why the page is read from the tree.** It is a text file here and not a
// build artifact, because what this checks is wording: `website/test/privacy.mjs`
// holds the wording on the website's side, and this file holds the app's copy of
// it to the same source.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';

import { SPEND_NOTICE, SPEND_STATEMENT } from './spend.js';

const PAGE_SOURCE = readFileSync(
  join(import.meta.dirname, '..', '..', '..', 'website', 'src', 'pages', 'privacy.astro'),
  'utf8',
);

/**
 * The page's clauses this statement is made of -- each a fragment of
 * `website/src/pages/privacy.astro`, asserted against both the page and the
 * statement. A fragment rather than a whole sentence, so the page's markup and
 * line wrapping (which the app has none of) do not matter: what matters is that
 * neither side can be edited into disagreeing with the other.
 */
const PAGE_CLAUSES = [
  'a second model session rather than a run',
  'its spend is billed to your own model account and not to Fugaro\'s caps',
  'run caps are not what bounds it',
  'No cap of Fugaro\'s bounds it yet',
  'Its turns live in your mailbox and expire with it',
  'the session\'s own record stays on the host',
];

/** The tags that end a paragraph or a block, which is where the page's prose is
 * cut: everything else is emphasis and line wrapping. */
const BLOCK_END = /<\/(?:p|div|li|ul|ol|h[1-6]|section|table|tr)>|<(?:br|hr)\s*\/?>/gi;

/** What a reader sees, read as one line per block, the way `notice.test.js`
 * reads the same page: markup and wrapping are not wording, and the block ends
 * are kept so a clause can only match inside one paragraph. */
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

test('the spend sentence is the privacy page\'s own, clause for clause', () => {
  // The control first, so a green run below is the page agreeing with the
  // sentence rather than the page failing to be read.
  assert.equal(
    carriesLine(PAGE_SOURCE, 'the front agent never spends anything'),
    false,
    'the page reading must be able to refuse a clause the page does not carry',
  );

  for (const clause of PAGE_CLAUSES) {
    assert.equal(
      carriesLine(PAGE_SOURCE, clause),
      true,
      `website/src/pages/privacy.astro no longer carries ${JSON.stringify(clause)}, so the app's spend sentence quotes a page that has moved: change both in the same task`,
    );
    assert.ok(carriesLine(SPEND_STATEMENT, clause), `the statement does not carry ${JSON.stringify(clause)}`);
  }
});

test('the sentence names the operator\'s account and not Fugaro\'s caps', () => {
  // The one fact D116 is about, asserted on its own so a rewrite that keeps the
  // page clauses while dropping the point of them fails here.
  assert.ok(
    SPEND_STATEMENT.includes('your own model account') && SPEND_STATEMENT.includes('not to Fugaro\'s caps'),
    'the spend sentence does not say whose account the conversation is billed to and whose caps do not cover it (D116)',
  );
});

test('the About page’s short text says the same two facts', () => {
  assert.match(SPEND_NOTICE, /your own model account/);
  assert.match(SPEND_NOTICE, /Fugaro’s spending limits don’t cover it yet/);
});
