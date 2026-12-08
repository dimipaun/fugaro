// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The usage meter (mobile identity and pairing plan, task Z3; D2789).
//
// The red step is first: a token with no readable limit shows `unknown`, which
// is every token today -- Z0 (Check 732, re-run 2026-12-08,
// `docs/mobile-identity-pairing/context-spike.md`) found the one machine route
// answers HTTP 403, so no window is measured and the meter invents no figure.
// The rest pins what the meter is handed and refuses: the named accounts and the
// active one, the strict judgement of both (fail closed, one code and one field
// per way an account can be wrong), and the one function a screen prints a window
// with, which never draws the missing window as a blank.
//
// What the tests deliberately do not cover: a source of readings. There is none
// -- the route refuses -- so no test feeds the meter a figure, and one that did
// would be inventing the reading Z3's acceptance guards against.

import assert from 'node:assert/strict';
import test from 'node:test';

import {
  ACCOUNT_ID_MAX,
  ACCOUNT_LABEL_MAX,
  MAX_ACCOUNTS,
  USAGE_CODES,
  USAGE_REASONS,
  USAGE_STATES,
  USAGE_WINDOWS,
  isMeter,
  isWindow,
  usageMeter,
  windowLabel,
} from './index.js';

/** Two named accounts, as a screen hands them in. Frozen, so no test mutates one. */
const PERSONAL = Object.freeze({ id: 'personal', label: 'Personal' });
const WORK = Object.freeze({ id: 'work', label: 'Work' });

/** A meter over the accounts, with the fake active id a caller would name. */
function meterOf(accounts = [PERSONAL], active = 'personal') {
  return usageMeter({ accounts, active });
}

test('a token with no readable limit shows unknown, and says why', () => {
  const { ok, meter } = meterOf();
  assert.equal(ok, true);
  for (const field of [USAGE_WINDOWS.FIVE_HOUR, USAGE_WINDOWS.WEEKLY]) {
    const window = meter.accounts[0][field];
    assert.equal(window.state, USAGE_STATES.UNKNOWN);
    assert.equal(window.state, 'unknown');
    assert.equal(window.reason, USAGE_REASONS.NOT_READABLE);
    // No figure at all: a window nobody read is not an empty one (§1's rule,
    // `src/feed/availability.js`), and a meter that drew `0%` would be saying
    // the window is untouched when no reader looked. The whole shape is the
    // state and the reason, nothing more.
    assert.deepEqual(Object.keys(window).sort(), ['reason', 'state']);
    assert.ok(isWindow(window));
    assert.equal(windowLabel(window), 'unknown');
  }
});

test('the meter names the accounts and marks the active one', () => {
  const { meter } = meterOf([PERSONAL, WORK], 'work');
  assert.equal(meter.active_account, 'work');
  assert.deepEqual(meter.accounts.map((a) => a.id), ['personal', 'work']);
  assert.deepEqual(meter.accounts.map((a) => a.label), ['Personal', 'Work']);
  // The active fact is on the entry as well as beside the list, so a screen
  // draws the row without searching for the id it is told.
  assert.deepEqual(meter.accounts.map((a) => a.active), [false, true]);
});

test('a meter is frozen, and its key set is the whole shape', () => {
  const { meter } = meterOf();
  assert.ok(Object.isFrozen(meter));
  assert.ok(Object.isFrozen(meter.accounts));
  assert.ok(Object.isFrozen(meter.accounts[0]));
  assert.ok(Object.isFrozen(meter.accounts[0][USAGE_WINDOWS.FIVE_HOUR]));
  assert.deepEqual(Object.keys(meter).sort(), ['accounts', 'active_account']);
  assert.deepEqual(
    Object.keys(meter.accounts[0]).sort(),
    ['active', 'five_hour', 'id', 'label', 'weekly'],
  );
  assert.ok(isMeter(meter));
});

