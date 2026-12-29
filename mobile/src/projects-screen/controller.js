// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the projects list does: it opens the projects this phone has paired, asks
// each whether it still answers, and removes one. It has the accounts
// controller's shape (`subscribe`/`state`).
//
// Each project is asked on its own and shown on its own: one that is gone, slow
// or damaged changes no other row.

import { NOTICES as ACCOUNT_NOTICES, accountTitles } from '../accounts-screen/index.js';
import { isLapsed } from '../identity/index.js';
import { SESSION_CODES } from '../session/index.js';

/** What a row says about its project. */
export const PROJECT_STATES = Object.freeze({
  CHECKING: 'checking',
  OK: 'ok',
  /** The project answers, and its account is signed out or was removed. */
  SIGNED_OUT: 'signed-out',
  /** This phone holds no session that works. */
  ENDED: 'ended',
  MOBILE_OFF: 'mobile-off',
  /** No answer came: the phone may be offline, or the service may be down. */
  NO_ANSWER: 'no-answer',
  /** The service answered, and not with a session. */
  UNAVAILABLE: 'unavailable',
  /** The phone's own store refused. */
  LOCKED: 'locked',
  /** The phone lost where the project was paired. */
  DAMAGED: 'damaged',
});

const STATE_OF = Object.freeze({
  [SESSION_CODES.SIGNED_OUT]: PROJECT_STATES.ENDED,
  [SESSION_CODES.DEVICE_REVOKED]: PROJECT_STATES.ENDED,
  [SESSION_CODES.ABSENT]: PROJECT_STATES.ENDED,
  [SESSION_CODES.UNREADABLE]: PROJECT_STATES.DAMAGED,
  [SESSION_CODES.MOBILE_DISABLED]: PROJECT_STATES.MOBILE_OFF,
  [SESSION_CODES.NETWORK]: PROJECT_STATES.NO_ANSWER,
  [SESSION_CODES.STORE_FAILED]: PROJECT_STATES.LOCKED,
  [SESSION_CODES.SIGN_FAILED]: PROJECT_STATES.LOCKED,
});

const stateOfCode = (code) => STATE_OF[code] ?? PROJECT_STATES.UNAVAILABLE;

/** The one state a row shows: the project's own first, then its account's. */
export const stateOf = ({ session, signedOut }) => (session === PROJECT_STATES.OK && signedOut ? PROJECT_STATES.SIGNED_OUT : session);

/** The sentences an action can end with. */
export const NOTICES = Object.freeze({
  SIGN_IN_FAILED: ACCOUNT_NOTICES.SIGN_IN_FAILED,
  OTHER_ACCOUNT: 'That’s another account. This project’s account is still signed out.',
  REMOVE_FAILED: 'The project couldn’t be removed completely. Unlock the phone and try again.',
  removed: (id) => `${id} was removed, and this phone’s access to it has ended.`,
  removedUntold: (id) => `${id} was removed from this phone, but the project didn’t confirm. Ask an admin to revoke this phone.`,
});

/**
 * Build the controller.
 *
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {object} options.projects `createPairedProjects`'s answer
 * @param {Function} options.onAdd opens the sign-in for a new account
 * @param {Function} options.onSignInAgain opens it for one identity id. Both
 *   resolve to the identity now held, or to null when the person left.
 */
