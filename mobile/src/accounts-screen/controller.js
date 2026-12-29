// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the accounts screen does: the identity store's own operations, M3's
// `signOutEverywhere`, and the state a screen is drawn from. It has the demo
// controller's shape (`subscribe`/`state`), so the entry wires both the same way.
//
// **What a sign-out can honestly claim.** `signOutEverywhere` clears the phone
// whatever a project answers, so a project that was offline can never be asked
// again: its token is gone. So a project that did not confirm stays on the
// phone's list, every sign-out names it until it is removed or paired again, and
// nothing says "signed out" while one is there.

import { RESTORE_CODES, SYNC_CODES } from '../continuity/index.js';
import { IDENTITY_CODES, PASSWORD_CODES, PASSWORD_PROVIDER, PROVIDERS, isDeleted, isLapsed } from '../identity/index.js';
import { REMOVALS } from '../pairing-screen/index.js';
import { SESSION_CODES, signOutEverywhere } from '../session/index.js';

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
  SIGN_IN_OPEN: 'A sign-in is still open. Finish or close it first.',
  SIGNED_OUT: 'This phone is signed out everywhere.',
  DELETED: 'That account is deleted.',
  DELETE_NOT_BEGUN: 'The deletion couldn’t start: the sign-in service didn’t answer. Check your connection and try again.',
  DELETE_PAIRING: 'A pairing is still under way, so the account isn’t deleted. Wait for it, then try again.',
  DELETE_NOT_ON_PHONE: 'The account isn’t deleted. Unlock the phone and try again.',
  DELETE_LIST_LEFT: 'The account and its saved project list may not be deleted yet. Check your connection and try again.',
  DELETE_ACCOUNT_LEFT: 'The saved project list is deleted, but the account may not be. Check your connection and try again.',
  DELETE_SIGN_IN: 'The account isn’t deleted yet. Press Delete account again and sign in to finish.',
  DELETE_KEPT_HERE: 'The account is deleted, but this phone couldn’t forget all of it. Unlock the phone and remove what is left.',
});

function plainTitle(identity) {
  if (identity.relay) return 'Hidden Apple address';
  return identity.email ?? 'No email address';
}

