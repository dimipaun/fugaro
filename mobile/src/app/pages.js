// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The app's own small pages: the menu, About, and a text another app shared.

import { STYLES, createKit } from '../kit/index.js';
import { SPEND_NOTICE } from '../mailbox/index.js';
import { CRASH_NOTICE, privacyLink } from '../telemetry/index.js';

/** The element types these pages use, in one place so a test can name them. */
export const PAGES = Object.freeze({
  BACK: 'fugaro.page.back',
  TITLE: 'fugaro.page.title',
  STATUS: 'fugaro.page.status',
  MENU: 'fugaro.menu',
  ACCOUNTS: 'fugaro.menu.accounts',
  OPEN_ABOUT: 'fugaro.menu.about',
  ABOUT: 'fugaro.about',
  CRASHES: 'fugaro.about.crashes',
  COSTS: 'fugaro.about.costs',
  PRIVACY: 'fugaro.about.privacy',
  VERSION: 'fugaro.about.version',
  SHARED: 'fugaro.shared',
  SHARED_TEXT: 'fugaro.shared.text',
  CLOSE: 'fugaro.shared.close',
});

export const NOT_OPENED = 'The page couldn’t be opened. Type its address in your browser.';
export const NOT_SENT = 'Fugaro can’t send this yet. Copy what you need: it’s gone when you close this page.';

/** Build the pages. `openUrl` is react-native's `Linking.openURL`, and `version` the app's own. */
export function createPages({ React, View, Text, Pressable, ScrollView, useSpoken, openUrl, version }) {
  const { createElement: h, useState } = React;
  const kit = createKit({ React, View, Text, Pressable, ScrollView, status: PAGES.STATUS });
  const types = { back: PAGES.BACK, title: PAGES.TITLE };

  function Menu({ scheme, onBack, onAccounts, onAbout }) {
    const { page, header, button } = kit(scheme);
    return page(
      PAGES.MENU,
      header(types, 'Menu', onBack),
      onAccounts === null ? null : button(PAGES.ACCOUNTS, 'Accounts', onAccounts),
      button(PAGES.OPEN_ABOUT, 'About', onAbout),
    );
  }

  function About({ scheme, onBack }) {
    const [failed, setFailed] = useState(false);
    useSpoken(failed ? NOT_OPENED : '');
    const { C, page, header, row, announce } = kit(scheme);
    const link = privacyLink();
    const open = async () => {
      setFailed(false);
      try {
        await openUrl(link.url);
      } catch {
        // A phone with no browser: the address is on the card.
        setFailed(true);
      }
    };
    const statement = (type, title, sentence) => h(
      View,
      { type, key: type, accessible: true, style: [STYLES.card, { gap: 2, backgroundColor: C.card, borderColor: C.line }] },
      h(Text, { style: [STYLES.value, { color: C.ink }] }, title),
      h(Text, { style: [STYLES.text, { color: C.muted }] }, sentence),
    );
    return page(
      PAGES.ABOUT,
      header(types, 'About', onBack),
      statement(PAGES.CRASHES, 'Crash reports', CRASH_NOTICE),
      statement(PAGES.COSTS, 'What a conversation costs', SPEND_NOTICE),
      row({
        type: PAGES.PRIVACY,
        name: 'Privacy policy',
        detail: link.url,
        ...(link.openable ? { state: 'Open', color: C.accent, onPress: open, role: 'link' } : {}),
      }),
      failed ? h(View, { key: 'failed' }, announce(NOT_OPENED)) : null,
      row({ type: PAGES.VERSION, name: 'Version', state: version }),
    );
  }

  /** What another app shared. `notice` says that a share could not be read; an earlier one's `text` may still be here. */
  function Shared({ scheme, text, notice, onClose }) {
    const { C, page, header, button, announce } = kit(scheme);
    return page(
      PAGES.SHARED,
      header(types, 'Shared text', onClose),
      notice === null ? null : h(View, { key: 'notice' }, announce(notice)),
      text === '' ? null : h(View, { key: 'unsent' }, announce(NOT_SENT)),
      text === '' ? null : h(
        View,
        { key: 'text', style: [STYLES.card, { backgroundColor: C.card, borderColor: C.line }] },
        h(Text, { type: PAGES.SHARED_TEXT, selectable: true, style: [STYLES.text, { color: C.ink }] }, text),
      ),
      h(View, { key: 'spacer', style: STYLES.spacer }),
      button(PAGES.CLOSE, 'Close', onClose),
    );
  }

  return Object.freeze({ Menu, About, Shared });
}
