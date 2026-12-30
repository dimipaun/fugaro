// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The paired projects, the pairing, the accounts and the sign-in, put together:
// the home screen, and the pages over it. The entry passes in the device, so what
// is drawn, and what the phone's back control does, is tested here.

import { IdentitySessionStore } from '../accounts/index.js';
import { createAccounts, createAccountsScreen } from '../accounts-screen/index.js';
import { createProjectConnections, createRunCancels } from '../connection/index.js';
import { PairedListStore } from '../continuity/index.js';
import { STALE_AFTER_MS } from '../feed/index.js';
import { IdentityStore, createAssertionFor } from '../identity/index.js';
import { createPairedProjects, createPairing, createPairingScreen, createScanner, isPageOpen, watchInviteLinks } from '../pairing-screen/index.js';
import { createPasswordScreen } from '../password-screen/index.js';
import { createProjects, createProjectsScreen, createRunPage } from '../projects-screen/index.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { ProjectSessionStore } from '../session/refresh.js';

/**
 * Build the pages.
 *
 * @param {object} options
 * @param {object} options.React `createElement` and the hooks
 * @param {object} options.native react-native's components and modules, and `useColorScheme`
 * @param {Function} options.first `createFirstScreen`'s answer, drawn while no project is paired
 * @param {object} options.shell `createPage`'s answer
 * @param {Function} options.guard the startup's `guard(what, run)`
 * @param {object} options.keychain the secure-store port
 * @param {object} options.settings the settings port
 * @param {object} options.linking Expo's native linking module
 * @param {object} options.ed25519 the Ed25519 primitive
 * @param {string} options.apiKey the identity service's
 * @param {Function} options.fetch the platform's `fetch`
 * @param {Function} options.loadCamera answers the `expo-camera` module, or throws
 */
