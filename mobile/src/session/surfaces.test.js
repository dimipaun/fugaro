// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Every surface on M3's real session, and every one of them stopping when it
// ends (mobile identity-pairing plan, task I2).
//
// **What this file is for.** C2 shipped a port and a fixed fake
// (`shared/mobile-session/stub.js`), so J2, J3, J4 and X1 could be written
// before the app could pair a project. I2 is the task where the real session
// arrives, and the plan's acceptance is one sentence: *the stub is deleted,
// jobs, text, confirmations and verbs run on M3's real session, and a test signs
// the session out and every surface stops.* This is that test.
//
// **Why it is not four small cases over the stub.** The stub answered the port's
// shape and nothing else: a fixed project, a fixed role, a fixed policy, no
// store, no key, no clock and no refresh. So a surface mounted on it proves it
// reads the port's fields, and proves nothing about what the app runs. Every
// session here is `src/session/fake.js`'s -- `createProjectSession` itself, M3's
// own class, over a token store that is a variable, a deterministic device key
// and a `fetch` that answers the two mobile routes -- which is what makes the
// three properties this file leans on real rather than arranged:
//
//   * the **rotation** a surface sees is M3's: `idToken()` presents the stored
//     refresh token, exchanges the custom token and rewrites the role and the
//     policy (O14, D2791), so a surface that reads either one through the
//     session's live getter sees the roster's answer rather than the pair-time
//     one;
//   * the **sign-out** is M3's: `endSession` is `signOutEverywhere`, which
//     revokes the family at the project, forgets the token and the device key,
//     and fires `signedOut` once -- the same path a refresh rotated out by
//     another device takes (D2794);
//   * the **refusal** a stopped surface meets is the port's own
//     `SessionPortError`, not a fake's stand-in: after sign-out `idToken()` and
//     `signMessage()` refuse `signed-out`, which is the one answer a surface is
//     allowed to rely on.
//
// **The red step, and how it was red.** With the stub mounted, the jobs case is
// the one that fails: the stub's `idToken()` refuses `signed-out` after
// `stubSignOut`, and `JobList.running()` used to catch every throw from the read
// and draw the project an `unreachable` row -- so a signed-out screen went on
// reading, accusing a project of an outage it did not have. `list.js` passes a
// `SessionPortError` on now, and the assertion below is what holds it.
//
// Hermetic (Global Constraint 10): no network, no device, no Firebase project
// and no home directory. Every token-shaped string is
// `src/session/fake.js`'s placeholder and every key-shaped one is this file's
// own.

import assert from 'node:assert/strict';
import { createPublicKey, generateKeyPairSync, sign as ed25519Sign, verify as ed25519Verify } from 'node:crypto';
import test from 'node:test';

import { PORT_CODES, SessionPortError } from '../../../shared/mobile-session/port.js';
import { canonicalBytes } from '../../../shared/mailbox-schema/index.js';
import { JOB_CODES, jobWrite, maySend } from '../../../shared/command/index.js';
import { costlyStart } from '../../../shared/confirm/index.js';
import { SecretStore, MemorySecureStore } from '../accounts/index.js';
import { STATE, dayKey } from '../feed/index.js';
import { JobList, createRunsRead } from '../jobs/index.js';
import { CLIENT_CODES, MemoryConnection, MemoryMailboxStore, MemorySpeaker, createMailboxClient } from '../mailbox/index.js';
import { TRANSCRIPT_CODES, createTranscript } from '../text/index.js';
import { FAKE_DATABASE_URL, FAKE_PROJECT_ID, FAKE_NOW_MS, endSession, fakeFetch, pairedSession, refreshAnswer } from './fake.js';

const RUN = '20261124-101530-ab12';
const SLUG = 'fugaro';
const TIMEOUT_MS = 21_600_000;
/** The run above started an hour and three quarters before the fake clock. */
const AGE_MS = FAKE_NOW_MS - Date.parse('2026-11-24T10:15:30Z');

/** D114's tuple, with a mailbox id shaped like an Auth uid and never a real one. */
const ACCOUNT = Object.freeze({
  id: 'laptop',
  firebaseProjectId: 'fugaro-dev',
  authUid: 'AbCdEf0123456789ghIJkl',
  fugaroProject: 'fugaro',
});

/** D118's secret list: what must not leave the device. Synthetic. */
const SECRETS = Object.freeze(['not-a-credential-test-secret']);

// The consumer's key pair, minted here and thrown away: its private half is the
// installation's in Cloud KMS and never comes near the app, and its public half
// is what C1's pair response carries and what a phone paired the new way pins
// (O12, J5c). A fake port would pin neither the key's length nor the bytes the
// signature covers, and those are exactly what the client holds the consumer to.
const CONSUMER = generateKeyPairSync('ed25519');

/** ED25519_SPKI_PREFIX is the twelve bytes every Ed25519 public key's DER
 * spelling starts with, so the raw 32-byte key the pair response carries can be
 * handed to Node. */
const ED25519_SPKI_PREFIX = Buffer.from('302a300506032b6570032100', 'hex');

/** The public half as the pair response spells it: the 32 raw bytes of an
 * Ed25519 key, unpadded base64url (`internal/mailbox/kmssigner.go`). */
