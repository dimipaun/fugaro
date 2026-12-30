// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The app's mailbox client (mobile plan, Task P3.6; D111, D113, D113b, D118).
//
// The plan writes this task's test list as a list of things the client does
// **not** do, and this file is in that order:
//
//   * one message per utterance, with a fresh id, and **no other path** --
//     asserted over the whole write set of a scenario, not per call;
//   * **no unsigned write is ever attempted**: with no key the refusal happens
//     before the store is called, and every record that does reach the store
//     carries a tag over P6.3's canonical bytes that verifies under the key
//     from platform secure storage;
//   * reads are exactly its own outbox and the heartbeat, in that order, and
//     **the heartbeat is never written** (D113b -- it is the orchestrator's);
//   * an outbox message or a heartbeat whose tag does not verify is dropped:
//     not spoken, not acked, and never able to announce a live orchestrator;
//   * **it acks only after it has spoken**, on the message's own `acked` child
//     and nowhere else -- asserted as an order and not only as a fact;
//   * a re-delivery after a reconnect is the same record, and P1.1 answers it
//     as a duplicate, so the consumer does not act on it twice.
//
// It runs against the fakes this directory ships (`MemoryMailboxStore`,
// `MemorySpeaker`, P3.1's `MemorySecureStore`) and, for the duplicate case,
// against P1.1 itself -- with no network, no device and no Firebase project
// (Global Constraint 10). The only two real modules it leans on are the ones
// the client is built from: P6.3's schema (`macOf`, used to sign a fixture the
// way the consumer's other end would) and P1.1's state machine.
//
// Every secret-shaped string below is synthetic and is not recorded from any
// installation (`belong` least of all, Global Constraint 11).

import assert from 'node:assert/strict';
import { createPublicKey, generateKeyPairSync, sign as ed25519Sign, verify as ed25519Verify } from 'node:crypto';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { KIND, OUTCOME, REFUSAL, initialState, step } from '../../../shared/mailbox/index.js';
import { REFUSALS as SCHEMA_REFUSALS, SIG_CHARS, canonicalBytes, validateHeartbeat, validateMessage } from '../../../shared/mailbox-schema/index.js';
import { REASON, STATE, evaluatePresence } from '../../../shared/presence/index.js';
import { MemorySecureStore, SecretStore, secret } from '../accounts/index.js';
import { LICENCE_SPEECH, LICENCE_STATE_CODES, LICENCE_STATES, createLicenceState } from '../licence/state.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { CLIENT_CODES, MAILBOX_TTL_MS, PRESENCE_REASON, createMailboxClient, toPresenceHeartbeat } from './client.js';
import { MemoryConnection } from './connection.js';
import { GATE_CODES, OFFLINE_SPEECH } from './gate.js';
import { macOf } from './mac.js';
import { MemoryMailboxStore, STORE_CODES } from './store.js';
import { MemorySpeaker } from './speaker.js';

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
const DAY_MS = 24 * 60 * 60 * 1_000;
const INTERVAL_MS = 60_000;

/** D171's per-pairing key, synthetic: 32 bytes of hex is what the store holds. */
const MAC_KEY = 'synthetic-mac-key-0123456789abcdef';
/** D118's secret list: what must not leave the device. */
const SECRETS = ['synthetic-token-0123456789'];
/** Another pairing's key, for the "the tag is not this pairing's" cases. */
const OTHER_KEY = 'synthetic-mac-key-fedcba9876543210';

const INBOX = `mailbox/${UID}/inbox`;
const OUTBOX = `mailbox/${UID}/outbox`;
const HEARTBEAT = `mailbox/${UID}/heartbeat`;

/** A message as this pairing signs it, for the phone to read out of its outbox. */
function signed(record, direction, key = MAC_KEY) {
  return { ...record, mac: macOf(record, key, direction) };
}

// ---------------------------------------------------------------------------
// O12's fixtures: the consumer's own key (J5c)
// ---------------------------------------------------------------------------

// The consumer's key pair, minted here and thrown away: its private half is the
// installation's in Cloud KMS and never comes near the app, and its public half
// is what C1's pair response carries and what a phone paired the new way pins.
// A fake port would pin neither the key's length nor the bytes the signature
// covers, and those are exactly what this client has to hold the consumer to.
const CONSUMER = generateKeyPairSync('ed25519');
const OTHER_CONSUMER = generateKeyPairSync('ed25519');

/** ED25519_SPKI_PREFIX is the twelve bytes every Ed25519 public key's DER
 * spelling starts with, so the raw 32-byte key the pair response carries can be
 * handed to Node. `licence/verify.test.js` has the same constant for the same
 * reason. */
const ED25519_SPKI_PREFIX = Buffer.from('302a300506032b6570032100', 'hex');

/** The public half as the pair response spells it: the 32 raw bytes of an
 * Ed25519 key, unpadded base64url (`internal/mailbox/kmssigner.go`). */
function rawPublicKey(pair) {
  const der = pair.publicKey.export({ type: 'spki', format: 'der' });
  return Buffer.from(der.subarray(der.length - 32)).toString('base64url');
}

/** The consumer's public key, as a phone paired the new way pinned it. */
const CONSUMER_KEY = rawPublicKey(CONSUMER);

/** The Ed25519 port `createMailboxClient` takes: Node's own, over the raw
 * 32-byte key, which is the shape the licence verifier is handed too. It
 * refuses a key or a signature of another length rather than reading one, so a
 * length the app's own primitive would throw on is a `false` here. */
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

/** A record as the consumer writes it: the same canonical bytes the phone MACs,
 * covered by its own signature instead (J6's KMS signer, in one line). */
function consumerSigned(record, direction, pair = CONSUMER) {
  const bytes = ed25519Sign(null, Buffer.from(canonicalBytes(record, direction), 'utf8'), pair.privateKey);
  return { ...record, sig: Buffer.from(bytes).toString('base64url') };
}

function refuse(code, field) {
  return Object.freeze({ ok: false, code, field });
}

/**
 * The store the client sees, with its own log of what the CLIENT asked for.
 *
 * The fixtures write through `db` instead, so `writes()` answers "what did the
 * client write" and not "what does the database hold" -- which is the question
 * D113 is about. The call order is recorded in `events`, so a test can assert
 * that the speak happens before the ack rather than next to it.
 */
class LoggedStore {
  #db;
  #events;
  #writes = [];
  #reads = [];

  constructor(db, events) {
    this.#db = db;
    this.#events = events;
  }

  /** The database behind the port, for plantings and for raw inspection. */
  get db() {
    return this.#db;
  }

  async write(path, value) {
    // The attempt is recorded whether or not it lands: the client's report is
    // about what it tried, and "no unsigned write was attempted" is a claim
    // about attempts.
    this.#writes.push(Object.freeze({ path, value }));
    this.#events.push(`write:${path}`);
    return this.#db.write(path, value);
  }

  async read(path) {
    this.#reads.push(Object.freeze({ path }));
    this.#events.push(`read:${path}`);
    return this.#db.read(path);
  }

