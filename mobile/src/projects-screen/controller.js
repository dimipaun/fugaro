// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the projects list does: it opens the projects this phone has paired, asks
// each whether it still answers, removes one, and offers to bring back, or to forget,
// those an account has and this phone has not. It has the accounts controller's shape
// (`subscribe`/`state`).
//
// **Nothing is brought back without a tap.** A refresh only reads the lists.
//
// Each project is asked on its own and shown on its own: one that is gone, slow
// or damaged changes no other row.

import { NOTICES as ACCOUNT_NOTICES, accountTitles } from '../accounts-screen/index.js';
import { REFUSAL_CODES } from '../../../shared/mobile-session/index.js';
import { RESTORE_CODES } from '../continuity/index.js';
import { isLapsed } from '../identity/index.js';
import { PAIR_CODES } from '../pairing/index.js';
import { REMOVALS } from '../pairing-screen/index.js';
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
  restored: (id) => `${id} is back on this phone.`,
  restoredUnsaved: (id) => `${id} is back, but the phone couldn’t save it. If it’s gone after a restart, bring it back again.`,
  forgotten: ({ id, host }) => `${id} at ${host} was forgotten.`,
  [REMOVALS.PAIRING]: () => 'A pairing is still under way. Wait for it, then remove the project.',
  [REMOVALS.ENDED]: (id) => `${id} was removed, and this phone’s access to it has ended.`,
  [REMOVALS.NO_ACCESS]: (id) => `${id} was removed. This phone had no access to it any more.`,
  [REMOVALS.UNCONFIRMED]: (id) => `${id} was removed from this phone, but the project didn’t confirm. Ask an admin to revoke this phone.`,
});

/** Why a project did not come back. `signIn` is whether only a new sign-in helps. */
const refusal = (sentence, signIn = false) => Object.freeze({ sentence, signIn });

const SIGN_IN = refusal('This account’s sign-in is over or too old for the project. Sign in again, then bring it back.', true);
const OTHER_KEY = refusal('The project’s key isn’t the one this account saved, so the app refused it. Ask an admin for a new invitation.');
const NEEDS_CODE = refusal('You need a new code, as after an admin disconnects a phone. Ask for an invitation, or run `fugaro pair` on your computer.');

/** What is said of each refusal. A new code of the contract gets its sentence here, and nowhere else. */
const REFUSALS = Object.freeze({
  // An admin disconnected a phone of this person's, or none was ever paired.
  [RESTORE_CODES.RESTORE_NEEDS_CODE]: NEEDS_CODE,
  // Also a person who is on the project and whom it has never seen sign in this way.
  [RESTORE_CODES.NOT_A_MEMBER]: refusal('This account no longer has access to the project. Ask an admin for a new invitation.'),
  [RESTORE_CODES.STRICT_NEW_DEVICE_NEEDS_QR]: refusal('This project needs an admin to approve each phone. Ask your admin for a code.'),
  [RESTORE_CODES.MOBILE_DISABLED]: refusal('Phone access is turned off for this project. Ask an admin.'),
  [RESTORE_CODES.PROVIDER_NOT_ACCEPTED]: refusal('This project doesn’t accept the way this account signs in. Ask an admin which accounts it accepts.'),
  [RESTORE_CODES.AUTH_TOO_OLD]: SIGN_IN,
  [RESTORE_CODES.SIGN_IN_AGAIN]: SIGN_IN,
  [RESTORE_CODES.NONCE_EXPIRED]: refusal('It took too long. Try again.'),
  [RESTORE_CODES.NETWORK]: refusal('No answer came. Check your connection and try again.'),
  [RESTORE_CODES.STORE_FAILED]: refusal('The phone couldn’t store its new key. Unlock the phone and try again.'),
  [RESTORE_CODES.CONSUMER_KEY_MISMATCH]: OTHER_KEY,
  [RESTORE_CODES.PROJECT_MISMATCH]: OTHER_KEY,
  [PAIR_CODES.LIST_FULL]: refusal('This phone’s list for this account is full. Remove a project from this phone, then try again.'),
  [PAIR_CODES.SIGNED_OUT_MEANWHILE]: refusal('Its account left this phone meanwhile, so the project wasn’t kept.', true),
  [REMOVALS.PAIRING]: refusal('A pairing is still under way. Wait for it, then try again.'),
});
const REFUSED = refusal('The project refused to bring this phone back. Ask an admin for a new invitation.');
const UNAVAILABLE = refusal('The service isn’t working right now. Try again later.');

const STILL_SAVED = refusal('It couldn’t be forgotten, so it’s still saved. Check your connection and try again.');
const STILL_SAVED_SIGN_IN = refusal('This account’s sign-in is over, so it’s still saved. Sign in again, then forget it.', true);

