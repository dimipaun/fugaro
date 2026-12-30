// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects this phone has paired: one session each, opened again from the
// phone's stores after a restart, and the lists they are written in
// (`PairedListStore`).
//
// **One session per project, ever.** A token is rotated on every use, so two
// sessions over one would end the phone's access. Every session is built or
// replaced here, one change at a time.
//
// **An account's synced list says what each project's switch says.** Only the
// project knows whether it may be named in the identity project (`mobile.sync`,
// D2796), so its entry is written, or taken out, after an answer that says so, and
// left alone while none has. Removing a project from this phone changes only the
// phone: the account still has it, and can bring it back.

import { audienceOf } from '../../../shared/mobile-session/index.js';
import { RESTORE_CODES, SYNC_CODES, consumerKeyFingerprint, deletePairedList, readPairedList, restoreProject, syncEntry } from '../continuity/index.js';
import { IDENTITY_SERVICE, isLapsed } from '../identity/index.js';
import { PAIR_CODES } from '../pairing/index.js';
import { REFRESH_CODES, wirePolicyOf } from '../session/refresh.js';
import { SESSION_CODES, createProjectSession, renewSession, signOutEverywhere, syncOf } from '../session/index.js';

/** How old a project's last answer may be when a screen says that it still answers. */
const RENEW_AFTER_MS = 60_000;

/** As long as a project id can be, for an invitation that does not name its project. */
const LONGEST_ID = 'x'.repeat(30);

/** How `remove` ended. */
export const REMOVALS = Object.freeze({
  /** The project ended this phone's access, or already had. */
  ENDED: 'ended',
  /** The project did not confirm, and may still trust this phone's key. */
  UNCONFIRMED: 'unconfirmed',
  /** The phone held nothing that opens the project. */
  NO_ACCESS: 'no-access',
  /** Nothing was removed: a pairing is saving a key now. */
  PAIRING: 'pairing',
});

/** What an account's synced list came to say of a project. */
export const REMEMBERED = Object.freeze({
  /** It names the project, so any phone of the account can bring it back. */
  KEPT: 'kept',
  /** The project may be named, and the list has no room. */
  FULL: 'full',
  /** The project may be named, and another one holds its id there. */
  TAKEN: 'taken',
});

/** Whether a `syncOne` left nothing of the project it was about: what another one holds is not it. */
const isGone = (code) => code === null || code === SYNC_CODES.OTHER_PROJECT;

/** What an open session answers once it is over, so that a new one may take its place. */
const OVER = Object.freeze([SESSION_CODES.SIGNED_OUT, SESSION_CODES.DEVICE_REVOKED, SESSION_CODES.ABSENT]);

/** What a project the phone cannot name is called, after "didn’t confirm: ". */
const LOST_NAME = 'any the phone can no longer list';

/** The project's public key as it was saved, or null when none was or it is not the one the pairing pinned. */
function consumerKeyOf({ consumer_public_key: key }, { consumer_key_fingerprint: pinned }) {
  const derived = consumerKeyFingerprint(key);
  return derived.ok && derived.fingerprint === pinned ? key : null;
}

/**
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {object} options.list the `PairedListStore`
 * @param {object} options.projectStore the `ProjectSessionStore`
 * @param {object} options.deviceKey the `DeviceKeyStore`
 * @param {Function} options.assertionFor `createAssertionFor`'s answer
 * @param {Function} options.fetch the platform's `fetch`
 */