export function createProjects({ identities, projects, onAdd, onSignInAgain }) {
  let snapshot = Object.freeze({
    status: 'loading',
    rows: Object.freeze([]),
    /** Whether the phone held more projects than it can still name. */
    lost: false,
    offline: false,
    /** The project whose page is open. */
    open: null,
    /** Whether its removal is being asked about. */
    confirming: false,
    notice: null,
  });
  const listeners = new Set();
  /** The newest `refresh`; an older one still in flight publishes nothing. */
  let reading = 0;
  let started = false;
  let signingIn = false;

  function publish(change) {
    snapshot = Object.freeze({ ...snapshot, ...change });
    for (const listener of [...listeners]) listener();
  }

  const rowOf = (id) => snapshot.rows.find((row) => row.id === id);

  function setRows(applies, change) {
    const rows = Object.freeze(snapshot.rows.map((row) => (applies(row) ? Object.freeze({ ...row, ...change }) : row)));
    const asked = rows.filter((row) => row.asked);
    // Said only when nothing answered at all: one silent project is that project's trouble.
    publish({ rows, offline: asked.length > 0 && asked.every(({ session }) => session === PROJECT_STATES.NO_ANSWER) });
  }

  /** Read the projects again, then ask each one, and each account, whether it still works. */
  async function refresh() {
    const mine = (reading += 1);
    let paired;
    let listed;
    try {
      [paired, listed] = await Promise.all([projects.all(), identities.list()]);
    } catch {
      // Shown as unreadable below; what was thrown is only a store's code.
    }
    if (mine !== reading) return;
    if (paired === undefined || !listed.ok) {
      publish({ status: 'unreadable', rows: Object.freeze([]), open: null, confirming: false, offline: false });
      return;
    }
    const titles = accountTitles(listed.identities);
    const named = paired.filter((project) => project.project_id !== null);
    const rows = named.map(({ project_id: id, identity, session, code }) => {
      const held = rowOf(id);
      return Object.freeze({
        id,
        identity,
        role: session?.role ?? null,
        account: titles.get(identity) ?? null,
        signedOut: !titles.has(identity) || (held?.identity === identity && held.signedOut && held.account !== null),
        /** Whether it has a session, so that its project is asked. */
        asked: session !== undefined,
        session: session === undefined ? stateOfCode(code) : PROJECT_STATES.CHECKING,
        busy: held?.busy ?? false,
      });
    });
    const only = !started && rows.length === 1 ? rows[0].id : null;
    started = true;
    const open = rows.some(({ id }) => id === snapshot.open) ? snapshot.open : only;
    publish({
      status: 'ready',
      rows: Object.freeze(rows),
      lost: named.length !== paired.length,
      offline: false,
      open,
      confirming: snapshot.confirming && open === snapshot.open,
    });

    const askProject = async ({ id }) => {
      const answer = await projects.check(id);
      const role = answer.ok ? { role: answer.role } : {};
      if (mine === reading) setRows((row) => row.id === id, { session: answer.ok ? PROJECT_STATES.OK : stateOfCode(answer.code), ...role });
    };
    const askAccount = async (id) => {
      const answer = await identities.idToken(id);
      // Any other refusal, an offline phone's among them, says nothing about the account.
      if (mine === reading && (answer.ok || isLapsed(answer))) setRows((row) => row.identity === id, { signedOut: !answer.ok });
    };
    await Promise.all([
      ...rows.filter(({ asked }) => asked).map(askProject),
      ...[...new Set(rows.filter(({ account }) => account !== null).map(({ identity }) => identity))].map(askAccount),
    ]);
  }

  async function signIn({ identity, account }) {
    if (signingIn) return;
    signingIn = true;
    publish({ notice: null });
    let notice = null;
    try {
      const now = await (account === null ? onAdd() : onSignInAgain(identity));
      if (now?.ok === false) notice = NOTICES.SIGN_IN_FAILED;
      else if (now && now.id !== identity) notice = NOTICES.OTHER_ACCOUNT;
    } catch {
      // Not carried: what a provider's sheet throws may quote a token.
      notice = NOTICES.SIGN_IN_FAILED;
    } finally {
      signingIn = false;
    }
    publish({ notice });
    await refresh();
  }

  async function remove(id) {
    setRows((row) => row.id === id, { busy: true });
    let notice;
    try {
      notice = (await projects.remove(id)) ? NOTICES.removed(id) : NOTICES.removedUntold(id);
    } catch {
      // Only a store's code, and the project is still on the list.
      notice = NOTICES.REMOVE_FAILED;
    }
    setRows((row) => row.id === id, { busy: false });
    publish({ notice });
    await refresh();
  }

  return Object.freeze({
    state: () => snapshot,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    refresh,
    /** A pairing is over: show the project it paired, or null for none. */
    async paired(id) {
      started = true;
      if (id === null) {
        await refresh();
        return;
      }
      publish({ confirming: false, notice: null });
      await refresh();
      if (rowOf(id) !== undefined) publish({ open: id });
    },
    open(id) {
      if (rowOf(id) !== undefined) publish({ open: id, confirming: false, notice: null });
    },
    /** Leave the open project. */
    close: () => publish({ open: null, confirming: false, notice: null }),
    /** Do the one thing the open project's state offers besides removing it. */
    async act() {
      const row = rowOf(snapshot.open);
      if (row === undefined || row.busy) return;
      publish({ notice: null });
      await (stateOf(row) === PROJECT_STATES.SIGNED_OUT ? signIn(row) : refresh());
    },
    askRemove() {
      if (rowOf(snapshot.open)?.busy === false) publish({ confirming: true, notice: null });
    },
    cancel: () => publish({ confirming: false }),
    /** Remove the open project, once it was asked about. Nothing destructive has another way in. */
    async confirm() {
      if (!snapshot.confirming) return;
      publish({ confirming: false });
      await remove(snapshot.open);
    },
  });
}
