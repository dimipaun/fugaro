// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The voice screen's rules (mobile plan, Task P3.5; D122, D127, D126, D118),
// and its two P5.3.7 additions at the end: the indicator's place (§4.2's badge,
// never blank, never a guess) and the engine tag on each transcript line.
//
// The plan's verification is four sentences, and this file is those four, in
// order, over the fakes -- no device, no network, no database, no microphone
// (Global Constraint 10):
//
//   1. *with the interrupt switch off, a proactive update is queued and not
//      spoken over the user; with it on, it is spoken at the next boundary and
//      **never** over an in-progress utterance;*
//   2. *the offline state is shown from P1.4 and the app **refuses to accept a
//      message** while offline;*
//   3. *a lease held by another consumer is surfaced rather than ignored;*
//   4. *and the digest's highest severity is the only thing that interrupts
//      when the switch is on.*
//
// The pipeline, the mailbox client and the three audio ports are the real ones
// (P3.4 and P3.6, merged), each built the way the app builds it, with only the
// device replaced: the database is `MemoryMailboxStore`, the speaker is P3.4's
// pipeline, and the microphone, the engine and the voice are P3.4's fakes. That
// is what makes "the app refuses to accept a message" a claim about **the
// store's write log** rather than about a returned value.
//
// The offline case is P1.4's own rule read through the real client: a mailbox
// with no heartbeat is `offline` with `no-heartbeat`, and one heartbeat younger
// than an interval is `live`. Both are planted here, so the screen is held to
// P1.4 rather than to a state a test typed in.
//
// Every secret-shaped string below is synthetic and is not recorded from any
// installation (`belong` least of all, Global Constraint 11).

import assert from 'node:assert/strict';
import test from 'node:test';

import { SEVERITY } from '../../../shared/digest/index.js';
import { emptyLeaseState, takeLease } from '../../../shared/lease/index.js';
import { STATE } from '../../../shared/presence/index.js';
import { MemorySecureStore, SecretStore, secret } from '../accounts/index.js';
import { AUDIO_IN_CODES, FakeAudioIn } from '../audio/audio-in.js';
import { createVoicePipeline } from '../audio/pipeline.js';
import { FakeStt } from '../audio/stt.js';
import { FakeTts } from '../audio/tts.js';
import { createMailboxClient } from '../mailbox/client.js';
import { MemoryConnection } from '../mailbox/connection.js';
import { LICENCE_SPEECH, LICENCE_STATE_CODES, LICENCE_STATES } from '../licence/state.js';
import { GATE_CODES } from '../mailbox/gate.js';
import { macOf } from '../mailbox/mac.js';
import { MemoryMailboxStore } from '../mailbox/store.js';
import { renderIndicator, withConsent } from '../voice-switch/index.js';
import { QUEUE_CAP, SCREEN_CODES, createVoiceScreen } from './screen.js';
import { DIALOGUE_OUTCOME, createVoiceDialogue } from './dialogue.js';
import { INTERRUPT_SWITCH } from './interrupt.js';
import { createPipelineSpeaker } from './speaker.js';
import { createVoiceTurn } from './turn.js';
import { createTranscript } from '../text/index.js';

/** A mailbox id shaped like an Auth uid, and never a real one. */
const UID = 'AbCdEf0123456789ghIJkl';

/** D114's tuple, with D111's item for the pairing key. */
const ACCOUNT = Object.freeze({
  id: 'laptop',
  firebaseProjectId: 'fugaro-dev',
  authUid: UID,
  fugaroProject: 'fugaro',
});

const T0 = 1_700_000_000_000;
const INTERVAL_MS = 60_000;

/** D171's per-pairing key, synthetic: 32 bytes of hex is what the store holds. */
const MAC_KEY = 'synthetic-mac-key-0123456789abcdef';
/** D118's secret list: what must not leave the device. */
const SECRETS = ['synthetic-token-0123456789'];

const HEARTBEAT = `mailbox/${UID}/heartbeat`;

/** The phone's own holder name, which is what P1.2 records on a lease. */
const PHONE = 'phone-installation-a';
/** The other consumer -- the laptop's `fugaro watch` -- and never this phone. */
const LAPTOP = 'laptop-watch';

/**
 * Let the app's promise chains drain before a test looks at the store, so that
 * "nothing was written" is asserted after the write would have happened.
 *
 * `setImmediate` and not a timer: it schedules no delay, it only yields until
 * the microtask queue is empty. No file under `src/voice/` that ships has one
 * of these -- the module's scan forbids a timer in production code.
 */
const settle = () => new Promise((resolve) => setImmediate(resolve));

/** Put the pairing key in the store, the way `fugaro pair` would (D111). */
async function pair(keys) {
  const made = secret('macKey', MAC_KEY);
  assert.equal(made.ok, true, 'the fixture key is a valid secret');
  const written = await keys.put(ACCOUNT.id, 'macKey', made.secret);
  assert.equal(written.ok, true, 'the fixture key is stored');
}

/**
 * The whole app's voice path, with the device replaced: P3.4's pipeline over
 * its three fakes, P3.5's speaker adapter, P3.6's client over the memory store,
 * and the screen over both. `now` is a variable rather than a clock -- nothing
 * here reads the time, and a test that wants "an hour later" says so.
 */
async function harness(options = {}) {
  const audioIn = new FakeAudioIn(options.refuse ? { refuse: options.refuse } : {});
  const stt = new FakeStt();
  const tts = new FakeTts();
  let nowMs = T0;
  // Two id sources, so a test can tell the pipeline's message ids from the
  // client's: they are different things, and a shared counter would make the
  // store's paths read as `m-2` for the first message the owner sends.
  let messageIds = 0;
  let clientIds = 0;
  const pipeline = createVoicePipeline({
    audioIn,
    stt,
    tts,
    sender: UID,
    newId: () => `p-${++messageIds}`,
    now: () => nowMs,
  });
  const keys = new SecretStore(new MemorySecureStore());
  await pair(keys);
  const db = new MemoryMailboxStore();
  const client = createMailboxClient({
    account: ACCOUNT,
    keys,
    store: db,
    connection: new MemoryConnection(),
    speaker: createPipelineSpeaker({ pipeline }),
    now: () => nowMs,
    newId: () => `m-${++clientIds}`,
    secrets: SECRETS,
    heartbeatIntervalMs: INTERVAL_MS,
    // S6.3's port, wired only where a test asks for a state: the app's own
    // default is the unenforced one, which is what every other test here runs
    // against.
    ...(options.licence === undefined ? {} : { licence: options.licence }),
  });
  const screen = createVoiceScreen({
    pipeline,
    client,
    now: () => nowMs,
    holder: PHONE,
    ...(options.switch === undefined ? {} : { switch: options.switch }),
    ...(options.queueCap === undefined ? {} : { queueCap: options.queueCap }),
    ...(options.utterance === undefined ? {} : { utterance: options.utterance }),
    ...(options.indicator === undefined ? {} : { indicator: options.indicator }),
    ...(options.engine === undefined ? {} : { engine: options.engine }),
    // X1's conversation (D2788): wired only where a test asks for one, because
    // the store is the test's own and the screen is handed its list.
    ...(options.transcript === undefined ? {} : { transcript: options.transcript }),
    ...(options.turn === undefined ? {} : { turn: options.turn }),
  });
  return {
    audioIn,
    stt,
    tts,
    pipeline,
    client,
    screen,
    db,
    setNow: (value) => {
      nowMs = value;
    },
    advance: (ms) => {
      nowMs += ms;
    },
    now: () => nowMs,
    /** How many times the store was written to, so a test can assert a delta. */
    writes: () => db.writes().length,
    /** Every path the store was written to, in order. */
    pathsWritten: () => db.writes().map((entry) => entry.path),
    /** Plant a signed heartbeat at the mailbox's node, the orchestrator's write. */
    plantHeartbeat: async (fields = {}) => {
      const base = { at: nowMs - 1_000, boot: 'boot-0001', ...fields };
      await db.write(HEARTBEAT, { ...base, mac: macOf(base, MAC_KEY, 'heartbeat') });
    },
  };
}

