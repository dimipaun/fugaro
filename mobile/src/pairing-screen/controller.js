// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the pairing screens do: from an opened link or a scanned code to a paired
// project, with the sign-in and the accounts screen on the way. It has the
// accounts controller's shape (`subscribe`/`state`).
//
// **Opening a link sends nothing.** Anybody can send one, so the invited address
// and the project's host are shown first, and the project is asked only after a
// tap. **The link's text stays in `current`**, because it holds the invitation's
// nonce: the state, the errors and the phone's stores never carry it. It outlives
// a sign-in, and is dropped once used, cancelled or replaced.

import { PAIR_CODES, isInviteUrl, lookupInvite, pairProject, readInvite, screenFor } from '../pairing/index.js';
import { createPasswordSignIn } from '../password-screen/index.js';

export const STEPS = Object.freeze({
  HOME: 'home',
  SCAN: 'scan',
  /** The person refused the camera. */
  CAMERA_OFF: 'camera-off',
  /** The camera may be used and did not start: the phone may have none. */
  CAMERA_FAILED: 'camera-failed',
  /** Who the invitation is for and which host it names. Nothing was sent. */
  OFFER: 'offer',
  /** The invited account is not signed in on this phone. */
  ACCOUNT: 'account',
  CHECKING: 'checking',
  ACCEPT: 'accept',
  PAIRING: 'pairing',
  REFUSED: 'refused',
  PAIRED: 'paired',
});

/** What a refusal's screen offers besides leaving. */
export const ACTIONS = Object.freeze({ RETRY: 'retry', SIGN_IN_AGAIN: 'sign-in-again', ADD: 'add' });

/** A code not here is final, and the invitation is dropped with it. */
const ACTION_OF = Object.freeze({
  [PAIR_CODES.NETWORK]: ACTIONS.RETRY,
  [PAIR_CODES.IDENTITY_UNAVAILABLE]: ACTIONS.RETRY,
  [PAIR_CODES.HELD_UNREADABLE]: ACTIONS.RETRY,
  [PAIR_CODES.ASSERTION_ABSENT]: ACTIONS.RETRY,
  [PAIR_CODES.BAD_RESPONSE]: ACTIONS.RETRY,
  [PAIR_CODES.UNKNOWN_CODE]: ACTIONS.RETRY,
  [PAIR_CODES.NOT_A_MEMBER]: ACTIONS.RETRY,
  [PAIR_CODES.MOBILE_DISABLED]: ACTIONS.RETRY,
  [PAIR_CODES.SIGN_IN_AGAIN]: ACTIONS.SIGN_IN_AGAIN,
  [PAIR_CODES.AUTH_TOO_OLD]: ACTIONS.SIGN_IN_AGAIN,
  [PAIR_CODES.PROVIDER_NOT_ACCEPTED]: ACTIONS.ADD,
  [PAIR_CODES.INVITE_WRONG_ACCOUNT]: ACTIONS.ADD,
});

const HOME = Object.freeze({ step: STEPS.HOME, invite: null, held: Object.freeze([]), found: null, refusal: null, paired: null, sent: false, notice: null });

/** Controls, and the marks that turn or hide text or draw nothing: an address is shown without them. */
const UNSEEN_RE = /[\u0000-\u001f\u007f-\u009f\u00ad\u034f\u061c\u115f\u1160\u17b4\u17b5\u180b-\u180f\u200b-\u200f\u2028-\u202e\u2060-\u206f\u2800\u3164\ufe00-\ufe0f\ufeff\uffa0\u{e0000}-\u{e0fff}]/gu;

const shownAddress = (email) => email.replace(UNSEEN_RE, '').slice(0, 254);

/** Whether a whole page is open, rather than the first screen's own part. */
export function isPageOpen({ step, visit, accounts }) {
  return step !== STEPS.HOME || visit !== null || accounts;
}

/**
 * Build the controller.
 *
 * @param {object} options
 * @param {object} options.ports `pairProject`'s own: `identities`, `assertionFor`,
 *   `deviceKey`, `projectStore`, `ed25519` and `fetch`
 * @param {object} options.projects `createPairedProjects`'s answer
 * @param {object} [options.scanner] the camera: `ask()` resolves to whether it may
 *   be used, `openSettings()` opens the system's settings, and `View` is the
 *   component that reads a code. Absent, no scan is offered.
 * @param {Function} [options.onProjects] called when a pairing is over, with the
 *   id of the project it paired or with null
 */