test('accounts this app did not build are refused, one code and one field per way', () => {
  const many = Array.from({ length: MAX_ACCOUNTS + 1 }, (_, i) => ({ id: `acct-${i}`, label: `Account ${i}` }));
  const cases = [
    [undefined, USAGE_CODES.BAD_ACCOUNTS, 'accounts'],
    ['personal', USAGE_CODES.BAD_ACCOUNTS, 'accounts'],
    [{}, USAGE_CODES.BAD_ACCOUNTS, 'accounts'],
    [[], USAGE_CODES.BAD_ACCOUNTS, 'accounts'],
    [many, USAGE_CODES.BAD_ACCOUNTS, 'accounts'],
    [['personal'], USAGE_CODES.BAD_ACCOUNT, 'accounts[0]'],
    [[null], USAGE_CODES.BAD_ACCOUNT, 'accounts[0]'],
    [[{ id: 'personal' }], USAGE_CODES.MISSING_ACCOUNT_FIELD, 'accounts[0].label'],
    [[{ label: 'Personal' }], USAGE_CODES.MISSING_ACCOUNT_FIELD, 'accounts[0].id'],
    [[{ id: 'personal', label: 'Personal', extra: 1 }], USAGE_CODES.UNKNOWN_ACCOUNT_FIELD, 'accounts[0].extra'],
    // A symbol-keyed member has no name to report, so the account itself is
    // what is refused -- and its `id` and `label` are readable, so nothing else
    // catches it.
    [[{ id: 'personal', label: 'Personal', [Symbol('note')]: 1 }], USAGE_CODES.UNKNOWN_ACCOUNT_FIELD, 'accounts[0]'],
    [[{ id: '', label: 'Personal' }], USAGE_CODES.BAD_ACCOUNT_ID, 'accounts[0].id'],
    [[{ id: ' personal', label: 'Personal' }], USAGE_CODES.BAD_ACCOUNT_ID, 'accounts[0].id'],
    [[{ id: 'a b', label: 'Personal' }], USAGE_CODES.BAD_ACCOUNT_ID, 'accounts[0].id'],
    [[{ id: 1, label: 'Personal' }], USAGE_CODES.BAD_ACCOUNT_ID, 'accounts[0].id'],
    [[{ id: 'p'.repeat(ACCOUNT_ID_MAX + 1), label: 'Personal' }], USAGE_CODES.BAD_ACCOUNT_ID, 'accounts[0].id'],
    [[{ id: 'personal', label: '' }], USAGE_CODES.BAD_ACCOUNT_LABEL, 'accounts[0].label'],
    [[{ id: 'personal', label: ' Personal' }], USAGE_CODES.BAD_ACCOUNT_LABEL, 'accounts[0].label'],
    [[{ id: 'personal', label: 'a\u0000b' }], USAGE_CODES.BAD_ACCOUNT_LABEL, 'accounts[0].label'],
    [[{ id: 'personal', label: 'x'.repeat(ACCOUNT_LABEL_MAX + 1) }], USAGE_CODES.BAD_ACCOUNT_LABEL, 'accounts[0].label'],
    [[PERSONAL, PERSONAL], USAGE_CODES.DUPLICATE_ACCOUNT, 'accounts[1].id'],
  ];
  for (const [bad, code, field] of cases) {
    const answer = usageMeter({ accounts: bad, active: 'personal' });
    assert.equal(answer.ok, false, `${JSON.stringify(bad)} was accepted as accounts`);
    assert.equal(answer.code, code, `${JSON.stringify(bad)} got the wrong code`);
    assert.equal(answer.field, field);
    assert.equal(answer.meter, undefined);
  }
});

test('an account is read once, so a getter cannot answer the check and the meter differently', () => {
  // Each field lies on its second read: the first value is clean, the second
  // carries what the check refuses (a space in the id, a control character in
  // the label). Read twice, the meter would answer `ok` with a value
  // `isAccountId` or `isAccountLabel` turned away, and `isMeter` would then
  // reject the very meter this module built.
  const reads = { id: 0, label: 0 };
  const shifting = {
    get id() {
      reads.id += 1;
      return reads.id === 1 ? 'personal' : 'personal ';
    },
    get label() {
      reads.label += 1;
      return reads.label === 1 ? 'Personal' : 'Per\u0000sonal';
    },
  };
  const answer = usageMeter({ accounts: [shifting], active: 'personal' });
  assert.equal(reads.id, 1);
  assert.equal(reads.label, 1);
  assert.equal(answer.ok, true);
  assert.equal(answer.meter.accounts[0].id, 'personal');
  assert.equal(answer.meter.accounts[0].label, 'Personal');
  assert.ok(isMeter(answer.meter));
});