/**
 * S6.3's port, held at the lapse: what the real `createLicenceState` answers
 * once the grace period is over, so a test's lapse is the state module's
 * vocabulary rather than a string of its own.
 */
const lapsedPort = () =>
  Object.freeze({ at: async () => Object.freeze({ state: LICENCE_STATES.LAPSED, claims: null }) });

/** A digest carrying one severity, which is the field this screen reads. */
const digestOf = (severity) => ({ severity });

// --- the plan, sentence one ------------------------------------------------

test('the plan, sentence one: with the switch off a proactive update is queued, and not spoken', async () => {
  const h = await harness();
  h.screen.setDigest(digestOf(SEVERITY.kill));

  const offered = h.screen.offer({ text: 'a run was killed', severity: SEVERITY.kill });

  assert.deepEqual({ ...offered }, { ok: true, queued: 1 });
  assert.deepEqual(h.tts.spoken(), [], 'the switch is off: nothing was said');
  assert.deepEqual(h.screen.state().queued, [{ text: 'a run was killed', severity: 'kill' }]);
  assert.deepEqual(h.screen.queued(), [{ text: 'a run was killed', severity: 'kill' }], 'and the reader answers with the same list');
  assert.equal(Object.isFrozen(h.screen.queued()), true, 'a list handed out is a list frozen');
  assert.equal(h.screen.state().switch, INTERRUPT_SWITCH.OFF, 'and off is where a phone starts');
  // The boundary is free -- nobody is speaking and no turn is open -- and it is
  // still not spoken, which is what makes the switch the reason rather than the
  // moment.
  assert.equal(h.pipeline.speaking(), false);
  assert.equal(h.pipeline.turn(), false);

  // ... and turning it on is the boundary: the queue drains at once, because
  // nothing else is happening.
  assert.deepEqual({ ...h.screen.setSwitch(INTERRUPT_SWITCH.ON) }, { ok: true, switch: 'on' });
  assert.deepEqual(h.tts.spoken(), ['a run was killed']);
  assert.deepEqual(h.screen.state().queued, [], 'and the queue is empty, because it was spoken');
});

test('with the switch on, an update waits for the boundary and is never spoken over an utterance', async () => {
  const h = await harness({ switch: INTERRUPT_SWITCH.ON });
  h.screen.setDigest(digestOf(SEVERITY.failed));

  // The assistant is mid-sentence -- a reply the mailbox client is reading out.
  const reply = h.pipeline.say('Run 42 finished.');
  assert.equal(h.pipeline.speaking(), true);

  h.screen.offer({ text: 'a run failed', severity: SEVERITY.failed });
  assert.deepEqual(h.tts.spoken(), ['Run 42 finished.'], 'nothing was spoken over the in-progress utterance');
  assert.deepEqual(h.screen.state().queued, [{ text: 'a run failed', severity: 'failed' }], 'it is queued instead');

  // The utterance ends: that is the boundary, and the update is spoken then.
  h.tts.finish();
  await reply;
  assert.deepEqual(h.tts.spoken(), ['Run 42 finished.', 'a run failed']);
  assert.deepEqual(h.screen.state().queued, []);
});

test('with the switch on, an update waits for the user\'s turn to close, and is spoken after it', async () => {
  const h = await harness({ switch: INTERRUPT_SWITCH.ON });
  h.screen.setDigest(digestOf(SEVERITY.failed));
  // **The phone has looked.** P6.10's gate fails closed on a consumer nothing
  // has observed (the review's M2), so the app's first act is the poll that
  // says whether the orchestrator is there at all -- the same pass `demo`
  // makes, and the state a running phone is in. Without it the user's own
  // words would be refused as unobserved rather than written, which is this
  // test's subject.
  await h.plantHeartbeat();
  await h.screen.poll();

  // The user is being listened to. Nothing may interrupt them -- the queue is
  // what "rather than accepting messages into the void" means on this side.
  await h.screen.start();
  h.audioIn.speechStart();
  assert.equal(h.pipeline.turn(), true);
  h.screen.offer({ text: 'a run failed', severity: SEVERITY.failed });
  assert.deepEqual(h.tts.spoken(), [], 'nothing is spoken while the user is speaking');
  assert.equal(h.screen.state().queued.length, 1);

  // The turn ends with the engine's final: their words become a message through
  // the client, and then the boundary is free and the update is spoken.
  h.audioIn.speechEnd();
  h.stt.final('run the tests');
  await settle();
  assert.deepEqual(h.tts.spoken(), ['a run failed']);
  assert.deepEqual(
    h.pathsWritten().filter((path) => path.includes('/inbox/')),
    [`mailbox/${UID}/inbox/m-1`],
    'and the user\'s own words were written by the client, as a message',
  );
});

test('one utterance at a time: two queued updates are spoken one after the other, not together', async () => {
  const h = await harness({ switch: INTERRUPT_SWITCH.ON });
  h.screen.setDigest(digestOf(SEVERITY.info));

  h.screen.offer({ text: 'the first', severity: SEVERITY.info });
  assert.deepEqual(h.tts.spoken(), ['the first']);
  h.screen.offer({ text: 'the second', severity: SEVERITY.info });
  // The first is still playing, so the second waits -- `already-speaking` is
  // never reached, because the screen does not ask the port to queue.
  assert.deepEqual(h.tts.spoken(), ['the first']);
  assert.deepEqual(h.screen.state().queued, [{ text: 'the second', severity: 'info' }]);

  h.tts.finish();
  await settle();
  assert.deepEqual(h.tts.spoken(), ['the first', 'the second']);
  assert.deepEqual(h.screen.state().queued, []);
});

test('a held queue speaks nothing at any boundary, and letting it go drains it', async () => {
  const h = await harness({ switch: INTERRUPT_SWITCH.ON });
  h.screen.setDigest(digestOf(SEVERITY.failed));

  // VS1.1's session holds the queue while it is paused or over, because the
  // stop that pauses it cancels the utterance in flight -- and that cancel is
  // itself an `utterance` event, so the queue's next update would otherwise be
  // spoken into the call the pause exists for.
  assert.deepEqual({ ...h.screen.setHeld(true) }, { ok: true, held: true });
  h.screen.offer({ text: 'a run failed', severity: SEVERITY.failed });
  assert.deepEqual(h.tts.spoken(), [], 'a held queue is not spoken, though the boundary is free');
  assert.deepEqual(h.screen.state().queued, [{ text: 'a run failed', severity: 'failed' }], 'and nothing is dropped');

  // No boundary drains it while it is held: the switch off and on again is the
  // boundary that would speak it, and it speaks nothing.
  h.screen.setSwitch(INTERRUPT_SWITCH.OFF);
  h.screen.setSwitch(INTERRUPT_SWITCH.ON);
  assert.deepEqual(h.tts.spoken(), [], 'and no boundary in between speaks it');

  assert.deepEqual({ ...h.screen.setHeld(false) }, { ok: true, held: false });
  assert.deepEqual(h.tts.spoken(), ['a run failed'], 'letting go is the boundary it goes out on');
  assert.deepEqual(h.screen.state().queued, []);

  // Re-stating the same value is not a refusal and says nothing new -- and a
  // hold that is not a boolean is refused rather than stored.
  assert.deepEqual({ ...h.screen.setHeld(false) }, { ok: true, held: false });
  assert.deepEqual(h.tts.spoken(), ['a run failed'], 'and it is not said twice');
  assert.deepEqual({ ...h.screen.setHeld('yes') }, { ok: false, code: 'bad-held', field: 'held' });
});

