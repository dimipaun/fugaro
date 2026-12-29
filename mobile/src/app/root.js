// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The app's shell: the room the phone's bars take, the demo's banner, and which
// one screen is drawn. What a screen holds is the screen's own.
//
// **The banner is here and not in the demo's screen** (owner ruling of
// 2026-10-19): every screen a reviewer sees while the demo is on says that it is
// sample data and offers the way out, a screen added later included.
//
// React and react-native are arguments, as in every module under `src/`, so the
// tree is tested with no device.

import { DEMO_BANNER, LEAVE_DEMO } from '../demo/index.js';
import { ON_PRIMARY, STYLES, paletteOf } from '../kit/index.js';
import { NOT_SENT } from './pages.js';

/** The element types the shell uses, in one place so a test can name them. */
export const SHELL = Object.freeze({
  ROOT: 'fugaro.app',
  BANNER: 'fugaro.banner',
  LEAVE: 'fugaro.banner.leave',
  HOME: 'fugaro.home',
});

const BANNER = Object.freeze({
  ...STYLES.primary, flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', marginHorizontal: 16, marginTop: 8, borderRadius: 13, paddingLeft: 12,
});

/**
 * Build the root component.
 *
 * @param {object} options
 * @param {object} options.React `createElement` and `useState`
 * @param {object} options.native react-native's components, `useColorScheme`,
 *   and the safe-area package's `SafeAreaView`
 * @param {Function} options.useDemo a hook: the demo's state
 * @param {Function} options.useShared a hook: what another app shared, as
 *   `{ text, notice, onClose }`, or null. It is called on every screen, so that
 *   no share is missed.
 * @param {Function} options.usePage a hook: the open pairing, account or sign-in page, or null
 * @param {Function} options.useProjectPage a hook: the open project's page, or null
 * @param {Function} options.home draws the home screen, given `{ scheme, onMenu }`
 * @param {Function} options.Demo the demo's screen
 * @param {object} options.pages `createPages`'s answer
 * @param {Function} options.Page `createPage`'s
 * @param {Function|null} options.onAccounts opens the accounts, or null in a build that has none
 * @param {Function} options.onLeaveDemo the demo controller's `leave`
 */
export function createRoot({ React, native, useDemo, useShared, usePage, useProjectPage, home, Demo, pages, Page, onAccounts, onLeaveDemo }) {
  const { createElement: h, useState } = React;
  const { View, Text, Pressable, SafeAreaView, StatusBar, useColorScheme } = native;

  return function Root() {
    const scheme = useColorScheme();
    const demo = useDemo();
    const shared = useShared();
    const pairing = usePage();
    const project = useProjectPage();
    /** The open one of the app's own pages: `menu`, `about` or null. */
    const [own, setOwn] = useState(null);
    const close = () => setOwn(null);

    const ownPage = (key, Body, props) => h(Page, { key, onBack: props.onBack ?? props.onClose, spoken: props.spoken ?? '' }, h(Body, { scheme, ...props }));

    /** One page at a time. A pairing goes first, because leaving it drops the invitation; a share was just asked for. */
    function open() {
      if (pairing !== null && !demo.active) return pairing;
      if (shared !== null) return ownPage('shared', pages.Shared, { ...shared, spoken: [shared.notice, shared.text === '' ? null : NOT_SENT].filter(Boolean).join(' ') });
      if (demo.active) return h(Demo, { key: 'demo', state: demo, scheme });
      if (project !== null) return project;
      if (own === 'about') return ownPage('about', pages.About, { onBack: close });
      if (own === null) return null;
      return ownPage('menu', pages.Menu, {
        onBack: close,
        onAccounts: onAccounts === null ? null : () => {
          close();
          onAccounts();
        },
        onAbout: () => setOwn('about'),
      });
    }
    const page = open();

    return h(
      SafeAreaView,
      { type: SHELL.ROOT, style: { flex: 1, backgroundColor: paletteOf(scheme).page } },
      h(StatusBar, { key: 'status', barStyle: scheme === 'light' ? 'dark-content' : 'light-content' }),
      demo.active ? h(
        View,
        { type: SHELL.BANNER, key: 'banner', style: BANNER },
        h(Text, { style: [STYLES.label, { color: ON_PRIMARY }] }, DEMO_BANNER),
        h(
          Pressable,
          { type: SHELL.LEAVE, onPress: onLeaveDemo, accessibilityRole: 'button', accessibilityLabel: 'Leave the demo', style: [STYLES.target, { paddingHorizontal: 12 }] },
          h(Text, { style: [STYLES.label, { color: ON_PRIMARY }] }, LEAVE_DEMO),
        ),
      ) : h(
        // Hidden and not removed under a page: the projects are read from here.
        View,
        { type: SHELL.HOME, key: 'home', style: page === null ? { flex: 1 } : { display: 'none' } },
        home({ scheme, onMenu: () => setOwn('menu') }),
      ),
      page,
    );
  };
}
