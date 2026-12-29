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
// The list is written for this device only. Whether a project's list may sync is
// that project's switch, which the pair answer does not carry (S8's to read).

import { audienceOf } from '../../../shared/mobile-session/index.js';
import { REFRESH_CODES, wirePolicyOf } from '../session/refresh.js';
import { createProjectSession, renewSession, signOutEverywhere } from '../session/index.js';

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

/** What a project the phone cannot name is called, after "didn’t confirm: ". */
const LOST_NAME = 'any the phone can no longer list';

/**
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {object} options.list the `PairedListStore`
 * @param {object} options.projectStore the `ProjectSessionStore`
 * @param {object} options.deviceKey the `DeviceKeyStore`
 * @param {Function} options.fetch the platform's `fetch`
 */
export function createPairedProjects({ identities, list, projectStore, deviceKey, fetch }) {
  /** The open sessions, by project id, each with its list entry. */
  const live = new Map();
  /** Projects whose key was found on the phone and whose entry was not. */
  const strays = new Set();
  /** The pairings under way: each its endpoint's `audience`, and `over`, which resolves as it ends. */
  const pairings = new Set();
  /** The newest `check` of each project, by project id. */
  const checks = new Map();
  let queue = Promise.resolve();

  /** Run `change` after every change before it. */
  function serial(change) {
    const run = queue.then(change);
    queue = run.catch(() => {
      // The caller has it; the next change must still run.
    });
    return run;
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
        live.set(id, Object.freeze({ ...entry, session: built.session }));
        return live.get(id);
      }
    }
    // S8 joins here: with no token on the phone, `restoreProject` is what brings the project back.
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

  async function ask(projectId) {
    // A session that rotates while its project is paired again would write its
    // successor over the new token.
    for (const { audience, over } of [...pairings]) if (audience === audienceOf(live.get(projectId)?.endpoint)) await over;
    const session = live.get(projectId)?.session;
    if (session === undefined) return { ok: false, code: REFRESH_CODES.ABSENT };
    try {
      await renewSession(session, RENEW_AFTER_MS);
    } catch (error) {
      return { ok: false, code: error?.code };
    }
    await serial(() => remember(projectId, session));
    return { ok: true, role: session.role };
  }

  return Object.freeze({
    /**
     * Every paired project once, as `signOutEverywhere` and the screens take it,
     * including one whose account was removed or whose token is gone. Projects
     * that a damaged store no longer names are one entry with a null
     * `project_id`. Throws when a store cannot be read: a sign-out must not miss one.
     */
    all: () => serial(read),

    /** Whether the project still answers this phone: `{ ok, role }`, or the session's refusal `code`. */
    check(projectId) {
      const answer = ask(projectId);
      checks.set(projectId, answer);
      return answer;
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
     * A pairing at `endpoint` begins. Until `end()` is called the project is not
     * asked and nothing is removed. `priorDeviceIdToken` is the ID token of the
     * device it replaces, or undefined.
     */
    async begin(endpoint) {
      const audience = audienceOf(endpoint);
      let over;
      const pairing = { audience, over: new Promise((resolve) => { over = resolve; }) };
      pairings.add(pairing);
      const end = () => {
        pairings.delete(pairing);
        over();
      };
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
    keep: ({ session, identityId, entry, details }) => serial(async () => {
      const kept = Object.freeze({ ...entry, name: '' });
      live.set(entry.project_id, Object.freeze({ ...kept, session }));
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
    }),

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
