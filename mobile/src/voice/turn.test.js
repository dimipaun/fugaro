// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The gate a go passes through (mobile plan, Task P5.4.7; D2786, P5.1g).
//
// The plan's sentence for this half of the task is "the biometric
// re-authentication a costly-mode start goes through, which this screen calls
// before it hands a go on", and these are its three claims:
//
//   * a costly start asks the phone's own lock, and **only** a costly start
//     does -- D162's ordinary launch passes straight through;
//   * a re-auth that did not happen leaves the go un-handed-on: the gate
//     refuses, and a screen that asked it writes nothing at all;
//   * a screen wired with no way to ask refuses the costly go rather than
//     starting it, which is the fail-closed half of D2786.
//
// The policy values are the session's (`costly_modes`, `biometric_on_costly`),
// so the two reads below are the two configurations a project really has: the
// switch off, and the switch on.

import assert from 'node:assert/strict';
import test from 'node:test';

import { VERB } from '../../../shared/confirm/index.js';
import { createVoiceTurn } from './index.js';

const LAUNCH = VERB.LAUNCH;
/** P6's own default list: the two modes the owner's ruling is about. */
const COSTLY = ['pro', 'critical'];

/** The go a confirmed start is handed on as: P6.3's action record, the one
 * shape of a launch that names a mode. */
function record(mode) {
  return { action: { id: 'a-2', verb: LAUNCH, mode, target: { repo: 'fugaro/mobile' } } };
}

/** A re-authentication port a test drives: `{ ok: true }` is the owner's own lock. */
function fakeBiometric(answer = { ok: true }) {
  const asked = [];
  return {
    asked,
    async ask() {
      asked.push(true);
      if (answer instanceof Error) throw answer;
      return answer;
    },
  };
}

test('a costly start asks the phone\'s lock, and hands the go on once the owner is authenticated', async () => {
  const biometric = fakeBiometric({ ok: true });
  const gate = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: COSTLY, biometricOnCostly: true });

  const allowed = await gate.allow(record('pro'));

  assert.deepEqual({ ...allowed }, { ok: true, costly: true, biometric: true });
  assert.equal(biometric.asked.length, 1, 'the phone was asked exactly once');
});

test('the mode the gate reads is the one the action record carries (P6.3)', async () => {
  // A launch travels through the write path in two shapes, and only one of them
  // names a mode: the record of a start the machine read back, which is what the
  // handoff (P5.4.6) sends. D162's pass-through names none -- the machine that
  // routed the utterance already judged it -- so the gate holds up the record
  // and lets the pass-through through.
  const biometric = fakeBiometric({ ok: true });
  const gate = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: COSTLY, biometricOnCostly: true });

  assert.deepEqual({ ...(await gate.allow(record('critical'))) }, { ok: true, costly: true, biometric: true });
  assert.equal(biometric.asked.length, 1, 'the lock is asked for the mode the record names');

  assert.deepEqual({ ...(await gate.allow(record('quick'))) }, { ok: true, costly: false, biometric: false });
  // An action record wins over the verb beside it, the way the lapse's own
  // `writeOf` reads the two: a cancel with a launch's verb is a cancel.
  assert.deepEqual(
    { ...(await gate.allow({ action: { verb: 'cancel', target: { run: 'run-42' } }, verb: LAUNCH })) },
    { ok: true, costly: false, biometric: false },
  );
  assert.equal(biometric.asked.length, 1, 'and neither of those is held up');
});

test('D162\'s ordinary launch and every other verb are asked nothing', async () => {
  const biometric = fakeBiometric({ ok: true });
  const gate = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: COSTLY, biometricOnCostly: true });

  // A mode the session does not call costly, and a go with no mode at all: the
  // machine that routed the utterance already judged it, and a start it passed
  // through is the plain launch D162 names.
  assert.deepEqual({ ...(await gate.allow(record('quick'))) }, {
    ok: true,
    costly: false,
    biometric: false,
  });
  assert.deepEqual({ ...(await gate.allow({ verb: LAUNCH })) }, { ok: true, costly: false, biometric: false });
  // A verb that is not a launch is not this gate's business: the screen asks it
  // only for a go, and it judges nothing here.
  assert.deepEqual({ ...(await gate.allow({ verb: 'cancel' })) }, { ok: true, costly: false, biometric: false });
  assert.equal(biometric.asked.length, 0, 'no lock screen for any of them');
});

