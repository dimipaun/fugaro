// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the accounts screen does: the identity store's own operations, M3's
// `signOutEverywhere`, and the state a screen is drawn from. It has the demo
// controller's shape (`subscribe`/`state`), so the entry wires both the same way.
//
// **What a sign-out can honestly claim.** `signOutEverywhere` clears the phone
// whatever a project answers, so a project that was offline can never be asked
// again: its token is gone. Pressing the control a second time then answers
// `ok` for that session, because it is already over *here*. So a project that
// did not confirm is kept by name for as long as the app runs, and nothing says
// "signed out" while one is.

import { SECURE_STORE_CODES } from '../accounts/index.js';
import { IDENTITY_CODES, PROVIDERS, PROVIDER_CODES } from '../identity/index.js';
import { signOutEverywhere } from '../session/index.js';

/** What a row says about its account. */
export const ACCOUNT_STATES = Object.freeze({
  OK: 'ok',
  SIGN_IN_AGAIN: 'sign-in-again',
  CANNOT_PAIR: 'cannot-pair',
});

/** The sentences an action can end with. None carries an address or an id. */
export const NOTICES = Object.freeze({
  SIGN_IN_FAILED: 'The sign-in didn’t finish. Try again.',
  REMOVE_FAILED: 'The account couldn’t be removed. Unlock the phone and try again.',
  PROJECTS_UNREADABLE: 'The project list couldn’t be read, so nothing was signed out. Unlock the phone and try again.',
  SIGN_OUT_INCOMPLETE: 'The sign-out didn’t finish. Unlock the phone and try again.',
  SIGNED_OUT: 'This phone is signed out everywhere.',
});

/**
 * Firebase's reasons that mean the stored session is over. Any other refusal (a
 * quota, an outage) says nothing about it, and a new sign-in would not help.
 */
const LAPSED_REASONS = Object.freeze(['TOKEN_EXPIRED', 'INVALID_REFRESH_TOKEN', 'USER_NOT_FOUND', 'USER_DISABLED']);

function isLapsed(answer) {
  if (answer.ok) return false;
  if (answer.code === IDENTITY_CODES.SESSION_ABSENT || answer.code === SECURE_STORE_CODES.UNREADABLE) return true;
  return answer.code === PROVIDER_CODES.SIGN_IN_REFUSED && LAPSED_REASONS.includes(answer.reason);
}

function titleOf(identity) {
  if (identity.relay) return 'Hidden Apple address';
  return identity.email ?? 'No email address';
}

/**
 * Build the controller.
 *
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {Function} options.projects every project this phone has paired, as an
 *   array (or a promise of one). Each is `signOutEverywhere`'s own entry -- a
 *   live `session`, or `{ endpoint, refreshToken, sign }` -- with `identity`,
 *   `name` and `project_id` from the paired list. It must include a project
 *   whose identity was removed, or a sign-out would miss it.
 * @param {Function} options.fetch the platform's `fetch`
 * @param {Function} options.onAdd opens the sign-in for a new account
 * @param {Function} options.onSignInAgain opens it for one identity id. Both
 *   settle when the sign-in is over; `{ ok: false }` or a throw is a failure.
 */