  writes() {
    return Object.freeze([...this.#writes]);
  }

  reads() {
    return Object.freeze([...this.#reads]);
  }

  /**
   * Start counting from here: the harness's own observing pass (P6.10's M2) is
   * fixture setup, and "poll read nothing" must stay a claim about the test's own
   * calls and not about the pass that put the phone in the state the app is in.
   * Nothing that happens after the mark is hidden, which is the whole point of
   * marking rather than swapping the store out.
   */
  mark() {
    this.#writes.length = 0;
    this.#reads.length = 0;
  }
}

/** A speaker that records the order it spoke in, beside the store's writes. */
class LoggedSpeaker extends MemorySpeaker {
  #events;

  constructor(events, options = {}) {
    super(options);
    this.#events = events;
  }

  async speak(text) {
    const said = await super.speak(text);
    if (said.ok) this.#events.push(`speak:${text}`);
    return said;
  }
}

/** A speaker that keeps what the client said about each speech, beside the words. */
class ProvenanceSpeaker extends MemorySpeaker {
  #said = [];

  async speak(text, speech) {
    const verdict = await super.speak(text);
    this.#said.push(Object.freeze({ text, speech }));
    return verdict;
  }

  said() {
    return Object.freeze([...this.#said]);
  }
}

/**
 * A paired phone, its database, its speaker and the ports to inspect.
 *
 * `now` is a variable rather than a clock: nothing here reads the time, and a
 * test that wants "an hour later" says so. The id source mints `m-1`, `m-2`, …
 * unless a test supplies its own (the id-conflict case does).
 */
async function harness(options = {}) {
  const events = [];
  const db = options.db ?? new MemoryMailboxStore();
  const store = new LoggedStore(db, events);
  const speaker = options.speaker ?? new LoggedSpeaker(events);
  const keys = options.keys ?? new SecretStore(new MemorySecureStore());
  // P6.10's port: ONLINE unless a test says otherwise, so that a suite about
  // signing and acking is not silently a suite about being in a tunnel.
  const connection = options.connection ?? new MemoryConnection();
  // The key is stored under the INSTALLATION's id, which is not the mailbox's
  // (D114 vs the rules' `$mb == auth.uid`): the two tests that move the account
  // tuple are about exactly that.
  if (options.pair !== false) await pair(keys, options.key ?? MAC_KEY, (options.account ?? ACCOUNT).id);
  let nowMs = options.startMs ?? T0;
  let minted = 0;
  const client = createMailboxClient({
    account: options.account ?? ACCOUNT,
    keys,
    store,
    connection,
    speaker,
    now: () => nowMs,
    newId: options.newId ?? (() => `m-${++minted}`),
    secrets: options.secrets ?? SECRETS,
    heartbeatIntervalMs: options.heartbeatIntervalMs ?? INTERVAL_MS,
    ...(options.mailboxTtlMs === undefined ? {} : { mailboxTtlMs: options.mailboxTtlMs }),
    // S6.3's port. It is NOT defaulted here: `null` and `{}` are wiring bugs the
    // constructor must still catch, and a harness that quietly replaced them
    // would be a harness no test could use to ask about them.
    ...(options.licence === undefined ? {} : { licence: options.licence }),
    // O6's port, on the same terms: a client without one is a phone paired the
    // OLD way and a test that never mentions it is a test about that phone.
    //
    // A session brings the other two with it (J5c, O12): a phone paired the new
    // way holds no MAC key, so it reads the consumer's records with the public
    // key the pairing returned and the Ed25519 port, and the harness defaults
    // both -- a test about a session-paired phone is a test about a phone that
    // has them. A test that wants the half-wired client passes them explicitly.
    ...(options.session === undefined
      ? {}
      : {
        session: options.session,
        consumerKey: options.consumerKey === undefined ? CONSUMER_KEY : options.consumerKey,
        verifySignature: options.verifySignature === undefined ? consumerVerify : options.verifySignature,
      }),
  });

  // **The phone starts where the app's does: one poll already made.**
  //
  // P6.10's gate fails closed on a consumer nothing has observed (the review's
  // M2), so a harness that handed out a phone which had never looked would make
  // every send in this file a test of the gate's `consumer-unobserved` refusal.
  // The pass below is the state a paired, running phone is in within one
  // heartbeat interval: a fresh heartbeat is delivered into the database the way
  // the consumer's other end would write it (a delivery, not a phone write) and
  // the client polls once, which is a read and mints no id.
  //
  // **It is fixture setup and not the scenario**, which is why the logs the test
  // asserts on start here: `mark()` drops the reads this pass made, and it is
  // the same for the event trail. Nothing else of the pass is invisible, and
  // nothing needs to be: it speaks nothing (the databases a test hands in carry
  // no unanswered outbox message -- the two restarts pass back a database whose
  // one message is acked) and writes nothing (a poll on an empty outbox acks
  // nothing). A test that wants the unobserved phone instead asks for it with
  // `observe: false`, and a test that wants to watch this pass asserts on the
  // client before the harness has made it.
  if (options.observe !== false && options.pair !== false) {
    // `deliver` and not `write`: this is the OTHER end's node, so it lands even
    // where the phone's own port is set to refuse (`{failWrites: true}` is a
    // store that says no to the phone, not a consumer that stopped writing),
    // and it is not logged as a phone write -- `writes()` is the record of what
    // the client asked for.
    //
    // It is tagged the way the consumer writes it for THIS phone (J5c, O12): a
    // phone paired the new way has no MAC key and could not verify a MAC-signed
    // heartbeat at all, so the fixture follows the same scheme the client does.
    db.deliver(client.paths.heartbeat, options.session === undefined
      ? signed({ at: nowMs - 1_000, boot: 'boot-0001' }, 'heartbeat', options.key ?? MAC_KEY)
      : consumerSigned({ at: nowMs - 1_000, boot: 'boot-0001' }, 'heartbeat'));
    await client.poll();
    store.mark();
    // The key's own count is fixture setup too: `countingKeys` answers "was the
    // material asked for", and the observing poll asked for it legitimately.
    if (typeof keys.mark === 'function') keys.mark();
    events.length = 0;
  }

  return {
    client,
    store,
    speaker,
    keys,
    connection,
    db,
    events,
    paths: client.paths,
    setNow: (value) => {
      nowMs = value;
    },
    advance: (ms) => {
      nowMs += ms;
    },
    now: () => nowMs,
    // How many ids the default source has minted. "The gate is asked before the
    // id is minted" is an ordering claim about the client, and a claim about an
    // ordering needs something to count: `minted` is that, the way
    // `countingKeys`'s `asked()` is for the key.
    minted: () => minted,
    valueAt: (path) => db.valueAt(path),
  };
}

/**
 * P3.1's `SecretStore`, with a log of how many times the material was asked
 * for. "The key was not touched" is a claim about the ASK, not about what the
 * store answered, so the count is the thing a test asserts.
 */
function countingKeys(inner) {
  let asked = [];
  return {
    asked: () => Object.freeze([...asked]),
    /** Start counting from here: the harness's observing poll is setup. */
    mark: () => {
      asked = [];
    },
    put: (accountId, item, value) => inner.put(accountId, item, value),
    use: (accountId, item, fn) => {
      asked.push(item);
      return inner.use(accountId, item, fn);
    },
  };
}

/** Put the pairing key in the store, the way `fugaro pair` would (D111). */
async function pair(keys, key = MAC_KEY, accountId = ACCOUNT.id) {
  const made = secret('macKey', key);
  assert.equal(made.ok, true, 'the fixture key is a valid secret');
  const written = await keys.put(accountId, 'macKey', made.secret);
  assert.equal(written.ok, true, 'the fixture key is stored');
}

/** Plant a signed outbox message, as the consumer's other end would write it. */
async function plantOutbox(h, id, fields = {}, options = {}) {
  const { direction = 'outbox', key = MAC_KEY, tamper } = options;
  const base = {
    id,
    sender: UID,
    text: 'run 42 finished',
    at: h.now() - 1_000,
    ...fields,
  };
  // The tag is made over the record as it will be written, and `tamper` runs
  // AFTER the signature -- which is what a forger on the wire does. One write,
  // so the database's own `!data.exists()` never has to be worked around.
  const signedRecord = signed(base, direction, key);
  const record = tamper === undefined ? signedRecord : tamper(signedRecord);
  await h.db.write(`${OUTBOX}/${id}`, record);
  return record;
}

/** Plant a signed heartbeat at the mailbox's heartbeat node. */
async function plantHeartbeat(h, fields = {}, { direction = 'heartbeat', key = MAC_KEY, raw } = {}) {
  const base = { at: h.now() - 1_000, boot: 'boot-0001', ...fields };
  const record = raw === undefined ? signed(base, direction, key) : raw;
  await h.db.write(HEARTBEAT, record);
  return record;
}

/**
 * Every write the client asked for is one of D113's two paths: a message node
 * under its own inbox, or an `acked` child of a message in its own outbox.
 * There is no third path, and the heartbeat is never among them (D113b).
 */
function assertD113WriteSet(store, paths) {
  for (const { path, value } of store.writes()) {
    if (path.startsWith(`${paths.inbox}/`)) {
      assert.match(value.mac, /^[0-9a-f]{64}$/, `an inbox write with no tag: ${path}`);
      assert.equal(validateMessage(value).ok, true, `an inbox write the schema refuses: ${path}`);
      continue;
    }
    if (path.startsWith(`${paths.outbox}/`) && path.endsWith('/acked')) {
      assert.equal(value, true, `the ack must be exactly true: ${path}`);
      continue;
    }
    assert.fail(`a write outside D113's two paths: ${path}`);
  }
  assert.equal(
    store.writes().some((entry) => entry.path === paths.heartbeat),
    false,
    'the heartbeat is the orchestrator\'s write, never the phone\'s',
  );
}

// ---------------------------------------------------------------------------
// The wiring
// ---------------------------------------------------------------------------

test('every port and every value source is required, and nothing is guessed', () => {
  const base = {
    account: ACCOUNT,
    keys: new SecretStore(new MemorySecureStore()),
    store: new MemoryMailboxStore(),
    connection: new MemoryConnection(),
    speaker: new MemorySpeaker(),
    now: () => T0,
    newId: () => 'm-1',
    secrets: SECRETS,
    heartbeatIntervalMs: INTERVAL_MS,
  };
  assert.equal(createMailboxClient(base).ok, true);
  // A missing port is a wiring bug, not a refusal a caller can ignore: a
  // client built without a key store would fail at the first utterance, with
  // the owner waiting.
  // `connection` is deliberately NOT in this list: P6.10's port is optional and
  // its default refuses (`UNWIRED_CONNECTION`) -- see the test below.
  for (const field of ['account', 'keys', 'store', 'speaker', 'now', 'newId', 'secrets', 'heartbeatIntervalMs']) {
    const { [field]: _gone, ...rest } = base;
    assert.throws(() => createMailboxClient(rest), TypeError, `without ${field}`);
  }
  for (const field of ['keys', 'store', 'connection', 'speaker']) {
    assert.throws(() => createMailboxClient({ ...base, [field]: {} }), TypeError, field);
  }
  assert.throws(() => createMailboxClient(null), TypeError);
  assert.throws(() => createMailboxClient([]), TypeError);
  // The secret list is P1.3's input: a list that is not a list of strings is
  // refused here, where the app is being wired.
  for (const secrets of [undefined, null, 'a-secret', 42, {}, ['ok', 42]]) {
    assert.throws(() => createMailboxClient({ ...base, secrets }), TypeError, String(secrets));
  }
  // D117's interval, with P1.4's floor and ceiling: outside the band is a
  // wiring failure rather than something that surfaces from a poll.
  for (const heartbeatIntervalMs of [29_999, 0, -1, 1.5, 24 * 60 * 60 * 1_000 + 1, 'x', null]) {
    assert.throws(() => createMailboxClient({ ...base, heartbeatIntervalMs }), TypeError, String(heartbeatIntervalMs));
  }
  for (const mailboxTtlMs of [0, -1, 1.5, 'x', null]) {
    assert.throws(() => createMailboxClient({ ...base, mailboxTtlMs }), TypeError, String(mailboxTtlMs));
  }
});

test('a client built without a connection refuses to send, and says why (the review\'s BLOCKER)', async () => {
  // The first version of P6.10 REQUIRED the port and threw without it, which
  // broke seventy-seven of this app's own tests -- a wiring failure wearing a
  // gate's clothes, and the review's BLOCKER. The port is optional now, and its
  // default is the one that cannot send into the SDK's queue: a phone whose
  // connection was never wired answers `no-connection`, so the owner is told
  // "No connection. I have not sent that." instead of a write that arrives an
  // hour later. (`connection.js`'s `UNWIRED_CONNECTION`.)
  const wiring = {
    account: ACCOUNT,
    keys: new SecretStore(new MemorySecureStore()),
    store: new MemoryMailboxStore(),
    speaker: new MemorySpeaker(),
    now: () => T0,
    newId: () => 'm-1',
    secrets: SECRETS,
    heartbeatIntervalMs: INTERVAL_MS,
  };
  const client = createMailboxClient(wiring);
  assert.equal(client.ok, true, 'a client without a connection is built, not thrown at');
  assert.deepEqual(await client.send('run 42 finished'), {
    ok: false,
    code: GATE_CODES.NO_CONNECTION,
    field: 'connection',
    message: OFFLINE_SPEECH[GATE_CODES.NO_CONNECTION],
    told: true,
  });
  // A port that IS given and cannot answer is still a wiring bug: the default
  // covers "not wired", not "wired to nothing".
  assert.throws(() => createMailboxClient({ ...wiring, connection: {} }), TypeError, 'a half-wired connection');
});

test('the session is optional -- its absence is the old pairing, not a hole -- and a half-wired one throws', () => {
  // O6: a phone paired the new way is handed C2's port and signs with the device
  // key; a phone paired the old way has no port at all and tags with D171's
  // per-pairing key. Both are real pairings, so -- exactly as with `connection`,
  // and for the opposite reason -- the absence is not a fault: a client with no
  // session is the phone that writes the MAC.
  const wiring = {
    account: ACCOUNT,
    keys: new SecretStore(new MemorySecureStore()),
    store: new MemoryMailboxStore(),
    speaker: new MemorySpeaker(),
    now: () => T0,
    newId: () => 'm-1',
    secrets: SECRETS,
    heartbeatIntervalMs: INTERVAL_MS,
  };
  for (const session of [undefined, null]) {
    assert.equal(createMailboxClient({ ...wiring, session }).ok, true, String(session));
  }
  // A port that IS given and cannot sign would write records no consumer can
  // verify: that is a wiring bug, and it is caught here rather than at the
  // first utterance, with the owner waiting.
  for (const session of [{}, { signMessage: 'sign' }, 7, 'session', [], () => {}]) {
    assert.throws(() => createMailboxClient({ ...wiring, session }), TypeError, String(session));
  }
});

test('a session-paired phone is handed the consumer key and the verify port, and neither is optional', () => {
  // J5c, O12: the phone paired the new way holds no MAC key, so what it checks
  // the consumer's replies and its heartbeat with is the public key the pairing
  // returned and the Ed25519 port. The two arrive with the session, and a client
  // that got one and not the other would silently drop every reply -- a wiring
  // bug, caught here rather than message by message.
  const session = signingSession().session;
  const wiring = {
    account: ACCOUNT,
    keys: new SecretStore(new MemorySecureStore()),
    store: new MemoryMailboxStore(),
    speaker: new MemorySpeaker(),
    now: () => T0,
    newId: () => 'm-1',
    secrets: SECRETS,
    heartbeatIntervalMs: INTERVAL_MS,
  };
  // The whole triple is a client; a session without the key, or the key without
  // the port, is not.
  assert.equal(
    createMailboxClient({ ...wiring, session, consumerKey: CONSUMER_KEY, verifySignature: consumerVerify }).ok,
    true,
  );
  for (const consumerKey of [undefined, null, '', 7, {}]) {
    assert.throws(
      () => createMailboxClient({ ...wiring, session, consumerKey, verifySignature: consumerVerify }),
      TypeError,
      `a session with consumerKey ${String(consumerKey)}`,
    );
  }
  for (const verifySignature of [undefined, null, 'verify', 7, {}]) {
    assert.throws(
      () => createMailboxClient({ ...wiring, session, consumerKey: CONSUMER_KEY, verifySignature }),
      TypeError,
      `a session with verifySignature ${String(verifySignature)}`,
    );
  }
  // And the other way round: a phone with no session is the OLD pairing, which
  // reads with its MAC key and has no consumer key at all. A key or a port on
  // that client is a wiring bug too -- it is not a phone the consumer signed
  // anything for.
  for (const extra of [{ consumerKey: CONSUMER_KEY }, { verifySignature: consumerVerify }]) {
    assert.throws(() => createMailboxClient({ ...wiring, ...extra }), TypeError, Object.keys(extra)[0]);
  }
});

test('an account tuple that is not usable is a wiring failure carrying P3.1\'s code', () => {
  // The tuple is owner-typed, so its refusal is P3.1's -- and the message must
  // not echo what was in it (a tuple is printed nowhere).
  const broken = { ...ACCOUNT, id: 'lap top' };
  assert.throws(
    () => createMailboxClient({
      account: broken,
      keys: new SecretStore(new MemorySecureStore()),
      store: new MemoryMailboxStore(),
      connection: new MemoryConnection(),
      speaker: new MemorySpeaker(),
      now: () => T0,
      newId: () => 'm-1',
      secrets: SECRETS,
      heartbeatIntervalMs: INTERVAL_MS,
    }),
    (error) => {
      assert.equal(error instanceof TypeError, true);
      assert.equal(typeof error.code, 'string');
      assert.equal(error.message.includes('lap top'), false);
      return true;
    },
  );
});

test('the client is frozen, and so are the paths it writes to', async () => {
  const h = await harness();
  assert.equal(Object.isFrozen(h.client), true);
  assert.equal(Object.isFrozen(h.paths), true);
  assert.equal(h.paths.mailbox, `mailbox/${UID}`);
  assert.equal(h.paths.inbox, INBOX);
  assert.equal(h.paths.outbox, OUTBOX);
  assert.equal(h.paths.heartbeat, HEARTBEAT);
  assert.equal(h.paths.inboxMessage('m-1'), `${INBOX}/m-1`);
  assert.equal(h.paths.outboxMessage('r-1'), `${OUTBOX}/r-1`);
  assert.equal(h.paths.acked('r-1'), `${OUTBOX}/r-1/acked`);
  assert.throws(() => {
    'use strict';
    h.client.send = () => {};
  }, TypeError);
});

test('the client object is exactly its ten names, and nothing else is on it', async () => {
  // `index.test.js` pins the DOOR's export set; the object the builder returns
  // is the other half of the same rule, and it is the one a screen holds. A
  // `raw(path, value)` added here "for one screen" would be a second write path
  // with its own key handling -- the thing D113 and this whole task are about.
  // `unsent` is P6.10's one addition, and it is a read: the utterances the gate
  // refused, which nothing here will ever send. `licenceRefusal` is S6.3's
  // addition and it is a read too -- the refusal the licence would make for one
  // write, which a screen with a refusal of its own asks before it makes one.
  // `register` is P5.2.8's (§3.5 (b)): the push registration is a mailbox
  // message like any other, so it goes through THIS object and the key handling
  // stays here -- a `push/` module that signed and wrote its own record would be
  // the second write path D113 forbids. `sendJob` is J4's and it is a WRITE: a
  // start or a cancel, composed by `shared/command/verbs.js` and written through
  // this same object, which is exactly why the composition lives out there (it
  // has no store, no gate and no key) and the write lives here.
  const h = await harness();
  assert.deepEqual(Object.keys(h.client).sort(),
    ['flush', 'licenceRefusal', 'ok', 'paths', 'pending', 'poll', 'register', 'send', 'sendJob', 'unsent']);
  for (const name of ['raw', 'write', 'read', 'store', 'keys', 'key', 'mac', 'database', 'ref']) {
    assert.equal(name in h.client, false, name);
  }
});

test('the mailbox is the account\'s uid, and the key is the account\'s id', async () => {
  // D114's tuple names the installation (the keychain item); the rules' `$mb ==
  // auth.uid` names the mailbox. A client that conflated them would write to
  // another mailbox's path and sign with the wrong item's key.
  const h = await harness({ account: { ...ACCOUNT, id: 'desk', authUid: 'ZzYyXx0987654321abCDef' } });
  assert.equal(h.paths.inbox, 'mailbox/ZzYyXx0987654321abCDef/inbox');
  const sent = await h.client.send('run 42 finished');
  assert.deepEqual(sent, { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });
  assert.deepEqual(h.store.writes().map((entry) => entry.path), ['mailbox/ZzYyXx0987654321abCDef/inbox/m-1']);
  assert.equal(h.store.writes()[0].value.sender, 'ZzYyXx0987654321abCDef');
});

// ---------------------------------------------------------------------------
// One message per utterance, signed, on one path
// ---------------------------------------------------------------------------

test('one utterance is one message, with a fresh id each time', async () => {
  const h = await harness();
  assert.deepEqual(await h.client.send('run 42 finished'), { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });
  h.advance(1_000);
  assert.deepEqual(await h.client.send('merge it'), { ok: true, id: 'm-2', at: T0 + 1_000, text: 'merge it' });
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`, `${INBOX}/m-2`]);
  assertD113WriteSet(h.store, h.paths);
});

test('the message it writes is exactly the five fields, tagged over the schema\'s bytes', async () => {
  const h = await harness();
  h.advance(2_500);
  await h.client.send('run 42 finished');
  const written = h.valueAt(`${INBOX}/m-1`);
  assert.deepEqual(Object.keys(written), ['id', 'sender', 'text', 'at', 'mac']);
  assert.equal(written.id, 'm-1');
  assert.equal(written.sender, UID);
  assert.equal(written.text, 'run 42 finished');
  assert.equal(written.at, T0 + 2_500);
  // The tag is P6.3's, over the record without it, for the INBOX direction --
  // and it verifies under the key the platform store holds, which the client
  // itself never kept.
  assert.equal(written.mac, macOf({ id: 'm-1', sender: UID, text: 'run 42 finished', at: T0 + 2_500 }, MAC_KEY, 'inbox'));
  assert.equal(validateMessage(written).ok, true);
});

test('no unsigned write is ever attempted: without a key the store is not called', async () => {
  // The plan's sentence, as a test. Two ways to have no usable key, and in both
  // the write set stays empty -- an unsigned message is never *attempted*, not
  // merely never landed.
  //
  // **The key goes missing AFTER the phone has looked, and P6.10's M2 is why.**
  // A phone with no key cannot poll either (`poll` verifies the heartbeat with
  // the same key), so a phone that never had one refuses at the gate as
  // unobserved before the key is ever reached -- true, but not this test's
  // question, which is what happens at the key. Taking the key away from a phone
  // that has already observed the consumer is that question: the gate passes and
  // the send stops where it should.
  const gonePort = new MemorySecureStore();
  const unpaired = await harness({ keys: new SecretStore(gonePort) });
  await gonePort.deleteItem(`fugaro.account.${ACCOUNT.id}.macKey`);
  assert.deepEqual(await unpaired.client.send('run 42 finished'), refuse(CLIENT_CODES.NO_KEY, 'keys'));
  assert.deepEqual(unpaired.store.writes(), []);

  // The item is there and cannot be read (a value this module could not have
  // written): a different fact, and a different code.
  const port = new MemorySecureStore();
  const unreadable = await harness({ keys: new SecretStore(port) });
  await port.setItem(`fugaro.account.${ACCOUNT.id}.macKey`, 42);
  assert.deepEqual(await unreadable.client.send('run 42 finished'), refuse(CLIENT_CODES.KEY_UNREADABLE, 'keys'));
  assert.deepEqual(unreadable.store.writes(), []);

  // ... and the key is not in the refusal.
  assert.equal(JSON.stringify(await unreadable.client.send('x')).includes(MAC_KEY), false);
});

test('a pairing key short enough to turn up inside its own tag still speaks', async () => {
  // The leak fence in P3.1's `SecretStore.use` walks what the callback returned,
  // and this client's callback returns the tag it made with the key. A short key
  // is inside a 64-hex tag by chance -- `ab` is, in this very record -- and a
  // fence that read that coincidence as "the material came back out" would
  // refuse EVERY send as `key-unreadable`, which is the store's word for a key
  // that cannot be used at all. The fence's own test is
  // `accounts/secure-store.test.js`'s; this is the same fact at the boundary
  // the owner meets, where the cost of getting it wrong is a phone that cannot
  // speak.
  const SHORT_KEY = 'ab';
  const h = await harness({ key: SHORT_KEY });
  const tag = macOf({ id: 'm-1', sender: UID, text: 'run 42 finished', at: T0 }, SHORT_KEY, 'inbox');
  assert.equal(tag.includes(SHORT_KEY), true, 'the coincidence this test is about');
  assert.deepEqual(await h.client.send('run 42 finished'), { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });
  assert.equal(h.valueAt(`${INBOX}/m-1`).mac, tag, 'and the tag is the tag that key makes');
  assertD113WriteSet(h.store, h.paths);
  // A poll reads the consumer's reply with the same short key, so the fence
  // cannot refuse one direction and not the other.
  await plantOutbox(h, 'r-1', {}, { key: SHORT_KEY });
  const report = await h.client.poll();
  assert.deepEqual(report.spoken, ['r-1']);
  // The key reads BOTH directions: the harness has already observed the consumer
  // through this same short key (P6.10's M2 means a phone has to have looked),
  // so this poll sees a live orchestrator rather than an empty node -- and the
  // fence cannot refuse one direction while accepting the other.
  assert.equal(report.presence.state, STATE.LIVE);
});

test('the tag is over the REDACTED text, so a secret is in neither the bytes nor the tag', async () => {
  // D118's ordering, which is why redaction is a step in `send` and not
  // something the database adapter does: what is signed is what is written.
  const h = await harness();
  const said = `deploy with ${SECRETS[0]} please`;
  await h.client.send(said);
  const written = h.valueAt(`${INBOX}/m-1`);
  assert.equal(written.text, 'deploy with [REDACTED] please');
  assert.equal(JSON.stringify(h.store.writes()).includes(SECRETS[0]), false);
  assert.equal(
    written.mac,
    macOf({ id: 'm-1', sender: UID, text: 'deploy with [REDACTED] please', at: T0 }, MAC_KEY, 'inbox'),
  );
  // The unredacted utterance is not recoverable from the tag either: it is a
  // keyed digest of the redacted bytes.
  assert.equal(written.mac.includes(SECRETS[0]), false);
});

test('a text that is not text, or too long, is refused before anything is signed', async () => {
  const h = await harness();
  for (const text of [undefined, null, 42, {}, ['a'], '']) {
    assert.deepEqual(await h.client.send(text), refuse(CLIENT_CODES.BAD_TEXT, 'text'), String(text));
  }
  assert.deepEqual(await h.client.send('a'.repeat(4097)), refuse(CLIENT_CODES.TOO_LONG, 'text'));
  // The bound itself is the schema's, and the schema's own limit passes.
  assert.equal((await h.client.send('a'.repeat(4096))).ok, true);
  assert.equal(h.store.writes().length, 1, 'only the utterance that fits was attempted');
});

test('a text nobody can sign is refused as unsignable, and never as key-unreadable', async () => {
  // `canonicalBytes` throws for the characters the two languages spell
  // differently -- U+2028 and U+2029, which Go's encoder escapes and
  // JavaScript's does not, and an unpaired surrogate -- so the tag cannot be
  // computed for them at all. That throw happens INSIDE the key's callback,
  // where it would otherwise be indistinguishable from a Keychain that would not
  // open: the owner would be sent to re-pair over a character in their own
  // sentence. It is asked before the key is touched instead.
  const h = await harness({ keys: countingKeys(new SecretStore(new MemorySecureStore())), newId: () => 'm-1' });
  for (const [name, text] of [
    ['U+2028 LINE SEPARATOR', 'run 42 finished'],
    ['U+2029 PARAGRAPH SEPARATOR', 'run 42 finished'],
    ['an unpaired high surrogate', 'run 42\ud800finished'],
    ['an unpaired low surrogate', 'run 42\udc00finished'],
  ]) {
    assert.deepEqual(await h.client.send(text), refuse(CLIENT_CODES.UNSIGNABLE, 'text'), name);
  }
  assert.deepEqual(h.keys.asked(), [], 'the key was not even asked for');
  assert.deepEqual(h.store.writes(), [], 'and nothing was written');
  assert.deepEqual(h.client.pending(), [], 'nor is an unsendable utterance something to show as pending');
  // Nothing was recorded as used either: the id source's first id is still
  // free, so the same sentence without the character is a message.
  const sent = await h.client.send('run 42 finished');
  assert.deepEqual(sent, { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });
  assert.equal(h.keys.asked().length, 1, 'the key is asked for once, by the send that could be signed');
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`]);
  assertD113WriteSet(h.store, h.paths);
});

test('a control character is refused with the schema\'s reason, and nothing is written', async () => {
  // The other half of the same question, and a different answer: U+0007 and its
  // neighbours ARE signable (`JSON.stringify` escapes them the same way in both
  // languages), so the tag is made -- and it is the schema that refuses the
  // record, with its own code, before the write. Deleting that validation would
  // leave a message carrying a control character in the inbox, so this test is
  // what holds the validation in place.
  const h = await harness();
  for (const [name, text] of [
    ['U+0000 NUL', 'run\u000042'],
    ['U+0007 BELL', 'run 42\u0007'],
    ['U+000B LINE TABULATION', 'run\u000b42'],
    ['U+007F DELETE', 'run 42\u007f'],
  ]) {
    assert.deepEqual(await h.client.send(text), refuse(SCHEMA_REFUSALS.BAD_CHARACTER, 'text'), name);
  }
  assert.deepEqual(h.store.writes(), [], 'a record the schema refuses is never attempted');
  assert.deepEqual(h.client.pending(), []);
  // The edge of that rule is the SCHEMA's and not this module's: its text rule
  // is the C0 controls and DEL, so a line break, a tab and a C1 control are all
  // sent -- D118 redacts and signs a sentence, it does not flatten it, and a
  // second character rule here would be a rule the consumer does not share.
  for (const text of ['run 42\nfinished', 'run 42\tfinished', 'run 42\r\nfinished', 'run 42\u009cfinished']) {
    assert.equal((await h.client.send(text)).ok, true, JSON.stringify(text));
  }
  assertD113WriteSet(h.store, h.paths);
});

test('a clock that is not a time, and an id that is not a database key, are refused', async () => {
  const h = await harness();
  for (const value of [0, -1, 1.5, Number.NaN, 'now', undefined]) {
    h.setNow(value);
    assert.deepEqual(await h.client.send('run 42 finished'), refuse(CLIENT_CODES.BAD_CLOCK, 'now'), String(value));
  }
  assert.deepEqual(h.store.writes(), [], 'a message with no time is not written');
  h.setNow(T0);
  for (const bad of ['', 'a/b', 'a.b', 'a%b', 42, null, undefined, 'x'.repeat(101)]) {
    const client = createMailboxClient({
      account: ACCOUNT,
      keys: h.keys,
      store: h.store,
      connection: h.connection,
      speaker: h.speaker,
      now: () => T0,
      newId: () => bad,
      secrets: SECRETS,
      heartbeatIntervalMs: INTERVAL_MS,
    });
    // P6.10's gate refuses an unobserved consumer before it looks at the id
    // (M2), and the observation is PER-CLIENT state: a second client is a second
    // phone and has to have looked, so this one polls first, exactly as the
    // harness does for its own.
    await client.poll();
    assert.deepEqual(await client.send('run 42 finished'), refuse(CLIENT_CODES.BAD_ID, 'newId'), String(bad));
  }
  assert.deepEqual(h.store.writes(), [], 'an id the rules would refuse is not attempted either');
});

test('an id that has already been used is not used twice', async () => {
  // P2.1's template denies a second write to a node that exists, so a reused id
  // means the consumer keeps the FIRST message and this utterance is lost
  // silently. The id source's bug is caught before anything is signed.
  const h = await harness({ newId: () => 'm-1' });
  assert.equal((await h.client.send('run 42 finished')).ok, true);
  h.advance(1_000);
  assert.deepEqual(await h.client.send('merge it'), refuse(CLIENT_CODES.ID_CONFLICT, 'newId'));
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`]);
  assert.equal(h.valueAt(`${INBOX}/m-1`).text, 'run 42 finished', 'the first utterance stands');
  assert.equal(h.valueAt(`${INBOX}/m-1`).at, T0, 'and its own time, not the second one\'s');
  // Nothing is pending: the refused utterance was never a message.
  assert.deepEqual(h.client.pending(), [
    { id: 'm-1', at: T0, text: 'run 42 finished', landed: true },
  ]);
});

// ---------------------------------------------------------------------------
// The reconnect: re-send, verbatim, until the outbox answers
// ---------------------------------------------------------------------------

test('a write that does not land is kept, reported, and re-sent byte for byte', async () => {
  const h = await harness();
  h.store.db.setFailures({ failWrites: true });
  const refused = await h.client.send('run 42 finished');
  assert.equal(refused.ok, false);
  assert.equal(refused.code, STORE_CODES.WRITE_FAILED, 'the store\'s own code, not a new one');
  assert.deepEqual(h.client.pending(), [
    { id: 'm-1', at: T0, text: 'run 42 finished', landed: false },
  ]);
  // The phone comes back. The re-send is the SAME record: same id, same `at`,
  // same tag (P1.1's caller duty -- never retry an id with a new `at`).
  h.store.db.setFailures({ failWrites: false });
  h.advance(30_000);
  const flushed = await h.client.flush();
  assert.deepEqual(flushed.written, ['m-1']);
  assert.deepEqual(flushed.failed, []);
  assert.deepEqual(flushed.outstanding, ['m-1']);
  const attempts = h.store.writes();
  assert.equal(attempts.length, 2);
  assert.deepEqual(attempts[1].value, attempts[0].value);
  assert.equal(h.valueAt(`${INBOX}/m-1`).at, T0, 'stamped when it was said, not when it landed');
  assert.deepEqual(h.client.pending(), [
    { id: 'm-1', at: T0, text: 'run 42 finished', landed: true },
  ]);
  assertD113WriteSet(h.store, h.paths);
});

test('a message that is already there is a landed write, not a failure', async () => {
  // The template's `!data.exists()` denies a re-write, and the phone cannot
  // tell that denial from "you are not allowed". Reading it as landed is what
  // makes a retry after a lost acknowledgement safe.
  const h = await harness();
  await h.client.send('run 42 finished');
  const first = h.valueAt(`${INBOX}/m-1`);
  const again = await h.client.flush();
  assert.deepEqual(again.written, ['m-1'], 'the re-write was denied, and that is "it is there"');
  assert.deepEqual(again.failed, []);
  assert.deepEqual(h.valueAt(`${INBOX}/m-1`), first, 'and the first message stands');
  // The same holds for a store that quietly accepts the re-write: the client
  // does not depend on the denial. What is asserted is that the re-write really
  // LANDED there -- the node is written a second time, and what stands
  // afterwards is the record the client re-sent and not whatever was at the
  // node. A planted value is what makes the two distinguishable: with the
  // denial in place there is nothing to overwrite, so only this half can show
  // the second write was accepted.
  const permissive = await harness({ db: new MemoryMailboxStore({ existsRefuses: false }) });
  await permissive.client.send('run 42 finished');
  const stamped = permissive.valueAt(`${INBOX}/m-1`);
  await permissive.db.write(`${INBOX}/m-1`, { ...stamped, text: 'something else' });
  assert.deepEqual((await permissive.client.flush()).written, ['m-1']);
  assert.deepEqual(permissive.valueAt(`${INBOX}/m-1`), stamped, 'the re-send is what stands');
  assert.equal(permissive.valueAt(`${INBOX}/m-1`).text, 'run 42 finished', 'the planted text is gone');
});

test('flush sends nothing when the outbox has answered everything', async () => {
  const h = await harness();
  assert.deepEqual(await h.client.flush(), { ok: true, written: [], failed: [], expired: [], outstanding: [] });
  assert.deepEqual(h.store.writes(), []);
  await h.client.send('run 42 finished');
  h.store.db.setFailures({ failWrites: true });
  const flushed = await h.client.flush();
  assert.deepEqual(flushed.failed, [{ id: 'm-1', code: STORE_CODES.WRITE_FAILED }]);
  assert.deepEqual(flushed.written, []);
  assert.deepEqual(flushed.outstanding, ['m-1'], 'still unanswered, so still re-sent');
});

test('a message still pending at D118\'s TTL is dropped and reported, not retried for ever', async () => {
  const h = await harness();
  h.store.db.setFailures({ failWrites: true });
  await h.client.send('run 42 finished');
  assert.equal(MAILBOX_TTL_MS, 72 * 60 * 60 * 1_000, 'D118\'s number, in the plan (O5)');
  // At the boundary the phone still tries, because the comparison is `>` and
  // not `>=`: exactly 72 h is still inside the mailbox TTL.
  h.advance(MAILBOX_TTL_MS);
  assert.deepEqual((await h.client.flush()).expired, []);
  // One millisecond past it, the phone stops -- and says so.
  h.advance(1);
  const flushed = await h.client.flush();
  assert.deepEqual(flushed.expired, [{ id: 'm-1', code: 'expired' }]);
  assert.deepEqual(flushed.outstanding, []);
  assert.deepEqual(h.client.pending(), []);
  // A later flush does not resurrect it, and nothing was written past the
  // boundary: the two attempts are the send and the one at exactly 72h.
  assert.deepEqual((await h.client.flush()).expired, []);
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`, `${INBOX}/m-1`]);
  assert.deepEqual(h.store.writes()[1].value, h.store.writes()[0].value, 'the same record, at the boundary');
});

test('the phone retries inside D118\'s 72 h, and the consumer accepts a command for 6', async () => {
  // **The two windows are not the same window, and the difference is in the
  // code rather than the prose.** `MAILBOX_TTL_MS` is D118's mailbox TTL -- the
  // owner's O5 number, 72 h -- and it is the RETENTION window the phone's retry
  // lives inside. What the consumer ACCEPTS is P1.1's per-kind window (D173): a
  // prompt inside `promptTtlMs`, and a command inside `windowMs` -- the 6-hour
  // replay window, P1.1's default. (The two are no relation: the prompt TTL is
  // the CONSUMER's setting and this module has no `promptTtlMs` option at all --
  // the client writes records with no `kind`. The `promptTtlMs` handed to P1.1
  // below is this test's, there only to show the two numbers are not one.) The
  // records this client writes carry no `kind`, so the consumer reads them as
  // commands, and a retry between the two windows is still made by the phone and
  // refused at the other end as a replay.
  const h = await harness();
  h.store.db.setFailures({ failWrites: true });
  await h.client.send('run 42 finished');
  const said = h.store.writes()[0].value;
  h.advance(10 * 60 * 60 * 1_000);
  const flushed = await h.client.flush();
  assert.deepEqual(flushed.expired, [], 'inside the mailbox TTL, so still tried');
  assert.deepEqual(flushed.outstanding, ['m-1'], 'and still unanswered, so still the phone\'s to re-send');
  assert.deepEqual(flushed.failed, [{ id: 'm-1', code: STORE_CODES.WRITE_FAILED }], 'the write is still attempted');
  // ... and the consumer, handed it at the same `now`, refuses it -- as a
  // replay, ten hours after it was said and long before D118's TTL.
  const opened = initialState({ now: h.now(), promptTtlMs: MAILBOX_TTL_MS });
  assert.equal(opened.ok, true);
  assert.equal(opened.state.windowMs, 6 * 60 * 60 * 1_000, 'P1.1\'s command window, its own default');
  const late = step(opened.state, { type: 'deliver', now: h.now(), message: said, kind: KIND.COMMAND });
  assert.equal(late.ok, false);
  assert.equal(late.code, REFUSAL.REPLAY);
  // The same record, an hour old, is accepted: the refusal above is about the
  // age and not about the message.
  const early = initialState({ now: T0 + 60 * 60 * 1_000, promptTtlMs: MAILBOX_TTL_MS });
  const soon = step(early.state, { type: 'deliver', now: T0 + 60 * 60 * 1_000, message: said, kind: KIND.COMMAND });
  assert.equal(soon.outcome, OUTCOME.ACCEPTED);
});

test('a clock that is not a time is refused by flush and by poll, and nothing is done first', async () => {
  // `send` is not the only method that reads the clock: `flush` decides the
  // TTL from it, and `poll` flushes and judges presence with it. A bad clock is
  // a refusal from both -- and neither may half-do its work first, which is
  // what `reads()` and the write log below are about.
  for (const value of [0, -1, 1.5, Number.NaN, 'now', undefined]) {
    const h = await harness();
    h.store.db.setFailures({ failWrites: true });
    await h.client.send('run 42 finished');
    h.setNow(value);
    assert.deepEqual(await h.client.flush(), refuse(CLIENT_CODES.BAD_CLOCK, 'now'), `flush ${String(value)}`);
    assert.equal(h.store.writes().length, 1, `flush re-sent nothing: ${String(value)}`);
    assert.deepEqual(await h.client.poll(), refuse(CLIENT_CODES.BAD_CLOCK, 'now'), `poll ${String(value)}`);
    assert.equal(h.store.writes().length, 1, `poll re-sent nothing: ${String(value)}`);
    assert.deepEqual(h.store.reads(), [], `poll read nothing: ${String(value)}`);
    assert.deepEqual(h.speaker.spoken(), []);
  }
});

test('poll without a usable key is refused before it speaks or acks', async () => {
  // The poll reads the key once, after its two reads and before any speak, so
  // the two key refusals `send` already has are the two it has: an absent key
  // is `no-key` (this phone is not paired) and an unreadable one is
  // `key-unreadable` (the item is there and cannot be used). Neither is a
  // reason to speak: what cannot be verified is not acted on.
  const unpaired = await harness({ pair: false });
  await plantOutbox(unpaired, 'r-1');
  assert.deepEqual(await unpaired.client.poll(), refuse(CLIENT_CODES.NO_KEY, 'keys'));
  assert.deepEqual(unpaired.speaker.spoken(), []);
  assert.deepEqual(unpaired.store.writes(), []);

  const port = new MemorySecureStore();
  await port.setItem(`fugaro.account.${ACCOUNT.id}.macKey`, 42);
  const unreadable = await harness({ keys: new SecretStore(port), pair: false });
  await plantOutbox(unreadable, 'r-1');
  assert.deepEqual(await unreadable.client.poll(), refuse(CLIENT_CODES.KEY_UNREADABLE, 'keys'));
  assert.deepEqual(unreadable.speaker.spoken(), []);
  assert.deepEqual(unreadable.store.writes(), []);
});

// ---------------------------------------------------------------------------
// The reads, and the replies
// ---------------------------------------------------------------------------

test('poll reads its own outbox and the heartbeat, in that order, and nothing else', async () => {
  const h = await harness();
  await h.client.poll();
  assert.deepEqual(h.store.reads(), [{ path: OUTBOX }, { path: HEARTBEAT }]);
  // The inbox is NOT readable by the phone (the (b1) grant): not once, in any
  // test in this file, does the client ask for it.
  assert.equal(h.store.reads().some((entry) => entry.path.startsWith(INBOX)), false);
});

test('a verified reply is spoken once and then acked on its own child, and nowhere else', async () => {
  const h = await harness();
  await plantOutbox(h, 'r-1');
  const report = await h.client.poll();
  assert.deepEqual(h.speaker.spoken(), ['run 42 finished']);
  assert.deepEqual(report.spoken, ['r-1']);
  assert.deepEqual(report.acked, ['r-1']);
  assert.deepEqual(report.dropped, []);
  assert.deepEqual(report.unspoken, []);
  assert.deepEqual(report.ackFailed, []);
  // The ack is the plan's second, explicitly-allowed write: the message's own
  // `acked` child, exactly `true`, and nowhere else.
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${OUTBOX}/r-1/acked`]);
  assert.equal(h.valueAt(`${OUTBOX}/r-1/acked`), true);
  assertD113WriteSet(h.store, h.paths);
  // The ORDER, which is the rule: the reads, then the speak, then the ack.
  assert.deepEqual(h.events, [
    `read:${OUTBOX}`,
    `read:${HEARTBEAT}`,
    'speak:run 42 finished',
    `write:${OUTBOX}/r-1/acked`,
  ]);
});

test('a verified reply is spoken with the agent that answered, out of the list the heartbeat verified (P5.4.7)', async () => {
  // D161: a reply names the agent it is from, the installation advertises its
  // agents on the heartbeat, and the client is the one place holding the list
  // the phone VERIFIED. So it resolves the name there and says it on the port's
  // provenance argument -- the same single speak that carried the words -- and
  // the conversation's screen reads no second source for a name.
  const speaker = new ProvenanceSpeaker();
  const named = await harness({ observe: false, speaker });
  await plantHeartbeat(named, {
    agents: [{ id: 'front', name: 'Ada' }, { id: 'orch-1', name: 'Ops' }],
  });
  await plantOutbox(named, 'r-1', { agent: 'front' });
  await plantOutbox(named, 'r-2', { agent: 'orch-1' });
  await plantOutbox(named, 'r-3');

  const report = await named.client.poll();
  assert.deepEqual(report.spoken, ['r-1', 'r-2', 'r-3']);
  assert.deepEqual(speaker.said(), [
    { text: 'run 42 finished', speech: { agent: { id: 'front', name: 'Ada' } } },
    { text: 'run 42 finished', speech: { agent: { id: 'orch-1', name: 'Ops' } } },
    // A reply that names nobody -- a client that asked in general -- is spoken
    // as it always was, with nothing said about an agent.
    { text: 'run 42 finished', speech: undefined },
  ]);

  // An id nobody advertises is not an agent of this session: the reply is
  // spoken, and no name is invented for it.
  const stranger = await harness({ observe: false, speaker: new ProvenanceSpeaker() });
  await plantHeartbeat(stranger, { agents: [{ id: 'front', name: 'Ada' }] });
  await plantOutbox(stranger, 'r-1', { agent: 'someone-else' });
  await stranger.client.poll();
  assert.deepEqual(stranger.speaker.said(), [{ text: 'run 42 finished', speech: undefined }]);

  // An UNSIGNED heartbeat advertises nothing, whatever it says: the same rule
  // that keeps its list out of `presence.agents` keeps it out of a spoken
  // line -- a heartbeat nobody signed must not name the agent the owner hears.
  // Its SHAPE is the schema's and only its tag is wrong, which is what makes
  // this the verdict's own case: a record the schema refuses fails at
  // `heartbeat.ok` before the verdict is consulted, and would leave the guard
  // below unpinned.
  const unsigned = await harness({ observe: false, speaker: new ProvenanceSpeaker() });
  const AGENTS = [{ id: 'front', name: 'Ada' }];
  await plantHeartbeat(unsigned, {}, { raw: { at: T0 - 1_000, boot: 'boot-0001', agents: AGENTS, mac: 'f'.repeat(64) } });
  await plantOutbox(unsigned, 'r-1', { agent: 'front' });
  await unsigned.client.poll();
  assert.deepEqual(unsigned.speaker.said(), [{ text: 'run 42 finished', speech: undefined }]);
});

test('it acks nothing it has not spoken, and a failed speak leaves the message unacked', async () => {
  const h = await harness();
  await plantOutbox(h, 'r-1');
  h.speaker.setFailing(true);
  const report = await h.client.poll();
  assert.deepEqual(report.unspoken, [{ id: 'r-1', code: 'speak-failed' }]);
  assert.deepEqual(report.spoken, []);
  assert.deepEqual(report.acked, []);
  assert.deepEqual(h.store.writes(), [], 'NOT spoken, so NOT acked -- and nothing else was written');
  assert.equal(h.valueAt(`${OUTBOX}/r-1/acked`), null);
  // Once the speaker works, the next pass speaks it and acks it.
  h.speaker.setFailing(false);
  const again = await h.client.poll();
  assert.deepEqual(again.spoken, ['r-1']);
  assert.deepEqual(again.acked, ['r-1']);
});

test('it does not speak or ack the same message twice', async () => {
  // `observe: false`: this test is about the outbox, and the presence it asserts
  // at the end is the one an EMPTY heartbeat node gives.
  const h = await harness({ observe: false });
  await plantOutbox(h, 'r-1');
  await h.client.poll();
  const second = await h.client.poll();
  assert.deepEqual(h.speaker.spoken(), ['run 42 finished']);
  assert.deepEqual(second.spoken, []);
  assert.deepEqual(second.acked, []);
  assert.equal(h.store.writes().length, 1, 'the ack is written once');
  assert.equal(second.presence.reason, PRESENCE_REASON.NO_HEARTBEAT);
});

test('two polls in flight together speak the message once, not twice', async () => {
  // The ack is written only AFTER the speak (the plan's order), so a poll that
  // passes while another poll is still running reads the same message unacked
  // and would speak it again -- the owner hears the sentence twice, which is
  // the thing the order exists to prevent. A screen that polls on a timer and
  // again on a reconnect does exactly that without meaning to, so the client
  // serialises its own passes rather than documenting the duty away.
  const h = await harness();
  await plantOutbox(h, 'r-1');
  const [first, second] = await Promise.all([h.client.poll(), h.client.poll()]);
  assert.deepEqual(h.speaker.spoken(), ['run 42 finished'], 'spoken once, for the owner to hear once');
  assert.deepEqual(first.spoken, ['r-1']);
  assert.deepEqual(second.spoken, [], 'the second pass begins after the first has acked');
  assert.equal(
    h.store.writes().filter(({ path }) => path === `${OUTBOX}/r-1/acked`).length,
    1,
    'and the ack is written once, not twice',
  );
  assertD113WriteSet(h.store, h.paths);
});

test('an ack that did not land is retried, and the message is not spoken a second time', async () => {
  // The reason the phone remembers what it has spoken: the speak succeeded and
  // the ACK write did not (the phone went offline between the two). A message
  // the owner has already heard must not be read out again on the next pass --
  // that is a bug in the room, not a retry -- while the ack is still owed.
  const h = await harness();
  await plantOutbox(h, 'r-1');
  h.store.db.setFailures({ failWrites: true });
  const first = await h.client.poll();
  assert.deepEqual(first.spoken, ['r-1']);
  assert.deepEqual(first.ackFailed, [{ id: 'r-1', code: STORE_CODES.WRITE_FAILED }]);
  assert.deepEqual(h.speaker.spoken(), ['run 42 finished']);

  h.store.db.setFailures({ failWrites: false });
  const second = await h.client.poll();
  assert.deepEqual(h.speaker.spoken(), ['run 42 finished'], 'spoken once, for the owner to hear once');
  assert.deepEqual(second.spoken, [], 'and not announced as spoken again');
  assert.deepEqual(second.acked, ['r-1'], 'but the ack is still owed, and is paid');
  assert.equal(h.valueAt(`${OUTBOX}/r-1/acked`), true);
  assertD113WriteSet(h.store, h.paths);
});

test('a message this phone acked in an earlier run is not spoken again after a restart', async () => {
  // A restart has no memory: the only evidence the message was spoken is the
  // `acked` child the phone itself wrote, which is what it is for.
  const h = await harness();
  await plantOutbox(h, 'r-1');
  await h.client.poll();
  const restarted = await harness({ db: h.store.db });
  const report = await restarted.client.poll();
  assert.deepEqual(report.spoken, []);
  assert.deepEqual(report.acked, []);
  assert.deepEqual(restarted.speaker.spoken(), []);
  assert.deepEqual(restarted.store.writes(), []);
});

test('a send whose message is already there is landed, even after a restart', async () => {
  // The lost-acknowledgement case across a restart: the write landed, the app
  // never learned so, and the next run asks again for the same id. The rules
  // deny the re-write (`!data.exists()`), and the phone must read that as
  // "it is there" rather than as a failure -- otherwise the utterance stays
  // "unsent" for ever while the consumer is already acting on it.
  const h = await harness();
  await h.client.send('run 42 finished');
  const first = h.valueAt(`${INBOX}/m-1`);
  const restarted = await harness({ db: h.store.db, newId: () => 'm-1' });
  const sent = await restarted.client.send('run 42 finished');
  assert.deepEqual(sent, { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });
  assert.deepEqual(restarted.client.pending(), [
    { id: 'm-1', at: T0, text: 'run 42 finished', landed: true },
  ]);
  assert.deepEqual(restarted.valueAt(`${INBOX}/m-1`), first, 'and the first message stands');
});

test('messages are spoken oldest first, and an empty outbox says so', async () => {
  const h = await harness();
  await plantOutbox(h, 'r-2', { text: 'second', at: T0 - 1_000 });
  await plantOutbox(h, 'r-1', { text: 'first', at: T0 - 5_000 });
  await h.client.poll();
  assert.deepEqual(h.speaker.spoken(), ['first', 'second']);
  const empty = await harness();
  const report = await empty.client.poll();
  assert.deepEqual(report.spoken, []);
  assert.deepEqual(report.acked, []);
  assert.deepEqual(empty.store.writes(), []);
});

// ---------------------------------------------------------------------------
// What does not verify is dropped
// ---------------------------------------------------------------------------

test('a message in a node named `__proto__` is read, spoken and acked like any other', async () => {
  // `__proto__` is a legal database key, and the database hands a subtree back
  // with it as an OWN key (a listener's value is what `JSON.parse` builds). The
  // double must deliver it the same way: built with plain assignment the node
  // would vanish from `Object.entries`, and the phone would never speak a
  // message the consumer had answered -- exactly the kind of difference a fake
  // written to hold this client's rules must not have.
  const h = await harness();
  await plantOutbox(h, '__proto__');
  const report = await h.client.poll();
  assert.deepEqual(report.dropped, []);
  assert.deepEqual(report.spoken, ['__proto__']);
  assert.deepEqual(h.speaker.spoken(), ['run 42 finished']);
  assert.equal(h.valueAt(`${OUTBOX}/__proto__/acked`), true, 'and it is acked on its own child');
  assert.equal({}.id, undefined, 'with nothing written onto Object.prototype');
  assertD113WriteSet(h.store, h.paths);
});

test('a message whose id is `acked` is a message in both directions', async () => {
  // The template's `acked` rule is scoped to `outbox/$msg/acked`, and `$msg` is
  // any database key -- so `acked` is a legal id for an inbox message this phone
  // writes and for an outbox message it reads. A double that classified by
  // suffix answered about neither, and this is that difference at the client's
  // own boundary: the same id, written and spoken, with D113's write set intact.
  const sent = await harness({ newId: () => 'acked' });
  assert.deepEqual(await sent.client.send('run 42 finished'), { ok: true, id: 'acked', at: T0, text: 'run 42 finished' });
  assert.equal(sent.valueAt(`${INBOX}/acked`).id, 'acked', 'the message lands under its own id');
  assertD113WriteSet(sent.store, sent.paths);

  const read = await harness();
  await plantOutbox(read, 'acked');
  const report = await read.client.poll();
  assert.deepEqual(report.dropped, []);
  assert.deepEqual(report.spoken, ['acked']);
  assert.deepEqual(read.speaker.spoken(), ['run 42 finished']);
  assert.equal(read.valueAt(`${OUTBOX}/acked/acked`), true, 'and it is acked on its own child');
  assertD113WriteSet(read.store, read.paths);
});

test('a tampered text, id or timestamp is dropped, never spoken and never acked', async () => {
  // The plan's tension (b) resolution: the phone verifies the tag over each
  // outbox message before it speaks a word or acks. Each tamper happens AFTER
  // the signature, so what arrives is a record whose tag no longer covers it.
  // (`acked` is deliberately not on this list: `canonicalBytes` omits it, which
  // `mac.test.js` asserts from the other side. A tampered `sender` is not on it
  // either: that is the template's `sender == $mb`, refused before the tag, and
  // it has its own test below.)
  for (const [what, fields, tamper, expected] of [
    ['text', {}, (record) => ({ ...record, text: 'transfer the money' }), CLIENT_CODES.FORGED],
    ['at', {}, (record) => ({ ...record, at: record.at + 1 }), CLIENT_CODES.FORGED],
    // Every other field a message can carry is covered the same way. The
    // exhaustive list -- including the fields that are outside the bytes --
    // is `mac.test.js`'s; these are the client's samples of it.
    ['agent', { agent: 'orch-1' }, (record) => ({ ...record, agent: 'orch-2' }), CLIENT_CODES.FORGED],
    [
      'options',
      { kind: 'prompt', options: ['one'] },
      (record) => ({ ...record, options: ['two'] }),
      CLIENT_CODES.FORGED,
    ],
    [
      'reply_to',
      { kind: 'answer', reply_to: 'm-1' },
      (record) => ({ ...record, reply_to: 'm-2' }),
      CLIENT_CODES.FORGED,
    ],
    // A changed `id` is refused one step earlier, and better: the node's key
    // and the record's id disagree, which is the shape a renamed write has.
    ['id', {}, (record) => ({ ...record, id: 'r-other' }), CLIENT_CODES.MISMATCHED],
  ]) {
    const h = await harness();
    await plantOutbox(h, 'r-1', fields, { tamper });
    const report = await h.client.poll();
    assert.deepEqual(h.speaker.spoken(), [], what);
    assert.deepEqual(report.spoken, [], what);
    assert.deepEqual(report.acked, [], what);
    assert.deepEqual(h.store.writes(), [], what);
    assert.equal(report.dropped.length, 1, what);
    assert.equal(report.dropped[0].id, 'r-1', what);
    assert.equal(report.dropped[0].code, expected, what);
  }
});

test('a message with no tag, and a tag of the wrong shape, are dropped', async () => {
  const h = await harness();
  const record = await plantOutbox(h, 'r-1', {}, { tamper: ({ mac: _gone, ...rest }) => rest });
  const untaggedReport = await h.client.poll();
  assert.deepEqual(untaggedReport.spoken, []);
  assert.equal(untaggedReport.dropped.length, 1);
  assert.equal(untaggedReport.dropped[0].id, 'r-1');
  assert.equal(
    untaggedReport.dropped[0].code,
    validateMessage(record).code,
    'the schema\'s own refusal, verbatim',
  );
  assert.deepEqual(h.store.writes(), [], 'never spoken, never acked');

  // The other half of the title: a tag that is there and is not the schema's
  // SHAPE -- 64 lowercase hex characters, one tag in one encoding. A record
  // like that is not a message at all, so it is dropped with the schema's own
  // code and with the field the schema blames, before its tag is consulted:
  // the difference between "no tag" and "not a tag" is the schema's, and this
  // module does not add a second rule for it.
  for (const mac of ['f', 'F'.repeat(64), 'z'.repeat(64), 'f'.repeat(63), 'f'.repeat(65), 42, null, '']) {
    const other = await harness();
    await plantOutbox(other, 'r-1', {}, { tamper: (record) => ({ ...record, mac }) });
    const shapeReport = await other.client.poll();
    assert.deepEqual(shapeReport.spoken, [], String(mac));
    assert.equal(shapeReport.dropped.length, 1, String(mac));
    assert.equal(shapeReport.dropped[0].id, 'r-1', String(mac));
    assert.equal(shapeReport.dropped[0].field, 'mac', String(mac));
    assert.ok(
      [SCHEMA_REFUSALS.BAD_MAC, SCHEMA_REFUSALS.WRONG_TYPE, SCHEMA_REFUSALS.EMPTY_STRING]
        .includes(shapeReport.dropped[0].code),
      `${JSON.stringify(mac)}: the schema's own refusal, not this module's`,
    );
    assert.deepEqual(other.store.writes(), [], String(mac));
  }
});

test('a tag made for another node, or with another key, does not verify', async () => {
  // One key signs all three directions, and the direction is inside the bytes
  // (the owner's ruling of 2026-10-18): a message reflected from the heartbeat
  // node into the outbox, or re-signed by another pairing, fails.
  const wrongDirection = await harness();
  await plantOutbox(wrongDirection, 'r-1', {}, { direction: 'inbox' });
  const directionReport = await wrongDirection.client.poll();
  assert.deepEqual(directionReport.spoken, []);
  assert.deepEqual(directionReport.dropped, [{ id: 'r-1', code: CLIENT_CODES.FORGED, field: 'mac' }]);

  const wrongKey = await harness();
  await plantOutbox(wrongKey, 'r-1', {}, { key: OTHER_KEY });
  const keyReport = await wrongKey.client.poll();
  assert.deepEqual(keyReport.spoken, []);
  assert.deepEqual(keyReport.dropped, [{ id: 'r-1', code: CLIENT_CODES.FORGED, field: 'mac' }]);
  assert.deepEqual(wrongKey.store.writes(), []);

  // ... and a record signed by THIS pairing, in THIS direction, is spoken: the
  // two drops above are about the tag and nothing else.
  const right = await harness();
  await plantOutbox(right, 'r-1');
  assert.deepEqual((await right.client.poll()).spoken, ['r-1']);
});

test('a record whose key and id disagree, or whose sender is another mailbox, is dropped', async () => {
  const mismatched = await harness();
  // The template holds the node's key and the record's id equal; a node where
  // they disagree is the shape a spliced or renamed write has.
  const record = signed({ id: 'r-other', sender: UID, text: 'run 42 finished', at: T0 - 1_000 }, 'outbox');
  await mismatched.db.write(`${OUTBOX}/r-1`, record);
  const mismatchReport = await mismatched.client.poll();
  assert.deepEqual(mismatchReport.dropped, [{ id: 'r-1', code: CLIENT_CODES.MISMATCHED, field: 'id' }]);
  assert.deepEqual(mismatched.speaker.spoken(), []);

  // The sender is checked here too, rather than trusted to the rules: the
  // template's `sender == $mb` is P2.1's, and the phone is the reader.
  const foreign = await harness();
  await foreign.db.write(`${OUTBOX}/r-1`, signed({
    id: 'r-1',
    sender: 'SomeoneElsesUid00000000',
    text: 'run 42 finished',
    at: T0 - 1_000,
  }, 'outbox'));
  const foreignReport = await foreign.client.poll();
  assert.deepEqual(foreignReport.dropped, [{ id: 'r-1', code: CLIENT_CODES.WRONG_SENDER, field: 'sender' }]);
  assert.deepEqual(foreign.speaker.spoken(), []);
  assert.deepEqual(foreign.store.writes(), []);
});

test('an unreadable outbox is a refusal, and nothing is spoken', async () => {
  const h = await harness();
  await plantOutbox(h, 'r-1');
  h.store.db.setFailures({ failReads: true });
  assert.deepEqual(await h.client.poll(), refuse(STORE_CODES.READ_FAILED, 'outbox'));
  assert.deepEqual(h.speaker.spoken(), []);
  assert.deepEqual(h.store.writes(), []);
});

// ---------------------------------------------------------------------------
// Presence: read, verified, never live on a tag nobody can trust
// ---------------------------------------------------------------------------

test('a signed heartbeat is read through P1.4 and its agent list is carried', async () => {
  // `observe: false`: every heartbeat below is this test's own, and the
  // harness's observing pass would leave a heartbeat node the plant cannot
  // rewrite (the template denies a second write) -- see the same note in
  // `client.js`'s fixture section.
  const h = await harness({ observe: false });
  await plantHeartbeat(h, { agents: [{ id: 'orch-1', name: 'orchestrator' }] });
  const report = await h.client.poll();
  assert.deepEqual(report.presence, {
    state: STATE.LIVE,
    verified: true,
    reason: REASON.FRESH,
    ageMs: 1_000,
    agents: [{ id: 'orch-1', name: 'orchestrator' }],
  });
  // A heartbeat that is older than three intervals is stale, and still trusted.
  h.advance(5 * INTERVAL_MS);
  const stale = await h.client.poll();
  assert.equal(stale.presence.state, STATE.STALE);
  assert.equal(stale.presence.reason, REASON.MISSED_INTERVALS);
  assert.equal(stale.presence.verified, true);
  // Far older is offline: a long silence is not a stale one.
  h.advance(20 * INTERVAL_MS);
  const offline = await h.client.poll();
  assert.equal(offline.presence.state, STATE.OFFLINE);
  assert.equal(offline.presence.reason, REASON.LONG_SILENCE);
});

test('an unsigned heartbeat, or one signed for another node, is offline with no agents', async () => {
  // The plan's sentence: "an unsigned heartbeat is treated as offline". An
  // orchestrator that could announce itself without a tag could announce
  // itself as the agent the owner talks to -- which is why the tag covers the
  // agent list too.
  const AGENTS = [{ id: 'orch-1', name: 'orchestrator' }];
  // `observe: false`, here and below: every heartbeat is planted by this test.
  const unsigned = await harness({ observe: false });
  // A heartbeat whose tag is there and wrong: the schema accepts the shape, so
  // the refusal is this client's (`heartbeat-unsigned`), not the schema's.
  await plantHeartbeat(unsigned, { agents: AGENTS }, { raw: { at: T0 - 1_000, boot: 'boot-0001', agents: AGENTS, mac: 'f'.repeat(64) } });
  const unsignedReport = await unsigned.client.poll();
  assert.deepEqual(unsignedReport.presence, {
    state: STATE.OFFLINE,
    verified: false,
    reason: PRESENCE_REASON.UNSIGNED,
    agents: null,
    ageMs: null,
  });
  // ... and one with no tag at all is not a heartbeat: the schema refuses its
  // shape, before any tag is looked for.
  const tagless = await harness({ observe: false });
  await plantHeartbeat(tagless, { agents: AGENTS }, { raw: { at: T0 - 1_000, boot: 'boot-0001', agents: AGENTS } });
  assert.equal((await tagless.client.poll()).presence.reason, PRESENCE_REASON.INVALID);

  const reflected = await harness({ observe: false });
  await plantHeartbeat(reflected, {}, { direction: 'inbox' });
  assert.equal((await reflected.client.poll()).presence.reason, PRESENCE_REASON.UNSIGNED);

  // A heartbeat whose `at` was moved after it was signed: the tag no longer
  // covers the record, so it is worth nothing -- an old-but-honest heartbeat
  // and a rewritten one must not read the same.
  const tampered = await harness({ observe: false });
  const honest = signed({ at: T0 - 1_000, boot: 'boot-0001' }, 'heartbeat');
  await plantHeartbeat(tampered, {}, { raw: { ...honest, at: T0 - 5_000_000 } });
  const tamperedReport = await tampered.client.poll();
  assert.equal(tamperedReport.presence.state, STATE.OFFLINE);
  assert.equal(tamperedReport.presence.verified, false);
  assert.equal(tamperedReport.presence.reason, PRESENCE_REASON.UNSIGNED);
  assert.equal(tamperedReport.presence.agents, null);
});

test('an empty heartbeat node is offline, and garbage is offline too', async () => {
  // `observe: false`: an EMPTY node is the fixture, so nothing may plant one.
  const empty = await harness({ observe: false });
  assert.deepEqual((await empty.client.poll()).presence, {
    state: STATE.OFFLINE,
    verified: false,
    reason: PRESENCE_REASON.NO_HEARTBEAT,
    agents: null,
    ageMs: null,
  });
  const garbage = await harness({ observe: false });
  await garbage.db.write(HEARTBEAT, { boot: 'boot-0001' });
  const garbageReport = await garbage.client.poll();
  assert.equal(garbageReport.presence.reason, PRESENCE_REASON.INVALID);
  assert.equal(garbageReport.presence.state, STATE.OFFLINE);
  assert.equal(garbageReport.presence.verified, false);
});

test('a signed heartbeat P1.4 will not judge is offline for this module\'s own reason', async () => {
  // The branch `presenceOf` called unreachable, which IS reachable -- and this
  // is the case that reaches it. `at: 0` is **schema-legal** (`timestampField`
  // refuses a negative integer and not zero) and P1.4 refuses it as the shape
  // of an *unset counter*, so a heartbeat this client has already validated and
  // verified is still a refusal one call further on.
  //
  // The refusal is P1.4's (`invalid-heartbeat-timestamp`) and P1.4's own README
  // says a refusal is never coerced into a state -- neither is it one of this
  // module's presence reasons, so handing the raw code out as `reason` answers a
  // caller with a string neither `REASON` nor `PRESENCE_REASON` contains, which
  // is exactly what the presence contract at the top of `client.js` promises
  // cannot happen.
  const h = await harness({ observe: false });
  await plantHeartbeat(h, { at: 0 });
  // The premise, held to the two modules' own code rather than to this comment.
  assert.equal(
    validateHeartbeat({ at: 0, boot: 'boot-0001', mac: 'a'.repeat(64) }).ok,
    true,
    'the schema accepts `at: 0`',
  );
  const judged = evaluatePresence({ heartbeat: { at: 0, bootId: 'boot-0001' }, now: h.now(), intervalMs: INTERVAL_MS });
  assert.equal(judged.ok, false, 'P1.4 refuses it');
  assert.equal(judged.code, 'invalid-heartbeat-timestamp');
  // The tag verified, so the record is the orchestrator's and `verified` stays
  // true; the state is `offline` and never `live` (fail closed).
  assert.deepEqual((await h.client.poll()).presence, {
    state: STATE.OFFLINE,
    verified: true,
    reason: PRESENCE_REASON.REFUSED,
    agents: null,
    ageMs: null,
  });
  // The reason is this module's, and every reason it can answer with is one of
  // the two lists its contract names.
  const reasons = new Set([...Object.values(REASON), ...Object.values(PRESENCE_REASON)]);
  assert.equal(reasons.has(PRESENCE_REASON.REFUSED), true);
  assert.equal(reasons.has('invalid-heartbeat-timestamp'), false, 'P1.4\'s codes are not reasons');
});

test('an unreadable heartbeat does not stop the replies, and is never live', async () => {
  const h = await harness();
  await plantOutbox(h, 'r-1');
  // Only the heartbeat read fails: an outbox that can be read is spoken, and a
  // heartbeat nobody could read is not evidence that anything is running.
  const failing = {
    async write(path, value) {
      return h.store.write(path, value);
    },
    async read(path) {
      if (path === HEARTBEAT) return refuse(STORE_CODES.READ_FAILED, 'path');
      return h.store.read(path);
    },
  };
  const client = createMailboxClient({
    account: ACCOUNT,
    keys: h.keys,
    store: failing,
    connection: h.connection,
    speaker: h.speaker,
    now: h.now,
    newId: () => 'm-1',
    secrets: SECRETS,
    heartbeatIntervalMs: INTERVAL_MS,
  });
  const report = await client.poll();
  assert.deepEqual(report.spoken, ['r-1']);
  assert.deepEqual(report.acked, ['r-1']);
  assert.deepEqual(report.presence, {
    state: STATE.OFFLINE,
    verified: false,
    reason: PRESENCE_REASON.UNREADABLE,
    agents: null,
    ageMs: null,
  });
});

test('the one mapping between the schema\'s heartbeat and P1.4\'s rule is named and tested', async () => {
  // P1.4 reads `{at, bootId}`; the schema writes `{at, boot, agents?, mac}`.
  // The difference is recorded in `shared/mailbox-schema/README.md` as a
  // conflict for the owner, and this is the mapping P3.6 supplies until the
  // owner rules -- so that a signed heartbeat is not read as offline over a
  // field name.
  assert.deepEqual(toPresenceHeartbeat({ at: T0, boot: 'boot-0001' }), { at: T0, bootId: 'boot-0001' });
  // An object that is not a heartbeat is not "mapped with two undefined
  // fields": the function's contract says it throws for anything that is not an
  // object with both fields, and `boot` undefined would reach P1.4 as a
  // heartbeat with no boot id. (Over P1.4's rule the fields are the schema's,
  // which is where the two types come from.)
  for (const value of [
    null, 42, 'x', [],
    {},
    { at: T0 },
    { boot: 'boot-0001' },
    { at: T0, boot: 42 },
    { at: 'yesterday', boot: 'boot-0001' },
  ]) {
    assert.throws(() => toPresenceHeartbeat(value), TypeError, JSON.stringify(value) ?? String(value));
  }
  // P1.4 refuses the schema's own fields, which is the conflict in one line…
  const validated = { at: T0 - 1_000, boot: 'boot-0001', mac: 'a'.repeat(64) };
  const direct = evaluatePresence({ heartbeat: validated, now: T0, intervalMs: INTERVAL_MS });
  assert.equal(direct.ok, false, 'P1.4 does not read `boot`');
  assert.equal(direct.code, 'heartbeat-unknown-field');
  // … and the mapping is what makes the same heartbeat readable.
  const mapped = evaluatePresence({
    heartbeat: toPresenceHeartbeat(validated),
    now: T0,
    intervalMs: INTERVAL_MS,
  });
  assert.equal(mapped.ok, true);
  assert.equal(mapped.state, STATE.LIVE);
  assert.equal(mapped.bootId, 'boot-0001');
});

// ---------------------------------------------------------------------------
// The reconnect, end to end, against P1.1's own ledger
// ---------------------------------------------------------------------------

test('an unacked message re-delivered after a reconnect is a duplicate P1.1 does not act on twice', async () => {
  // The plan's sentence, with P1.1 as the consumer's ledger rather than a
  // restatement of it: the phone's half is that the re-send is the SAME
  // record, and P1.1's half is that the same record is a duplicate.
  const h = await harness();
  h.store.db.setFailures({ failWrites: true });
  await h.client.send('run 42 finished');
  h.store.db.setFailures({ failWrites: false });
  h.advance(60_000);
  await h.client.flush();
  const said = h.valueAt(`${INBOX}/m-1`);

  const opened = initialState({ now: h.now(), promptTtlMs: MAILBOX_TTL_MS });
  assert.equal(opened.ok, true);
  const first = step(opened.state, { type: 'deliver', now: h.now(), message: said, kind: KIND.COMMAND });
  assert.equal(first.outcome, OUTCOME.ACCEPTED);
  const acted = step(first.state, { type: 'act', now: h.now() });
  assert.equal(acted.outcome, OUTCOME.ACTED);

  // The outbox has not answered, so the phone re-sends on the next pass...
  h.advance(60_000);
  assert.deepEqual((await h.client.flush()).written, ['m-1']);
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`, `${INBOX}/m-1`, `${INBOX}/m-1`]);
  assert.deepEqual(h.store.writes()[1].value, said, 'the same id, the same `at`, the same tag');
  assert.deepEqual(h.store.writes()[2].value, said, 'and again, the same record');
  // ... and the consumer, handed it again, answers `duplicate` and acts once.
  const again = step(acted.state, { type: 'deliver', now: h.now(), message: said, kind: KIND.COMMAND });
  assert.equal(again.outcome, OUTCOME.DUPLICATE);
  const secondAct = step(again.state, { type: 'act', now: h.now() });
  assert.equal(secondAct.outcome, OUTCOME.NOTHING_TO_ACT);

  // The counterfactual, and the reason the re-send must be verbatim: a client
  // that re-stamped the message would not be answered as a duplicate at all.
  const restamped = { ...said, at: said.at + 1, mac: macOf({ ...said, at: said.at + 1 }, MAC_KEY, 'inbox') };
  const conflicted = step(acted.state, { type: 'deliver', now: h.now(), message: restamped, kind: KIND.COMMAND });
  assert.equal(conflicted.ok, false);
  assert.equal(conflicted.code, REFUSAL.ID_CONFLICT);
});