// --- the plan, sentence four -----------------------------------------------

test('the plan, sentence four: the digest\'s highest severity is the only thing that interrupts', async () => {
  const h = await harness({ switch: INTERRUPT_SWITCH.ON });
  h.screen.setDigest(digestOf(SEVERITY.failed));

  // Two updates below the digest's top: both are queued, neither is spoken.
  h.screen.offer({ text: 'the burn is fast', severity: SEVERITY.fast_burn });
  h.screen.offer({ text: 'a run is running', severity: SEVERITY.info });
  assert.deepEqual(h.tts.spoken(), []);
  assert.equal(h.screen.state().queued.length, 2);

  // The one at the top interrupts, even though it was offered last: the rule is
  // the ladder, not the queue's order.
  h.screen.offer({ text: 'a run failed', severity: SEVERITY.failed });
  assert.deepEqual(h.tts.spoken(), ['a run failed']);
  assert.deepEqual(
    h.screen.state().queued,
    [{ text: 'the burn is fast', severity: 'fast_burn' }, { text: 'a run is running', severity: 'info' }],
    'and the ones below the top are still waiting',
  );

  // When the digest's top falls to `info`, the waiting update that is AT the
  // new top is spoken, and it is spoken in the order it was queued.
  h.tts.finish();
  await settle();
  h.screen.setDigest(digestOf(SEVERITY.info));
  assert.deepEqual(h.tts.spoken(), ['a run failed', 'a run is running']);

  // ... and the one ABOVE the new top is not spoken, and is not dropped
  // either: the rule is the digest's own highest, and a digest's `severity` is
  // the most severe item it has -- so an update above it is an update about
  // something the digest no longer carries. It waits. The queue's bound is
  // what surfaces that (`the queue is bounded, and refuses rather than
  // dropping what is in it`), because a silent drop is the failure this whole
  // module is written against.
  assert.deepEqual(h.screen.state().queued, [{ text: 'the burn is fast', severity: 'fast_burn' }]);
  assert.deepEqual(h.tts.spoken(), ['a run failed', 'a run is running'], 'and nothing else was said');
});

test('a digest that arrives after the queue does not speak an update it does not cover', async () => {
  // The order matters and is not an accident: an update is judged against the
  // digest that is current when the boundary arrives, so an update offered
  // before any digest is refused rather than queued against a rule nobody has.
  const h = await harness({ switch: INTERRUPT_SWITCH.ON });
  assert.deepEqual(
    { ...h.screen.offer({ text: 'a run failed', severity: SEVERITY.failed }) },
    { ok: false, code: 'no-digest', field: 'digest' },
  );
  assert.deepEqual(h.screen.state().queued, []);
});

// --- the plan, sentence two ------------------------------------------------

test('the plan, sentence two: the offline state shows from P1.4, and the app refuses to accept a message', async () => {
  const h = await harness();
  // A mailbox with no heartbeat: P1.4's own answer, read through the client.
  const report = await h.screen.poll();
  assert.equal(report.presence.state, STATE.OFFLINE);
  assert.equal(report.presence.reason, 'no-heartbeat');

  const state = h.screen.state();
  assert.equal(state.offline, true, 'the screen shows it');
  assert.equal(state.presence.state, 'offline', 'from P1.4, with P1.4\'s reason');
  assert.equal(state.presence.reason, 'no-heartbeat');

  // ... and the refusal is the point: the app does not take the message.
  const before = h.writes();
  const accepted = await h.screen.accept('run the tests');
  await settle();
  assert.deepEqual({ ...accepted }, { ok: false, code: 'offline', field: 'presence' });
  assert.equal(h.writes(), before, 'and NOTHING was written: no message into the void');
  assert.deepEqual(h.screen.state().refused, { code: 'offline', field: 'presence' }, 'and the refusal is shown');

  // The message is judged before the presence is: an empty message is refused
  // as an empty message, offline or not, because the code names the fault the
  // caller can fix. Without this the two guards could be swapped and no test
  // would tell -- the client refuses an empty text with the same code.
  assert.deepEqual({ ...(await h.screen.accept('')) }, { ok: false, code: 'bad-text', field: 'text' });
  assert.equal(h.writes(), before, 'and still nothing was written');
});

test('a live orchestrator is what lifts the refusal, and it is P1.4 that says so', async () => {
  const h = await harness();
  await h.screen.poll();
  assert.equal(h.screen.state().offline, true);

  await h.plantHeartbeat();
  const live = await h.screen.poll();
  assert.equal(live.presence.state, STATE.LIVE);
  assert.equal(h.screen.state().offline, false);

  const accepted = await h.screen.accept('run the tests');
  await settle();
  assert.deepEqual({ ...accepted }, { ok: true, id: 'm-1', at: T0, text: 'run the tests' });
  assert.deepEqual(
    h.pathsWritten().filter((path) => path.includes('/inbox/')),
    [`mailbox/${UID}/inbox/m-1`],
    'the message is written, by the client, to the client\'s own path',
  );
  assert.equal(h.screen.state().refused, null, 'and there is no refusal to show');
});

