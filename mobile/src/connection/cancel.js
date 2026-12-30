// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Cancelling a run from the phone: a signed message to the computer that runs
// `fugaro mailbox`, and that computer's signed answer.
//
// **Nothing here says that a run was cancelled but the answer**, verified with the
// project's key by the mailbox client. What was sent is kept in memory only, by
// run, so a person who leaves the page and comes back still finds the answer; a
// restart of the app forgets it.

import { claimsOf } from '../identity/providers.js';
import { GATE_CODES, STORE_CODES, createMailboxClient, evaluateGate, isDatabaseKey } from '../mailbox/index.js';
import { encodeBase64url } from '../pairing/base64url.js';
import { maySend } from '../../../shared/command/index.js';
import { actionAnswerCode } from '../../../shared/mailbox-answers/index.js';
import { DEFAULT_INTERVAL_MS } from '../../../shared/presence/index.js';
import { createProjectStore } from './connection.js';

/** Where a cancel is. */
export const CANCEL = Object.freeze({
  SENDING: 'sending',
  /** It did not leave the phone: nothing was asked. */
  FAILED: 'failed',
  /** The sending was not answered, or was denied as one that had arrived is: it may have arrived. */
  UNKNOWN: 'unknown',
  /** The project has it, and no computer has answered yet. */
  WAITING: 'waiting',
  /** Answered: `code` is one of `ACTION_ANSWERS`, or null for a sentence this build does not know. */
  ANSWERED: 'answered',
  /** No answer came while the confirmation was good. */
  UNCONFIRMED: 'unconfirmed',
});

/** Whether a computer listens for this phone. */
export const COMPUTER = Object.freeze({
  CHECKING: 'checking',
  LISTENING: 'listening',
  NONE: 'none',
  /** The phone's clock is off by so much that no computer would take its message. */
  CLOCK: 'clock',
});

/** How long a confirmation is good for: `internal/mailbox`'s `ConfirmWindowMs`. */
export const CONFIRMED_FOR_MS = 6 * 60 * 60 * 1_000;

/** The phases in which an answer is awaited. */
const AWAITED = Object.freeze([CANCEL.WAITING, CANCEL.UNKNOWN]);

/**
 * How often the mailbox is read, and how often while an answer is awaited.
 *
 * shortcut: the whole outbox is fetched each time, though only an awaited answer
 * is verified, until a phone gets more there than the answers to its cancels.
 */
const POLL_MS = 15_000;
const AWAITED_POLL_MS = 5_000;
const POLL_MAX_MS = 60_000;

const randomId = () => encodeBase64url(globalThis.crypto.getRandomValues(new Uint8Array(16)));

/** The client speaks what it reads, and marks as read only what was spoken: nothing is, here. */
const SILENT = Object.freeze({ speak: async () => Object.freeze({ ok: false, code: 'silent' }) });
/** A paired phone signs with its session, so the client never asks for a stored key. */
const NO_KEYS = Object.freeze({ use: async () => Object.freeze({ ok: false, code: 'absent' }) });

/**
 * @param {object} options
 * @param {object} options.projects `createPairedProjects`' `access` and `signer`
 * @param {object} options.ed25519 the Ed25519 primitive
 * @param {Function} options.fetch the platform's `fetch`
 * @param {object} options.AppState react-native's
 * @param {Function} [options.newId] a message's id
 * @param {Function} [options.now] the clock
 * @param {Function} [options.setTimer] `setTimeout`
 * @param {Function} [options.clearTimer] `clearTimeout`
 */