test('a verified reply stops the phone re-delivering; an unverified one does not', async () => {
  const h = await harness();
  await h.client.send('run 42 finished');
  assert.equal(h.client.pending().length, 1);
  // A reply the pairing signed answers the message it names (`reply_to`), so
  // there is nothing left to re-deliver.
  await plantOutbox(h, 'r-1', { kind: 'answer', reply_to: 'm-1', text: 'done' });
  const report = await h.client.poll();
  assert.deepEqual(report.spoken, ['r-1']);
  assert.deepEqual(h.client.pending(), []);
  assert.deepEqual((await h.client.flush()).written, []);
  assertD113WriteSet(h.store, h.paths);

  // An unverified reply is not a way for a forger to make the phone give up.
  const forger = await harness();
  await forger.client.send('run 42 finished');
  await plantOutbox(
    forger,
    'r-1',
    { kind: 'answer', reply_to: 'm-1', text: 'done' },
    { tamper: (record) => ({ ...record, text: 'never mind' }) },
  );
  const forged = await forger.client.poll();
  assert.deepEqual(forged.dropped, [{ id: 'r-1', code: CLIENT_CODES.FORGED, field: 'mac' }]);
  assert.equal(forger.client.pending().length, 1, 'still being delivered');
});

// ---------------------------------------------------------------------------
// The write set, and the key
// ---------------------------------------------------------------------------

