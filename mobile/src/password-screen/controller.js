// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the email and password screen does, over the identity store's own
// operations. It has the accounts controller's shape (`subscribe`/`state`).
//
// **One controller is one visit.** `close` ends it for good: it aborts the
// request in flight, and the store then holds no account for a late answer. The
// password leaves the state the moment it is sent, whatever comes back.

import { IDENTITY_CODES, PASSWORD_CODES } from '../identity/index.js';

export const STEPS = Object.freeze({
  SIGN_IN: 'sign-in',
  CREATE: 'create',
  RESET: 'reset',
  /** The address is not confirmed yet. */
  CONFIRM: 'confirm',
});

/** Firebase's own minimum. The project's policy may ask for more, and answers for itself. */
const MIN_PASSWORD = 6;

/** Enough to catch a slip; the identity project judges the address. */
const EMAIL_RE = /^[^\s@]+@[^\s@]+$/;

/** The sentences an action can end with. None carries an address. */
export const NOTICES = Object.freeze({
  BAD_EMAIL: 'Enter a full email address.',
  NO_PASSWORD: 'Enter your password.',
  WRONG_CREDENTIALS: 'That email and password don’t match. Try again or reset the password.',
  NOT_CREATED: 'The account couldn’t be created. If you already have one, sign in or reset the password.',
  TOO_SHORT: `Use at least ${MIN_PASSWORD} characters.`,
  TOO_WEAK: 'That password is too weak. Make it longer, with mixed letters, numbers and symbols.',
  RATE_LIMITED: 'Too many tries. Wait a few minutes and try again.',
  OFFLINE: 'Couldn’t reach the sign-in service. Check your connection and try again.',
  SIGN_IN_AGAIN: 'That sign-in has ended. Sign in again.',
  DUPLICATE: 'That account is already on this phone.',
  OTHER_ACCOUNT: 'That’s a different account. Nothing changed.',
  NOT_SAVED: 'The account couldn’t be saved. Unlock the phone and try again.',
  FAILED: 'That didn’t work. Try again.',
  RESET_SENT: 'If that address has an account, a reset mail is on its way.',
  MAIL_SENT: 'Mail sent. Check spam if it doesn’t arrive.',
  NOT_CONFIRMED: 'Not confirmed yet. Open the link in the mail first.',
});

/** The sentence of each refusal; a code not here reads as `FAILED`. */
const NOTICE_OF = Object.freeze({
  [PASSWORD_CODES.BAD_EMAIL]: NOTICES.BAD_EMAIL,
  [PASSWORD_CODES.WRONG_CREDENTIALS]: NOTICES.WRONG_CREDENTIALS,
  [PASSWORD_CODES.NOT_CREATED]: NOTICES.NOT_CREATED,
  [PASSWORD_CODES.TOO_SHORT]: NOTICES.TOO_SHORT,
  [PASSWORD_CODES.TOO_WEAK]: NOTICES.TOO_WEAK,
  [PASSWORD_CODES.RATE_LIMITED]: NOTICES.RATE_LIMITED,
  [PASSWORD_CODES.NETWORK]: NOTICES.OFFLINE,
  [PASSWORD_CODES.TIMEOUT]: NOTICES.OFFLINE,
  [PASSWORD_CODES.SIGN_IN_AGAIN]: NOTICES.SIGN_IN_AGAIN,
  [IDENTITY_CODES.DUPLICATE_IDENTITY]: NOTICES.DUPLICATE,
  [IDENTITY_CODES.IDENTITY_CHANGED]: NOTICES.OTHER_ACCOUNT,
  [IDENTITY_CODES.STORE_FAILED]: NOTICES.NOT_SAVED,
  [IDENTITY_CODES.UNREADABLE_RECORDS]: NOTICES.NOT_SAVED,
});

/**
 * Build the controller for one visit to the screen.
 *
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {{id: string, email: string}} [options.again] the identity to sign in
 *   again, from the store's list. Its address is fixed and no account is created.
 * @param {Function} options.onDone called once, when the visit is over: with the
 *   identity now held, or with null when the person left. The caller must
 *   `close` the controller when the screen unmounts.
 */