/** What each account is called, by id. No two are called the same. */
export function accountTitles(identities) {
  return new Map(identities.map((one) => {
    const title = plainTitle(one);
    const twins = identities.filter((other) => other !== one && plainTitle(other) === title);
    if (twins.length === 0) return [one.id, title];
    if (twins.every(({ provider }) => provider !== one.provider)) return [one.id, `${title} (${PROVIDERS[one.provider].label})`];
    return [one.id, `${title} (${one.relay ? one.email.split('@')[0] : one.sub})`];
  }));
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
 * @param {Function} options.forgetProjects clears every paired project from the
 *   phone, or throws. Called by a sign-out, after the projects were told, with
 *   the projects that were asked and the set of ids that did not confirm: those
 *   must stay in `projects`, and so must one that was paired meanwhile.
 * @param {Function} options.endProject ends this phone's access to one project and
 *   forgets it on the phone: `createPairedProjects`' `remove`, by project id
 * @param {object} options.saved an account's saved project list, by identity id:
 *   `read` (`offered`) and `erase` (`deleteSaved`) of `createPairedProjects`
 * @param {Function} options.fetch the platform's `fetch`
 * @param {Function} options.onAdd opens the sign-in for a new account
 * @param {Function} options.onSignInAgain opens it for one identity id. Both
 *   settle when the sign-in is over; `{ ok: false }` or a throw is a failure.
 * @param {Function} [options.onChanged] called after a sign-in, a removal or a sign-out
 */
export function createAccounts({ identities, projects, forgetProjects, endProject, saved, fetch, onAdd, onSignInAgain, onChanged = () => {} }) {
  for (const method of ['list', 'idToken', 'remove', 'deleteAccount']) {
    if (typeof identities?.[method] !== 'function') throw new TypeError(`createAccounts: the identity store must provide ${method}`);
  }
  for (const [name, port] of [['projects', projects], ['forgetProjects', forgetProjects], ['endProject', endProject], ['saved.read', saved?.read], ['saved.erase', saved?.erase], ['saved.hold', saved?.hold], ['fetch', fetch], ['onAdd', onAdd], ['onSignInAgain', onSignInAgain], ['onChanged', onChanged]]) {
    if (typeof port !== 'function') throw new TypeError(`createAccounts needs ${name}`);
  }

  let snapshot = Object.freeze({
    status: 'loading',
    rows: Object.freeze([]),
    confirming: null,
    signingOut: false,
    /** The identity id of the account being deleted, or null. */
    deleting: null,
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
    const titles = accountTitles(listed.identities);
    publish({
      status: 'ready',
      rows: Object.freeze(listed.identities.map((identity) => Object.freeze({
        id: identity.id,
        title: titles.get(identity.id),
        provider: PROVIDERS[identity.provider].label,
        projects: paired === null ? null : paired.filter((project) => project.identity === identity.id).length,
        state: identity.usableForPairing ? held.get(identity.id)?.state ?? ACCOUNT_STATES.OK : ACCOUNT_STATES.CANNOT_PAIR,
        busy: held.get(identity.id)?.busy ?? false,
        // The sign-ins of S5 join here, each with what its provider must be told
        // first: Apple's asks for its own token to be revoked.
        deletable: identity.provider === PASSWORD_PROVIDER,
      }))),
    });
    await Promise.all(listed.identities.filter((identity) => identity.usableForPairing).map(async ({ id }) => {
      const answer = await identities.idToken(id);
      // Any other refusal, an offline phone's among them, says nothing about the session.
      if (mine === reading && (answer.ok || isLapsed(answer))) setRow(id, { state: answer.ok ? ACCOUNT_STATES.OK : ACCOUNT_STATES.SIGN_IN_AGAIN });
    }));
  }

  /** After an action: the rows, and whoever else shows the accounts. */
  async function changed() {
    onChanged();
    await refresh();
  }

  /** Run one of the caller's sign-ins, once at a time per account. */
  async function signIn(key, open) {
    if (snapshot.signingOut || snapshot.deleting !== null || signingIn.has(key)) return;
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
    await changed();
  }

  async function remove(id) {
    setRow(id, { busy: true });
    const removed = await identities.remove(id);
    setRow(id, { busy: false });
    if (!removed.ok && removed.code !== IDENTITY_CODES.UNKNOWN_IDENTITY) publish({ notice: NOTICES.REMOVE_FAILED });
    await changed();
  }

  /** End this phone's access to every project of `id`. A `NOTICES`, or null. */
  async function endProjects(id) {
    const paired = await readProjects();
    if (paired === null) return NOTICES.DELETE_NOT_ON_PHONE;
    const missed = new Set(snapshot.unconfirmed);
    let notice = null;
    for (const project of paired) {
      // One the phone can no longer name may be this account's.
      if (project.project_id === null) missed.add(project.name);
      if (project.identity !== id) continue;
      const ending = await endProject(project.project_id);
      if (ending === REMOVALS.PAIRING) {
        notice = NOTICES.DELETE_PAIRING;
        break;
      }
      if (ending !== REMOVALS.ENDED) missed.add(project.name || project.project_id);
      publish({ unconfirmed: Object.freeze([...missed]) });
    }
    publish({ unconfirmed: Object.freeze([...missed]) });
    return notice;
  }

  /**
   * One pass over what is left of an account, in the only order that works: the
   * saved list needs the account's token, and the phone's copy is what a second try
   * starts from. Resolves to the `NOTICES` it ended with, or to null when a new
   * sign-in must come first.
   */
  async function erase(id) {
    const held = await identities.idToken(id);
    if (!isDeleted(held)) {
      if (isLapsed(held)) return null;
      if (!held.ok) return NOTICES.DELETE_NOT_BEGUN;
      // Asked before anything is ended, so that an offline phone loses nothing. A
      // damaged list can't be read either, and must still be deletable.
      const { code } = await saved.read(id);
      if (code === RESTORE_CODES.SIGN_IN_AGAIN) return null;
      if (code === SYNC_CODES.NETWORK) return NOTICES.DELETE_NOT_BEGUN;
    }
    const stopped = await endProjects(id);
    if (stopped !== null) return stopped;
    if (!isDeleted(held)) {
      const left = await saved.erase(id);
      if (left === RESTORE_CODES.SIGN_IN_AGAIN) return null;
      if (left !== null) return NOTICES.DELETE_LIST_LEFT;
      const gone = await identities.deleteAccount(id);
      if (gone.code === PASSWORD_CODES.SIGN_IN_AGAIN || (isLapsed(gone) && !isDeleted(gone))) return null;
      if (!gone.ok && !isDeleted(gone)) return NOTICES.DELETE_ACCOUNT_LEFT;
    }
    try {
      const removed = await identities.remove(id);
      if (!removed.ok && removed.code !== IDENTITY_CODES.UNKNOWN_IDENTITY) return NOTICES.DELETE_KEPT_HERE;
      return NOTICES.DELETED;
    } catch {
      return NOTICES.DELETE_KEPT_HERE;
    }
  }

  /** `erase`, with no pairing under way and none that starts. */
  async function eraseAlone(id) {
    const release = saved.hold();
    if (release === null) return NOTICES.DELETE_PAIRING;
    try {
      return await erase(id);
    } finally {
      release();
    }
  }

  async function deleteAccount(id) {
    publish({ deleting: id, notice: null });
    let notice;
    try {
      notice = await eraseAlone(id);
      if (notice === null) {
        const again = await onSignInAgain(id);
        notice = (again && again.ok !== false ? await eraseAlone(id) : null) ?? NOTICES.DELETE_SIGN_IN;
      }
    } catch {
      // A store refused, or a sign-in threw. Not carried: it may quote a token.
      notice = NOTICES.DELETE_NOT_ON_PHONE;
    }
    publish({ deleting: null, notice });
    await changed();
  }

  /** Remove every identity. Throws when one stayed. */
  async function removeAll() {
    const listed = await identities.list();
    if (!listed.ok) throw new Error(listed.code);
    let kept = false;
    for (const { id } of listed.identities) {
      if (!(await identities.remove(id)).ok) kept = true;
    }
    if (kept) throw new Error(IDENTITY_CODES.STORE_FAILED);
  }

  /** Ask `paired` to end this phone's access: the ones that did not confirm, and whether every answer is known. */
  async function tell(paired) {
    try {
      const { failed } = await signOutEverywhere({ projects: paired, fetch });
      const endpointOf = (project) => project.endpoint ?? project.session?.endpoint;
      return { known: true, failed: paired.filter((project) => failed.some(({ endpoint, code }) => code !== SESSION_CODES.DEVICE_REVOKED && endpoint === endpointOf(project))) };
    } catch {
      // A surface's `signedOut` listener threw, which stops the loop: which
      // projects had answered by then is lost, so none is claimed.
      return { known: false, failed: paired };
    }
  }

  async function signOut() {
    publish({ signingOut: true });
    const paired = await readProjects();
    if (paired === null) {
      publish({ signingOut: false, notice: NOTICES.PROJECTS_UNREADABLE });
      return;
    }
    const idsOf = (some) => new Set(some.map((project) => project.project_id));
    let { known: cleared, failed } = await tell(paired);
    try {
      if (cleared) {
        // First, because the projects are found through the identities.
        await forgetProjects(paired, idsOf(failed));
        await removeAll();
        // A pairing that was under way. Another can't follow: its account is gone.
        const known = idsOf(failed);
        const late = (await projects()).filter((project) => !paired.includes(project) && (project.session !== undefined || !known.has(project.project_id)));
        if (late.length > 0) {
          const again = await tell(late);
          cleared = again.known;
          failed = [...failed, ...again.failed];
          if (cleared) await forgetProjects(late, idsOf(failed));
        }
      }
    } catch {
      // Shown as a sign-out that did not finish, which can be pressed again.
      cleared = false;
    }
    const unconfirmed = [...new Set(failed.map((project) => project.name || project.project_id))];
    let notice = null;
    if (!cleared) notice = NOTICES.SIGN_OUT_INCOMPLETE;
    else if (unconfirmed.length === 0) notice = NOTICES.SIGNED_OUT;
    publish({ signingOut: false, unconfirmed: Object.freeze(unconfirmed), notice });
    await changed();
  }

  function ask(confirming) {
    if (!snapshot.signingOut && snapshot.deleting === null) publish({ confirming: Object.freeze(confirming), notice: null });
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
    askDelete(id) {
      if (signingIn.has(id)) publish({ notice: NOTICES.SIGN_IN_OPEN });
      else if (snapshot.rows.some((row) => row.id === id && row.deletable)) ask({ what: 'delete', id });
    },
    askSignOut() {
      // It could finish afterwards, and add an account to a phone that says it is signed out.
      if (signingIn.size > 0) publish({ notice: NOTICES.SIGN_IN_OPEN });
      else ask({ what: 'sign-out' });
    },
    cancel: () => publish({ confirming: null }),
    /** Do what was asked about. Nothing destructive has another way in. */
    async confirm() {
      const asked = snapshot.confirming;
      if (asked === null) return;
      publish({ confirming: null });
      if (asked.what === 'remove') await remove(asked.id);
      else if (asked.what === 'delete') await deleteAccount(asked.id);
      else await signOut();
    },
  });
}