export function createPairingPages({ React, native, first, shell, guard, keychain, settings, linking, ed25519, apiKey, fetch, loadCamera }) {
  const { createElement, useEffect, useMemo, useState, useSyncExternalStore } = React;
  const { AppState, useColorScheme } = native;
  const { Page, useSpoken } = shell;

  /** A controller as everything here calls it: what a press throws, now or later, is drawn. */
  const guarded = (what, controller) => Object.fromEntries(
    Object.entries(controller).map(([name, member]) => [
      name,
      // `guard` runs its step with no arguments, and a press has some.
      typeof member === 'function' ? (...args) => guard(what, () => member(...args))() : member,
    ]),
  );

  const identities = new IdentityStore({ settings, sessions: new IdentitySessionStore(keychain), apiKey });
  const deviceKey = new DeviceKeyStore({ port: keychain, ed25519 });
  const projectStore = new ProjectSessionStore(keychain);
  const assertionFor = createAssertionFor({ identities, fetch });
  const projects = createPairedProjects({ identities, list: new PairedListStore({ port: keychain }), projectStore, deviceKey, assertionFor, fetch });
  const connections = createProjectConnections({ access: projects.access, fetch, AppState });
  const cancels = createRunCancels({ projects, ed25519, fetch, AppState });
  const remove = (id) => {
    connections.stop(id);
    cancels.drop(id);
    return projects.remove(id);
  };
  const scanner = createScanner({ React, AppState, Linking: native.Linking, load: loadCamera });
  const pairs = createPairing({
    ports: { identities, assertionFor, deviceKey, projectStore, ed25519, fetch },
    projects,
    scanner,
    onProjects: (id) => paired.paired(id),
  });
  const pairing = guarded('pairing this phone', pairs);
  // Not guarded: whoever asks for a sign-in shows its failure.
  const signIns = { onAdd: () => pairs.signIn(), onSignInAgain: pairs.signInAgain };
  const accountsOf = createAccounts({
    identities,
    projects: projects.all,
    forgetProjects: projects.clear,
    endProject: remove,
    saved: { read: projects.offered, erase: projects.deleteSaved, hold: projects.hold },
    fetch,
    ...signIns,
    onChanged: () => paired.refresh(),
  });
  const accounts = guarded('the accounts', {
    ...accountsOf,
    // A sign-out among them, and no project's page is drawn under the accounts.
    confirm() {
      connections.stopAll();
      cancels.dropAll();
      return accountsOf.confirm();
    },
  });
  const paired = guarded('the projects', createProjects({ identities, projects: { ...projects, remove }, ...signIns }));
  watchInviteLinks({ linking, onLink: pairing.open });

  const primitives = { ...native, React };
  const pairingScreen = createPairingScreen({ ...primitives, pairing, Camera: scanner?.View });
  const projectsScreen = createProjectsScreen({ ...primitives, projects: paired });
  const RunPage = createRunPage({ ...primitives, Page, openUrl: (url) => native.Linking.openURL(url) });
  const accountsScreen = createAccountsScreen({ ...primitives, accounts, onBack: pairing.back });

  function Accounts() {
    useEffect(() => {
      accounts.refresh();
    }, []);
    return accountsScreen(useSyncExternalStore(accounts.subscribe, accounts.state), useColorScheme());
  }

  function SignIn({ visit }) {
    const screen = useMemo(() => createPasswordScreen({ ...primitives, signIn: guarded('signing in', visit) }), [visit]);
    return screen(useSyncExternalStore(visit.subscribe, visit.state), useColorScheme());
  }

  function PairingPage({ state }) {
    const scheme = useColorScheme();
    let page;
    if (state.visit !== null) page = createElement(SignIn, { visit: state.visit });
    else if (isPageOpen({ ...state, accounts: false })) page = pairingScreen.page(state, scheme);
    else page = createElement(Accounts);
    const spoken = state.visit === null ? pairingScreen.spoken(state) : '';
    return createElement(Page, { onBack: pairing.back, onLeave: pairing.leave, spoken }, page);
  }

  const cancelOf = (id, run) => ({
    project: id,
    state: cancels.state(id, run),
    onConfirm: (one, ids) => cancels.confirm(id, one, ids),
    onRetry: (one) => cancels.retry(id, one),
  });

  function ProjectPage({ state }) {
    const scheme = useColorScheme();
    const { id, busy, session } = state.rows.find((row) => row.id === state.open);
    const connection = useSyncExternalStore(connections.subscribe, () => connections.state(id));
    const [, setLooked] = useState(0);
    /** The run whose page is open, as it was when it was pressed. */
    const [opened, setOpened] = useState(null);
    useEffect(() => {
      // Back in front, what was read before is drawn as old until the project answers.
      const watched = AppState.addEventListener('change', (to) => {
        if (to === 'active') setLooked(Date.now());
      });
      return () => {
        watched.remove();
        connections.stop(id);
      };
    }, [id]);
    // With `session`, because a row that was asked again is a reason to try a connection that is over again.
    useEffect(() => {
      if (busy) connections.stop(id);
      else connections.start(id);
    }, [id, busy, session]);
    const { readAt } = connection;
    // A read that hangs publishes nothing, and what was read is old all the same.
    useEffect(() => {
      if (readAt === null) return undefined;
      const timer = setTimeout(() => setLooked(Date.now()), Math.max(readAt + STALE_AFTER_MS - Date.now(), 0) + 1);
      return () => clearTimeout(timer);
    }, [readAt]);
    const now = Date.now();
    const found = projectsScreen.found(state, connection, now);
    const shows = found.data !== null;
    useEffect(() => {
      // Or a project that is brought back would open the run again by itself.
      if (!shows) setOpened(null);
    }, [shows]);
    const run = shows && opened?.id === id ? opened : null;
    const isOpen = run !== null;
    useEffect(() => (isOpen ? cancels.watch(id) : undefined), [id, isOpen]);
    useSyncExternalStore(cancels.subscribe, cancels.version);
    return createElement(
      Page,
      { onBack: paired.close, spoken: run === null ? projectsScreen.spoken(state, connection, now) : '' },
      // Hidden and not removed under a run, so that it is where it was left.
      createElement(
        native.View,
        { key: 'project', style: run === null ? { flex: 1 } : { display: 'none' } },
        projectsScreen.page(state, scheme, { connection, now, onOpen: (one) => setOpened({ id, run: one, readAt: connection.readAt }) }),
      ),
      run === null ? null : createElement(RunPage, { key: `${run.run.slug}/${run.run.run}`, scheme, opened: run, found, readAt: connection.readAt, now, cancel: cancelOf(id, run.run.run), onBack: () => setOpened(null) }),
    );
  }

  const usePaired = () => useSyncExternalStore(paired.subscribe, paired.state);

  // Mounted behind every page, so this is where the projects are read: at a
  // start, and when the app is in front again.
  function Home({ onMenu }) {
    const scheme = useColorScheme();
    const state = usePaired();
    useEffect(() => {
      paired.refresh();
      const watched = AppState.addEventListener('change', (now) => {
        if (now === 'active') paired.resume();
      });
      return () => watched.remove();
    }, []);
    useSpoken(state.open === null ? projectsScreen.spoken(state) : '');
    const onScan = pairs.canScan ? () => pairing.scan() : null;
    if (state.rows.length > 0) return projectsScreen.list(state, scheme, { onMenu, onPair: onScan });
    return first({
      scheme,
      onMenu,
      onScan,
      saved: projectsScreen.saved(state, scheme),
      loading: state.status === 'loading',
      unreadable: state.status === 'unreadable',
    });
  }

  return Object.freeze({
    /** The paired projects' connections, which a project's page starts and stops. */
    connections,
    /** The cancels that were sent, which a removal and a sign-out forget. */
    cancels,
    home: ({ onMenu }) => createElement(Home, { key: 'home', onMenu }),
    openAccounts: () => pairing.openAccounts(),
    /** The open pairing step, sign-in or accounts page, or null. */
    usePage() {
      const state = useSyncExternalStore(pairing.subscribe, pairing.state);
      return isPageOpen(state) ? createElement(PairingPage, { key: 'pairing', state }) : null;
    },
    useProjectPage() {
      const state = usePaired();
      return state.open === null ? null : createElement(ProjectPage, { key: 'project', state });
    },
  });
}