test('a costly go asks the phone\'s lock before it is handed on, and a refused one is never written (P5.4.7)', async () => {
  // D2786's sentence is about consequences, and this is the half of it the
  // phone owns: the go is held until the owner has unlocked the phone, and a
  // lock screen that was cancelled writes NOTHING -- the gate is asked before
  // the send, so there is no message to undo and no launch in flight.
  const locked = (answer) => {
    const asked = [];
    return {
      asked,
      turn: createVoiceTurn({
        askBiometric: async () => {
          asked.push(true);
          return answer;
        },
        costlyModes: ['pro'],
        biometricOnCostly: true,
      }),
    };
  };
  // The go is the shape the handoff sends for a start the owner confirmed: the
  // action record (P6.3), which is the only shape of a launch that names a mode.
  const go = (mode) => ({ action: { id: 'a-2', verb: 'launch', mode, target: { repo: 'fugaro/mobile' } } });
  const unlocked = locked({ ok: true });
  const h = await harness({ turn: unlocked.turn });
  await h.plantHeartbeat();
  await h.screen.poll();

  const sent = await h.screen.accept('kick off the release', go('pro'));
  await settle();
  assert.equal(sent.ok, true, 'the owner unlocked the phone, so the go goes');
  assert.deepEqual(unlocked.asked, [true], 'the lock was asked exactly once');
  assert.deepEqual(
    h.pathsWritten().filter((path) => path.includes('/inbox/')),
    [`mailbox/${UID}/inbox/m-1`],
    'and the go reached the session through the client, the app\'s one write path',
  );

  // Cancelled, or any answer that is not the port's own `ok`: the message is
  // not written and the refusal is what the screen shows.
  const cancelled = locked({ ok: false, code: 'cancelled' });
  const refused = await harness({ turn: cancelled.turn });
  await refused.plantHeartbeat();
  await refused.screen.poll();
  const stopped = await refused.screen.accept('kick off the release', go('pro'));
  await settle();
  assert.deepEqual({ ...stopped }, { ok: false, code: 'biometric-refused', field: 'biometric' });
  assert.equal(refused.pathsWritten().filter((path) => path.includes('/inbox/')).length, 0,
    'and NOTHING was written: the go never reached the mailbox');
  assert.deepEqual(refused.screen.state().refused, { code: 'biometric-refused', field: 'biometric' },
    'so the screen has something to show for it');

  // A start the session does not call costly, and D162's own pass-through: the
  // first names a mode the list does not hold, the second names none at all,
  // and neither is locked or held up. A cancel is not a go either, whatever
  // verb travels beside it.
  const plain = locked({ ok: true });
  const unhurried = await harness({ turn: plain.turn });
  await unhurried.plantHeartbeat();
  await unhurried.screen.poll();
  const through = await unhurried.screen.accept('kick off the release', go('quick'));
  await settle();
  assert.equal(through.ok, true);
  const passThrough = await unhurried.screen.accept('kick off the release', { verb: 'launch' });
  await settle();
  assert.equal(passThrough.ok, true);
  const stoppedRun = await unhurried.screen.accept('stop the run', {
    action: { id: 'a-3', verb: 'cancel', target: { run: 'run-42' }, confirmation: { id: 'c-1', at: T0 } },
    verb: 'launch',
  });
  await settle();
  assert.equal(stoppedRun.ok, true);
  assert.deepEqual(plain.asked, [], 'and no lock screen for any of them');
});

test('the refusal a screen shows is the last one, and the message that is accepted clears it', async () => {
  // The snapshot's `refused` is a state, not a history. A screen that went on
  // rendering `offline` over a message that had just left the phone would be
  // showing a state the phone is not in -- which is the one thing a status line
  // must not do -- and the lease's own refusal is cleared by the call that
  // succeeds for the same reason.
  const h = await harness();
  await h.screen.poll();
  await h.screen.accept('run the tests');
  assert.deepEqual(h.screen.state().refused, { code: 'offline', field: 'presence' }, 'shown while it holds');

  await h.plantHeartbeat();
  await h.screen.poll();
  const accepted = await h.screen.accept('run the tests');
  await settle();
  assert.equal(accepted.ok, true, 'the orchestrator is back, so the message goes');
  assert.equal(h.screen.state().refused, null, 'and the refusal it followed is cleared');
});

test('P1.4\'s answer is adopted through one guard, whether a caller or the poll brings it', async () => {
  const h = await harness();
  // A caller may hand the screen a presence directly -- a screen that reads the
  // node itself, or a test -- and the same guard adopts it.
  assert.deepEqual({ ...h.screen.setPresence({ state: STATE.LIVE, reason: null }) }, { ok: true });
  assert.deepEqual({ ...h.screen.presence() }, { state: STATE.LIVE, reason: null }, 'and the reader answers with it');
  assert.equal(h.screen.state().offline, false);

  // A state outside P1.4's four is refused, and the last real answer stands
  // rather than being replaced by it.
  assert.deepEqual({ ...h.screen.setPresence({ state: 'gone' }) }, { ok: false, code: 'bad-presence', field: 'state' });
  assert.deepEqual({ ...h.screen.presence() }, { state: STATE.LIVE, reason: null });
});

test('the poll\'s presence goes through that same guard, which is the path the app takes', async () => {
  // The real client reports one of P1.4's own four states, so this is the
  // port's contract rather than a case the app meets today -- and a rule
  // checked only on a path the app does not take is a rule the screen does not
  // have. The client's report is returned as itself; what the screen shows is
  // what it adopted, and a refusal it did not choose is shown rather than
  // swallowed.
  const h = await harness();
  const stub = {
    send: async () => Object.freeze({ ok: true }),
    poll: async () => Object.freeze({ ok: true, presence: { state: 'gone', reason: 'nonsense' } }),
    licenceRefusal: async () => null,
  };
  const screen = createVoiceScreen({ pipeline: h.pipeline, client: stub, now: h.now, holder: PHONE });

  const report = await screen.poll();
  assert.equal(report.presence.state, 'gone', 'the client\'s report is the client\'s');
  assert.equal(screen.presence(), null, 'and nothing outside P1.4\'s four is stored');
  assert.deepEqual(screen.state().refused, { code: 'bad-presence', field: 'state' }, 'the screen shows why');
  assert.equal(screen.state().offline, false, 'and an unreadable state is not read as offline');
});

test('stale is not offline for the screen, and P6.10 is what refuses it', async () => {
  // Two rules that are easy to confuse, held apart here.
  //
  // The SCREEN refuses P1.4's `offline` and nothing wider: a stale orchestrator
  // is one whose heartbeat is late, not one that is down, and a status line
  // that widened `offline` to cover it would be showing a state P1.4 does not
  // have.
  //
  // The PHONE refuses it anyway, and that is P6.10's rule rather than this
  // screen's: the plan's P6.10 sentence names **stale** beside offline ("with no
  // connection, or a stale/offline consumer, nothing is written and the user is
  // told"), so the client's gate refuses a stale consumer with its own code and
  // the screen shows the client's code as it is. This test asserted the
  // opposite until the gate was merged in; the P6.10 sentence is what changed
  // it.
  const h = await harness();
  await h.plantHeartbeat();
  h.advance(5 * INTERVAL_MS);
  const stale = await h.screen.poll();
  assert.equal(stale.presence.state, STATE.STALE);
  assert.equal(h.screen.state().offline, false, 'P1.4 has no `stale` and offline means offline');

  // The refusal SPEAKS (`gate.js`'s sentence, through the app's own speaker), so
  // the utterance is played out the way every other one in this file is: the
  // fake tts settles when the test says it does.
  const refused = h.screen.accept('run the tests');
  await settle();
  h.tts.finish();
  const accepted = await refused;
  await settle();
  assert.deepEqual(
    { ...accepted },
    {
      ok: false,
      code: GATE_CODES.CONSUMER_STALE,
      field: 'presence',
      message: 'The orchestrator has gone quiet. I have not sent that.',
      told: true,
    },
    'stale refuses the write, with the gate\'s own code rather than a wider `offline`',
  );
  assert.deepEqual(h.tts.spoken(), ['The orchestrator has gone quiet. I have not sent that.']);
  // `refused` stays null: the screen records ITS OWN refusals (`noteRefusal`),
  // and this one is the client's, returned as the client's -- which is the
  // screen's existing rule and not something P6.10 changes.
  assert.equal(h.screen.state().refused, null);
  // Nothing was written BY THE PHONE: `writes()` counts the fixture's own
  // heartbeat too, so the claim is about the client's path (D113).
  assert.deepEqual(
    h.pathsWritten().filter((path) => path.includes('/inbox/')),
    [],
    'and nothing was written',
  );
});