export function createRunCancels({ projects, ed25519, fetch, AppState, newId = randomId, now = Date.now, setTimer = setTimeout, clearTimer = clearTimeout }) {
  /** Each project's mailbox, by project id: its client, the session it signs with, and whether it is `over`. */
  const boxes = new Map();
  /** What was sent, by project id and then by run id. */
  const sent = new Map();
  const listeners = new Set();
  let version = 0;
  /** The project whose mailbox is read now, and its timer. */
  let watched = null;

  function publish() {
    version += 1;
    for (const listener of [...listeners]) listener();
  }

  const sentOf = (projectId) => sent.get(projectId) ?? new Map();

  function set(projectId, run, one) {
    sent.set(projectId, new Map(sentOf(projectId)).set(run, Object.freeze(one)));
    publish();
  }

  function drop(projectId) {
    const box = boxes.get(projectId);
    if (box !== undefined) box.over = true;
    boxes.delete(projectId);
    sent.delete(projectId);
  }

  /** The project's mailbox, built again when the phone was paired again, or null when the phone has none. */
  async function boxOf(projectId) {
    const held = await projects.access(projectId);
    const signer = projects.signer(projectId);
    const uid = held.ok ? claimsOf(held.idToken)?.sub : undefined;
    if (!signer?.consumerKey || !isDatabaseKey(uid)) return null;
    const kept = boxes.get(projectId);
    if (kept?.session === signer.session) return kept;
    // An answer to the pairing before this one can't be read any more.
    if (kept !== undefined) {
      kept.over = true;
      for (const [run, one] of sentOf(projectId)) if (one.phase === CANCEL.SENDING || AWAITED.includes(one.phase)) set(projectId, run, { ...one, phase: CANCEL.UNCONFIRMED, id: null });
    }
    const box = { session: signer.session, computer: COMPUTER.CHECKING, over: false };
    const access = async (options) => {
      const answer = await projects.access(projectId, options);
      return box.over ? { ok: false } : answer;
    };
    box.client = createMailboxClient({
      account: { id: projectId, firebaseProjectId: projectId, authUid: uid, fugaroProject: projectId },
      keys: NO_KEYS,
      store: createProjectStore({ access, fetch }),
      // The client's reads say whether there is a connection, by failing.
      connection: { isOnline: () => true },
      session: signer.session,
      consumerKey: signer.consumerKey,
      verifySignature: (signature, message, key) => ed25519.verify(signature, message, key, { zip215: false }),
      speaker: SILENT,
      now,
      newId,
      secrets: [],
      heartbeatIntervalMs: DEFAULT_INTERVAL_MS,
    });
    boxes.set(projectId, box);
    return box;
  }

  function computerOf(presence) {
    const gate = evaluateGate({ online: true, presence });
    if (gate.ok) return COMPUTER.LISTENING;
    return gate.code === GATE_CODES.CONSUMER_CLOCK_DIFFERS ? COMPUTER.CLOCK : COMPUTER.NONE;
  }

  /** Whether a cancel that is not answered was confirmed too long ago to be sent, or to be waited for. */
  const isLate = ({ phase, action }) => (phase === CANCEL.FAILED || AWAITED.includes(phase)) && now() - action.confirmation.at > CONFIRMED_FOR_MS;

  /** The messages an answer may still come to. */
  const awaitedIds = (projectId) => [...sentOf(projectId).values()].filter(({ id, phase }) => id !== null && phase !== CANCEL.ANSWERED).map(({ id }) => id);

  /** Take the answers that were read, and end what is too old to be answered. */
  function settle(projectId, answers) {
    for (const [run, one] of sentOf(projectId)) {
      if (one.phase === CANCEL.ANSWERED) continue;
      const answer = answers.find(({ reply_to: to }) => to === one.id);
      if (answer !== undefined) set(projectId, run, { ...one, phase: CANCEL.ANSWERED, code: actionAnswerCode(answer, one.id) });
      else if (isLate(one)) set(projectId, run, { ...one, phase: CANCEL.UNCONFIRMED });
    }
  }

  async function poll(mine) {
    clearTimer(mine.timer);
    if (mine.busy) return;
    mine.busy = true;
    let read = { ok: false };
    try {
      const box = await boxOf(mine.projectId);
      const answer = await box?.client.poll({ awaited: awaitedIds(mine.projectId) });
      if (answer?.ok && !box.over) read = answer;
    } catch {
      // Not carried: it may quote the token.
    }
    mine.busy = false;
    settle(mine.projectId, read.ok ? read.answers : []);
    // Unread is not listening: a cancel sent now might meet no computer.
    listens(mine.projectId, read.ok ? computerOf(read.presence) : COMPUTER.CHECKING);
    if (watched !== mine || !mine.front) return;
    const awaited = [...sentOf(mine.projectId).values()].some(({ phase }) => AWAITED.includes(phase));
    if (read.ok) mine.delay = awaited ? AWAITED_POLL_MS : POLL_MS;
    else mine.delay = Math.min(mine.delay * 2, POLL_MAX_MS);
    mine.timer = setTimer(() => poll(mine), mine.delay);
  }

  function listens(projectId, computer) {
    const box = boxes.get(projectId);
    if (box === undefined || box.computer === computer) return;
    box.computer = computer;
    publish();
  }

  /** What was known of the computer before is old by now. */
  function begin(mine) {
    listens(mine.projectId, COMPUTER.CHECKING);
    mine.delay = AWAITED_POLL_MS;
    poll(mine);
  }

  function unwatch() {
    if (watched === null) return;
    clearTimer(watched.timer);
    watched.listening.remove();
    watched = null;
  }

  /** Send, or send again, what `run` was asked. The client writes the same record for the same action. */
  async function send(projectId, run, one) {
    set(projectId, run, { ...one, phase: CANCEL.SENDING });
    let answer;
    try {
      const box = await boxOf(projectId);
      // Dropped, or paired again, while the project was asked for a token.
      if (sentOf(projectId).get(run)?.phase !== CANCEL.SENDING) return;
      answer = box === null
        ? { ok: false }
        : await box.client.sendJob(box.session, { verb: 'cancel', text: `Cancel run ${run}.`, record: one.action });
    } catch {
      answer = { ok: false };
    }
    const mine = sentOf(projectId).get(run);
    if (mine?.action !== one.action || mine.phase !== CANCEL.SENDING) return;
    const id = answer.id ?? one.id;
    // Once one sending may have arrived, a later one that was refused does not say that none did.
    const maybe = one.maybe || answer.code === STORE_CODES.UNKNOWN;
    let phase = maybe ? CANCEL.UNKNOWN : CANCEL.FAILED;
    if (answer.ok) phase = CANCEL.WAITING;
    set(projectId, run, { ...mine, id, maybe, phase });
    // Its answer is looked for soon, and not at the next slow read.
    if (watched?.projectId === projectId && watched.front) poll(watched);
  }

  return Object.freeze({
    /** Read `projectId`'s mailbox while the app is in front. Answers the function that stops it. */
    watch(projectId) {
      unwatch();
      const mine = { projectId, front: AppState.currentState !== 'background', busy: false };
      mine.listening = AppState.addEventListener('change', (state) => {
        mine.front = state === 'active';
        clearTimer(mine.timer);
        if (mine.front) begin(mine);
      });
      watched = mine;
      if (mine.front) begin(mine);
      return () => {
        if (watched === mine) unwatch();
      };
    },
    /** What a run's page needs: whether this phone `may` cancel and `canSign`, the `computer`, and what was `sent` for `run`, or null. */
    state(projectId, run) {
      const signer = projects.signer(projectId);
      const box = boxes.get(projectId);
      return {
        may: signer === null || maySend(signer.session, 'cancel'),
        canSign: signer === null || signer.consumerKey !== null,
        computer: box !== undefined && box.session === signer?.session ? box.computer : COMPUTER.CHECKING,
        sent: sentOf(projectId).get(run) ?? null,
      };
    },
    /** A person confirmed: `ids`, `confirmIds`' answer, belong to that one question, so a second tap on it asks nothing more. */
    confirm(projectId, run, ids) {
      const one = sentOf(projectId).get(run);
      if (one?.action.id === ids.action || one?.phase === CANCEL.SENDING || AWAITED.includes(one?.phase)) return undefined;
      const action = Object.freeze({ id: ids.action, verb: 'cancel', target: Object.freeze({ run }), confirmation: Object.freeze({ id: ids.confirmation, at: now() }) });
      return send(projectId, run, { action, id: null, maybe: false, code: null });
    },
    /** Send again what failed, or may have. One confirmed too long ago is to be asked about afresh. */
    retry(projectId, run) {
      const one = sentOf(projectId).get(run);
      if (![CANCEL.FAILED, CANCEL.UNKNOWN].includes(one?.phase)) return undefined;
      return isLate(one) ? set(projectId, run, { ...one, phase: CANCEL.UNCONFIRMED }) : send(projectId, run, one);
    },
    /** Forget a project that is leaving the phone, or them all. */
    drop(projectId) {
      drop(projectId);
      publish();
    },
    dropAll() {
      for (const projectId of new Set([...boxes.keys(), ...sent.keys()])) drop(projectId);
      publish();
    },
    /** What `useSyncExternalStore` compares: another number after every change. */
    version: () => version,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  });
}

/** The ids of one question to the person, made as it is asked. */
export const confirmIds = () => Object.freeze({ action: randomId(), confirmation: randomId() });
