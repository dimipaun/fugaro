// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.

import assert from 'node:assert/strict';
import test from 'node:test';

import { MAX_RUNS, projectPlan, readProject } from './project.js';

const SLUG = 'acme-app-0123456789abcdef';
const RUN = '20261224-101500-ab12';
const AT = Date.parse('2026-12-24T10:15:00Z');
const ENTRY = {
  repo: 'acme/app', title: 'Fix the login', stage: 'review', round: 2, action: 'Edit main.go', spent: 1_250_000,
  prUrl: 'https://github.com/acme/app/pull/7', requestedBy: 'dana@example.test', startedAt: AT, updatedAt: AT + 1, halted: 'waiting', waiting_until: AT + 2,
};
const read = (nodes) => readProject('2026-12-24', { agents: null, caps: null, spend: null, kill: null, ...nodes });
const only = (entry) => read({ agents: { [SLUG]: { [RUN]: { ...ENTRY, ...entry } } } }).runs[0];

test('the plan is four granted paths, and its day is UTC’s', () => {
  const before = Date.parse('2026-12-24T23:59:59.999Z');
  const { day, paths } = projectPlan(before);
  assert.equal(day, '2026-12-24');
  assert.deepEqual(paths, { agents: 'agents', caps: 'config/caps/global', spend: `spend/${Math.floor(before / 86_400_000)}/global`, kill: 'config/kill/global' });
  assert.equal(projectPlan(before + 1).day, '2026-12-25');
  assert.notEqual(projectPlan(before + 1).paths.spend, paths.spend);
});

test('a run is read whole, and what the phone has no use for is left behind', () => {
  assert.deepEqual(only({ credential: 'x', auth: 'x', from: 'x', source: 'x', fallback: true, newer: { a: 1 } }), {
    slug: SLUG, run: RUN, repo: 'acme/app', title: 'Fix the login', stage: 'review', round: 2, action: 'Edit main.go', spent: 1_250_000,
    prUrl: ENTRY.prUrl, requestedBy: 'dana@example.test', startedAt: AT, updatedAt: AT + 1, halted: 'waiting', waitingUntil: AT + 2,
  });
});

test('a bad field is not known, an absent count is zero, and neither costs the run', () => {
  const bad = only({ title: 7, stage: 'x'.repeat(201), action: 'a\u202eb\u0007', round: 'two', spent: -1, startedAt: 'now', waiting_until: 0 });
  assert.deepEqual([bad.title, bad.stage, bad.action, bad.round, bad.spent, bad.startedAt, bad.waitingUntil], [null, null, 'ab', null, null, null, null]);
  assert.equal(only({ spent: undefined }).spent, 0);
});

test('only an https pull request address is carried', () => {
  for (const prUrl of ['http://github.com/a/b/pull/1', 'javascript:alert(1)', 'https://user@evil.example/', 'https://a\\@b/', 7, undefined]) assert.equal(only({ prUrl }).prUrl, null, String(prUrl));
});

test('an entry that is not a run is skipped and counted, and the others stay', () => {
  const { runs, skipped } = read({ agents: { [SLUG]: { [RUN]: ENTRY, 'not a run': ENTRY, '20261224-101501-ab12': { ...ENTRY, repo: 7 }, '20261224-101502-ab12': 'x' }, 'Not A Slug': { [RUN]: ENTRY }, other: 7 } });
  assert.deepEqual(runs.map(({ run }) => run), [RUN]);
  assert.equal(skipped, 5);
});

test('the newest runs are kept, up to the bound', () => {
  const idOf = (i) => `20261224-${String(i).padStart(6, '0')}-ab12`;
  const { runs, skipped } = read({ agents: { [SLUG]: Object.fromEntries(Array.from({ length: MAX_RUNS + 3 }, (_, i) => [idOf(i), ENTRY])) } });
  assert.deepEqual([runs.length, skipped, runs[0].run, runs.at(-1).run], [MAX_RUNS, 3, idOf(MAX_RUNS + 2), idOf(3)]);
});

test('no runs, runs that were refused, and no registry at all are three answers', () => {
  assert.deepEqual(read({}).runs, []);
  assert.equal(read({ agents: undefined }).runs, null);
  for (const agents of ['x', 7, []]) assert.equal(read({ agents }), null);
});

test('the figures are dollars, and one that can’t be read is not zero', () => {
  const kill = { on: true, by: 'da\u202ena', reason: 'x'.repeat(201), at: AT };
  const data = read({ caps: { dailyMicros: 50_000_000, newer: 1 }, spend: { counted: 12_500_000, spent: 'x' }, kill });
  assert.deepEqual([data.dailyCapUsd, data.countedUsd, data.spentUsd, data.notionalUsd], [50, 12.5, null, 0]);
  assert.deepEqual(data.kill, { on: true, by: 'dana', at: '2026-12-24T10:15:00.000Z', reason: null });
  const none = read({ spend: 'x' });
  assert.deepEqual([none.dailyCapUsd, none.countedUsd, none.kill, none.day], [null, null, null, '2026-12-24']);
  assert.ok([data, data.kill, data.runs].every(Object.isFrozen));
});