test('a send the client refused is not a line in the one conversation, and one it accepted is', async () => {
  // X1's recording rule (D2788) at the door the voice view writes through: the
  // conversation holds the words that REACHED the session. A refusal is not a
  // line -- D167's `unsent` is where refused text stays visible -- so the guard
  // sits at the accept, before anything is recorded. This is the guard a
  // reader cannot see: `record` is three lines below the refusal's return, and
  // moving it up one statement would put words in the conversation that the
  // agent was never sent.
  const transcript = createTranscript({ now: () => T0, newId: () => 'l-1' });
  const h = await harness({ transcript });
  await h.plantHeartbeat();
  h.advance(5 * INTERVAL_MS);
  await h.screen.poll();

  // P6.10's gate refuses the stale consumer, and the refusal SPEAKS (`gate.js`'s
  // sentence), so the utterance is played out the way every other one here is.
  const refused = h.screen.accept('run the tests');
  await settle();
  h.tts.finish();
  assert.equal((await refused).ok, false, 'the client refused it');
  await settle();
  assert.deepEqual(h.pathsWritten().filter((path) => path.includes('/inbox/')), []);
  assert.deepEqual(transcript.entries(), [], 'and the conversation did not take it');

  // The same phone with a live consumer: the words reach the session, and the
  // line is the operator's own -- so the assertion above is about the refusal
  // and not about a screen that records nothing at all.
  h.setNow(T0);
  const sent = await h.screen.accept('ship the release notes');
  await settle();
  assert.equal(sent.ok, true, 'and the same door sends when nothing refuses it');
  assert.deepEqual(transcript.entries().map((one) => [one.who, one.source, one.text]),
    [['operator', 'voice', 'ship the release notes']]);
});

test('a transcript that arrives while offline is refused too, and nothing is written', async () => {
  // The hands-free half of the same rule: the pipeline composes the message,
  // and the screen is what decides whether the app accepts it. The user's words
  // are refused by the same guard as a typed one -- there is one door.
  const h = await harness();
  await h.screen.poll();
  const before = h.writes();

  await h.screen.start();
  h.audioIn.speechStart();
  h.audioIn.speechEnd();
  h.stt.final('run the tests');
  await settle();

  assert.equal(h.writes(), before, 'nothing reached the store');
  assert.deepEqual(h.screen.state().refused, { code: 'offline', field: 'presence' });
  assert.equal(h.screen.state().transcript.text, 'run the tests', 'and what was heard is still shown');
});

test('offline and lapsed at once: the licence answers this door, and the network does not', async () => {
  // The masking the design forbids (§5.7, and §4.4's rule that "a lapse may not
  // be the reason the app hears nothing"): a lapsed owner must
  // not be told "the orchestrator is offline", which sends them to wait for a
  // network that is not the problem, when the way out is the key screen.
  //
  // This screen's own refusal sits in FRONT of `client.send` -- it has to, or a
  // write would escape while offline -- so on its own it would answer a lapsed
  // launch with its own offline code. Both states are true of the one utterance
  // here: no heartbeat was ever planted, and the port is held at the lapse.
  const h = await harness({ licence: lapsedPort() });
  await h.screen.poll();
  assert.equal(h.screen.state().offline, true, 'the orchestrator is not there');
  const before = h.writes();

  // The refusal is SPOKEN (`state.js`'s own sentence, through the app's
  // speaker), so the utterance is played out the way every other one in this
  // file is.
  const refused = h.screen.accept('run the release', { verb: 'launch' });
  await settle();
  h.tts.finish();
  const accepted = await refused;
  assert.equal(accepted.ok, false);
  assert.equal(accepted.code, LICENCE_STATE_CODES.LAPSED, 'the licence\'s answer, and not this screen\'s');
  assert.deepEqual(h.tts.spoken(), [LICENCE_SPEECH[LICENCE_STATE_CODES.LAPSED]],
    'the owner hears the licence\'s own sentence, which names the key screen');
  await settle();
  assert.equal(h.writes(), before, 'nothing reached the store');
  // Not recorded as this screen's own: `refused` is what THIS screen refused,
  // and the licence's refusal is the client's, returned as the client's (the
  // rule P6.10's stale refusal follows too).
  assert.equal(h.screen.state().refused, null);

  // The control, on the wiring the app ships today (no licence port, so no
  // opinion): this screen's own refusal stands exactly where it stood, code and
  // record both. Without it the assertion above could be an offline refusal
  // that some other change replaced, rather than the licence answering.
  const plain = await harness();
  await plain.screen.poll();
  assert.deepEqual(
    { ...(await plain.screen.accept('run the release', { verb: 'launch' })) },
    { ok: false, code: 'offline', field: 'presence' },
  );
  assert.deepEqual(plain.screen.state().refused, { code: 'offline', field: 'presence' }, 'and it is recorded here');
});

// --- the plan, sentence three ----------------------------------------------

test('the plan, sentence three: a lease held by another consumer is surfaced rather than ignored', async () => {
  const h = await harness();
  // The laptop's consumer holds the lease -- it is the one running the agents,
  // and the phone is the one being spoken to.
  const taken = await h.screen.setLease(emptyLeaseState());
  assert.equal(taken.ok, true);
  const held = h.screen.state().lease;
  assert.equal(held, null, 'nothing is held to begin with');
  assert.deepEqual({ ...h.screen.lease() }, { ok: true, lease: null }, 'and the reader says so in P1.2\'s own shape');

  // The other consumer takes it, in P1.2's own shape, and the phone adopts the
  // state it read out of the database.
  const theirs = takeLease(emptyLeaseState(), { holder: LAPTOP, at: h.now() });
  assert.equal(theirs.ok, true, 'the fixture lease is taken');
  assert.deepEqual({ ...(await h.screen.setLease(theirs.state)) }, { ok: true });

  // Now the phone asks for it, and hears who has it.
  const mine = h.screen.takeLease();
  assert.equal(mine.ok, false);
  assert.equal(mine.code, 'already-claimed');
  assert.deepEqual({ ...mine.existing }, { holder: LAPTOP, at: h.now() });
  assert.match(mine.message, new RegExp(LAPTOP), 'and the message names the holder');
  assert.deepEqual(h.screen.state().lease, { holder: LAPTOP, at: h.now() }, 'surfaced in the view, not swallowed');
  assert.deepEqual({ ...h.screen.lease() }, { ok: true, lease: { holder: LAPTOP, at: h.now() } }, 'and by the reader');
  assert.equal(h.screen.state().leaseRefused.code, 'already-claimed');

  // A release that is not the phone's is refused as itself, and never done.
  const released = h.screen.releaseLease();
  assert.equal(released.ok, false);
  assert.equal(released.code, 'not-holder');
  assert.deepEqual(h.screen.state().lease, { holder: LAPTOP, at: h.now() }, 'the other consumer still holds it');
});

test('a lease the other consumer has let go of is the phone\'s to take, and it is taken', async () => {
  const h = await harness();
  const theirs = takeLease(emptyLeaseState(), { holder: LAPTOP, at: h.now() });
  await h.screen.setLease(theirs.state);
  assert.equal(h.screen.takeLease().ok, false, 'a fresh lease is not taken over');

  // P1.2's TTL: ten minutes later the claim is no longer fresh, and the phone
  // may take it -- which is the half of the rule that keeps a dead laptop from
  // blocking the phone forever.
  h.advance(10 * 60 * 1000);
  const mine = h.screen.takeLease();
  assert.deepEqual({ ...mine.lease }, { holder: PHONE, at: h.now() });
  assert.deepEqual(h.screen.state().lease, { holder: PHONE, at: h.now() });
  assert.equal(h.screen.state().leaseRefused, null, 'and there is nothing to show, because nothing was refused');

  const released = h.screen.releaseLease();
  assert.equal(released.ok, true);
  assert.equal(h.screen.state().lease, null);
});