/** Whether two entries are one project: an id alone is only what a project calls itself. */
const isSame = (one, other) => one.project_id === other.project_id && one.endpoint === other.endpoint
  && one.consumer_key_fingerprint === other.consumer_key_fingerprint;

/** The host of an entry's address, or null for one whose address is lost. */
const hostOf = ({ endpoint }) => endpoint?.slice('https://'.length).split('/')[0] ?? null;

/** A project's refusal is never told as an outage, even one this build does not know. */
function refusalFor(code) {
  if (Object.hasOwn(REFUSALS, code)) return REFUSALS[code];
  return code === RESTORE_CODES.REFUSED || REFUSAL_CODES.includes(code) ? REFUSED : UNAVAILABLE;
}

/** The least time between two reads that no one asked for. */
const RESUME_AFTER_MS = 60_000;

/**
 * Build the controller.
 *
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {object} options.projects `createPairedProjects`'s answer
 * @param {Function} options.onAdd opens the sign-in for a new account
 * @param {Function} options.onSignInAgain opens it for one identity id. Both
 *   resolve to the identity now held, or to null when the person left.
 * @param {Function} [options.now] the clock
 */
export function createProjects({ identities, projects, onAdd, onSignInAgain, now = Date.now }) {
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
    /**
     * What the signed-in accounts have and this phone has not:
     * `{ key, id, host, account, busy, leaving, conflict, refusal }`. With `conflict`
     * this phone has another project of the same id, so it can only be forgotten.
     */
    offers: Object.freeze([]),
    /** The key of the offer whose forgetting is being asked about. */
    forgetting: null,
    /** Why the list of an account with nothing on this phone is not known: a `RESTORE_CODES`, or null. */
    unchecked: null,
  });
  const listeners = new Set();
  /** Each account's synced list as `offered` answered it, by identity id. */
  const lists = new Map();
  /** What each account is called, by identity id. */
  let titles = new Map();
  /** The offers being brought back, and why the others did not come: both by offer key. */
  const restoring = new Set();
  const refusals = new Map();
  /** The offers being forgotten, by offer key. */
  const leaving = new Set();
  /** The newest `refresh`; an older one still in flight publishes nothing. */
  let reading = 0;
  let readAt = -Infinity;
  let started = false;
  let signingIn = false;

  function publish(change) {
    snapshot = Object.freeze({ ...snapshot, ...change });
    for (const listener of [...listeners]) listener();
  }

  const rowOf = (id) => snapshot.rows.find((row) => row.id === id);

  const keyOf = (identity, id) => `${identity} ${id}`;

  /** Draw the offers again from the lists, the rows and what is under way. */
  function publishOffers() {
    const offers = [];
    let unchecked = null;
    for (const [identity, answer] of lists) {
      if (!answer.ok) {
        // An account that has projects here is not on a new phone, and is not nagged.
        if (!snapshot.rows.some((row) => row.identity === identity)) unchecked = answer.code;
        continue;
      }
      for (const entry of answer.entries) {
        const { project_id: id } = entry;
        const key = keyOf(identity, id);
        const row = rowOf(id);
        // A row whose address is lost can't be told from the entry, and is removed first.
        const conflict = row?.entry.endpoint !== undefined && !isSame(row.entry, entry);
        if (row === undefined || conflict) offers.push(Object.freeze({ key, id, host: hostOf(entry), identity, entry, account: titles.get(identity), busy: restoring.has(key) || leaving.has(key), leaving: leaving.has(key), conflict, refusal: refusals.get(key) ?? null }));
      }
    }
    // A question is about one entry: another under the same id is not what was asked.
    const named = ({ key }) => key === snapshot.forgetting;
    const asked = snapshot.offers.find(named);
    const still = offers.find(named);
    const forgetting = asked !== undefined && still !== undefined && isSame(asked.entry, still.entry) ? snapshot.forgetting : null;
    publish({ offers: Object.freeze(offers), unchecked, forgetting });
  }

  function setRows(applies, change) {
    const rows = Object.freeze(snapshot.rows.map((row) => (applies(row) ? Object.freeze({ ...row, ...change }) : row)));
    const asked = rows.filter((row) => row.asked);
    // Said only when nothing answered at all: one silent project is that project's trouble.
    publish({ rows, offline: asked.length > 0 && asked.every(({ session }) => session === PROJECT_STATES.NO_ANSWER) });
  }

  /** Read the projects again, then ask each one, and each account, whether it still works. */
  async function refresh() {
    const mine = (reading += 1);
    readAt = now();
    let paired;
    let listed;
    try {
      [paired, listed] = await Promise.all([projects.all(), identities.list()]);
    } catch {
      // Shown as unreadable below; what was thrown is only a store's code.
    }
    if (mine !== reading) return;
    if (paired === undefined || !listed.ok) {
      publish({ status: 'unreadable', rows: Object.freeze([]), offers: Object.freeze([]), unchecked: null, open: null, confirming: false, forgetting: null, offline: false });
      return;
    }
    titles = accountTitles(listed.identities);
    for (const id of lists.keys()) if (!titles.has(id)) lists.delete(id);
    const named = paired.filter((project) => project.project_id !== null);
    const rows = named.map(({ project_id: id, identity, session, code, endpoint, consumer_key_fingerprint }) => {
      const held = rowOf(id);
      return Object.freeze({
        id,
        identity,
        entry: { project_id: id, endpoint, consumer_key_fingerprint },
        host: hostOf({ endpoint }),
        role: session?.role ?? null,
        account: titles.get(identity) ?? null,
        signedOut: !titles.has(identity) || (held?.identity === identity && held.signedOut && held.account !== null),
        /** Whether it has a session, so that its project is asked. */
        asked: session !== undefined,
        session: session === undefined ? stateOfCode(code) : PROJECT_STATES.CHECKING,
        busy: held?.busy ?? false,
        restoring: held?.restoring ?? false,
        /** Whether the account's list has it, for its other phones: a `REMEMBERED`, or null while that is not known. */
        remembered: held?.identity === identity ? held.remembered : null,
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
    publishOffers();

    const askProject = async ({ id }) => {
      const answer = await projects.check(id);
      const role = answer.ok ? { role: answer.role } : {};
      if (mine === reading) setRows((row) => row.id === id, { session: answer.ok ? PROJECT_STATES.OK : stateOfCode(answer.code), ...role });
      const remembered = await answer.remembered ?? null;
      if (answer.ok && mine === reading) setRows((row) => row.id === id, { remembered });
    };
    const askAccount = async (id) => {
      const answer = await identities.idToken(id);
      // Any other refusal, an offline phone's among them, says nothing about the account.
      if (mine === reading && (answer.ok || isLapsed(answer))) setRows((row) => row.identity === id, { signedOut: !answer.ok });
    };
    const askList = async (id) => {
      let answer;
      try {
        answer = await projects.offered(id);
      } catch {
        // Not carried: what the account's store threw may quote a token.
        answer = { ok: false, code: RESTORE_CODES.UNKNOWN_CODE };
      }
      if (mine !== reading) return;
      // A list that was read stays while the service can't be asked again.
      if (answer.ok || lists.get(id)?.ok !== true) lists.set(id, answer);
      publishOffers();
    };
    await Promise.all([
      // An Apple relay address can't pair, so it has no projects.
      ...listed.identities.filter(({ relay }) => !relay).map(({ id }) => askList(id)),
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
      const held = await (account === null ? onAdd() : onSignInAgain(identity));
      if (held?.ok === false) notice = NOTICES.SIGN_IN_FAILED;
      else if (held && held.id !== identity) notice = NOTICES.OTHER_ACCOUNT;
      else if (held) for (const [key, { signIn: needed }] of refusals) if (needed && key.startsWith(`${identity} `)) refusals.delete(key);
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
    let gone = false;
    try {
      const code = await projects.remove(id);
      notice = NOTICES[code](id);
      gone = code !== REMOVALS.PAIRING;
    } catch {
      // Only a store's code, and the project is still on the list.
      notice = NOTICES.REMOVE_FAILED;
    }
    // Off the screen at once: its page would start reading it again before the lists are read.
    if (gone) publish({ rows: Object.freeze(snapshot.rows.filter((row) => row.id !== id)), open: snapshot.open === id ? null : snapshot.open });
    else setRows((row) => row.id === id, { busy: false });
    publish({ notice });
    await refresh();
  }

  /** Bring one project back: what is said of it, and `refusal` when it did not come. */
  async function restore(id, entry) {
    let answer;
    try {
      answer = await projects.restore(id, entry);
    } catch {
      // Only a store's code.
      answer = { ok: false, code: RESTORE_CODES.STORE_FAILED };
    }
    if (!answer.ok) return { refusal: refusalFor(answer.code) };
    return { notice: answer.saved ? NOTICES.restored(id) : NOTICES.restoredUnsaved(id) };
  }

  /** Bring a listed project back, whose session here is over. */
  async function restoreRow({ id }) {
    setRows((row) => row.id === id, { busy: true, restoring: true });
    const done = await restore(id);
    const signedOut = done.refusal?.signIn ? { signedOut: true } : {};
    setRows((row) => row.id === id, { busy: false, restoring: false, ...signedOut });
    publish({ notice: done.notice ?? done.refusal.sentence });
    if (done.refusal === undefined) await refresh();
  }

  /** Off the offers at once; the next refresh reads the list again. */
  function unoffer(identity, id) {
    const held = lists.get(identity);
    if (held?.ok) lists.set(identity, { ok: true, entries: held.entries.filter((one) => one.project_id !== id) });
  }

  /** Forget one offered project in every account that offers the same one. */
  async function forgetOffer(offer) {
    const same = snapshot.offers.filter((one) => !one.busy && isSame(one.entry, offer.entry));
    for (const { key } of same) {
      leaving.add(key);
      refusals.delete(key);
    }
    publishOffers();
    const codes = await Promise.all(same.map(async ({ key, id, identity, entry }) => {
      let code;
      try {
        code = await projects.forget(identity, entry);
      } catch {
        // Not carried: what the account's store threw may quote a token.
        code = RESTORE_CODES.STORE_FAILED;
      }
      leaving.delete(key);
      if (code === null) unoffer(identity, id);
      else refusals.set(key, code === RESTORE_CODES.SIGN_IN_AGAIN ? STILL_SAVED_SIGN_IN : STILL_SAVED);
      publishOffers();
      return code;
    }));
    if (codes.every((code) => code === null)) publish({ notice: NOTICES.forgotten(offer) });
    // The project of that id on this phone, if any, can be saved now.
    if (codes.includes(null)) await refresh();
  }

  async function restoreOffers(chosen) {
    const free = chosen.filter(({ busy, conflict, refusal: why }) => !busy && !conflict && !why?.signIn);
    if (free.length === 0) return;
    for (const { key } of free) {
      restoring.add(key);
      refusals.delete(key);
    }
    publish({ notice: null });
    publishOffers();
    const back = [];
    await Promise.all(free.map(async ({ key, id, identity, entry }) => {
      const done = await restore(id, entry);
      restoring.delete(key);
      if (done.refusal !== undefined) refusals.set(key, done.refusal);
      else {
        back.push(done.notice);
        unoffer(identity, id);
      }
      publishOffers();
    }));
    if (back.length === 0) return;
    publish({ notice: back.join(' ') });
    await refresh();
  }

  return Object.freeze({
    state: () => snapshot,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    refresh,
    /** The app is in front again: a person may have been removed meanwhile. */
    async resume() {
      if (now() - readAt >= RESUME_AFTER_MS) await refresh();
    },
    /** A pairing is over: show the project it paired, or null for none. */
    async paired(id) {
      started = true;
      if (id === null) {
        await refresh();
        return;
      }
      publish({ confirming: false, forgetting: null, notice: null });
      await refresh();
      if (rowOf(id) !== undefined) publish({ open: id });
    },
    open(id) {
      if (rowOf(id) !== undefined) publish({ open: id, confirming: false, forgetting: null, notice: null });
    },
    /** Leave the open project. */
    close: () => publish({ open: null, confirming: false, forgetting: null, notice: null }),
    /** Bring back one offered project, or sign its account in again when only that helps. */
    async restore(key) {
      const offer = snapshot.offers.find((one) => one.key === key);
      if (offer === undefined) return;
      await (offer.refusal?.signIn ? signIn(offer) : restoreOffers([offer]));
    },
    /** Bring back every offered project that a sign-in is not in the way of. */
    restoreAll: () => restoreOffers(snapshot.offers),
    /** Do the one thing the open project's state offers besides removing it. `over` is whether its connection found the access ended. */
    async act(over = false) {
      const row = rowOf(snapshot.open);
      if (row === undefined || row.busy) return;
      publish({ notice: null });
      const ended = over || stateOf(row) === PROJECT_STATES.ENDED;
      if (stateOf(row) === PROJECT_STATES.SIGNED_OUT || (ended && row.signedOut)) await signIn(row);
      else await (ended ? restoreRow(row) : refresh());
    },
    askRemove() {
      if (rowOf(snapshot.open)?.busy === false) publish({ confirming: true, forgetting: null, notice: null });
    },
    askForget(key) {
      if (snapshot.offers.some((one) => one.key === key && !one.busy)) publish({ forgetting: key, confirming: false, notice: null });
    },
    /** Forget the offered project that was asked about. */
    async forget() {
      const offer = snapshot.offers.find((one) => one.key === snapshot.forgetting);
      publish({ forgetting: null });
      if (offer !== undefined) await forgetOffer(offer);
    },
    cancel: () => publish({ confirming: false, forgetting: null }),
    /** Remove the open project, once it was asked about. Nothing destructive has another way in. */
    async confirm() {
      if (!snapshot.confirming) return;
      publish({ confirming: false });
      await remove(snapshot.open);
    },
  });
}