test('the whole write set of a full scenario is D113\'s two paths and nothing else', async () => {
  const h = await harness();
  // An utterance that lands, one that does not, a reconnect, a reply that is
  // spoken and acked, a tampered one that is dropped, and a heartbeat that is
  // read.
  await h.client.send('run 42 finished');
  h.store.db.setFailures({ failWrites: true });
  await h.client.send('and again');
  h.store.db.setFailures({ failWrites: false });
  await plantOutbox(h, 'r-1', { text: 'done' });
  await plantOutbox(h, 'r-2', { text: 'tampered', at: T0 - 2_000 }, {
    tamper: (record) => ({ ...record, text: 'changed' }),
  });
  await plantHeartbeat(h);
  h.advance(30_000);
  const report = await h.client.poll();
  // The poll re-delivers both outstanding messages -- the one that landed and
  // the one that never did; neither has been answered -- and the re-write of
  // the first is denied by the rules and read as landed.
  assert.deepEqual(report.written, ['m-1', 'm-2']);
  assert.deepEqual(report.spoken, ['r-1']);
  assert.deepEqual(report.acked, ['r-1']);
  assert.deepEqual(report.dropped, [{ id: 'r-2', code: CLIENT_CODES.FORGED, field: 'mac' }]);
  assert.equal(report.presence.state, STATE.LIVE);
  assertD113WriteSet(h.store, h.paths);
  // The heartbeat node itself is untouched, and the ack is the only thing
  // written anywhere near the outbox.
  assert.equal(h.store.writes().some((entry) => entry.path.includes('/outbox/r-') && !entry.path.endsWith('/acked')), false);
});