export function createAccounts({ identities, projects, fetch, onAdd, onSignInAgain }) {
  for (const method of ['list', 'idToken', 'remove']) {
    if (typeof identities?.[method] !== 'function') throw new TypeError(`createAccounts: the identity store must provide ${method}`);
  }
  for (const [name, port] of [['projects', projects], ['fetch', fetch], ['onAdd', onAdd], ['onSignInAgain', onSignInAgain]]) {
    if (typeof port !== 'function') throw new TypeError(`createAccounts needs ${name}`);
  }

  let snapshot = Object.freeze({
    status: 'loading',
    rows: Object.freeze([]),
    confirming: null,
    signingOut: false,
    notice: null,
    unconfirmed: Object.freeze([]),
  });
  const listeners = new Set();
  /** The sign-ins that are open: an identity's id, or `null` for a new account. */
  const signingIn = new Set();
  /** The newest `refresh`; an older one still in flight publishes nothing. */
  let reading = 0;

  function publish(change) {
    snapshot = Object.freeze({ ...snapshot, ...change });
    for (const listener of [...listeners]) listener();
  }

  function setRow(id, change) {
    publish({ rows: Object.freeze(snapshot.rows.map((row) => (row.id === id ? Object.freeze({ ...row, ...change }) : row))) });
  }

  /** The paired projects, or null when they cannot be read. */
  async function readProjects() {
    try {
      const read = await projects();
      return Array.isArray(read) ? read : null;
    } catch {
      // The caller shows this as "not known"; what was thrown may name a project.
      return null;
    }
  }

  /** Read the accounts again, then ask each usable one whether its session still works. */
  async function refresh() {
    const mine = (reading += 1);
    const [listed, paired] = await Promise.all([identities.list(), readProjects()]);
    if (mine !== reading) return;
    if (!listed.ok) {
      publish({ status: 'unreadable', rows: Object.freeze([]), confirming: null });
      return;
    }
    const held = new Map(snapshot.rows.map((row) => [row.id, row]));
    publish({
      status: 'ready',
      rows: Object.freeze(listed.identities.map((identity) => Object.freeze({
        id: identity.id,
        title: titleOf(identity),
        provider: PROVIDERS[identity.provider].label,
        projects: paired === null ? null : paired.filter((project) => project.identity === identity.id).length,
        state: identity.usableForPairing ? held.get(identity.id)?.state ?? ACCOUNT_STATES.OK : ACCOUNT_STATES.CANNOT_PAIR,
        busy: held.get(identity.id)?.busy ?? false,
      }))),
    });
    await Promise.all(listed.identities.filter((identity) => identity.usableForPairing).map(async ({ id }) => {
      const answer = await identities.idToken(id);
      if (mine === reading) setRow(id, { state: isLapsed(answer) ? ACCOUNT_STATES.SIGN_IN_AGAIN : ACCOUNT_STATES.OK });
    }));
  }

  /** Run one of the caller's sign-ins, once at a time per account. */
  async function signIn(key, open) {
    if (snapshot.signingOut || signingIn.has(key)) return;
    signingIn.add(key);
    publish({ notice: null, confirming: null });
    let failed = false;
    try {
      failed = (await open())?.ok === false;
    } catch {
      // Not carried: what a provider's sheet throws may quote a token.
      failed = true;
    } finally {
      signingIn.delete(key);
    }
    if (failed) publish({ notice: NOTICES.SIGN_IN_FAILED });
    await refresh();
  }

  async function remove(id) {
    setRow(id, { busy: true });
    const removed = await identities.remove(id);
    setRow(id, { busy: false });
    if (!removed.ok && removed.code !== IDENTITY_CODES.UNKNOWN_IDENTITY) publish({ notice: NOTICES.REMOVE_FAILED });
    await refresh();
  }

  /** Remove every identity. Throws when one stayed, which is how `signOutEverywhere` is told. */
  async function removeAll() {
    const listed = await identities.list();
    if (!listed.ok) throw new Error(listed.code);
    let kept = false;
    for (const { id } of listed.identities) {
      if (!(await identities.remove(id)).ok) kept = true;
    }
    if (kept) throw new Error(IDENTITY_CODES.STORE_FAILED);
  }

  async function signOut() {
    publish({ signingOut: true });
    const paired = await readProjects();
    if (paired === null) {
      publish({ signingOut: false, notice: NOTICES.PROJECTS_UNREADABLE });
      return;
    }
    let result;
    try {
      result = await signOutEverywhere({ projects: paired, identities: removeAll, fetch });
    } catch {
      // A surface's `signedOut` listener threw, which stops the loop: which
      // projects had answered by then is lost, so none is claimed.
      result = null;
    }
    const endpointOf = (project) => project.endpoint ?? project.session?.endpoint;
    const failed = result === null ? paired : paired.filter((project) => result.failed.some(({ endpoint }) => endpoint === endpointOf(project)));
    const unconfirmed = [...new Set([...snapshot.unconfirmed, ...failed.map((project) => project.name || project.project_id)])];
    const cleared = result !== null && (result.ok || (await identities.list()).identities?.length === 0);
    let notice = null;
    if (!cleared) notice = NOTICES.SIGN_OUT_INCOMPLETE;
    else if (unconfirmed.length === 0) notice = NOTICES.SIGNED_OUT;
    publish({ signingOut: false, unconfirmed: Object.freeze(unconfirmed), notice });
    await refresh();
  }

  function ask(confirming) {
    if (!snapshot.signingOut) publish({ confirming: Object.freeze(confirming), notice: null });
  }

  return Object.freeze({
    state: () => snapshot,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    refresh,
    add: () => signIn(null, onAdd),
    signInAgain: (id) => signIn(id, () => onSignInAgain(id)),
    askRemove: (id) => ask({ what: 'remove', id }),
    askSignOut: () => ask({ what: 'sign-out' }),
    cancel: () => publish({ confirming: null }),
    /** Do what was asked about. Nothing destructive has another way in. */
    async confirm() {
      const asked = snapshot.confirming;
      if (asked === null) return;
      publish({ confirming: null });
      await (asked.what === 'remove' ? remove(asked.id) : signOut());
    },
  });
}
