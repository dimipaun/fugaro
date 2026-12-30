// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What every page over the home screen has: the phone's back control leaves it,
// and iOS, which reads no live region, is told what changed.

export function createPage({ React, View, AccessibilityInfo, BackHandler, Platform }) {
  const { createElement, useEffect } = React;

  const useSpoken = (spoken) => useEffect(() => {
    if (Platform.OS === 'ios' && spoken !== '') AccessibilityInfo.announceForAccessibility(spoken);
  }, [spoken]);

  /** Two pages drawn in one place need a `key` each: `onBack` is the one the page opened with. */
  function Page({ onBack, onLeave, spoken = '', children }) {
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
    return createElement(View, { style: { flex: 1 } }, children);
  }

  return { Page, useSpoken };
}