test('a window is read once, so a getter cannot answer the check and the label differently', () => {
  // The state lies on its second read: the first is the one this module builds,
  // the second is a word no state has. Read twice -- once by `isWindow`, once
  // by the label -- `windowLabel` would hand a screen a word the meter never
  // carries, which is exactly what its own contract says it cannot do.
  let reads = 0;
  const shifting = {
    get state() {
      reads += 1;
      return reads === 1 ? USAGE_STATES.UNKNOWN : 'measured';
    },
    reason: USAGE_REASONS.NOT_READABLE,
  };
  assert.equal(windowLabel(shifting), USAGE_STATES.UNKNOWN);
  assert.equal(reads, 1);
});

test('a meter is judged from one read of its fields, not from several', () => {
  // `accounts` answers a meter the first time and a list with a row this module
  // refuses after it. Judged once, the answer is the meter that was read; read
  // again for the row search, a value nothing judged could be answered for.
  const { meter } = meterOf([PERSONAL, WORK], 'work');
  let reads = 0;
  const shifting = {
    get accounts() {
      reads += 1;
      return reads === 1 ? meter.accounts : [{ id: 'personal', label: '' }];
    },
    active_account: 'work',
  };
  assert.equal(isMeter(shifting), true);
  assert.equal(reads, 1);
});

test('the active account must be one of the accounts', () => {
  // Not a name at all: a caller that has not read which account is active
  // hands none, and absence is never a default one.
  for (const active of [undefined, null, 1, true]) {
    const answer = usageMeter({ accounts: [PERSONAL], active });
    assert.equal(answer.ok, false, `${JSON.stringify(active)} was read as an active account`);
    assert.equal(answer.code, USAGE_CODES.BAD_ACTIVE);
    assert.equal(answer.field, 'active');
  }
  // A name, and no account carries it: a different fault from silence, and a
  // different code -- one says "you never read it", the other "you read it
  // wrong".
  for (const active of ['', 'work']) {
    const answer = usageMeter({ accounts: [PERSONAL], active });
    assert.equal(answer.ok, false, `${JSON.stringify(active)} was accepted as an active account`);
    assert.equal(answer.code, USAGE_CODES.UNKNOWN_ACCOUNT);
    assert.equal(answer.field, 'active');
  }
});

test('windowLabel refuses what this module did not build', () => {
  const { meter } = meterOf();
  assert.equal(windowLabel(meter.accounts[0][USAGE_WINDOWS.WEEKLY]), USAGE_STATES.UNKNOWN);
  const cases = [
    {},
    null,
    'unknown',
    { state: USAGE_STATES.UNKNOWN },
    { reason: USAGE_REASONS.NOT_READABLE },
    { state: 'measured', reason: null },
    { state: 'unknown', reason: 'somewhere-else' },
    { state: 'unknown', reason: USAGE_REASONS.NOT_READABLE, extra: true },
    { state: 'unknown', reason: USAGE_REASONS.NOT_READABLE, [Symbol('extra')]: true },
  ];
  for (const bad of cases) {
    assert.equal(isWindow(bad), false, `${JSON.stringify(bad)} was accepted as a window`);
    assert.throws(() => windowLabel(bad), TypeError);
  }
});

test('isMeter refuses a value this module did not build', () => {
  const { meter } = meterOf([PERSONAL, WORK], 'work');
  const [personal, work] = meter.accounts;
  const cases = [
    {},
    null,
    [],
    { ...meter, active_account: 'personal' },
    { ...meter, active_account: '' },
    { ...meter, accounts: [] },
    { ...meter, accounts: [personal] },
    // No active row, two active rows, and an account row that is not one.
    { ...meter, accounts: [{ ...personal, active: false }, { ...work, active: false }] },
    { ...meter, accounts: [{ ...personal, active: true }, { ...work, active: true }] },
    { ...meter, accounts: [{ ...personal, label: '' }, work] },
    { ...meter, accounts: [personal, { ...work, id: 'personal' }] },
    { ...meter, accounts: [{ ...personal, five_hour: { state: USAGE_STATES.UNKNOWN } }, work] },
    { ...meter, extra: true },
    { ...meter, [Symbol('extra')]: true },
  ];
  for (const bad of cases) {
    assert.equal(isMeter(bad), false, `${JSON.stringify(bad)} was accepted as a meter`);
  }
  assert.ok(isMeter(meter));
});