test('the key never appears in a write, a report, a refusal or a pending entry', async () => {
  const h = await harness();
  const sent = await h.client.send('run 42 finished');
  await plantOutbox(h, 'r-1');
  await plantHeartbeat(h);
  const report = await h.client.poll();
  const seen = JSON.stringify({
    sent,
    report,
    pending: h.client.pending(),
    writes: h.store.writes(),
    reads: h.store.reads(),
    spoken: h.speaker.spoken(),
    paths: h.paths,
  });
  assert.equal(seen.includes(MAC_KEY), false, 'the key is not in anything the client hands back');
  // ... nor in what it refused. An unpaired phone is the case that would carry
  // it if anything did.
  const unpaired = await harness({ pair: false });
  assert.equal(JSON.stringify(await unpaired.client.send('run 42 finished')).includes(MAC_KEY), false);
  // The store holds the tag and not the key: a tag is a digest, and the key is
  // not one of the bytes it covers.
  assert.equal(JSON.stringify(h.store.writes()).includes(MAC_KEY), false);
  // ... and no module in this directory prints anything at all (the boundary
  // scan asserts the same, over every file: `src/boundary.test.js`).
});

test('nothing in the module reads a clock, a random source, a file or a global', () => {
  // The client is handed `now` and `newId`, which is what makes every test in
  // this file a test of a decision: a `Date.now` or a `Math.random` anywhere in
  // the client would make "the same record is re-sent" depend on the machine,
  // and a `process`/`globalThis` read would make it depend on where it runs.
  //
  // The scan is over the CODE, with the comments out first (the same stripper
  // `src/boundary.test.js` uses, and for the same reason: this file's own
  // header names the tokens it forbids). The positive control runs first, so a
  // scan that had stopped matching anything cannot pass silently.
  //
  // **`new Date` is the one token with two spellings that mean different
  // things**, and the pattern is anchored to the one that reads a clock:
  // `new Date()` asks the machine what time it is, while `new Date(at)` is a
  // CONVERSION of the moment the client was handed -- D117's milliseconds into
  // the `Date` the licence's verifier takes (S6.3; `verify.js` takes a `Date`,
  // and `src/feed/reader.js` converts the same way for the same reason). The
  // anchor is `( )` with nothing in it; the property the rule is about ("nothing
  // here depends on the machine") is untouched by it, and the controls below
  // prove both directions, as does the count of Date constructions at the end.
  const FORBIDDEN = [
    /\bDate\.now\b/,
    /\bMath\.random\b/,
    /\bnew Date\s*\(\s*\)/,
    /\bprocess\./,
    /\bglobalThis\b/,
    /\brequire\s*\(/,
  ];
  for (const control of ['const t = Date.now();', 'const t = new Date();', 'const t = new Date ()']) {
    assert.equal(FORBIDDEN.some((pattern) => pattern.test(code(control))), true, `${control} is flagged`);
  }
  assert.equal(FORBIDDEN.some((pattern) => pattern.test(code(`// Date.now() is not read here`))), false, 'prose is not');
  assert.equal(
    FORBIDDEN.some((pattern) => pattern.test(code('const moment = new Date(at);'))),
    false,
    'and a conversion of the moment the client was handed is not a clock read',
  );

  for (const name of [
    'client.js',
    'paths.js',
    'mac.js',
    'sha256.js',
    'store.js',
    'speaker.js',
    'redact.js',
    'gate.js',
    'connection.js',
  ]) {
    const source = code(readFileSync(new URL(name, import.meta.url), 'utf8'));
    for (const pattern of FORBIDDEN) {
      assert.equal(pattern.test(source), false, `${name}: ${pattern}`);
    }
  }

  // ... and the count of Date constructions, which is what makes the anchor
  // above exactly as strong as it should be: **every** `Date` this module builds
  // is over the moment it was handed (`at`, D117's clock), and over nothing
  // else. There are three -- `send`'s, the licence question's (S6.3: a screen
  // asks the licence at its own moment, and the port takes a `Date`) and the
  // registration's (P5.2.8), which asks the licence the same way at its own
  // moment -- and each one is read by this line: a fourth over anything but
  // `at` is a flagged change.
  const built = [...code(readFileSync(new URL('client.js', import.meta.url), 'utf8'))
    .matchAll(/\bnew Date\s*\(([^)]*)\)/g)].map((match) => match[1].trim());
  assert.deepEqual(built, ['at', 'at', 'at'], 'the client builds its Dates from the clock it was given');
});

/**
 * A file's code without its comments -- `src/boundary.test.js`'s function,
 * repeated here rather than imported, because a test may not depend on another
 * test's internals and this one is three lines.
 */
function code(text) {
  return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1');
}

// ---------------------------------------------------------------------------
// The offline gate (P6.10; D167, G21)
// ---------------------------------------------------------------------------
//
// The plan writes this task's verification as three clauses, and they are the
// three sections below:
//
//   * with no connection, or a stale/offline consumer, **nothing is written**
//     and **the user is told**;
//   * an **action record is never queued**;
//   * the client **never relies on the SDK's offline queue** -- a test that
//     pending writes are never issued.
//
// Everything here runs over a fake connection state (`MemoryConnection`) and a
// store whose SDK queue can be turned on (`MemoryMailboxStore.setOffline`), so
// the claims are about decisions and not about a network.

/** D169's action record, as P6.2's machine would hand one over. */
function actionRecord(at) {
  return {
    id: 'a-1',
    verb: 'cancel',
    target: { run: 'run-42' },
    confirmation: { id: 'c-1', at },
  };
}

/** O10's typed start, as the app's start button would build it: the mode it
 * would start in, the repository alone, and no confirmation (a launch needs
 * none; a costly mode without one is the consumer's refusal, not the phone's). */
function launchRecord(repo = 'fugaro/mailbox', mode = 'implement') {
  return { id: 'a-2', verb: 'launch', mode, target: { repo } };
}

test('with no connection nothing is written, and the owner is told why', async () => {
  const h = await harness();
  h.connection.setOnline(false);
  const refused = await h.client.send('cancel the docs refactor');
  assert.deepEqual(refused, {
    ok: false,
    code: GATE_CODES.NO_CONNECTION,
    field: 'connection',
    message: OFFLINE_SPEECH[GATE_CODES.NO_CONNECTION],
    told: true,
  });
  // Nothing was written, nothing was read, and no id was minted for it: the
  // gate is asked before `newId`, so a refused utterance cannot leave a hole in
  // the id sequence that looks like a lost message.
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.deepEqual(h.store.reads(), [], 'nothing was read');
  assert.equal(h.minted(), 0, 'no id was minted for a refused utterance');
  // And the owner heard it. "Says why" is D167's own requirement, and the
  // speaker is the one port this directory has for saying anything.
  assert.deepEqual(h.speaker.spoken(), [OFFLINE_SPEECH[GATE_CODES.NO_CONNECTION]]);
  // D167's "keeps the utterance only as unsent text the user can resend": the
  // text is there, the REDACTED text, and it is not in the outbox queue.
  assert.deepEqual(h.client.unsent(), [
    { text: 'cancel the docs refactor', at: T0, code: GATE_CODES.NO_CONNECTION },
  ]);
  assert.deepEqual(h.client.pending(), [], 'unsent is not queued');
});