test('the lease does not gate the app: the phone sends while another consumer holds it', async () => {
  // The plan says the lease is **surfaced**, not enforced, and this is the line
  // that keeps a lease held by the laptop from silencing the phone. A rule that
  // blocked the phone on it would be a policy the plan does not have, and one
  // whose failure mode -- an owner who cannot say anything because a stale
  // laptop holds a lease -- is worse than the one it prevents.
  const h = await harness();
  const theirs = takeLease(emptyLeaseState(), { holder: LAPTOP, at: h.now() });
  await h.screen.setLease(theirs.state);
  await h.plantHeartbeat();
  await h.screen.poll();
  assert.equal(h.screen.takeLease().ok, false);

  const accepted = await h.screen.accept('run the tests');
  await settle();
  assert.deepEqual({ ...accepted }, { ok: true, id: 'm-1', at: T0, text: 'run the tests' });
});

// --- D122: the microphone the OS refused ------------------------------------

test('D122: a refused microphone is shown, and the screen keeps working without it', async () => {
  const h = await harness({ refuse: AUDIO_IN_CODES.MICROPHONE_DENIED });
  assert.deepEqual(h.screen.state().microphone, { ok: true }, 'nothing has been asked for yet');

  const started = await h.screen.start();
  assert.deepEqual({ ...started }, { ok: false, code: 'microphone-denied', field: 'start' });
  assert.deepEqual(
    h.screen.state().microphone,
    { ok: false, code: 'microphone-denied' },
    'the screen shows it, which is what the "tap to speak" control is built on',
  );
  // ... and the rest of the screen is not degraded with it: the queue, the
  // switch and the mailbox all still work.
  h.screen.setDigest(digestOf(SEVERITY.kill));
  h.screen.setSwitch(INTERRUPT_SWITCH.ON);
  h.screen.offer({ text: 'a run was killed', severity: SEVERITY.kill });
  assert.deepEqual(h.tts.spoken(), ['a run was killed']);
});

test('a microphone the OS granted is shown as granted', async () => {
  const h = await harness();
  assert.deepEqual({ ...(await h.screen.start()) }, { ok: true, changed: true });
  assert.deepEqual(h.screen.state().microphone, { ok: true });
  // ... and stopping is not a refusal: the screen shows what the OS answered.
  await h.screen.stop();
  assert.deepEqual(h.screen.state().microphone, { ok: true });
});

// --- the guards -------------------------------------------------------------

test('the queue is bounded, and refuses rather than dropping what is in it', async () => {
  const h = await harness({ switch: INTERRUPT_SWITCH.OFF, queueCap: 2 });
  h.screen.setDigest(digestOf(SEVERITY.info));
  assert.equal(h.screen.offer({ text: 'the first', severity: SEVERITY.info }).ok, true);
  assert.equal(h.screen.offer({ text: 'the second', severity: SEVERITY.info }).ok, true);

  const full = h.screen.offer({ text: 'the third', severity: SEVERITY.info });
  assert.deepEqual({ ...full }, { ok: false, code: 'queue-full', field: 'queue' });
  assert.deepEqual(
    h.screen.state().queued.map((item) => item.text),
    ['the first', 'the second'],
    'the oldest are still there: nothing is evicted to make room',
  );
  assert.ok(QUEUE_CAP >= 2, 'and the default cap is not a one-item queue');
});

test('an update that is not an update, and a switch that is not a switch, are refusals with a code', async () => {
  const h = await harness();
  h.screen.setDigest(digestOf(SEVERITY.kill));

  assert.deepEqual({ ...h.screen.offer(null) }, { ok: false, code: 'bad-update', field: null });
  assert.deepEqual({ ...h.screen.offer({ text: '', severity: 'kill' }) }, { ok: false, code: 'bad-text', field: 'text' });
  assert.deepEqual(
    { ...h.screen.offer({ text: 'a run was killed', severity: 'critical' }) },
    { ok: false, code: 'bad-severity', field: 'severity' },
  );
  assert.deepEqual(
    { ...h.screen.offer({ text: 'a run was killed', severity: 'kill', loud: true }) },
    { ok: false, code: 'unknown-field', field: 'loud' },
  );
  assert.deepEqual(h.screen.state().queued, [], 'and none of them was queued');

  assert.deepEqual({ ...h.screen.setSwitch('sometimes') }, { ok: false, code: 'bad-switch', field: 'switch' });
  assert.equal(h.screen.state().switch, INTERRUPT_SWITCH.OFF, 'the setting is unchanged');

  assert.deepEqual({ ...h.screen.setDigest({ severity: 'critical' }) }, { ok: false, code: 'bad-severity', field: 'severity' });
  assert.deepEqual({ ...h.screen.setDigest(null) }, { ok: false, code: 'bad-digest', field: null });
  assert.deepEqual({ ...h.screen.setPresence({ state: 'gone' }) }, { ok: false, code: 'bad-presence', field: 'state' });
  assert.deepEqual({ ...h.screen.setPresence(null) }, { ok: false, code: 'bad-presence', field: null });

  // ... and a message that is not one is refused by the same door.
  assert.deepEqual({ ...(await h.screen.accept('')) }, { ok: false, code: 'bad-text', field: 'text' });
  assert.deepEqual({ ...(await h.screen.accept(null)) }, { ok: false, code: 'bad-text', field: 'text' });
});

test('a lease state that is not one is refused, and the screen keeps the one it had', async () => {
  const h = await harness();
  const theirs = takeLease(emptyLeaseState(), { holder: LAPTOP, at: h.now() });
  await h.screen.setLease(theirs.state);

  const refused = await h.screen.setLease({ claim: { holder: LAPTOP }, ttl: 0 });
  assert.equal(refused.ok, false);
  assert.equal(refused.code, 'bad-lease');
  assert.deepEqual(h.screen.state().lease, { holder: LAPTOP, at: h.now() }, 'P1.2\'s refusal, and no state lost');
});

test('the screen is built from a pipeline, a client, a clock and a holder, and says so when it is not', async () => {
  const h = await harness();
  const deps = { pipeline: h.pipeline, client: h.client, now: h.now, holder: PHONE };
  assert.throws(() => createVoiceScreen({ ...deps, pipeline: {} }), TypeError);
  assert.throws(() => createVoiceScreen({ ...deps, client: { send: () => {} } }), TypeError);
  // A client this screen can send with and poll but not ASK about the licence
  // is a wiring failure too (S6.3): `accept` asks it before its own offline
  // refusal, and a screen that refused offline otherwise would be answering
  // "the orchestrator is offline" for a licence's reason.
  assert.throws(
    () => createVoiceScreen({ ...deps, client: { send: () => {}, poll: () => {} } }),
    TypeError,
    'the licence question is part of the client this screen needs',
  );
  assert.throws(() => createVoiceScreen({ ...deps, now: 'now' }), TypeError);
  assert.throws(() => createVoiceScreen({ ...deps, holder: '' }), TypeError);
  assert.throws(() => createVoiceScreen({ ...deps, switch: 'sometimes' }), TypeError);
  assert.throws(() => createVoiceScreen({ ...deps, utterance: 'confirm' }), TypeError);
  assert.throws(() => createVoiceScreen(), TypeError);
});