test('a costly start with the switch off is read back and not locked (D2786)', async () => {
  // The switch is the session's (`mobile.biometric_on_costly`), and its default
  // is off: the read-back is P6.2's half and the lock is only this one.
  const biometric = fakeBiometric({ ok: true });
  const gate = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: COSTLY });

  const allowed = await gate.allow(record('critical'));

  assert.deepEqual({ ...allowed }, { ok: true, costly: true, biometric: false });
  assert.equal(biometric.asked.length, 0, 'a costly start is not locked unless the session says so');
});

test('a re-auth that did not happen leaves the go un-handed-on', async () => {
  // Three ways the phone answers "not this person": a cancel or a failed scan,
  // an answer that is not this port's shape, and a throw. All three are a
  // refusal -- and the throw is swallowed rather than carried, because the app
  // has no logger and what a lock screen threw may be anything.
  for (const answer of [{ ok: false, code: 'cancelled' }, null, 'granted', new Error('the lock screen threw')]) {
    const biometric = fakeBiometric(answer);
    const gate = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: COSTLY, biometricOnCostly: true });
    const refused = await gate.allow(record('pro'));
    assert.deepEqual({ ...refused }, { ok: false, code: 'biometric-refused', field: 'biometric' }, String(answer));
    assert.equal(biometric.asked.length, 1);
  }
});

test('a costly go is refused when the screen has no way to ask for the lock', async () => {
  // Fail closed: a screen wired without P5.1g's path cannot start a costly run,
  // and saying so is the point -- the alternative is the hole D2786 closes.
  const gate = createVoiceTurn({ costlyModes: COSTLY, biometricOnCostly: true });
  assert.deepEqual({ ...(await gate.allow(record('pro'))) }, {
    ok: false,
    code: 'no-biometric',
    field: 'biometric',
  });
});

test('an unreadable policy is the stricter one, which is the policy module\'s own reading', async () => {
  // `costlyModes` and `biometricOnCostly` are handed through unread: a list
  // that is not a list makes every start costly, and a switch that is not
  // exactly `false` asks for the lock -- `null` below is a caller that had no
  // value to hand in at all, which `undefined` is not (an absent key is P6's
  // own default). A caller that skipped the session reader therefore meets the
  // stronger confirmation and never the weaker one.
  const biometric = fakeBiometric({ ok: true });
  const gate = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: null, biometricOnCostly: null });

  const allowed = await gate.allow(record('quick'));

  assert.deepEqual({ ...allowed }, { ok: true, costly: true, biometric: true });
  assert.equal(biometric.asked.length, 1);

  // And with the switch explicitly off, an unreadable list is still costly --
  // it is read back (P6.2's half), and not locked.
  const off = createVoiceTurn({ askBiometric: biometric.ask, costlyModes: 'pro', biometricOnCostly: false });
  assert.deepEqual({ ...(await off.allow(record('quick'))) }, {
    ok: true,
    costly: true,
    biometric: false,
  });
});

test('the gate refuses a go it cannot read, and refuses to be built without a port it can call', async () => {
  const gate = createVoiceTurn({ askBiometric: fakeBiometric().ask, costlyModes: COSTLY, biometricOnCostly: true });
  for (const go of [null, 'launch', [], 7]) {
    assert.deepEqual({ ...(await gate.allow(go)) }, { ok: false, code: 'bad-go', field: null }, String(go));
  }
  assert.throws(() => createVoiceTurn({ askBiometric: 'the lock screen' }), TypeError);
  assert.equal(Object.isFrozen(gate), true);
});
