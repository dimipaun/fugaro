// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The paired projects, the pairing, the accounts and the sign-in, put together:
// the first screen's part (`home`) and the page over it (`usePage`). The entry
// passes in the device, so what is drawn, and what the phone's back control
// does, is tested here.

import { IdentitySessionStore } from '../accounts/index.js';
import { createAccounts, createAccountsScreen } from '../accounts-screen/index.js';
import { PairedListStore } from '../continuity/index.js';
import { IdentityStore, createAssertionFor } from '../identity/index.js';
import { createPairedProjects, createPairing, createPairingScreen, createScanner, isPageOpen, watchInviteLinks } from '../pairing-screen/index.js';
import { createPasswordScreen } from '../password-screen/index.js';
import { createProjects, createProjectsScreen } from '../projects-screen/index.js';
import { DeviceKeyStore } from '../session/devicekey.js';
import { ProjectSessionStore } from '../session/refresh.js';

/**
 * Build the pages.
 *
 * @param {object} options
 * @param {object} options.React `createElement` and the hooks
 * @param {object} options.native react-native's components and modules, and `useColorScheme`
 * @param {Function} options.guard the startup's `guard(what, run)`
 * @param {object} options.keychain the secure-store port
 * @param {object} options.settings the settings port
 * @param {object} options.linking Expo's native linking module
 * @param {object} options.ed25519 the Ed25519 primitive
 * @param {string} options.apiKey the identity service's
 * @param {Function} options.fetch the platform's `fetch`
 * @param {Function} options.loadCamera answers the `expo-camera` module, or throws
 */
export function createPairingPages({ React, native, guard, keychain, settings, linking, ed25519, apiKey, fetch, loadCamera }) {
  const { createElement, useEffect, useMemo, useSyncExternalStore } = React;
  const { AccessibilityInfo, AppState, BackHandler, Platform, SafeAreaView, StatusBar, View, useColorScheme } = native;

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
  const accounts = guarded('the accounts', createAccounts({
    identities,
    projects: projects.all,
    forgetProjects: projects.clear,
    endProject: projects.remove,
    saved: { read: projects.offered, erase: projects.deleteSaved, hold: projects.hold },
    fetch,
    ...signIns,
    onChanged: () => paired.refresh(),
  }));
  const paired = guarded('the projects', createProjects({ identities, projects, ...signIns }));
  watchInviteLinks({ linking, onLink: pairing.open });

  const primitives = { ...native, React };
  const pairingScreen = createPairingScreen({ ...primitives, pairing, Camera: scanner?.View });
  const projectsScreen = createProjectsScreen({ ...primitives, projects: paired });
  const accountsScreen = createAccountsScreen({ ...primitives, accounts, onBack: pairing.back });

  function Accounts() {
    useEffect(() => {
      accounts.refresh();
    }, []);
    return accountsScreen(useSyncExternalStore(accounts.subscribe, accounts.state));
  }

  function SignIn({ visit }) {
    const screen = useMemo(() => createPasswordScreen({ ...primitives, signIn: guarded('signing in', visit) }), [visit]);
    return screen(useSyncExternalStore(visit.subscribe, visit.state));
  }

  /** Tell iOS what changed: it reads no live region. */
  const useSpoken = (spoken) => useEffect(() => {
    if (Platform.OS === 'ios' && spoken !== '') AccessibilityInfo.announceForAccessibility(spoken);
  }, [spoken]);

  /** A whole page, and what the phone's back control does on it. */
  function Page({ onBack, onLeave, spoken, children }) {
    useEffect(() => {
      const pressed = BackHandler.addEventListener('hardwareBackPress', () => {
        onBack();
        return true;
      });
      return () => {
        pressed.remove();
        onLeave?.();
      };
    }, []);
    useSpoken(spoken);
    // shortcut: react-native's own SafeAreaView is deprecated, replace it when a safe-area package is added.
    return Platform.OS === 'ios'
      ? createElement(SafeAreaView, { style: { flex: 1 } }, children)
      : createElement(View, { style: { flex: 1, paddingTop: StatusBar.currentHeight } }, children);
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

  const ProjectPage = ({ state }) => createElement(
    Page,
    { onBack: paired.close, spoken: projectsScreen.spoken(state) },
    projectsScreen.page(state, useColorScheme()),
  );

  const usePaired = () => useSyncExternalStore(paired.subscribe, paired.state);

  // Mounted behind every page, so this is where the projects are read: at a
  // start, and when the app is in front again.
  function Home() {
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
    return createElement(View, null, projectsScreen.home(state, scheme), pairingScreen.home(scheme));
  }

  return Object.freeze({
    home: () => createElement(Home, { key: 'pairing' }),
    usePage() {
      const state = useSyncExternalStore(pairing.subscribe, pairing.state);
      const projectsState = usePaired();
      if (isPageOpen(state)) return createElement(PairingPage, { state });
      return projectsState.open === null ? null : createElement(ProjectPage, { state: projectsState });
    },
    /** Whether the phone is known to have no paired project. */
    useEmpty() {
      const { status, rows } = usePaired();
      return status === 'ready' && rows.length === 0;
    },
  });
}