export function createPasswordSignIn({ identities, again, onDone }) {
  for (const method of ['signInWithPassword', 'resetPassword']) {
    if (typeof identities?.[method] !== 'function') throw new TypeError(`createPasswordSignIn: the identity store must provide ${method}`);
  }
  if (again !== undefined && (typeof again?.id !== 'string' || typeof again.email !== 'string')) {
    throw new TypeError('createPasswordSignIn: `again` is an identity with an id and an email');
  }
  if (typeof onDone !== 'function') throw new TypeError('createPasswordSignIn needs onDone');

  let snapshot = Object.freeze({
    step: STEPS.SIGN_IN,
    again: again !== undefined,
    email: again?.email ?? '',
    password: '',
    busy: false,
    notice: null,
  });
  const listeners = new Set();
  const visit = new AbortController();
  const { signal } = visit;
  let over = false;
  /** The store's handle on an account whose address is unconfirmed. */
  let unconfirmed = null;

  function publish(change) {
    snapshot = Object.freeze({ ...snapshot, ...change });
    for (const listener of [...listeners]) listener();
  }

  function finish(identity) {
    if (over) return;
    over = true;
    visit.abort();
    unconfirmed = null;
    publish({ email: '', password: '', busy: false, notice: null });
    onDone(identity);
  }

  /** Ask the store one thing at a time. Null when the visit ended before the answer. */
  async function ask(open) {
    publish({ busy: true, notice: null, password: '' });
    let answer;
    try {
      answer = await open();
    } catch {
      // Not carried: what was thrown may quote the request.
      answer = { ok: false, code: PASSWORD_CODES.FAILED };
    }
    if (over) return null;
    const ended = answer.code === PASSWORD_CODES.SIGN_IN_AGAIN;
    if (ended) unconfirmed = null;
    publish({
      busy: false,
      notice: answer.ok ? null : NOTICE_OF[answer.code] ?? NOTICES.FAILED,
      ...(ended ? { step: STEPS.SIGN_IN } : {}),
    });
    return answer;
  }

  async function sendMail() {
    const sent = await ask(() => unconfirmed.sendMail({ signal }));
    if (sent?.ok) publish({ notice: NOTICES.MAIL_SENT });
  }

  async function open({ email, password, create }) {
    const answer = await ask(() => identities.signInWithPassword({ email, password, create, again: again?.id, signal }));
    if (!answer?.ok) return;
    if (answer.identity !== null) {
      finish(answer.identity);
      return;
    }
    unconfirmed = answer.unconfirmed;
    publish({ step: STEPS.CONFIRM });
    if (create) await sendMail();
  }

  async function reset(email) {
    const sent = await ask(() => identities.resetPassword({ email, signal }));
    if (sent?.ok) publish({ step: STEPS.SIGN_IN, notice: NOTICES.RESET_SENT });
  }

  const idle = () => !over && !snapshot.busy;

  return Object.freeze({
    state: () => snapshot,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setEmail(email) {
      if (idle() && again === undefined) publish({ email });
    },
    setPassword(password) {
      if (idle()) publish({ password });
    },
    /** Open the sign-in, the new account or the reset form. */
    go(step) {
      if (!idle() || step === STEPS.CONFIRM || (step === STEPS.CREATE && again !== undefined)) return;
      unconfirmed = null;
      publish({ step, password: '', notice: null });
    },
    /** Send the form on screen. */
    async submit() {
      const { step, password } = snapshot;
      if (!idle() || step === STEPS.CONFIRM) return;
      const email = snapshot.email.trim();
      const create = step === STEPS.CREATE;
      let wrong = null;
      if (!EMAIL_RE.test(email)) wrong = NOTICES.BAD_EMAIL;
      else if (step !== STEPS.RESET && password === '') wrong = NOTICES.NO_PASSWORD;
      else if (create && password.length < MIN_PASSWORD) wrong = NOTICES.TOO_SHORT;
      if (wrong !== null) {
        publish({ notice: wrong });
        return;
      }
      await (step === STEPS.RESET ? reset(email) : open({ email, password, create }));
    },
    /** Mail the confirmation link again. */
    async resend() {
      if (idle() && unconfirmed !== null) await sendMail();
    },
    /** "I've confirmed it": ask, and hold the account if so. */
    async recheck() {
      if (!idle() || unconfirmed === null) return;
      const answer = await ask(() => unconfirmed.recheck({ signal }));
      if (!answer?.ok) return;
      if (answer.identity !== null) {
        finish(answer.identity);
        return;
      }
      unconfirmed = answer.unconfirmed;
      publish({ notice: NOTICES.NOT_CONFIRMED });
    },
    /** End the visit: the back control and the unmount. A second call does nothing. */
    close: () => finish(null),
  });
}