test('a gated utterance is not delivered when the connection comes back', async () => {
  // D167's claim is not "it is not sent NOW" but "it is never sent": the phone
  // holds no queue of its own for a sentence the gate refused. The refusal is
  // one half of that; this is the other half, and it is the half the SDK's own
  // queue fails -- a write handed over while offline arrives on reconnect, at a
  // time nobody chose. The existing queue test does this for an ACTION; a
  // command is the case the hazard is about, so it is done for one here.
  const h = await harness();
  h.connection.setOnline(false);
  const refused = await h.client.send('cancel the docs refactor');
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.equal(h.minted(), 0, 'no id was minted for the refused utterance');

  // The tunnel ends and the phone does a full pass.
  h.connection.setOnline(true);
  h.advance(60_000);
  const flushed = await h.client.flush();
  const polled = await h.client.poll();

  // Nothing either call did carries the sentence: no write on reconnect, nothing
  // held for one, nothing in the outbox queue waiting for the TTL.
  assert.equal(flushed.ok, true, 'the flush itself ran');
  assert.equal(polled.ok, true, 'and so did the poll');
  assert.deepEqual(h.store.writes(), [], 'the reconnect writes nothing of it');
  assert.deepEqual(h.client.pending(), [], 'and never queued it');
  // The id counter is the sharper witness: `flush` re-sends what `outbound`
  // holds, and a refused utterance was never put there, so no id was minted for
  // it even after the connection came back.
  assert.equal(h.minted(), 0, 'no id was ever minted for it');
  // What is left of it is the owner's text, waiting to be said again by hand --
  // this module never resends it.
  assert.deepEqual(h.client.unsent().map((kept) => kept.text), ['cancel the docs refactor']);
});

test('the connection is asked before the key is, and before anything is written', async () => {
  // The ordering is the guard rather than a detail: a gate that runs after the
  // tag is made has already read the pairing key for an utterance that was
  // never going to be sent, and a gate that runs after the write has already
  // handed the write to the SDK.
  const h = await harness({ keys: countingKeys(new SecretStore(new MemorySecureStore())), pair: false });
  await pair(h.keys, MAC_KEY);
  h.connection.setOnline(false);
  const refused = await h.client.send('run 42 finished');
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.deepEqual(h.keys.asked(), [], 'the key was never asked for');
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.deepEqual(h.connection.asked().slice(-1), [false], 'the connection was what was asked');
});

test('a connection that goes while the key is being read is caught at the write', async () => {
  // **The review's M1, as a test.** The gate at the top of `send` is what keeps
  // the id, the key and the tag from happening at all -- and it is not the last
  // word, because the key read between the two is a Keychain on a device: a
  // prompt the owner may take seconds to answer, over which the connection can
  // go. A write handed to the SDK after that is a write the SDK HOLDS and sends
  // on reconnect, which is the one thing D167 rules out (G21). So the gate is
  // asked again immediately before the write, and this test takes the connection
  // away inside the key's own callback -- the moment no other test can reach.
  const inner = new SecretStore(new MemorySecureStore());
  let goOff = null;
  const keys = Object.freeze({
    put: (...args) => inner.put(...args),
    use: async (accountId, item, fn) => {
      const answer = await inner.use(accountId, item, fn);
      // The connection goes while the Keychain is up: the `await` above is that
      // prompt, and the client has already minted an id and made a tag.
      if (goOff !== null) goOff.setOnline(false);
      return answer;
    },
  });
  const h = await harness({ keys, newId: () => 'm-1' });
  // Armed only now: the harness's own observing poll is fixture setup and reads
  // the key too.
  goOff = h.connection;

  const refused = await h.client.send('run 42 finished');
  assert.deepEqual(refused, {
    ok: false,
    code: GATE_CODES.NO_CONNECTION,
    field: 'connection',
    message: OFFLINE_SPEECH[GATE_CODES.NO_CONNECTION],
    told: true,
  });
  assert.deepEqual(h.store.writes(), [], 'the write never reached the SDK, and never will');
  // The id was minted and then NOT recorded as used: a send that died between
  // the tag and the write leaves the id free rather than burning it, and the
  // same id goes out on the next attempt. (Were it burned, this second send
  // would be refused as `id-conflict` and the utterance would be lost.)
  goOff = null;
  h.connection.setOnline(true);
  assert.deepEqual(await h.client.send('run 42 finished'), { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [h.paths.inboxMessage('m-1')]);
});

test('a speak that failed does not change the refusal, and says so', async () => {
  // The refusal's CODE is what a screen switches on, and it must not depend on
  // whether the owner happened to be listening. `told` reports that separately.
  const h = await harness();
  h.speaker.setFailing(true);
  h.connection.setOnline(false);
  const refused = await h.client.send('run 42 finished');
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.equal(refused.told, false);
  assert.deepEqual(h.store.writes(), []);
  // The utterance is still kept: the owner can still resend it, and the text
  // screen (P6.9) shows it even though the speaker did not.
  assert.equal(h.client.unsent().length, 1);
});

test('flush writes nothing while the connection is down, and keeps what it has', async () => {
  // The second half of "nothing is written", and the one a reader is most
  // likely to miss: a re-send is a write too, and with no connection it goes
  // into the SDK's queue exactly like a first one.
  const h = await harness({ db: new MemoryMailboxStore({ failWrites: true }) });
  const sent = await h.client.send('run 42 finished');
  assert.equal(sent.ok, false, 'the write did not land');
  h.db.setFailures({ failWrites: false });
  const before = h.store.writes().length;
  h.connection.setOnline(false);
  const refused = await h.client.flush();
  assert.deepEqual(refused, { ok: false, code: GATE_CODES.NO_CONNECTION, field: 'connection' });
  assert.equal(h.store.writes().length, before, 'no write was attempted');
  assert.equal(h.client.pending().length, 1, 'the record is still there');
  // And with the connection back, the same record goes out, unchanged.
  h.connection.setOnline(true);
  const flushed = await h.client.flush();
  assert.deepEqual(flushed.written, ['m-1']);
  assert.equal(h.client.pending()[0].landed, true);
  assert.equal(h.store.writes().length, before + 1);
});

test('an offline poll does nothing at all, and hears nothing', async () => {
  // A poll with no connection would read the SDK's cache (and could believe a
  // heartbeat that stopped being written) and would ack a message it read out
  // of that cache. There is nothing it can do that is not wrong, so it does
  // nothing.
  const h = await harness();
  await plantOutbox(h, 'r-1');
  h.connection.setOnline(false);
  const refused = await h.client.poll();
  assert.deepEqual(refused, { ok: false, code: GATE_CODES.NO_CONNECTION, field: 'connection' });
  assert.deepEqual(h.store.reads(), [], 'nothing was read');
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.deepEqual(h.speaker.spoken(), [], 'and nothing was spoken over the owner');
});

test('a consumer that has gone quiet since the last poll refuses the sentence', async () => {
  // The gate reads the LAST poll's heartbeat and judges it AGAIN, at the moment
  // the owner speaks. A verdict cached at poll time would say "live" for a
  // consumer that died five minutes ago, which is the sentence D167 is about.
  const h = await harness();
  await plantHeartbeat(h);
  const polled = await h.client.poll();
  assert.equal(polled.presence.state, STATE.LIVE);
  assert.equal((await h.client.send('run 42 finished')).ok, true, 'a live consumer is spoken to');
  h.advance(INTERVAL_MS * 5);
  const refused = await h.client.send('and another thing');
  assert.deepEqual(refused, {
    ok: false,
    code: GATE_CODES.CONSUMER_STALE,
    field: 'presence',
    message: OFFLINE_SPEECH[GATE_CODES.CONSUMER_STALE],
    told: true,
  });
  assert.equal(h.store.writes().length, 1, 'only the first utterance was written');
});

test('a consumer that is offline, or unsigned, or on another clock, refuses too', async () => {
  // P1.4's other three states, each through the client rather than through the
  // gate alone: the presence the client reports is the presence the gate reads.
  for (const [name, plant, code] of [
    ['silent', async (h) => { await plantHeartbeat(h); h.advance(INTERVAL_MS * 20); }, GATE_CODES.CONSUMER_OFFLINE],
    ['empty', async () => {}, GATE_CODES.CONSUMER_OFFLINE],
    ['unsigned', async (h) => { await plantHeartbeat(h, {}, { raw: { at: h.now() - 1_000, boot: 'boot-0001' } }); }, GATE_CODES.CONSUMER_OFFLINE],
    ['another node\'s', async (h) => { await plantHeartbeat(h, {}, { direction: 'inbox' }); }, GATE_CODES.CONSUMER_OFFLINE],
    ['ahead of the server', async (h) => { await plantHeartbeat(h, { at: h.now() + INTERVAL_MS * 5 }); }, GATE_CODES.CONSUMER_CLOCK_DIFFERS],
  ]) {
    // `observe: false`: the presence each case asserts is the one its own
    // planting (or its own empty database) produces, and each one polls for it
    // before the send.
    const h = await harness({ observe: false });
    await plant(h);
    const polled = await h.client.poll();
    assert.equal(polled.presence.state === STATE.LIVE, false, name);
    const refused = await h.client.send('run 42 finished');
    assert.equal(refused.code, code, name);
    assert.deepEqual(h.store.writes(), [], name);
    assert.deepEqual(h.speaker.spoken(), [OFFLINE_SPEECH[code]], name);
  }
});

test('before anything has been observed the phone refuses, and then sends once it has looked', async () => {
  // **The review's M2, at the client.** The first version of the gate let a
  // phone that had never polled send, on the argument that `null` is not
  // evidence that the consumer is down. A gate that sends on "probably fine" is
  // the gate G21 is about, so it fails closed: an unobserved consumer is a
  // refusal, with its own code, and the owner is told which of the two it is
  // ("I have not heard from the orchestrator yet" and not "it is offline").
  // The cost is one poll before the first sentence, which is asserted here as
  // the way out rather than argued about.
  const h = await harness({ observe: false });
  const refused = await h.client.send('run 42 finished');
  assert.deepEqual(refused, {
    ok: false,
    code: GATE_CODES.CONSUMER_UNOBSERVED,
    field: 'presence',
    message: OFFLINE_SPEECH[GATE_CODES.CONSUMER_UNOBSERVED],
    told: true,
  });
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.equal(h.minted(), 0, 'and no id was minted');
  assert.deepEqual(h.client.pending(), []);
  assert.deepEqual(h.client.unsent(), [
    { text: 'run 42 finished', at: T0, code: GATE_CODES.CONSUMER_UNOBSERVED },
  ]);

  // The look that changes it: one poll over the consumer's own heartbeat, and
  // the same sentence goes out.
  await plantHeartbeat(h);
  const polled = await h.client.poll();
  assert.equal(polled.presence.state, STATE.LIVE);
  assert.deepEqual(await h.client.send('run 42 finished'), { ok: true, id: 'm-1', at: T0, text: 'run 42 finished' });

  // ... and once the consumer has been observed and gone quiet, the refusal is
  // the offline one and not the unobserved one: the two are not the same news.
  h.advance(INTERVAL_MS * 20);
  assert.equal((await h.client.send('and another thing')).code, GATE_CODES.CONSUMER_OFFLINE);
});

test('an action record is written once and never queued', async () => {
  // D167: "a destructive action record is never queued at all". It is not in
  // the outbox, so `flush` cannot re-send it, `pending()` cannot offer it and
  // the next poll cannot retry it -- a destructive command that arrives late is
  // exactly what the gate exists to prevent, and a retry is the same arrival
  // with a longer fuse.
  const h = await harness();
  const sent = await h.client.send('cancel the docs refactor', { action: actionRecord(T0) });
  assert.deepEqual(sent, { ok: true, id: 'm-1', at: T0, text: 'cancel the docs refactor' });
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`]);
  assert.equal(h.store.writes()[0].value.kind, 'action');
  assert.deepEqual(h.store.writes()[0].value.action, actionRecord(T0));
  assert.deepEqual(h.client.pending(), [], 'an action is not in the outbox queue');
  assert.deepEqual(h.client.unsent(), [], 'and it is not unsent text either');
  await h.client.flush();
  assert.equal(h.store.writes().length, 1, 'flush never re-sends an action');
});

test('the same action sent again is the same record, and another under its id is refused', async () => {
  const h = await harness({ db: new MemoryMailboxStore({ failWrites: true }) });
  const refused = await h.client.send('cancel the docs refactor', { action: actionRecord(T0) });
  assert.deepEqual([refused.ok, refused.id], [false, 'm-1']);
  const other = { ...actionRecord(T0), target: { run: '20261229-120000-9c0d' } };
  assert.deepEqual(await h.client.send('cancel another', { action: other }), refuse(CLIENT_CODES.ID_CONFLICT, 'action.id'));
  h.db.setFailures({ failWrites: false });
  assert.equal((await h.client.send('cancel the docs refactor', { action: actionRecord(T0) })).id, 'm-1');
  const [first, second] = h.store.writes();
  assert.equal(h.store.writes().length, 2);
  assert.deepEqual(second, first);
});

test('an action whose write did not land is not retried by itself', async () => {
  // The same rule from the other side: an action that reaches the store and is
  // refused is REPORTED, and nothing here sends it again.
  const h = await harness({ db: new MemoryMailboxStore({ failWrites: true }) });
  const refused = await h.client.send('cancel the docs refactor', { action: actionRecord(T0) });
  assert.equal(refused.ok, false);
  assert.deepEqual(h.client.pending(), []);
  h.db.setFailures({ failWrites: false });
  await h.client.flush();
  assert.equal(h.store.writes().length, 1, 'the failed action was not re-sent');
});

test('a gated action is not kept as unsent text either', async () => {
  // The two rules meet here. With no connection the action is refused BEFORE
  // anything is written -- and it is not offered back as text to resend, because
  // resending a destructive command means confirming it again.
  const h = await harness();
  h.connection.setOnline(false);
  const refused = await h.client.send('cancel the docs refactor', { action: actionRecord(T0) });
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.equal(refused.told, true, 'the owner is still told');
  assert.deepEqual(h.client.unsent(), [], 'but nothing is kept');
  assert.deepEqual(h.client.pending(), []);
  assert.deepEqual(h.store.writes(), []);
});

test('the client never relies on the SDK\'s offline queue: nothing is ever issued', async () => {
  // G21's hazard made concrete. The store here is the SDK: with an offline flag
  // set it does not refuse a write, it HOLDS it and resolves it as though it had
  // landed. The gate's job is that the client never hands it anything -- and the
  // test is worth nothing unless the queue would have noticed, so the positive
  // control comes first.
  const h = await harness();
  h.db.setOffline(true);
  await h.db.write(`${INBOX}/handed-over`, { any: 'value' });
  assert.equal(h.db.pendingWrites().length, 1, 'the queue does notice a write it is given');
  assert.equal(h.db.cancelPending(), 1);

  h.connection.setOnline(false);
  const refused = await h.client.send('cancel the docs refactor', { action: actionRecord(T0) });
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.deepEqual(h.store.writes(), [], 'no write was issued');
  assert.deepEqual(h.db.pendingWrites(), [], 'and the SDK is holding nothing of ours');
  // The reconnect, spelled out: had a write been handed over, this is where it
  // would have run -- hours later, at a time nobody chose. It is empty.
  h.db.setOffline(false);
  assert.deepEqual(h.db.flushQueue(), { applied: [], refused: [] });
  assert.equal(h.valueAt(`${INBOX}/m-1`), null);
  assert.equal(h.valueAt(`${INBOX}/handed-over`), null);
});

test('a sentence comes from the gate and from the licence, and every other refusal is bare', async () => {
  // README's bullet tells the screens (P6.9's text screen, P6.12's voice screen)
  // which refusal they may render. The claim was wrong twice: first it said
  // `flush` and `poll` carry a sentence too, then it said every refused `send`
  // does -- and the second is the worse one, because a screen following it
  // renders `undefined` on exactly the refusals it meets most (`bad-text`,
  // `too-long`, the redactor's, the key's, the store's). So all three shapes are
  // asserted here, and the `message` key's ABSENCE is the assertion.
  const h = await harness();
  h.connection.setOnline(false);

  const gated = await h.client.send('cancel the docs refactor');
  assert.equal(gated.message, OFFLINE_SPEECH[GATE_CODES.NO_CONNECTION]);
  assert.equal(typeof gated.told, 'boolean', 'a gated `send` says whether it was heard');

  // Still no connection: these two are the gate's refusals, and the gate has no
  // sentence for a read or a re-send.
  const whileOffline = [
    ['flush', await h.client.flush()],
    ['poll', await h.client.poll()],
  ];

  // The connection comes back, so this one is a refusal the gate did NOT make --
  // an ordinary failure of an ordinary send, and the shape the screens meet most.
  h.connection.setOnline(true);
  const tooLong = await h.client.send('x'.repeat(4097));

  for (const [what, refused] of [...whileOffline, ['a `send` the gate did not refuse', tooLong]]) {
    assert.equal(refused.ok, false, `a refused ${what} is a refusal`);
    assert.deepEqual(
      Object.keys(refused).sort(),
      ['code', 'field', 'ok'],
      `nothing to render and nothing to speak on ${what}: no \`message\`, no \`told\``,
    );
    assert.equal(refused.message, undefined, `no sentence on ${what}`);
  }
  // And it is still refused for its own reason: the bare shape is not one code.
  assert.equal(tooLong.code, CLIENT_CODES.TOO_LONG, 'and it is the refusal it says it is');
  assert.equal(whileOffline[0][1].code, GATE_CODES.NO_CONNECTION);

  // **The second refuser with a sentence is the licence** (S6.3, D436, T12;
  // §5.7: the lapse's refusal is rendered the way the offline one is). It is a
  // table of its own -- `licence/state.js`'s -- and the two are disjoint, which
  // is what makes the lookup in `spokenRefusal` answer a reason rather than a
  // preference. Its sentence names the state and the way out, and it carries no
  // figure (D430).
  const lapsed = await harness({ licence: licenceIn(LICENCE_STATES.LAPSED).port });
  const byLicence = await lapsed.client.send('launch the docs task', { verb: 'launch' });
  assert.equal(byLicence.message, LICENCE_SPEECH[LICENCE_STATE_CODES.LAPSED]);
  assert.equal(typeof byLicence.told, 'boolean', 'and a licence refusal says whether it was heard');
});