test('a final transcript goes to the spoken dialogue when the app wires one in (P6.12)', async () => {
  // P6.12's seam: the dialogue decides whether the words are a message, an app
  // command or a confirmation. The screen's `accept` is what the dialogue's own
  // `send` is wired to, so the message path -- and its offline refusal -- is
  // unchanged; what changes is that a final is no longer *always* a message.
  const heard = [];
  const wired = await harness({
    utterance: async (text) => {
      heard.push(text);
      return { ok: true };
    },
  });

  await wired.screen.start();
  wired.audioIn.speechStart();
  wired.audioIn.speechEnd();
  wired.stt.final('Fugaro, confirm');
  await settle();

  assert.deepEqual(heard, ['Fugaro, confirm'], 'the final went to the dialogue');
  assert.deepEqual(wired.pathsWritten().filter((path) => path.includes('/inbox/')), [],
    'and nothing was written: a confirmation is not a message');

  // The same turn without a dialogue is what P3.5 shipped: every final is a
  // message, written by the client. The phone looks first (P6.10's gate fails
  // closed on a consumer nothing has observed, so without the poll the words are
  // refused as unobserved rather than written), which the half above does not
  // need: what it asserts is that a dialogue was handed the words, not that a
  // message left the phone.
  const plain = await harness();
  await plain.plantHeartbeat();
  await plain.screen.poll();
  await plain.screen.start();
  plain.audioIn.speechStart();
  plain.audioIn.speechEnd();
  plain.stt.final('Fugaro, confirm');
  await settle();

  assert.deepEqual(plain.pathsWritten().filter((path) => path.includes('/inbox/')),
    [`mailbox/${UID}/inbox/m-1`], 'without a dialogue the words are a message');
});

test('a spoken launch on a lapsed licence is refused by the client, and never written', async () => {
  // S6.3's rule, at the seam P6.12 built: **a lapsed launch never reaches the
  // inbox** (the design's §4.3). The dialogue is wired the way the app wires it
  // -- its `send` IS the screen's `accept` -- and the client holds a licence at
  // the lapse, so this is the whole voice path from the resolved command to the
  // store. It holds because the verb the machine classified the sentence as
  // travels with it: a launch and agent text are the same bytes at the write
  // path, so without the classification a lapsed launch would be written as
  // ordinary chatter.
  const wired = await harness({ licence: lapsedPort() });
  const dialogue = createVoiceDialogue({
    pipeline: wired.pipeline,
    send: wired.screen.accept,
    now: wired.now,
    newId: () => 'u-1',
  });
  // The phone looks before it writes (P6.10's gate fails closed on a consumer
  // nothing has observed), so that the chatter below is written and the launch's
  // silence is the licence's doing rather than the gate's.
  await wired.plantHeartbeat();
  await wired.screen.poll();

  // The refusal is SPOKEN (`state.js`'s own sentence, through the app's
  // speaker), so the utterance is played out the way every other one in this
  // file is.
  const refused = dialogue.propose({ text: 'Fugaro, launch the release', verb: 'launch' });
  await settle();
  wired.tts.finish();
  const launch = await refused;
  assert.equal(launch.ok, false);
  assert.equal(launch.code, LICENCE_STATE_CODES.LAPSED);
  // What the dialogue carries back is the code and the field, not the client's
  // whole refusal (P6.12's own rule, and the one its offline test pins), so the
  // proof that the owner was TOLD is the spoken sentence itself.
  assert.deepEqual(wired.tts.spoken(), [LICENCE_SPEECH[LICENCE_STATE_CODES.LAPSED]],
    'the owner hears the licence’s own sentence, and not a network one');
  await settle();
  assert.deepEqual(wired.pathsWritten().filter((path) => path.includes('/inbox/')), [],
    'a lapsed launch is not written, and nothing else was sent in its place');

  // The same phone, the same port, and agent text. The lapse keeps the chatter
  // (T12), so the refusal above is the classification's doing and not a client
  // that refuses everything.
  const said = await dialogue.utterance('hello there');
  assert.equal(said.outcome, DIALOGUE_OUTCOME.SENT);
  await settle();
  assert.deepEqual(wired.pathsWritten().filter((path) => path.includes('/inbox/')),
    [`mailbox/${UID}/inbox/m-1`], 'the chatter is still the owner’s, and still travels');
});

test('the screen shows what it is doing, in one frozen snapshot', async () => {
  const h = await harness();
  const state = h.screen.state();
  assert.equal(Object.isFrozen(state), true);
  assert.deepEqual(Object.keys(state).sort(), [
    'conversation',
    'indicator',
    'lease',
    'leaseRefused',
    'microphone',
    'offline',
    'presence',
    'queued',
    'refused',
    'speaking',
    'switch',
    'transcript',
    'turn',
  ]);
  assert.equal(Object.isFrozen(state.queued), true);
  // Nothing has happened yet, and the snapshot says so rather than guessing:
  // no presence is `offline: false`, because P1.4 has not answered.
  const { indicator, ...rest } = state;
  assert.deepEqual(rest, {
    switch: 'off',
    presence: null,
    offline: false,
    microphone: { ok: true },
    queued: [],
    lease: null,
    leaseRefused: null,
    speaking: false,
    turn: false,
    transcript: null,
    // No transcript is wired in this harness, so there is no conversation to
    // show and the snapshot says so rather than guessing at one (X1, D2788).
    conversation: [],
    refused: null,
  });
  // The indicator has its place and is never blank (P5.3.7, design §4.2): one
  // badge per direction, and P5.3.6's fail-closed badge until the switch
  // answers -- which is `local — checking`, engine local, send false. This
  // harness wires no switch, so there is nothing to ask and the stand-in is
  // what a screen renders.
  assert.equal(Object.isFrozen(indicator), true);
  assert.deepEqual(Object.keys(indicator).sort(), ['stt', 'tts']);
  for (const [direction, badge] of Object.entries(indicator)) {
    assert.deepEqual(Object.keys(badge).sort(), [
      'direction', 'dismissible', 'engine', 'inFlight', 'persistent', 'provider', 'reason', 'refusal', 'send', 'state', 'text',
    ], direction);
    assert.equal(badge.direction, direction);
    assert.equal(badge.text, 'local — checking');
    assert.equal(badge.state, 'checking');
    assert.equal(badge.engine, 'local');
    assert.equal(badge.provider, null);
    assert.equal(badge.send, false, 'a badge the app could not build is never permission to send');
    assert.equal(badge.persistent, true);
    assert.equal(badge.dismissible, false);
    assert.equal(badge.refusal.code, SCREEN_CODES.NO_BADGE);
  }
  // ... and it follows the pipeline rather than caching: the user speaking is
  // in it, and so is the partial they are still saying.
  await h.screen.start();
  h.audioIn.speechStart();
  h.stt.partial('run the');
  assert.equal(h.screen.state().turn, true);
  assert.deepEqual(h.screen.state().transcript, { text: 'run the', final: false, engine: 'local' });
  h.audioIn.speechEnd();
  h.stt.final('run the tests');
  assert.deepEqual(h.screen.state().transcript, { text: 'run the tests', final: true, engine: 'local' });
});

// --- P5.3.7: the indicator's place, and the engine on each line -------------

