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

  return Object.freeze({
    /**
     * Every paired project, as `signOutEverywhere` and the accounts screen take
     * it. Throws when a list cannot be read: a sign-out must not miss one.
     *
     * shortcut: a project whose account was removed is missed after a restart,
     * until S7 keeps a list that does not depend on the accounts.
     */
    async all() {
      const listed = await identities.list();
      if (!listed.ok) throw new Error(listed.code);
      const read = await Promise.all(listed.identities.map(({ id }) => list.read(id)));
      const unread = read.find((one) => !one.ok);
      if (unread !== undefined) throw new Error(unread.code);
      const stored = read.flatMap((one) => one.entries).filter((entry) => !live.has(entry.project_id));
      return [...live.values(), ...await Promise.all(stored.map(async (entry) => ({
        ...entry,
        // Undefined when it cannot be read, which the revoke then reports as failed.
        refreshToken: (await projectStore.get(entry.project_id)).token,
        sign: async (message) => (await deviceKey.sign(entry.project_id, message)).signature,
      })))];
    },

    /** Where `projectId` was paired, or null. An unreadable list holds no project that works. */
    async endpointOf(projectId) {
      const held = live.get(projectId);
      if (held !== undefined) return held.endpoint;
      const listed = await identities.list();
      if (!listed.ok) return null;
      for (const { id } of listed.identities) {
        const read = await list.read(id);
        const entry = read.ok ? read.entries.find((one) => one.project_id === projectId) : undefined;
        if (entry !== undefined) return entry.endpoint;
      }
      return null;
    },

    /** Keep what `pairProject` answered. Resolves to whether the phone will know it after a restart. */
    async keep({ session, identityId, entry }) {
      live.set(entry.project_id, Object.freeze({ ...entry, name: '', session }));
      const held = await list.read(identityId);
      if (!held.ok) return false;
      const others = held.entries.filter((one) => one.project_id !== entry.project_id);
      return (await list.put(identityId, [...others, { ...entry, name: '' }])).ok;
    },
  });
}