// ---------------------------------------------------------------------------
// The lapse (S6.3; D436, T12; the design is docs/lapse-read-only/spec.md §4)
// ---------------------------------------------------------------------------
//
// The plan's test for this task is one sentence -- "after grace the mailbox
// client refuses launch and config actions and allows cancel and the kill
// switch", and "the no-key state behaves as S6.1 says" -- and the two halves of
// it are the two halves below, in that order.
//
// **Why the check is in this client at all.** D113 makes `send` the app's one
// write path: a launch, a settings change and a chat message all leave the
// phone through this function, so a lapse enforced anywhere else would be a
// lapse a caller could walk around. The design says it in one line (§4.3: "the
// check runs in the mailbox client's `send`, beside the connection gate, before
// anything is minted, signed or written"), and what these tests hold is exactly
// that sentence: the refusal comes back with nothing written, no id minted and
// no key read.
//
// **What the state module owns, and what this file owns.** Which state the app
// is in and which writes a lapse keeps is `src/licence/state.js` and has its own
// suite (`state.test.js`, over real Ed25519 keys); the port this file is handed
// is that module's reading, and the tests here hand in stub ports, because what
// is being tested is the CLIENT's use of one. The seam between the two -- the
// port `createLicenceState` builds, read by this client with no adapter between
// -- has a test of its own at the end.
//
// **The verb has to be handed in, and that is the one new thing `send` takes.**
// D162's launch travels as an ordinary message: it is not one of D169's four
// action verbs and it is not an app command, so at the write path a launch and
// a question are the same bytes and this module cannot tell them apart. It
// arrives as `options.verb`, classified by the caller (the screens, through
// `shared/confirm`'s machine) because the classification is about what the owner
// SAID and not about what this module writes.
//
// **The refusal is the gate's shape, and it is the second sentence in the app.**
// A licence refusal carries `message` and `told` exactly as a gated one does
// (§5.7: it is rendered the way the offline refusal is), and its sentence comes
// from `licence/state.js`'s table rather than from `gate.js`'s -- the same
// lookup, a different table, so the voice screen and the text screen need no
// licence concept of their own. The case is named in the belief test at the end
// of this file, which is where the README's claim about sentences lives.

/** A licence port stuck in one state, with a log of when it was read. */
function licenceIn(state) {
  const read = [];
  return {
    /** Every moment the port was asked about, in order. */
    read: () => Object.freeze([...read]),
    port: Object.freeze({
      at: async (now) => {
        read.push(now);
        return Object.freeze({ state, claims: null });
      },
    }),
  };
}

/** The refusal a lapsed write comes back with: the gate's shape, the licence's
 * sentence (D436, §5.7). */
function lapsedRefusal() {
  return {
    ok: false,
    code: LICENCE_STATE_CODES.LAPSED,
    field: 'licence',
    message: LICENCE_SPEECH[LICENCE_STATE_CODES.LAPSED],
    told: true,
  };
}

/** D169's merge record: a repository write, and the one action whose verb the
 * schema demands a head SHA for (`shared/mailbox-schema/index.js`). */
function mergeRecord(at) {
  return {
    id: 'a-2',
    verb: 'merge',
    target: { repo: 'acme/site', pr: 7 },
    head_sha: 'a'.repeat(40),
    confirmation: { id: 'c-2', at },
  };
}

/** D169's confirmation of a merge: the same repository write, confirmed. */
function confirmMergeRecord(at) {
  return {
    id: 'a-3',
    verb: 'confirm',
    target: { repo: 'acme/site', pr: 7 },
    confirmation: { id: 'c-3', at },
  };
}

test('after the grace a launch is refused, and nothing is minted, signed or written', async () => {
  const lapse = licenceIn(LICENCE_STATES.LAPSED);
  const h = await harness({ licence: lapse.port, keys: countingKeys(new SecretStore(new MemorySecureStore())) });
  const askedOfTheConnection = h.connection.asked().length;

  const refused = await h.client.send('launch the docs task', { verb: 'launch' });

  assert.deepEqual(refused, lapsedRefusal(), 'the refusal is a code, a field, a sentence and a `told`');
  assert.deepEqual(
    h.speaker.spoken(),
    [LICENCE_SPEECH[LICENCE_STATE_CODES.LAPSED]],
    'the owner is told, in the licence’s own words',
  );
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.equal(h.minted(), 0, 'no id was minted');
  assert.deepEqual(h.keys.asked(), [], 'and the pairing key was never touched');
  // The licence is asked BEFORE the connection is, and that order is a decision:
  // both are true of this utterance, and the licence is the one whose sentence
  // can help (the key screen) -- "try again when you are online" would be advice
  // that cannot work, to someone whose next launch is refused either way.
  assert.equal(h.connection.asked().length, askedOfTheConnection, 'the connection was not even asked');
  assert.deepEqual(lapse.read(), [new Date(T0)], 'the state was read at the client’s own clock, as a Date');
  // D167's rule, unchanged by the second refuser: the utterance is kept as text
  // the owner can resend after adding a key, and it is NOT in the outbox queue --
  // `flush` never sends it, because delivering it hours later is what the rule
  // is about. Resending it is a new utterance with a new id.
  assert.deepEqual(h.client.unsent(), [
    { text: 'launch the docs task', at: T0, code: LICENCE_STATE_CODES.LAPSED },
  ]);
  assert.deepEqual(h.client.pending(), []);
});

test('the licence can be asked about one write without writing it, which is what a screen asks first', async () => {
  // S6.3's second door into the same table, and it is a QUESTION rather than a
  // write. A screen with a refusal of its own -- the voice screen will not
  // accept a message while P1.4 says offline -- would otherwise answer "the
  // orchestrator is offline" for a licence's reason, which §5.7 forbids; and it
  // cannot make the licence's refusal itself, because the lapse is decided in
  // the write path and nowhere else. So the write path is asked, and what comes
  // back is the refusal `send` would have returned, reported the same way.
  const lapse = licenceIn(LICENCE_STATES.LAPSED);
  const h = await harness({ licence: lapse.port, keys: countingKeys(new SecretStore(new MemorySecureStore())) });

  const refused = await h.client.licenceRefusal('launch the docs task', { verb: 'launch' });
  assert.deepEqual(refused, lapsedRefusal(), 'the refusal `send` returns, in the same shape');
  assert.deepEqual(h.speaker.spoken(), [LICENCE_SPEECH[LICENCE_STATE_CODES.LAPSED]], 'and it is said out loud');
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.equal(h.minted(), 0, 'no id was minted');
  assert.deepEqual(h.keys.asked(), [], 'and the pairing key was never touched');
  assert.deepEqual(h.client.unsent(), [
    { text: 'launch the docs task', at: T0, code: LICENCE_STATE_CODES.LAPSED },
  ], 'the text is kept for a resend, exactly as a refused `send` keeps it');

  // An action record is refused too, and NOT kept: D167's rule is about what the
  // utterance is, and this is the same refusal by the same table.
  const merged = await h.client.licenceRefusal('merge it', { action: mergeRecord(T0) });
  assert.equal(merged.code, LICENCE_STATE_CODES.LAPSED);
  assert.equal(h.client.unsent().length, 1, 'a refused action is not kept as unsent text');

  // A kept write gets NO answer: the licence has no opinion about a message, a
  // cancel or the kill switch, so the caller's own refusal stands where it
  // stood -- and the store is not opened to say so.
  const reads = lapse.read().length;
  assert.equal(await h.client.licenceRefusal('how is it going'), null, 'chatter is a kept class');
  assert.equal(await h.client.licenceRefusal('stop everything', { verb: 'kill-switch' }), null);
  assert.equal(lapse.read().length, reads, 'and neither of them reads the licence store');

  // Every other state has no opinion either, and asking writes nothing at all.
  const keeps = await harness({ licence: licenceIn(LICENCE_STATES.VALID).port });
  assert.equal(await keeps.client.licenceRefusal('launch the docs task', { verb: 'launch' }), null);
  assert.deepEqual(keeps.speaker.spoken(), [], 'nothing is said about a licence that is in order');
  assert.deepEqual(keeps.store.writes(), [], 'and the question is not a write');
});

test('after the grace the configuration change is refused too', async () => {
  // §4.2's second refused row. The app has no settings command yet (the class
  // is named in `state.js` so that the day one lands it is a row rather than an
  // oversight), and this is the client half of it: a caller that classifies an
  // utterance as a configuration change is refused at a lapse whatever the
  // command it would have become.
  const h = await harness({ licence: licenceIn(LICENCE_STATES.LAPSED).port });
  const refused = await h.client.send('make it quieter', { verb: 'config' });
  assert.equal(refused.code, LICENCE_STATE_CODES.LAPSED);
  assert.deepEqual(h.store.writes(), []);
  assert.deepEqual(h.client.unsent().map((entry) => entry.text), ['make it quieter']);
});

// --- the registration (mobile plan, Task P5.2.8; P5.2.1's kind) --------------
//
// `register` is the app's registration write: one `registration` message
// carrying the push token, the platform and §3.8's switches. P5.2.8's own suite
// (`src/push/registration.test.js`) asserts the whole path -- the token, the
// switches, the schema, the tag -- and what is tested HERE is what belongs to
// the write path itself: that it is the same one write path (D113), that it
// queues nothing, and that the two refusers it shares with `send` -- the lapse
// and the connection -- answer it the same way. **It does not ask for
// presence**: push exists for the times the consumer is away, so a phone whose
// orchestrator is offline is exactly the phone that has to be able to register.

/** §3.8's switches, as the app's controls door hands them over. */
const PREFS = Object.freeze({
  kill_switch: true,
  cap_reached: true,
  consumer_offline: true,
  cap_near: false,
  prompt: true,
});

test('a registration is one signed message in the inbox, and it queues nothing', async () => {
  const h = await harness({ observe: false });
  const written = await h.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: PREFS });
  assert.equal(written.ok, true);
  assert.equal(typeof written.id, 'string');
  assert.equal(written.at, T0);
  // One write, to this mailbox's inbox: the path set D113 fences is unchanged.
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [h.paths.inboxMessage(written.id)]);
  const record = h.valueAt(h.paths.inboxMessage(written.id));
  assert.equal(record.kind, 'registration');
  assert.equal(record.token, 'not-a-real-token');
  assert.equal(record.platform, 'ios');
  assert.deepEqual({ ...record.prefs }, { ...PREFS });
  assert.equal(record.mac, macOf({ ...record, mac: undefined }, MAC_KEY, 'inbox'), 'the tag is this pairing’s');
  // Nothing is remembered for a retry: §3.5 (b) registers "on next open" and §6
  // recovers by the same act, so a registration in the outbox would only give
  // `flush` an older registration to deliver after a newer one. And nothing is
  // said out loud: `unsent` is D167's text the OWNER resends, and the speaker is
  // for their utterances.
  assert.deepEqual(h.client.pending(), []);
  assert.deepEqual(h.client.unsent(), []);
  assert.deepEqual(h.speaker.spoken(), []);
});

test('a registration the schema refuses is refused before the key is touched', async () => {
  const h = await harness({ observe: false, keys: countingKeys(new SecretStore(new MemorySecureStore())) });
  // The field the schema blames is the CALLER's: an empty token is the case
  // P5.2.8's verification names, and it never reaches the store.
  const empty = await h.client.register({ token: '', platform: 'ios', prefs: PREFS });
  assert.equal(empty.ok, false);
  assert.equal(empty.code, SCHEMA_REFUSALS.EMPTY_STRING);
  assert.equal(empty.field, 'token');
  const platform = await h.client.register({ token: 'not-a-real-token', platform: 'web', prefs: PREFS });
  assert.equal(platform.code, SCHEMA_REFUSALS.UNKNOWN_PLATFORM);
  const prefs = await h.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: {} });
  assert.equal(prefs.code, SCHEMA_REFUSALS.MISSING_FIELD);
  // A field the kind does not carry, and a registration missing one it requires,
  // are the schema's answers too.
  const undeclared = await h.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: { ...PREFS, extra: true } });
  assert.equal(undeclared.code, SCHEMA_REFUSALS.UNKNOWN_FIELD);
  const missing = await h.client.register({ platform: 'ios', prefs: PREFS });
  assert.equal(missing.code, SCHEMA_REFUSALS.MISSING_FIELD);
  assert.equal(missing.field, 'token');
  assert.deepEqual(h.store.writes(), [], 'nothing was written, and no id was recorded as used');
  assert.deepEqual(h.keys.asked(), [], 'and the pairing key was never asked for');
});

test('after the grace a registration is refused, silently and unqueued', async () => {
  // A registration changes the installation's configuration, and `writeOf`
  // names that class `config` -- which T12's kept set does not carry. The
  // refusal is a CODE and not a sentence: nothing here is spoken, because the
  // registration is not an utterance (the push screen renders the code).
  const lapse = licenceIn(LICENCE_STATES.LAPSED);
  const h = await harness({ observe: false, licence: lapse.port });
  const askedOfTheConnection = h.connection.asked().length;
  const refused = await h.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: PREFS });
  assert.equal(refused.ok, false);
  assert.equal(refused.code, LICENCE_STATE_CODES.LAPSED);
  assert.equal(refused.field, 'licence');
  assert.deepEqual(h.store.writes(), []);
  assert.deepEqual(h.client.unsent(), [], 'there is no owner sentence to resend');
  assert.deepEqual(h.speaker.spoken(), []);
  assert.equal(h.connection.asked().length, askedOfTheConnection, 'the lapse is asked first');
  assert.deepEqual(lapse.read(), [new Date(T0)]);
});

test('a registration with no connection is refused, and the retry is the next call', async () => {
  const h = await harness({ observe: false, connection: new MemoryConnection({ online: false }) });
  const refused = await h.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: PREFS });
  assert.equal(refused.ok, false);
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.deepEqual(h.store.writes(), [], 'the SDK is never handed a write D167 says it would hold');
  assert.deepEqual(h.client.pending(), [], 'and the record is not kept for a flush to deliver later');
  // A store that says no is reported as it is, and the id is not reused: the
  // next call mints a new one.
  const failing = await harness({ observe: false, db: new MemoryMailboxStore({ failWrites: true }) });
  const failed = await failing.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: PREFS });
  assert.equal(failed.ok, false);
  assert.equal(failed.code, STORE_CODES.WRITE_FAILED);
  assert.deepEqual(failing.client.pending(), [], 'a failed registration is not queued either');
});

test('after the grace a merge is refused, and a confirm of one, while a cancel is written', async () => {
  const h = await harness({ licence: licenceIn(LICENCE_STATES.LAPSED).port });

  // A repository write is not among the three things T12 keeps (§4.2's own
  // call), whether it arrives as D169's `merge` or as a `confirm` naming a
  // repository -- and the two records here are schema-VALID, so the refusal is
  // the licence's and not the schema's.
  assert.equal((await h.client.send('merge it', { action: mergeRecord(T0) })).code, LICENCE_STATE_CODES.LAPSED);
  assert.equal(
    (await h.client.send('yes, merge it', { action: confirmMergeRecord(T0) })).code,
    LICENCE_STATE_CODES.LAPSED,
  );
  assert.deepEqual(h.store.writes(), [], 'nothing was written');
  assert.deepEqual(h.client.unsent(), [], 'and a refused action is not kept as unsent text either (D167)');
  assert.deepEqual(h.client.pending(), []);

  // The cancel, by contrast, is kept: it is T12's own set, and a stopped job
  // must stay stoppable however the subscription stands. The verb handed in
  // beside the record is not consulted -- the record is what is being written.
  const cancelled = await h.client.send('cancel the docs refactor', { action: actionRecord(T0), verb: 'launch' });
  assert.deepEqual(cancelled, { ok: true, id: 'm-1', at: T0, text: 'cancel the docs refactor' });
  assert.equal(h.store.writes()[0].value.kind, 'action', 'written as D169’s record, not as a message');
  assert.deepEqual(h.store.writes()[0].value.action, actionRecord(T0));
});

test('after the grace a message and the kill switch are kept, and the lapse is not read for them', async () => {
  const lapse = licenceIn(LICENCE_STATES.LAPSED);
  const h = await harness({ licence: lapse.port });

  // Ordinary chatter, and every read the app speaks, is a message like any
  // other at a lapse (T12 keeps the reads; §4.2 keeps the message).
  assert.deepEqual(await h.client.send('how is it going'), { ok: true, id: 'm-1', at: T0, text: 'how is it going' });
  // The kill switch is T12's third kept row. The app READS the kill state and
  // draws it as a job field (§4.1) and `shared/confirm` refuses `kill` and
  // `kill-switch` as verbs, so there is no kill action to send -- a verb
  // classified as one is a message here, and it is the kept class that says so.
  assert.deepEqual(await h.client.send('stop everything', { verb: 'kill-switch' }), { ok: true, id: 'm-2', at: T0, text: 'stop everything' });

  // **And the store is never opened for either of them.** A kept write is kept
  // at every state, so there is nothing to read: the phone does not consult its
  // licence store to send a message. That rule lives with the kept set in
  // `state.js` (`lapseRefusalAt`), and this is the client end of it.
  assert.deepEqual(lapse.read(), [], 'a kept write never reads the licence store');
  assert.equal(h.store.writes().length, 2);
});

test('the no-key state, and every state but the lapse, refuses nothing at all (S6.1)', async () => {
  // The plan's second half, and the one D523 makes load-bearing: the no-key
  // state is what an installation upgraded into the enforcing release is in, and
  // what a fresh install is in, so a refusal there would stop work for everyone
  // who has not bought a licence yet. The unverified state reads as the no-key
  // state too (§5.4), and the two states with a key that applies keep everything
  // until the grace runs out (§5.1).
  for (const state of [LICENCE_STATES.NO_KEY, LICENCE_STATES.VALID, LICENCE_STATES.GRACE, LICENCE_STATES.UNVERIFIED]) {
    const h = await harness({ licence: licenceIn(state).port });
    assert.deepEqual(
      await h.client.send('launch the docs task', { verb: 'launch' }),
      { ok: true, id: 'm-1', at: T0, text: 'launch the docs task' },
      `${state}: a launch goes out`,
    );
    assert.deepEqual(
      await h.client.send('merge it', { action: mergeRecord(T0) }),
      { ok: true, id: 'm-2', at: T0, text: 'merge it' },
      `${state}: so does a merge`,
    );
    assert.equal(h.store.writes().length, 2, `${state}: both were written`);
    assert.deepEqual(h.speaker.spoken(), [], `${state}: nothing is said about a licence`);
  }
});