/** A badge built by P5.3.6's own renderer, never by hand: a fixture that spelled
 * a badge itself could agree with `isBadge` about a shape the switch never
 * produces. */
function badgeFor(direction) {
  const consent = withConsent(null, 'deepgram', Date.UTC(2026, 9, 19)).consent;
  return renderIndicator({
    direction,
    settings: { stt: 'remote', tts: 'local' },
    consent,
    status: { ok: true, providers: ['deepgram'], direction: { stt: true, tts: false }, reason: null },
    lastCallInDirection: null,
  });
}

test('the indicator has its place, and the switch’s answer is what it shows', async () => {
  const asked = [];
  const h = await harness({
    indicator: async (direction) => {
      asked.push(direction);
      return badgeFor(direction);
    },
  });
  // The screen asks once as it is built (design §4.2: the badge is in place
  // before anything is spoken): the first direction's ask is already made by
  // the time a caller holds the screen, with no call of its own.
  assert.ok(asked.length > 0, 'the screen asks the switch as it is built');
  // ... and the app asks again on the design's own events, for both directions:
  // the switch is per direction, and one badge over two directions would be a
  // badge about neither.
  const built = asked.length;
  await h.screen.refreshIndicator();
  assert.ok(asked.length >= built + 2, 'a refresh asks both directions');
  assert.deepEqual([...new Set(asked)].sort(), ['stt', 'tts']);

  const { indicator } = h.screen.state();
  assert.deepEqual({ ...indicator.stt }, {
    ...indicator.stt,
    text: 'remote (deepgram)',
    state: 'remote',
    engine: 'remote',
    provider: 'deepgram',
    send: true,
    reason: null,
    inFlight: false,
    persistent: true,
    dismissible: false,
    refusal: null,
  });
  assert.equal(indicator.stt.direction, 'stt');
  // The other direction's switch is `local`, and its badge says so: two
  // directions, two answers, in one snapshot.
  assert.equal(indicator.tts.text, 'local');
  assert.equal(indicator.tts.engine, 'local');
  assert.equal(indicator.tts.send, false);

});

test('the badge is in the snapshot before the switch has answered, and it is never blank', async () => {
  // A source that never settles is what the slot before the first answer is
  // for: the screen is waiting on the hop, and §4.2 says the owner sees
  // `local — checking` rather than nothing while they wait. An app that
  // rendered a blank badge would be showing a blank where a promise about the
  // owner's speech belongs.
  const h = await harness({ indicator: () => new Promise(() => {}) });
  const { indicator } = h.screen.state();
  for (const direction of ['stt', 'tts']) {
    assert.equal(indicator[direction].text, 'local — checking', direction);
    assert.equal(indicator[direction].engine, 'local', direction);
    assert.equal(indicator[direction].provider, null, direction);
    assert.equal(indicator[direction].send, false, direction);
    assert.equal(indicator[direction].refusal.code, SCREEN_CODES.NO_BADGE, direction);
  }
});

test('a badge source that throws, or answers what is not a badge, leaves the fail-closed badge', async () => {
  const h = await harness({
    indicator: async (direction) => {
      if (direction === 'stt') throw new Error('the record could not be read');
      // A badge with a field the screen does not know is not a badge: the field
      // set is P5.3.6's, and rendering an unknown field would be rendering a
      // shape the switch never promised.
      return { ...badgeFor(direction), extra: true };
    },
  });
  await h.screen.refreshIndicator();

  const { indicator } = h.screen.state();
  for (const direction of ['stt', 'tts']) {
    assert.equal(indicator[direction].text, 'local — checking', direction);
    assert.equal(indicator[direction].engine, 'local', direction);
    assert.equal(indicator[direction].send, false, direction);
    assert.equal(indicator[direction].refusal.code, SCREEN_CODES.NO_BADGE, direction);
  }
  // A screen whose switch cannot be read keeps working: the badge is a
  // stand-in, and nothing else in the snapshot changed.
  assert.equal(h.screen.state().refused, null, 'the badge is not a refusal of the owner’s message');
});

test('the engine that produced an utterance is tagged on that line, and stays with it', async () => {
  let engine = 'local';
  const h = await harness({ engine: () => engine });
  await h.screen.start();

  h.audioIn.speechStart();
  h.stt.final('run the tests');
  assert.deepEqual(h.screen.state().transcript, { text: 'run the tests', final: true, engine: 'local' });

  // The tag is a fact about the utterance, not about the route taken later: a
  // line read after the second utterance went to a provider still says `local`.
  engine = 'deepgram';
  assert.equal(h.screen.state().transcript.engine, 'local');

  h.audioIn.speechStart();
  h.stt.final('and the linter');
  assert.deepEqual(h.screen.state().transcript, { text: 'and the linter', final: true, engine: 'deepgram' });
});

test('the line in the conversation keeps the engine of the words it holds, not the next utterance\'s', async () => {
  // X1 (D2788). The tag is read when the utterance arrives, and the send is a
  // round trip: reading it again where the line is appended -- one await later
  // -- stamps the owner's words with whatever the pipeline heard in between,
  // which is the lie the snapshot's own rule forbids one screen up.
  const transcript = createTranscript({ now: () => T0, newId: () => 'l-1' });
  let engine = 'local';
  // P6.12's dialogue, so the second final is not a second message the screen
  // accepts: this test is about one line's tag, not about the door.
  const h = await harness({ transcript, engine: () => engine, utterance: async () => null });
  await h.plantHeartbeat();
  await h.screen.poll();
  await h.screen.start();

  // The send is out and has not answered: `accept` yields at its first await,
  // and the next utterance -- from a provider -- arrives in the same tick.
  const accepting = h.screen.accept('run the tests');
  engine = 'deepgram';
  h.audioIn.speechStart();
  h.stt.final('and the linter');
  assert.equal(h.screen.state().transcript.engine, 'deepgram', 'the tag belongs to the words just heard');

  await accepting;
  await settle();
  assert.deepEqual(transcript.entries().map((one) => [one.text, one.engine]),
    [['run the tests', 'local']],
    'and the line says the engine that produced the words it holds');
});

test('an engine that cannot be named leaves its line untagged, and never tagged local', async () => {
  const bad = [
    () => { throw new Error('no route'); },
    () => '',
    () => 7,
    () => undefined,
  ];
  for (const engine of bad) {
    const h = await harness({ engine });
    await h.screen.start();
    h.audioIn.speechStart();
    h.stt.final('run the tests');
    // Not `local`: a line that said local about words that may have reached a
    // provider is the one lie the badge exists to prevent (§4.2).
    assert.equal(h.screen.state().transcript.engine, null);
    assert.equal(h.screen.state().transcript.text, 'run the tests', 'and the words are still shown');
  }
});

test('a badge source or an engine that is not a function is refused where the screen is built', async () => {
  const h = await harness();
  for (const indicator of ['renderIndicator', {}, 7]) {
    assert.throws(
      () => createVoiceScreen({
        pipeline: h.pipeline, client: h.client, now: h.now, holder: PHONE, indicator,
      }),
      TypeError,
      String(indicator),
    );
  }
  for (const engine of ['local', {}, 7]) {
    assert.throws(
      () => createVoiceScreen({
        pipeline: h.pipeline, client: h.client, now: h.now, holder: PHONE, engine,
      }),
      TypeError,
      String(engine),
    );
  }
});
