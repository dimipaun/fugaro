// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The first screen of a phone with no paired project, and the demo's front door
// (owner ruling of 2026-10-19): a store reviewer has no project to pair with, so
// the demo is offered beside the pairing, never behind it
// (`docs/mobile/play-review-access.md` promises "no account, sign-in or network").

import { TRY_DEMO } from '../demo/index.js';
import { STYLES, createKit } from '../kit/index.js';

/** The element types this screen uses, in one place so a test can name them. */
export const FIRST_SCREEN = Object.freeze({
  ROOT: 'fugaro.first',
  MENU: 'fugaro.first.menu',
  LOGO: 'fugaro.first.logo',
  TITLE: 'fugaro.first.title',
  LEAD: 'fugaro.first.lead',
  SCAN: 'fugaro.first.scan',
  TRY_DEMO: 'fugaro.first.try-demo',
  INVITED: 'fugaro.first.invited',
});

export const APP_TITLE = 'Fugaro';
export const LEAD = 'Pair this phone with a project to follow its runs.';
export const INVITED = 'New to a project? Open the invitation link your admin sent you.';

/** Said only by a build that cannot pair, which is the one it is true of. */
export const NO_INSTALLATION = 'This build can’t pair with a project. You can only try the demo.';

const LOGO = Object.freeze({ width: 84, height: 84, borderRadius: 20 });

/**
 * Build the screen. `logo` is the image's source.
 *
 * It is drawn from `{ scheme, onMenu, canPair, onScan, saved, loading, unreadable }`:
 * `onScan` is null in a build with no camera, and `saved` is what the projects
 * have to say here, or null.
 */
export function createFirstScreen({ React, View, Text, Pressable, ScrollView, Image, logo, onTryDemo }) {
  if (typeof onTryDemo !== 'function') throw new TypeError('createFirstScreen needs what the demo control does');
  const h = React.createElement;
  const S = FIRST_SCREEN;
  const kit = createKit({ React, View, Text, Pressable, ScrollView });

  return function FirstScreen({ scheme, onMenu, canPair = true, onScan = null, saved = null, loading = false, unreadable = false }) {
    const { C, page, button, menu, note } = kit(scheme);
    // Neither sentence is true of a phone whose projects are not known yet.
    const lead = canPair ? LEAD : NO_INSTALLATION;
    return page(
      S.ROOT,
      h(View, { key: 'top', style: [STYLES.top, { justifyContent: 'flex-end' }] }, menu(S.MENU, onMenu)),
      h(
        View,
        { key: 'middle', style: STYLES.middle },
        h(Image, { type: S.LOGO, source: logo, style: LOGO, accessible: false }),
        h(Text, { type: S.TITLE, accessibilityRole: 'header', style: [STYLES.heading, { color: C.ink }] }, APP_TITLE),
        loading || unreadable ? null : note(S.LEAD, lead),
      ),
      saved,
      ...(loading ? [] : [
        // The saved projects, when there are any, are the way back in and lead.
        onScan === null ? null : button(S.SCAN, 'Scan a code', onScan, saved === null),
        button(S.TRY_DEMO, TRY_DEMO, onTryDemo),
        canPair ? note(S.INVITED, INVITED) : null,
      ]),
    );
  };
}