function rawPublicKey(pair) {
  const der = pair.publicKey.export({ type: 'spki', format: 'der' });
  return Buffer.from(der.subarray(der.length - 32)).toString('base64url');
}

const CONSUMER_KEY = rawPublicKey(CONSUMER);

/** The Ed25519 port `createMailboxClient` takes: Node's own, over the raw
 * 32-byte key. It refuses a key or a signature of another length rather than
 * reading one, so a length the app's own primitive would throw on is a `false`. */
function consumerVerify(signature, message, publicKey) {
  if (publicKey.length !== 32) throw new RangeError('the public key is not 32 bytes');
  if (signature.length !== 64) throw new RangeError('the signature is not 64 bytes');
  const key = createPublicKey({
    key: Buffer.concat([ED25519_SPKI_PREFIX, Buffer.from(publicKey)]),
    format: 'der',
    type: 'spki',
  });
  return ed25519Verify(null, Buffer.from(message), key, Buffer.from(signature));
}

/** A record as the consumer writes it: the schema's canonical bytes, covered by
 * its own signature (J6's KMS signer, in one line). */
function consumerSigned(record, direction) {
  const bytes = ed25519Sign(null, Buffer.from(canonicalBytes(record, direction), 'utf8'), CONSUMER.privateKey);
  return { ...record, sig: Buffer.from(bytes).toString('base64url') };
}

/** A launch as O10's typed action carries it, and a cancel as P6.3's record
 * does. Both are the shapes `internal/mailbox` writes; neither is minted here. */
const LAUNCH = Object.freeze({ id: 'a-1', verb: 'launch', mode: 'pro', target: { repo: 'fugaro/fugaro' } });
const CANCEL = Object.freeze({ id: 'a-2', verb: 'cancel', target: { run: RUN }, confirmation: { id: 'c-1', at: FAKE_NOW_MS } });

/** The two nodes of the run above, as the read composes them. */
const day = dayKey(Date.parse('2026-11-24T10:15:30Z'));
const OUTCOME = `${FAKE_DATABASE_URL}/outcomes/${day}/${SLUG}/${RUN}.json`;
const SPEND = `${FAKE_DATABASE_URL}/spend/${day}/runs/${SLUG}/${RUN}.json`;

/** The database, answering the run's two nodes: a share spent, no outcome
 * entry, which is what a running job is (J2). */
function database(answers = { [SPEND]: { status: 200, body: JSON.stringify({ spent: 1_250_000 }) } }) {
  const asked = [];
  return {
    asked,
    fetch: async (url, init) => {
      asked.push({ url, init });
      const answer = answers[url] ?? { status: 200, body: 'null' };
      return { status: answer.status, text: async () => answer.body };
    },
  };
}

/** The running-jobs half of the app's screen, over one paired session. */
function jobListFor(session, fetch) {
  const read = createRunsRead({
    projects: [{ projectId: FAKE_PROJECT_ID, databaseUrl: FAKE_DATABASE_URL, runs: [{ run: RUN, slug: SLUG, timeoutMs: TIMEOUT_MS }] }],
    fetch,
  });
  assert.equal(read.ok, true);
  // The feed half is not this file's: `list.js` only asks the reader for a
  // snapshot, and this surface's half is the paired sessions beside it.
  const reader = { snapshot: () => ({}) };
  return new JobList({ reader, sessions: [session], readRuns: read.readRuns, now: () => FAKE_NOW_MS });
}

/**
 * The app's mailbox client over a real session -- session-paired, so it signs
 * with the port's `signMessage` and writes `sig` rather than D171's `mac`
 * (J5b, O6).
 *
 * The consumer's key and the Ed25519 port are wired with it because the
 * constructor requires both of a session-paired phone (O12) and a half-wired
 * phone is a bug it must catch, and because a send is gated on having heard
 * from the orchestrator: the phone starts where the app's does, with one poll
 * already made over a heartbeat the consumer's end delivered, signed with its
 * own key. Without that pass every send here would be a test of the gate's
 * `consumer-unobserved` refusal instead of the write.
 */
async function mailboxFor(session) {
  const store = new MemoryMailboxStore();
  let minted = 0;
  const client = createMailboxClient({
    account: ACCOUNT,
    keys: new SecretStore(new MemorySecureStore()),
    store,
    connection: new MemoryConnection(),
    session,
    consumerKey: CONSUMER_KEY,
    verifySignature: consumerVerify,
    speaker: new MemorySpeaker(),
    now: () => FAKE_NOW_MS,
    newId: () => `m-${++minted}`,
    secrets: SECRETS,
    heartbeatIntervalMs: 60_000,
  });
  // `deliver` and not `write`: this is the OTHER end's node, and `writes()` must
  // stay the record of what the phone itself asked for. A poll is a read and
  // mints no id.
  store.deliver(client.paths.heartbeat, consumerSigned({ at: FAKE_NOW_MS - 1_000, boot: 'boot-0001' }, 'heartbeat'));
  const heard = await client.poll();
  assert.equal(heard.ok, true, 'the fixture heartbeat is one this phone can verify');
  return { client, writes: () => [...store.writes()] };
}