test('a client built with no licence port refuses nothing, which is the product D523 deferred', async () => {
  // The default port is `UNENFORCED_LICENCE` and it is deliberate: there is
  // nothing to enforce WITH until the app has a verifier and a key service
  // (D523), and a release that had not wired one must not refuse a launch on a
  // state it never read. This test is the shipped behaviour of `mobile/index.js`
  // today, and it is the one that would fail if the default were ever flipped to
  // a refusing port.
  const h = await harness();
  assert.deepEqual(await h.client.send('launch the docs task', { verb: 'launch' }), { ok: true, id: 'm-1', at: T0, text: 'launch the docs task' });
});

test('the port the licence state module builds fits this client, with no adapter between', async () => {
  // The seam, end to end and the reason the two modules are shaped as they are:
  // `createLicenceState` takes the store and the verifier `licence/index.js`
  // wires, `send` takes its port, and nothing sits between them. The verifier
  // here is a stub FOR THE SEAM'S SAKE -- the real one, over real signatures, is
  // `state.test.js`'s -- because what this test holds is the shape of the
  // hand-off, not the arithmetic of a key.
  const noKey = createLicenceState({
    store: { keys: async () => Object.freeze({ ok: true, keys: [] }) },
    verifier: { latest: () => null },
  });
  const fresh = await harness({ licence: noKey });
  assert.deepEqual(
    await fresh.client.send('launch the docs task', { verb: 'launch' }),
    { ok: true, id: 'm-1', at: T0, text: 'launch the docs task' },
    'the store is empty: the no-key state, and nothing is refused',
  );

  const lapsed = createLicenceState({
    store: { keys: async () => Object.freeze({ ok: true, keys: ['a-key-this-phone-installed'] }) },
    verifier: { latest: () => Object.freeze({ state: 'expired', claims: Object.freeze({}) }) },
  });
  const expired = await harness({ licence: lapsed });
  assert.deepEqual(
    await expired.client.send('launch the docs task', { verb: 'launch' }),
    lapsedRefusal(),
    'the key expired past its grace: the launch is refused',
  );
  assert.deepEqual(expired.client.unsent().map((entry) => entry.code), [LICENCE_STATE_CODES.LAPSED]);
});

test('a licence port that cannot be asked is a wiring failure, like every other port', async () => {
  // The constructor rule the connection already has, for the same reason: a
  // half-wired port that quietly refused nothing would be a licence nobody
  // enforces and nobody notices, which is worse than a crash at the wiring.
  for (const licence of [{}, null, { at: 'not a function' }]) {
    await assert.rejects(harness({ licence }), TypeError, `${JSON.stringify(licence)} is not a port`);
  }
});

// ---------------------------------------------------------------------------
// A job command from the phone: start and cancel through the mailbox (J4)
// ---------------------------------------------------------------------------
//
// The composition is `shared/command`'s (`jobWrite`): which kind of record a
// verb makes, and whether the session's role may make it. What these tests pin
// is the half that is this file's -- that the composition is written through
// the ONE write path, as D113 has it, and that a start is O10's typed launch and
// a cancel D169's action record (D2787).

/** The session value `sendJob` reads: the port's `role`, and nothing else. */
const OPERATOR_SESSION = Object.freeze({ role: 'operator' });
const VIEWER_SESSION = Object.freeze({ role: 'viewer' });

test('a start is one typed launch action through the one write path', async () => {
  const h = await harness();
  const record = launchRecord();
  assert.deepEqual(
    await h.client.sendJob(OPERATOR_SESSION, { verb: 'launch', text: 'fix the flaky test', record }),
    { ok: true, id: 'm-1', at: T0, text: 'fix the flaky test' },
  );
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`]);
  assertD113WriteSet(h.store, h.paths);

  // O10 (J5b): a start is D162's launch, typed -- the five fields plus the
  // record the button built, so the consumer can read the mode it would start in
  // rather than guess at prose. The owner's own words travel beside it, and the
  // record is the caller's, uncopied.
  const written = h.valueAt(`${INBOX}/m-1`);
  assert.deepEqual(Object.keys(written), ['id', 'sender', 'text', 'at', 'kind', 'action', 'mac']);
  assert.equal(written.kind, 'action');
  assert.deepEqual(written.action, record);
  assert.equal(written.text, 'fix the flaky test');
  assert.equal(validateMessage(written).ok, true);
});

test('a cancel is one action record, and it is never queued', async () => {
  const h = await harness();
  const record = actionRecord(T0);
  assert.deepEqual(
    await h.client.sendJob(OPERATOR_SESSION, { verb: 'cancel', text: 'Cancel run run-42.', record }),
    { ok: true, id: 'm-1', at: T0, text: 'Cancel run run-42.' },
  );
  assert.deepEqual(h.store.writes().map((entry) => entry.path), [`${INBOX}/m-1`]);
  assertD113WriteSet(h.store, h.paths);

  // D169: the record the machine built travels as it was built, as an `action`
  // -- and D167's "never queued at all" holds for it (it is in neither the
  // outbox nor `unsent`, so nothing here will ever write it twice).
  const written = h.valueAt(`${INBOX}/m-1`);
  assert.equal(written.kind, 'action');
  assert.deepEqual(written.action, record);
  assert.equal(validateMessage(written).ok, true);
  assert.deepEqual(h.client.pending(), []);
  assert.deepEqual(h.client.unsent(), []);
});

test('a viewer sends nothing: the write is refused before the store is called', async () => {
  for (const request of [
    { verb: 'launch', text: 'fix the flaky test', record: launchRecord() },
    { verb: 'cancel', text: 'Cancel run run-42.', record: actionRecord(T0) },
  ]) {
    const h = await harness();
    assert.deepEqual(await h.client.sendJob(VIEWER_SESSION, request), {
      ok: false,
      code: 'not-permitted',
      field: 'verb',
    });
    assert.deepEqual(h.store.writes(), [], request.verb);
  }
});

test('a refusal from the composition is returned unchanged, and nothing is written', async () => {
  const h = await harness();
  // A record that is not a cancel of a run, and a verb outside the closed set:
  // both are `jobWrite`'s refusals, and the screen gets them in the same shape
  // `send` refuses in, so it switches on one vocabulary.
  const merge = { id: 'a-2', verb: 'merge', target: { repo: 'fugaro', pr: 7 }, confirmation: { id: 'c-2', at: T0 } };
  assert.deepEqual(await h.client.sendJob(OPERATOR_SESSION, { verb: 'cancel', text: 'x', record: merge }), {
    ok: false,
    code: 'bad-record',
    field: 'record.verb',
  });
  assert.deepEqual(await h.client.sendJob(OPERATOR_SESSION, { verb: 'launch', text: 'fix it' }), {
    ok: false,
    code: 'bad-record',
    field: 'record',
  });
  assert.deepEqual(await h.client.sendJob(OPERATOR_SESSION, { verb: 'delete', text: 'x' }), {
    ok: false,
    code: 'unknown-verb',
    field: 'verb',
  });
  assert.deepEqual(h.store.writes(), []);
});

test('a job command meets the same gate as every other write', async () => {
  // The composition happens first and writes nothing; the gate is still `send`'s,
  // so an offline phone writes no start and no cancel and is told why -- there is
  // no second path around the gate for a job command either.
  const h = await harness();
  h.connection.setOnline(false);
  const refused = await h.client.sendJob(OPERATOR_SESSION,
    { verb: 'launch', text: 'fix the flaky test', record: launchRecord() });
  assert.equal(refused.ok, false);
  assert.equal(refused.code, GATE_CODES.NO_CONNECTION);
  assert.deepEqual(h.store.writes(), []);
});

test('the role is a display claim: it is read, and it is not written anywhere', async () => {
  // F14, D2791: the roster's authority is the consumer's. This side reads the
  // role to decide whether to send at all, and the record that lands carries no
  // trace of it -- a role in a message would be a grant the phone had made
  // itself.
  const h = await harness();
  await h.client.sendJob(OPERATOR_SESSION, { verb: 'launch', text: 'fix the flaky test', record: launchRecord() });
  assert.equal(JSON.stringify(h.store.writes()).includes('operator'), false);
});

// ---------------------------------------------------------------------------
// O6: the device signature, chosen at the wiring (J5b)
// ---------------------------------------------------------------------------

/** A device signature: 64 bytes, fixed, so a test can say what the tag must be.
 * The real one is Ed25519 over the same canonical bytes, and `mac.test.js` owns
 * that shape; what this file is about is which scheme a client is wired for. */
const DEVICE_SIGNATURE = Uint8Array.from({ length: 64 }, (_, index) => index);

/**
 * C2's port, as far as this file needs it: a `role` for `sendJob`, and a
 * `signMessage` that records the bytes it was handed and answers with a 64-byte
 * signature. **A function and not a key** -- the device key never leaves the
 * session, which is the whole reason `sigOf` is handed a signer.
 */
function signingSession(options = {}) {
  const signed = [];
  return {
    signed,
    session: {
      role: options.role ?? 'operator',
      async signMessage(bytes) {
        signed.push(Uint8Array.from(bytes));
        if (options.refuse === true) throw new Error('the session has no key to sign with');
        return DEVICE_SIGNATURE;
      },
    },
  };
}

test('a session-paired phone signs: the record carries a sig, and the keychain is never read', async () => {
  // O6 and the acceptance's first half: a phone paired the new way signs every
  // mailbox message with its device key, through the port, and writes `sig`
  // instead of `mac`. Exactly one of the two is on the record -- the schema
  // refuses both or neither (`tagFields`).
  const session = signingSession();
  const h = await harness({
    session: session.session,
    keys: countingKeys(new SecretStore(new MemorySecureStore())),
  });
  assert.deepEqual(
    await h.client.send('fix the flaky test'),
    { ok: true, id: 'm-1', at: T0, text: 'fix the flaky test' },
  );
  const written = h.valueAt(`${INBOX}/m-1`);
  assert.deepEqual(Object.keys(written), ['id', 'sender', 'text', 'at', 'sig'], 'a sig, and no mac');
  assert.equal(written.sig, encodeBase64url(DEVICE_SIGNATURE));
  assert.equal(validateMessage(written).ok, true);

  // **The bytes are the schema's, and they are the ones the MAC covers too**:
  // one serialisation, whichever scheme covers it, so the consumer verifies the
  // same string it would have MAC'd.
  assert.equal(session.signed.length, 1);
  const { sig: _tag, ...base } = written;
  assert.equal(new TextDecoder().decode(session.signed[0]), canonicalBytes(base, 'inbox'));

  // The pairing's key is not part of this write at all: it is not read, so a
  // session-paired phone does not depend on the keychain being readable -- which
  // is the other half of the task's last acceptance line.
  assert.deepEqual(h.keys.asked(), [], 'the pairing key was not asked for');
});

test('a session that cannot sign writes nothing, and the refusal names the session', async () => {
  // A session that has signed out is the same fault the Keychain's is -- this
  // machine holds signing material for the pairing and could not use it -- so it
  // is the same code; the field is what says which material to look at, because
  // the fix is not the same one.
  const session = signingSession({ refuse: true });
  const h = await harness({ session: session.session });
  assert.deepEqual(await h.client.send('fix the flaky test'), refuse(CLIENT_CODES.KEY_UNREADABLE, 'session'));
  assert.deepEqual(h.store.writes(), [], 'nothing is written, and nothing is queued');
  assert.deepEqual(h.client.pending(), []);
  assert.deepEqual(h.client.unsent(), []);
  assert.deepEqual(h.speaker.spoken(), [], 'and nothing is said: a failed key is not an event to speak');
});

test('a registration and a job command are signed by the same chosen scheme', async () => {
  // D113: there is ONE write path, so the scheme is not a property of `send`.
  // The registration and the two job verbs go through the same `tagOf`, and a
  // session-paired phone signs all three.
  const session = signingSession();
  const h = await harness({
    session: session.session,
    keys: countingKeys(new SecretStore(new MemorySecureStore())),
  });
  const registered = await h.client.register({ token: 'not-a-real-token', platform: 'ios', prefs: PREFS });
  assert.equal(registered.ok, true);
  const launch = await h.client.sendJob(OPERATOR_SESSION,
    { verb: 'launch', text: 'fix the flaky test', record: launchRecord() });
  assert.equal(launch.ok, true);
  const cancel = await h.client.sendJob(OPERATOR_SESSION,
    { verb: 'cancel', text: 'Cancel run run-42.', record: actionRecord(T0) });
  assert.equal(cancel.ok, true);

  for (const id of [registered.id, launch.id, cancel.id]) {
    const written = h.valueAt(`${INBOX}/${id}`);
    assert.equal(typeof written.sig, 'string', id);
    assert.equal(written.sig.length, SIG_CHARS, id);
    assert.equal('mac' in written, false, id);
    assert.equal(validateMessage(written).ok, true, id);
  }
  assert.deepEqual(h.keys.asked(), [], 'no write asked for the pairing key');
});


// ---------------------------------------------------------------------------
// O12 on the read side: the phone checks the consumer with the key it pinned
// ---------------------------------------------------------------------------

test('a session-paired phone verifies the consumer\'s reply with the pinned key, and never reads the keychain', async () => {
  // J5c's second half: what the consumer writes back is checked with the public
  // key C1's pair response carried, not with the per-pairing MAC this phone no
  // longer has. The keychain is not asked for at all -- a phone paired the new
  // way stores no MAC key to read, which is the same absence the write side
  // shows.
  const h = await harness({
    session: signingSession().session,
    keys: countingKeys(new SecretStore(new MemorySecureStore())),
  });
  await h.db.write(`${OUTBOX}/r-1`, consumerSigned(
    { id: 'r-1', sender: UID, text: 'run 42 finished', at: T0 - 1_000 },
    'outbox',
  ));
  const report = await h.client.poll();
  assert.deepEqual(report.spoken, ['r-1']);
  assert.deepEqual(report.dropped, []);
  assert.deepEqual(h.store.writes(), [{ path: `${OUTBOX}/r-1/acked`, value: true }]);
  assert.deepEqual(h.keys.asked(), [], 'a signature-paired phone has no MAC key to read');
});

test('a session-paired phone drops a reply the pinned key does not vouch for, and blames the sig', async () => {
  // The consumer's tag is the only thing that admits a reply, and the scheme is
  // the wiring's, never the record's: a record that could name its own scheme
  // would let a forger pick the weaker one. So a MAC-tagged reply -- valid to
  // the schema, and unverifiable to THIS phone -- is dropped like any other
  // forgery, and the field named is `sig`, the tag this phone's scheme reads.
  const base = { id: 'r-1', sender: UID, text: 'run 42 finished', at: T0 - 1_000 };
  const cases = [
    ['a MAC-tagged reply, which this phone cannot check at all',
      () => signed(base, 'outbox')],
    ['a signature by another consumer',
      () => consumerSigned(base, 'outbox', OTHER_CONSUMER)],
    ['a signature over another direction\'s bytes',
      () => consumerSigned(base, 'inbox')],
    ['a signature the wire moved a field under',
      () => ({ ...consumerSigned(base, 'outbox'), text: 'run 43 finished' })],
  ];
  for (const [what, forge] of cases) {
    const h = await harness({ session: signingSession().session });
    await h.db.write(`${OUTBOX}/r-1`, forge());
    const report = await h.client.poll();
    assert.deepEqual(report.spoken, [], what);
    assert.deepEqual(report.dropped, [{ id: 'r-1', code: CLIENT_CODES.FORGED, field: 'sig' }], what);
    assert.deepEqual(h.store.writes(), [], what);
  }
});

test('a read for awaited answers verifies those alone, and still believes only a signed one', async () => {
  let verified = 0;
  const verifySignature = (...asked) => { verified += 1; return consumerVerify(...asked); };
  const h = await harness({ session: signingSession().session, verifySignature });
  const answer = (id, over = {}) => ({ id, sender: UID, text: 'done', at: T0 - 1_000, kind: 'answer', reply_to: 'm-1', ...over });
  for (let i = 0; i < 50; i += 1) await h.db.write(`${OUTBOX}/other-${i}`, consumerSigned(answer(`other-${i}`, { reply_to: 'm-9' }), 'outbox'));
  await h.db.write(`${OUTBOX}/r-a`, consumerSigned(answer('r-a', { sender: 'another' }), 'outbox'));
  await h.db.write(`${OUTBOX}/r-b`, { ...consumerSigned(answer('r-b'), 'outbox'), extra: 1 });
  await h.db.write(`${OUTBOX}/r-c`, consumerSigned({ id: 'r-c', sender: UID, text: 'done', at: T0 - 1_000 }, 'outbox'));
  const checks = async (options) => {
    verified = 0;
    return [(await h.client.poll(options)).answers.map(({ id }) => id), verified];
  };
  // The heartbeat is the one that is left.
  assert.deepEqual(await checks({ awaited: ['m-1'] }), [[], 1]);
  assert.deepEqual(await checks({ awaited: [] }), [[], 1]);
  await h.db.write(`${OUTBOX}/r-d`, consumerSigned(answer('r-d'), 'outbox', OTHER_CONSUMER));
  assert.deepEqual(await checks({ awaited: ['m-1'] }), [[], 2]);
  await h.db.write(`${OUTBOX}/r-1`, consumerSigned(answer('r-1'), 'outbox'));
  assert.deepEqual(await checks({ awaited: ['m-1'] }), [['r-1'], 3]);
  // A read of everything checks everything, as before.
  const [all, checked] = await checks();
  assert.equal(all.length, 51);
  assert.ok(checked > 50);
});

test('a heartbeat the pinned key does not vouch for leaves a session-paired phone unverified', async () => {
  // Presence is the other record the consumer writes, so it is the other one the
  // pinned key has to cover: an orchestrator that could announce itself without
  // the consumer's signature could announce itself as the agent the owner talks
  // to. A MAC-tagged heartbeat is the shape an old-way consumer writes, and this
  // phone cannot verify it -- offline, with no agents, not live.
  const unsigned = await harness({ session: signingSession().session, observe: false });
  await plantHeartbeat(unsigned, {}, { raw: signed({ at: T0 - 1_000, boot: 'boot-0001' }, 'heartbeat') });
  const unsignedReport = await unsigned.client.poll();
  assert.deepEqual(unsignedReport.presence, {
    state: STATE.OFFLINE,
    verified: false,
    reason: PRESENCE_REASON.UNSIGNED,
    agents: null,
    ageMs: null,
  });

  // ... and the consumer's OWN heartbeat is live: the drop above is about the
  // tag and nothing else.
  const right = await harness({ session: signingSession().session, observe: false });
  await plantHeartbeat(right, {}, { raw: consumerSigned({ at: T0 - 1_000, boot: 'boot-0001' }, 'heartbeat') });
  const rightReport = await right.client.poll();
  assert.equal(rightReport.presence.verified, true);
  assert.equal(rightReport.presence.state, STATE.LIVE);
});