export function createPairing({ ports, projects, scanner = null, onProjects = () => {} }) {
  const { identities } = ports;
  let snapshot = Object.freeze({ ...HOME, visit: null, accounts: false });
  const listeners = new Set();
  /** The invitation in hand: its text, nonce included. */
  let current = null;
  /** The request a refusal's screen tries again. */
  let attempt = null;
  /** A pair request may have used the invitation, and no answer to it could be read. */
  let unanswered = false;
  /** An invitation that came while another was pairing. */
  let waiting = null;
  /** Moves on with every invitation and every cancel; an answer to an older one is ignored. */
  let turn = 0;
  /** Ends what the invitation in hand is still preparing. */
  let request = new AbortController();

  function publish(change) {
    snapshot = Object.freeze({ ...snapshot, ...change });
    for (const listener of [...listeners]) listener();
  }

  /** Go to a step of the same invitation. */
  const go = (step, change = {}) => publish({ step, refusal: null, notice: null, held: HOME.held, sent: false, ...change });

  function drop() {
    turn += 1;
    request.abort();
    request = new AbortController();
    current = null;
    attempt = null;
    unanswered = false;
  }

  function begin(text, notice = null) {
    drop();
    snapshot.visit?.close();
    const read = readInvite(text);
    if (!read.ok) {
      publish({ ...HOME, step: STEPS.REFUSED, refusal: refusalOf(read), notice });
      return;
    }
    const { email, endpoint } = read.payload;
    current = text;
    // The QR's own flow has no lookup: the scan is the admin beside the phone.
    attempt = isInviteUrl(text) ? check : accept;
    publish({
      ...HOME,
      step: STEPS.OFFER,
      invite: Object.freeze({ email, host: endpoint.slice('https://'.length).split('/')[0], pairsAtOnce: attempt === accept }),
      notice,
    });
  }

  const refusalOf = (answer, action = null) => Object.freeze({ ...screenFor(answer.code, answer), action, identityId: answer.identityId ?? null });

  /** Run one of the two flows. What it throws is not carried: it may quote a token. */
  async function run(flow, options) {
    try {
      return await flow({ text: current, ...ports, signal: request.signal, ...options });
    } catch {
      return { ok: false, code: PAIR_CODES.UNKNOWN_CODE };
    }
  }

  async function refuse(answer) {
    const mine = turn;
    if (answer.code === PAIR_CODES.NO_IDENTITY || answer.code === PAIR_CODES.RELAY_IDENTITY) {
      const listed = await identities.list();
      if (mine !== turn) return;
      const held = listed.ok ? listed.identities.filter(({ relay, email }) => !relay && email !== null).map(({ email }) => shownAddress(email)) : [];
      go(STEPS.ACCOUNT, { held: Object.freeze([...new Set(held)]), refusal: answer.code === PAIR_CODES.RELAY_IDENTITY ? refusalOf(answer) : null });
      return;
    }
    const action = ACTION_OF[answer.code] ?? null;
    const code = answer.code === PAIR_CODES.INVITE_USED && unanswered ? 'invite_used_here' : answer.code;
    if (action === null) drop();
    go(STEPS.REFUSED, { refusal: refusalOf({ ...answer, code }, action) });
  }

  /** Ask the project what the invitation is for. */
  async function check() {
    const mine = turn;
    attempt = check;
    go(STEPS.CHECKING);
    const answer = await run(lookupInvite);
    if (mine !== turn) return;
    if (!answer.ok) {
      await refuse(answer);
      return;
    }
    const { projectId, role, expiresAt } = answer;
    go(STEPS.ACCEPT, { found: Object.freeze({ projectId, role, expiresAt }) });
  }

  /** How a pairing ended, for the invitation that was opened meanwhile. */
  function pairedOrNot(answer, saved) {
    if (!answer.ok) return `The invitation before this one wasn’t paired: ${screenFor(answer.code).title}.`;
    return `${answer.entry.project_id} is paired${saved ? '' : ', but the phone couldn’t save it'}.`;
  }

  async function accept() {
    const mine = turn;
    attempt = accept;
    go(STEPS.PAIRING);
    const { priorDeviceIdToken, end } = await projects.begin(readInvite(current).payload.endpoint, request.signal);
    let answer;
    let saved;
    try {
      if (mine !== turn) return;
      answer = await run(pairProject, {
        heldEndpoint: projects.endpointOf,
        hasRoom: projects.hasRoom,
        onSaving: projects.name,
        priorDeviceIdToken,
        onSend: () => publish({ sent: true }),
      });
      if (mine !== turn) return;
      saved = answer.ok && (await projects.keep(answer));
    } finally {
      end();
    }
    if (saved === null) answer = Object.freeze({ ok: false, code: PAIR_CODES.SIGNED_OUT_MEANWHILE });
    onProjects(answer.ok ? answer.entry.project_id : null);
    const next = waiting;
    waiting = null;
    if (next !== null) {
      begin(next, pairedOrNot(answer, saved));
      return;
    }
    if (!answer.ok) {
      if (answer.field === 'pair' || answer.code === PAIR_CODES.BAD_RESPONSE || answer.code === PAIR_CODES.UNKNOWN_CODE) unanswered = true;
      await refuse(answer);
      return;
    }
    drop();
    publish({ ...HOME, step: STEPS.PAIRED, paired: Object.freeze({ projectId: answer.entry.project_id, saved }) });
  }

  /**
   * Open a sign-in, and resolve to the identity now held or to null when the
   * person left. `again` is the identity to sign in to once more.
   *
   * Email and password is the only sign-in today. The provider sheets (S5) are
   * offered here, beside it.
   */
  function signIn(again) {
    snapshot.visit?.close();
    return new Promise((resolve) => {
      const visit = createPasswordSignIn({
        identities,
        again,
        onDone: (identity) => {
          publish({ visit: null });
          resolve(identity);
        },
      });
      publish({ visit });
    });
  }

  async function signInAgain(id) {
    const mine = turn;
    const listed = await identities.list();
    if (mine !== turn) return null;
    if (!listed.ok) return { ok: false, code: PAIR_CODES.IDENTITY_UNAVAILABLE };
    const identity = listed.identities.find((one) => one.id === id);
    if (identity === undefined) return { ok: false, code: PAIR_CODES.NO_IDENTITY };
    return signIn({ id, email: identity.email });
  }

  /** Go on with the invitation once `opened` ended in an account. */
  async function resume(opened) {
    const mine = turn;
    const identity = await opened;
    if (mine !== turn || identity === null) return;
    await (identity.ok === false ? refuse(identity) : attempt());
  }

  async function scan() {
    if (scanner === null) return;
    const mine = (turn += 1);
    let allowed = false;
    try {
      allowed = await scanner.ask();
    } catch {
      // Shown as a camera that is off, which is what the person can act on.
    }
    if (mine === turn) publish({ ...HOME, step: allowed ? STEPS.SCAN : STEPS.CAMERA_OFF });
  }

  function cancel() {
    // A pair request that went out may already have paired the phone.
    if (snapshot.sent) return;
    drop();
    publish(HOME);
  }

  return Object.freeze({
    state: () => snapshot,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    /** An invitation link was opened. The same link again changes nothing while it is in hand. */
    open(text) {
      if (text === current && snapshot.step !== STEPS.REFUSED) return;
      if (snapshot.sent) waiting = text;
      else begin(text);
    },
    canScan: scanner !== null,
    scan,
    scanned(text) {
      if (snapshot.step === STEPS.SCAN) begin(text);
    },
    cameraFailed() {
      if (snapshot.step === STEPS.SCAN) go(STEPS.CAMERA_FAILED);
    },
    openSettings: () => scanner.openSettings(),
    /** Ask the project about the invitation on screen. */
    async proceed() {
      if (snapshot.step === STEPS.OFFER) await attempt();
    },
    async accept() {
      if (snapshot.step === STEPS.ACCEPT) await accept();
    },
    /** Add the invited account, then go on. */
    async addAccount() {
      if (snapshot.step === STEPS.ACCOUNT) await resume(signIn());
    },
    /** Do what the refusal on screen offers. */
    async act() {
      if (snapshot.step !== STEPS.REFUSED) return;
      const { action, identityId } = snapshot.refusal;
      if (action === ACTIONS.RETRY) await attempt();
      if (action === ACTIONS.SIGN_IN_AGAIN) await resume(signInAgain(identityId));
      if (action === ACTIONS.ADD) await resume(signIn());
    },
    signIn,
    signInAgain,
    openAccounts: () => publish({ accounts: true }),
    /** The page is gone from the display: nothing it was preparing may still leave the phone. */
    leave() {
      snapshot.visit?.close();
      cancel();
    },
    /** Leave the screen on top: the back controls, Cancel and Done. */
    back() {
      if (snapshot.visit !== null) snapshot.visit.close();
      else if (snapshot.step !== STEPS.HOME) cancel();
      else publish({ accounts: false });
    },
  });
}