/** A session whose first `idToken()` rotates into the answer given. */
function rotatingInto(overrides) {
  return pairedSession({ fetch: fakeFetch({ refresh: { status: 200, body: refreshAnswer(overrides) } }) });
}

test('the jobs surface reads the paired project, and stops when the session ends', async () => {
  const session = await pairedSession();
  const list = jobListFor(session, database().fetch);

  assert.deepEqual(await list.running(), {
    ok: true,
    read: true,
    rows: [{
      project: FAKE_PROJECT_ID,
      run: RUN,
      state: 'running',
      ageMs: AGE_MS,
      spend: { state: STATE.MEASURED, value: 1.25 },
    }],
  });

  await endSession(session);
  // The port's refusal and not a row: a screen that has signed out stops, and
  // "this project is unreachable" is a sentence about an outage it did not have.
  await assert.rejects(
    () => list.running(),
    (error) => error instanceof SessionPortError && error.code === PORT_CODES.SIGNED_OUT,
  );
});

test('the text surface holds the conversation, and stops when the session ends', async () => {
  const session = await pairedSession();
  const transcript = createTranscript({ session, now: () => FAKE_NOW_MS, newId: () => 'line-1' });

  assert.equal(transcript.project_id, FAKE_PROJECT_ID);
  const said = transcript.append({ who: 'operator', source: 'text', text: 'what is running?' });
  assert.equal(said.ok, true);
  assert.equal(transcript.ended(), false);

  await endSession(session);
  assert.equal(transcript.ended(), true);
  assert.deepEqual(transcript.append({ who: 'agent', source: 'outbox', text: 'two runs' }), {
    ok: false,
    code: TRANSCRIPT_CODES.SIGNED_OUT,
    field: 'session',
  });
  // What was already said stays: the conversation happened.
  assert.deepEqual(transcript.entries().map((line) => line.text), ['what is running?']);
});

test('the confirmations surface reads the session’s live policy, and its write stops', async () => {
  // The paired policy names `pro` as costly; the refresh that follows does not.
  const session = await rotatingInto({
    policy: { costly_modes: [], biometric_on_costly: false, compact_threshold_percent: 40, crash_reports: true },
  });
  const costly = () => costlyStart('pro', session.policy.costly_modes, session.policy.biometric_on_costly);
  assert.deepEqual(costly(), { costly: true, biometric: false });

  // A rotation rewrites the policy (O14, D2791), and the surface reads it
  // through the session rather than holding the pair-time answer.
  await session.idToken();
  assert.deepEqual(costly(), { costly: false, biometric: false });

  // ... and the launch the read-back authorises stops at the app's one write
  // path once the session is over: the record is not written and the owner is
  // told which of the two it was.
  const { client, writes } = await mailboxFor(session);
  const launch = jobWrite(session, { verb: 'launch', text: 'launch the docs task', record: LAUNCH });
  assert.equal(launch.ok, true);
  await endSession(session);
  const refused = await client.send(launch.text, launch.options);
  assert.equal(refused.code, CLIENT_CODES.KEY_UNREADABLE);
  assert.deepEqual(writes(), [], 'a signed-out phone writes nothing');
});

test('the verbs surface rides the session’s role and token, and stops when the session ends', async () => {
  const session = await rotatingInto({ role: 'viewer' });
  const { client, writes } = await mailboxFor(session);

  assert.equal(maySend(session, 'launch'), true);
  const cancel = jobWrite(session, { verb: 'cancel', text: 'cancel the docs refactor', record: CANCEL });
  assert.equal(cancel.ok, true);
  const sent = await client.send(cancel.text, cancel.options);
  assert.equal(sent.ok, true);
  // The write is a session's: signed with the device key the port holds, and
  // never with a keychain MAC key this phone does not have (J5b, O6).
  const [written] = writes();
  assert.equal(written.value.sig.length, 86);
  assert.equal(Object.hasOwn(written.value, 'mac'), false);
  assert.equal(written.value.action.verb, 'cancel');

  // The roster's role is rewritten at every refresh: a person whose membership
  // changed learns it here, and a control the session cannot use is hidden --
  // an operator's two verbs, and neither of them for a viewer.
  await session.idToken();
  assert.equal(maySend(session, 'launch'), false);
  assert.equal(jobWrite(session, { verb: 'cancel', text: 'cancel the docs refactor', record: CANCEL }).ok, false);
  assert.deepEqual(jobWrite(session, { verb: 'launch', text: 'launch the docs task', record: LAUNCH }), {
    ok: false,
    code: JOB_CODES.NOT_PERMITTED,
    field: 'verb',
  });

  await endSession(session);
  const stopped = await client.send(cancel.text, cancel.options);
  assert.equal(stopped.code, CLIENT_CODES.KEY_UNREADABLE);
  assert.equal(writes().length, 1, 'the signed-out send added nothing');
  // The token the read rides on refuses too: one sign-out, one answer.
  await assert.rejects(
    () => session.idToken(),
    (error) => error instanceof SessionPortError && error.code === PORT_CODES.SIGNED_OUT,
  );
});
