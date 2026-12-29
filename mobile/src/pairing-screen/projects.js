// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects this phone has paired: the live sessions of this run, and the
// list on the phone (`PairedListStore`) for the ones paired before it.
//
// The list is written for this device only. Whether a project's list may sync is
// that project's switch, which the pair answer does not carry (S8's to read).

/**
 * @param {object} options
 * @param {object} options.identities the `IdentityStore`
 * @param {object} options.list the `PairedListStore`
 * @param {object} options.projectStore the `ProjectSessionStore`
 * @param {object} options.deviceKey the `DeviceKeyStore`
 */
export function createPairedProjects({ identities, list, projectStore, deviceKey }) {
  /** This run's sessions, by project id. */
  const live = new Map();

  /** Throws the code of a store that refused. What is held is never guessed. */
  const must = (answer) => {
    if (!answer.ok) throw new Error(answer.code);
    return answer;
  };

  /** Each account's own list, as `{ id, entries }`. Throws when one cannot be read. */
  async function lists() {
    const { identities: held } = must(await identities.list());
    return Promise.all(held.map(async ({ id }) => ({ id, entries: must(await list.read(id)).entries })));
  }

  /** Take `projectId` off every account's list but `except`'s. */
  async function unlist(projectId, except) {
    for (const { id, entries } of await lists()) {
      const others = entries.filter((one) => one.project_id !== projectId);
      if (id !== except && others.length !== entries.length) must(await list.put(id, others));
    }
  }

  /** Forget a project's credentials: its session, its token and its key. */
  async function drop(projectId) {
    live.delete(projectId);
    must(await projectStore.delete(projectId));
    must(await deviceKey.delete(projectId));
  }

  return Object.freeze({
    /**
     * Every paired project once, as `signOutEverywhere` and the accounts screen
     * take it. Throws when a list cannot be read: a sign-out must not miss one.
     *
     * shortcut: a project whose account was removed is missed after a restart,
     * until S7 keeps a list that does not depend on the accounts.
     */
    async all() {
      const stored = new Map((await lists()).flatMap(({ entries }) => entries).map((entry) => [entry.project_id, entry]));
      for (const projectId of live.keys()) stored.delete(projectId);
      return [...live.values(), ...await Promise.all([...stored.values()].map(async (entry) => ({
        ...entry,
        // Undefined when it cannot be read, which the revoke then reports as failed.
        refreshToken: (await projectStore.get(entry.project_id)).token,
        sign: async (message) => (await deviceKey.sign(entry.project_id, message)).signature,
      })))];
    },

    /** Where `projectId` was paired, or null. Throws when the phone cannot tell. */
    async endpointOf(projectId) {
      const held = live.get(projectId);
      if (held !== undefined) return held.endpoint;
      const entries = (await lists()).flatMap((one) => one.entries);
      return entries.find((one) => one.project_id === projectId)?.endpoint ?? null;
    },

    /**
     * The ID token of this run's device at `endpoint`, for a pairing that
     * replaces it, or undefined. After a restart there is none: the key that a
     * token is exchanged with came with the pairing answer and is not stored.
     */
    async idTokenAt(endpoint) {
      const held = [...live.values()].find((one) => one.endpoint === endpoint);
      try {
        return await held?.session.idToken();
      } catch {
        // The old device is then replaced on the phone alone.
        return undefined;
      }
    },

    /** Keep what `pairProject` answered. Resolves to whether the phone will know it after a restart. */
    async keep({ session, identityId, entry }) {
      live.set(entry.project_id, Object.freeze({ ...entry, name: '', session }));
      try {
        const { entries } = must(await list.read(identityId));
        const others = entries.filter((one) => one.project_id !== entry.project_id);
        must(await list.put(identityId, [...others, { ...entry, name: '' }]));
        // One project is one device here, whichever account it was paired with before.
        await unlist(entry.project_id, identityId);
        return true;
      } catch {
        // Shown: the page says that the phone could not save it.
        return false;
      }
    },

    /** Forget one project on this phone. Throws when a store refuses. The project itself is not told. */
    async remove(projectId) {
      await drop(projectId);
      await unlist(projectId);
    },

    /** Forget them all, which is a sign-out's. Throws when a store refuses. */
    async clear() {
      const held = await lists();
      for (const projectId of new Set([...live.keys(), ...held.flatMap(({ entries }) => entries.map((one) => one.project_id))])) await drop(projectId);
      for (const { id } of held) must(await list.delete(id));
    },
  });
}