export function createPairedProjects({ identities, list, projectStore, deviceKey, assertionFor, fetch }) {
  /** The open sessions, by project id, each with its list entry. */
  const live = new Map();
  /** Projects whose key was found on the phone and whose entry was not. */
  const strays = new Set();
  /** Resolves as the deletion of an account ends, or null while none runs. */
  let holding = null;
  /** The pairings under way: each its endpoint's `audience`, and `over`, which resolves as it ends. */
  const pairings = new Set();
  /** What was asked of each project's session and has not ended, by project id. */
  const checks = new Map();
  /** What the synced list was last made to say of each project, by project id. */
  const synced = new Map();
  let queue = Promise.resolve();
  /** The changes of the synced lists, one at a time: each reads a whole list and writes it back. */
  let syncs = Promise.resolve();

  /** Run `change` after every change before it. */
  function serial(change) {
    const run = queue.then(change);
    queue = run.catch(() => {
      // The caller has it; the next change must still run.
    });
    return run;
  }

  /** Note `answer`, so that a pairing of the project waits for it. */
  function track(projectId, answer) {
    checks.set(projectId, Promise.allSettled([checks.get(projectId), answer]).then(() => {}));
    return answer;
  }

  /** Throws the code of a store that refused. What is held is never guessed. */
  const must = (answer) => {
    if (!answer.ok) throw new Error(answer.code);
    return answer;
  };

  /**
   * Every list on this phone, as `{ id, entries, ids }`: `ids` also names what a
   * damaged list held. `lost` is whether something was held that nothing names.
   * Throws when a store cannot be read now.
   */
  async function lists() {
    const { identities: held } = must(await identities.list());
    const index = await list.indexed();
    if (!index.ok && index.code !== REFRESH_CODES.UNREADABLE) must(index);
    let lost = !index.ok;
    const named = new Map(held.map(({ id }) => [id, []]));
    // An account that was removed is in the index alone.
    if (index.ok) for (const [id, ids] of index.lists) named.set(id, ids);
    const read = await Promise.all([...named].map(async ([id, ids]) => {
      const answer = await list.read(id);
      if (!answer.ok && answer.code !== REFRESH_CODES.UNREADABLE) must(answer);
      if (!answer.ok && ids.length === 0) lost = true;
      const entries = answer.ok ? answer.entries : [];
      return { id, entries, ids: [...new Set([...ids, ...entries.map((entry) => entry.project_id)])] };
    }));
    return { lists: read, lost };
  }

  /** The entries by project id. One without an `endpoint` is only a name. */
  function entriesOf(read) {
    const found = new Map([...strays].map((id) => [id, { project_id: id, identity: null, name: '' }]));
    for (const { id, ids } of read) for (const one of ids) found.set(one, { project_id: one, identity: id, name: '' });
    for (const { entries } of read) for (const entry of entries) found.set(entry.project_id, entry);
    return found;
  }

  /** Take `projectId` off every account's list but `except`'s. */
  async function unlist(projectId, except) {
    const { lists: read } = await lists();
    for (const { id, entries, ids } of read) {
      if (id === except || !ids.includes(projectId)) continue;
      const others = entries.filter((one) => one.project_id !== projectId);
      // By the ids, so that a damaged list goes once nothing it held is left to name.
      if (ids.length === 1) must(await list.delete(id));
      else if (others.length !== entries.length) must(await list.put(id, others));
    }
    const index = await list.indexed();
    // A damaged index names nothing; signing out everywhere clears it.
    if (!index.ok) return;
    must(await list.setIndexed(new Map([...index.lists].map(([id, ids]) => [id, id === except ? ids : ids.filter((one) => one !== projectId)]))));
  }

  /** Forget a project's credentials: its session, its token and its key. */
  async function drop(projectId) {
    must(await projectStore.delete(projectId));
    must(await deviceKey.delete(projectId));
    // Last: until both are gone, a second try must still find the project.
    live.delete(projectId);
    strays.delete(projectId);
  }

  /** One account's list with `entry` in place of an earlier one. */
  async function withEntry(identityId, entry) {
    const held = await list.read(identityId);
    // A damaged list is written anew. The index still names what it held.
    if (!held.ok && held.code !== REFRESH_CODES.UNREADABLE) must(held);
    return [...(held.entries ?? []).filter((one) => one.project_id !== entry.project_id), entry];
  }

  const enlist = async (identityId, entry) => must(await list.put(identityId, await withEntry(identityId, entry)));

  /** End a pairing whose account left the phone while it was made. */
  async function endOrphan(identityId, entry) {
    const { ok: told } = await signOutEverywhere({ projects: [live.get(entry.project_id)], fetch });
    try {
      await drop(entry.project_id);
      if (told) {
        await unlist(entry.project_id);
        return;
      }
    } catch {
      // It stays listed, so that the next sign-out ends it.
    }
    try {
      await enlist(identityId, entry);
    } catch {
      // Nothing can be written; a key that stayed is still found in `live`.
    }
  }

  /**
   * One stored project with its session opened, or with the `code` that says why
   * it was not and what `signOutEverywhere` needs to end it all the same.
   */
  async function open(entry) {
    const id = entry.project_id;
    const stored = await projectStore.get(id);
    const kept = await projectStore.details(id);
    if (stored.ok && kept.ok && entry.endpoint !== undefined) {
      const { api_key: apiKey, role, policy } = kept.details;
      const built = createProjectSession({ projectId: id, endpoint: entry.endpoint, role, policy, refreshToken: stored.token, store: projectStore, deviceKey, apiKey, fetch });
      if (built.ok) {
        live.set(id, Object.freeze({ ...entry, session: built.session, databaseUrl: kept.details.database_url, consumerKey: consumerKeyOf(kept.details, entry) }));
        return live.get(id);
      }
    }
    const failed = [stored, kept].find(({ code }) => code === REFRESH_CODES.STORE_FAILED);
    return Object.freeze({
      ...entry,
      code: entry.endpoint === undefined ? REFRESH_CODES.UNREADABLE : failed?.code ?? REFRESH_CODES.ABSENT,
      hasToken: stored.code !== REFRESH_CODES.ABSENT,
      // Undefined when it cannot be read, which the revoke then reports as failed.
      refreshToken: stored.token,
      sign: async (message) => (await deviceKey.sign(id, message)).signature,
    });
  }

  /** Every paired project once, opened. */
  async function read() {
    const { lists: held, lost } = await lists();
    const projects = [];
    for (const [id, entry] of entriesOf(held)) projects.push(live.get(id) ?? await open(entry));
    // Paired in this run, and never saved.
    for (const one of live.values()) if (!projects.includes(one)) projects.push(one);
    if (lost) projects.push(Object.freeze({ project_id: null, identity: null, name: LOST_NAME }));
    return projects;
  }

  /** Write down what the last refresh changed, so that the next start shows it. */
  async function remember(projectId, session) {
    const kept = await projectStore.details(projectId);
    if (!kept.ok) return;
    const now = { ...kept.details, role: session.role, policy: wirePolicyOf(session.policy) };
    // A write that fails costs an older role on the next start, until the project answers.
    if (JSON.stringify(now) !== JSON.stringify(kept.details)) await projectStore.putDetails(projectId, now);
  }

  /** Make one account's synced list say `sync` of `held`: a `SYNC_CODES`, or null once it does. */
  async function syncOne(identityId, held, sync) {
    const token = await identities.idToken(identityId);
    if (!token.ok) return isLapsed(token) ? RESTORE_CODES.SIGN_IN_AGAIN : token.code;
    const { project_id, endpoint, identity, consumer_key_fingerprint } = held;
    const entry = { project_id, endpoint, identity, consumer_key_fingerprint };
    const answer = await syncEntry({ entry, sync, identityEndpoint: IDENTITY_SERVICE.url, idToken: token.idToken, fetch });
    return answer.ok ? null : answer.code;
  }

  /**
   * Bring the synced lists in line with the project's last answer. Resolves to one
   * of `REMEMBERED`, or to null. What did not get through is tried again after the
   * next answer, and so is everything after a restart.
   */
  function reflect(held) {
    const run = syncs.then(async () => {
      const sync = syncOf(held.session);
      if (sync === null) return null;
      // Removed meanwhile. Saving it now would bring back a list its account's deletion took away.
      if (sync && live.get(held.project_id) !== held) return null;
      const now = JSON.stringify([held.identity, held.endpoint, held.consumer_key_fingerprint, sync]);
      if (synced.get(held.project_id) !== now) {
        const code = await syncOne(held.identity, held, sync);
        if (code === SYNC_CODES.LIST_TOO_BIG) return REMEMBERED.FULL;
        if (sync && code === SYNC_CODES.OTHER_PROJECT) return REMEMBERED.TAKEN;
        let settled = isGone(code);
        if (!sync) {
          // Another account here may have paired it before, and off is off for the project.
          const { identities: others = [] } = await identities.list();
          for (const { id, relay } of others) {
            if (id !== held.identity && !relay) settled = isGone(await syncOne(id, held, false)) && settled;
          }
        }
        if (!settled) return null;
        synced.set(held.project_id, now);
      }
      return sync ? REMEMBERED.KEPT : null;
    }).catch(() => null); // Only an account's store: tried again after the next answer.
    syncs = run;
    return run;
  }

  /**
   * Wait for the pairings of a project: a session that rotates while its project
   * is paired again would write its successor over the new token.
   */
  async function pairingsOver(projectId) {
    for (const { audience, over } of [...pairings]) if (audience === audienceOf(live.get(projectId)?.endpoint)) await over;
  }

  async function credentials(projectId, fresh) {
    try {
      // A pairing is known by the project's address, so the project is read before the wait.
      const found = live.get(projectId) ?? (await serial(read)).find((one) => one.project_id === projectId);
      await pairingsOver(projectId);
      const held = live.get(projectId) ?? found;
      if (held?.session === undefined) return { ok: false, code: held?.code ?? REFRESH_CODES.ABSENT };
      const idToken = await (fresh ? renewSession(held.session, 0) : held.session.idToken());
      return { ok: true, databaseUrl: held.databaseUrl, idToken };
    } catch (error) {
      // What has no code is a store's refusal.
      return { ok: false, code: error?.code ?? REFRESH_CODES.STORE_FAILED };
    }
  }

  async function ask(projectId) {
    await pairingsOver(projectId);
    const held = live.get(projectId);
    if (held === undefined) return { ok: false, code: REFRESH_CODES.ABSENT };
    const { session } = held;
    try {
      await renewSession(session, RENEW_AFTER_MS);
    } catch (error) {
      return { ok: false, code: error?.code };
    }
    await serial(() => remember(projectId, session));
    return { ok: true, role: session.role, remembered: reflect(held) };
  }

  /** `keep`'s own work, for a caller whose turn it already is. */
  async function save({ session, identityId, entry, details }) {
    const kept = Object.freeze({ ...entry, name: '' });
    live.set(entry.project_id, Object.freeze({ ...kept, session, databaseUrl: details.database_url, consumerKey: consumerKeyOf(details, entry) }));
    try {
      const { identities: held } = must(await identities.list());
      if (!held.some(({ id }) => id === identityId)) {
        await endOrphan(identityId, kept);
        return null;
      }
      // First, so that a project whose details can't be saved can still be removed.
      await enlist(identityId, kept);
      must(await projectStore.putDetails(entry.project_id, details));
      // One project is one device here, whichever account it was paired with before.
      await unlist(entry.project_id, identityId);
      return true;
    } catch {
      // Shown: the page says that the phone could not save it.
      return false;
    }
  }

  /** Why the device `held` names may not be replaced yet, or null once it is over. */
  async function stillHeld(held) {
    if (held.session !== undefined) {
      try {
        await held.session.idToken();
        return { ok: true, saved: true };
      } catch (error) {
        return OVER.includes(error?.code) ? null : { ok: false, code: error?.code };
      }
    }
    if (held.refreshToken === undefined) return null;
    // A token that opens no session: the project is asked to end that device first.
    const { failed } = await signOutEverywhere({ projects: [held], fetch });
    return failed.some(({ code }) => code === REFRESH_CODES.NETWORK) ? { ok: false, code: REFRESH_CODES.NETWORK } : null;
  }

  /** `restore`'s own work, in its turn. */
  async function bringBack(projectId, offered) {
    if (pairings.size > 0) return { ok: false, code: REMOVALS.PAIRING };
    const listed = (await read()).find((one) => one.project_id === projectId);
    if ((listed ?? offered)?.endpoint === undefined) return { ok: false, code: REFRESH_CODES.UNREADABLE };
    // A token left here that no list names goes with the key below, and is sent
    // nowhere: the offer's host was not the one it was paired with, for all that is known.
    const held = listed ?? { ...offered, name: '' };
    const answered = await stillHeld(held);
    if (answered !== null) return answered;
    const { endpoint, identity, consumer_key_fingerprint, name } = held;
    const entry = { project_id: projectId, endpoint, identity, consumer_key_fingerprint, name };
    // Before anything is sent, or the project would admit a device this phone can't list.
    if (!(await list.hasRoom(identity, await withEntry(identity, entry)))) return { ok: false, code: PAIR_CODES.LIST_FULL };
    must(await projectStore.delete(projectId));
    must(await deviceKey.delete(projectId));
    const restored = await restoreProject({
      entry,
      identityId: identity,
      assertionFor,
      deviceKey,
      projectStore,
      fetch,
      onSaving: async () => must(await list.name(identity, [projectId])),
    });
    if (!restored.ok) {
      // It may have been named, and is not on this phone after all.
      if (listed === undefined) await unlist(projectId);
      return restored;
    }
    const saved = await save({ ...restored, identityId: identity });
    return saved === null ? { ok: false, code: PAIR_CODES.SIGNED_OUT_MEANWHILE } : { ok: true, saved };
  }

  return Object.freeze({
    /**
     * Every paired project once, as `signOutEverywhere` and the screens take it,
     * including one whose account was removed or whose token is gone. Projects
     * that a damaged store no longer names are one entry with a null
     * `project_id`. Throws when a store cannot be read: a sign-out must not miss one.
     */
    all: () => serial(read),

    /**
     * Whether the project still answers this phone: `{ ok, role, remembered }`, or
     * the session's refusal `code`. `remembered` is a promise of its own, `reflect`'s.
     */
    check(projectId) {
      return track(projectId, ask(projectId));
    },

    /**
     * What a project's database is read with now: `{ ok, databaseUrl, idToken }`,
     * or the session's refusal `code`. `fresh` asks the project for a new token.
     */
    access: (projectId, { fresh = false } = {}) => track(projectId, credentials(projectId, fresh)),

    /**
     * What an open project's commands are signed and its answers checked with,
     * `{ session, consumerKey }`, or null while it is not open. `consumerKey` is
     * null when this phone has none it can trust.
     */
    signer(projectId) {
      const held = live.get(projectId);
      return held === undefined ? null : { session: held.session, consumerKey: held.consumerKey };
    },

    /** Where `projectId` was paired, or null when no key of it is held. Throws when the phone cannot tell. */
    endpointOf: (projectId) => serial(async () => {
      const { lists: held } = await lists();
      // A code names no project: this only says whether the phone can be read.
      if (projectId === undefined) return null;
      const entry = live.get(projectId) ?? entriesOf(held).get(projectId);
      const stored = await projectStore.get(projectId);
      if (stored.code === REFRESH_CODES.ABSENT) return null;
      if (stored.code === REFRESH_CODES.STORE_FAILED) must(stored);
      if (entry?.endpoint !== undefined) return entry.endpoint;
      // Listed from now on, so that it can be removed.
      strays.add(projectId);
      throw new Error(REFRESH_CODES.UNREADABLE);
    }),

    /**
     * An account is about to be deleted: until the returned function is called, a
     * pairing or a restore that begins waits, or it would save the list again. Null
     * when a pairing is under way.
     */
    hold() {
      if (pairings.size > 0) return null;
      let over;
      holding = new Promise((resolve) => { over = resolve; });
      return () => {
        holding = null;
        over();
      };
    },

    /**
     * A pairing at `endpoint` begins. Until `end()` is called the project is not
     * asked and nothing is removed. `priorDeviceIdToken` is the ID token of the
     * device it replaces, or undefined. `signal` ends it too: it is aborted only
     * while nothing was sent, and the old device's token can take long to come.
     */
    async begin(endpoint, signal) {
      while (holding !== null) await holding;
      const audience = audienceOf(endpoint);
      let over;
      const pairing = { audience, over: new Promise((resolve) => { over = resolve; }) };
      pairings.add(pairing);
      const end = () => {
        pairings.delete(pairing);
        over();
      };
      signal?.addEventListener('abort', end, { once: true });
      if (signal?.aborted) end();
      const held = [...live.values()].find((one) => audienceOf(one.endpoint) === audience);
      try {
        // One that began before this pairing may still be rotating the token.
        await checks.get(held?.project_id);
        return { priorDeviceIdToken: await held?.session.idToken(), end };
      } catch {
        // The old device is then replaced on the phone alone.
        return { priorDeviceIdToken: undefined, end };
      }
    },

    /** Whether the phone can list one more project. An invitation's `project_id` may be missing. */
    hasRoom: (entry) => serial(async () => {
      const again = [...live.values()].find((one) => one.endpoint === entry.endpoint)?.project_id;
      return list.hasRoom(entry.identity, await withEntry(entry.identity, { ...entry, project_id: entry.project_id ?? again ?? LONGEST_ID, name: '' }));
    }),

    /** Name a project whose key is about to be saved, or throw. */
    name: (entry) => serial(async () => {
      must(await list.name(entry.identity, [entry.project_id]));
    }),

    /**
     * Keep what `pairProject` answered. Resolves to whether the phone will know
     * it after a restart, or to null when its account left the phone meanwhile
     * and the pairing was ended.
     */
    keep: (paired) => serial(() => save(paired)),

    /**
     * The projects one account's synced list names, `{ ok, entries }`, or the
     * `code` that says why it could not be read. Nothing is restored by asking, and
     * asking names no project.
     */
    async offered(identityId) {
      const held = await identities.idToken(identityId);
      if (!held.ok) return { ok: false, code: isLapsed(held) ? RESTORE_CODES.SIGN_IN_AGAIN : held.code };
      const answer = await readPairedList({ identityEndpoint: IDENTITY_SERVICE.url, idToken: held.idToken, fetch });
      if (!answer.ok) return answer;
      // The account whose list it is, which is the one that can prove itself for it.
      return { ok: true, entries: answer.entries.map((entry) => Object.freeze({ ...entry, identity: identityId })) };
    },

    /**
     * Take exactly `entry` off one account's synced list, for all the phones of the
     * account. Resolves to null once the list doesn't name it, or to the code that
     * says why it still may. A phone that has the project keeps it.
     */
    forget(identityId, entry) {
      const run = syncs.then(async () => {
        const code = await syncOne(identityId, entry, false);
        if (!isGone(code)) return code;
        // Paired again, it is to be saved again.
        synced.delete(entry.project_id);
        return null;
      });
      syncs = run.catch(() => null);
      return run;
    },

    /**
     * Delete one account's synced list, for all the phones of the account. Resolves
     * to null once it is gone, or to the code that says why it still may not be.
     */
    deleteSaved(identityId) {
      const run = syncs.then(async () => {
        const token = await identities.idToken(identityId);
        if (!token.ok) return isLapsed(token) ? RESTORE_CODES.SIGN_IN_AGAIN : token.code;
        const answer = await deletePairedList({ identityEndpoint: IDENTITY_SERVICE.url, idToken: token.idToken, fetch });
        if (!answer.ok) return answer.code;
        // The account may stay after all, and its projects are then to be saved again.
        synced.clear();
        return null;
      });
      syncs = run.catch(() => null);
      return run;
    },

    /**
     * Bring one project back as a new device with a key of its own: one this
     * phone lists and has no working session for, or one of `offered`'s entries.
     * Resolves to `{ ok, saved }`, `saved` being `keep`'s, or to `{ ok, code }`.
     * Throws when a store refuses.
     *
     * The whole of it is one turn, so that a pairing or a sign-out that comes
     * meanwhile waits for it and then finds the project.
     */
    async restore(projectId, offered) {
      while (holding !== null) await holding;
      return serial(() => bringBack(projectId, offered));
    },

    /**
     * Ask one project to end this phone's access, then forget it on the phone
     * whatever it answered. Resolves to one of `REMOVALS`. Throws when the phone
     * kept something. A pairing that begins meanwhile waits for it, at its
     * `endpointOf`.
     */
    remove: (projectId) => serial(async () => {
      if (pairings.size > 0) return REMOVALS.PAIRING;
      const project = (await read()).find((one) => one.project_id === projectId);
      let ending = REMOVALS.UNCONFIRMED;
      if (project === undefined || project.hasToken === false) ending = REMOVALS.NO_ACCESS;
      else {
        try {
          const { ok, failed } = await signOutEverywhere({ projects: [project], fetch });
          if (ok || failed[0].code === REFRESH_CODES.DEVICE_REVOKED) ending = REMOVALS.ENDED;
        } catch {
          // A surface's own listener threw, so the answer is lost and not claimed.
        }
      }
      await drop(projectId);
      await unlist(projectId);
      return ending;
    }),

    /**
     * Forget the credentials of them all, which is a sign-out's. `asked` is what
     * `all` answered when it began: a project paired since is left as it is. The
     * projects in `unconfirmed`, a set of ids, stay on the list: they may still
     * trust this phone, and the next sign-out must not claim otherwise. Throws
     * when a store refuses.
     *
     * shortcut: what a damaged store no longer names is said once and not kept,
     * until the keychain can be listed.
     */
    clear: (asked, unconfirmed) => serial(async () => {
      const { lists: held } = await lists();
      const since = new Set([...live].filter(([, one]) => !asked.includes(one)).map(([id]) => id));
      const stays = (id) => since.has(id) || unconfirmed.has(id);
      for (const id of new Set([...live.keys(), ...entriesOf(held).keys()])) if (!since.has(id)) await drop(id);
      for (const { id, entries } of held) {
        const others = entries.filter((one) => stays(one.project_id));
        must(await (others.length === 0 ? list.delete(id) : list.put(id, others)));
      }
      // Last: a list that stayed must still be found by the next try.
      must(await list.setIndexed(new Map(held.map(({ id, ids }) => [id, ids.filter(stays)]))));
    }),
  });
}
