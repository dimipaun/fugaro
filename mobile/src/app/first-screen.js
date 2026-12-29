// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The app's first screen, and the demo's front door (owner ruling of
// 2026-10-19).
//
// **Why it carries the demo.** The owner's ruling is that a reviewer, who has no
// project to pair with, must be able to reach everything the app shows, through
// a "Try the demo" control that works with no setup. The pairing's own part
// (`pairingScreen`) is drawn above that control and never instead of it. A build
// that cannot pair passes nothing, and the screen then says so.
//
// **The "ask your admin" sentence (docs/mobile-auth, Task P4; the spec's step
// 5).** Whoever has no invitation is told who can give one, whatever the reason
// they have none. It is not drawn from a refusal: no code this app answers with
// means "the project would not have this person", so `createFirstScreen` refuses
// an option it does not know, and nothing here reads an allowlist.
//
// **What the sentence may never do.** It may not stand in front of the demo. The
// demo is the path for exactly the people this sentence is about -- a reviewer
// with no project to pair with among them -- so it is drawn BESIDE
// the control and the control is drawn either way
// (`docs/mobile/play-review-access.md` promises Play's reviewers "no account,
// sign-in or network", and `src/demo/safety.test.js` holds that promise).

import { TRY_DEMO } from '../demo/index.js';

/** The element types this screen uses, in one place so a test can name them. */
export const FIRST_SCREEN = Object.freeze({
  ROOT: 'fugaro.first',
  PAIRING_SLOT: 'fugaro.first.pairing-slot',
  TRY_DEMO: 'fugaro.first.try-demo',
  HINT: 'fugaro.first.demo-hint',
  ASK_YOUR_ADMIN: 'fugaro.first.ask-your-admin',
});

/** The options this screen takes, so a caller cannot hand it one it does not use
 * and believe it wired something (the header's "Why it is not drawn from a
 * refusal": a pairing flow's refusal is exactly such an option). */
const OPTIONS = Object.freeze(['React', 'View', 'Text', 'Pressable', 'onTryDemo', 'pairingScreen']);

/** The words "ask your admin" are the spec's and the owner-run check's, kept verbatim. */
export const ASK_YOUR_ADMIN = 'No invitation? Then ask your admin for one.';

/** Said only by a build with no pairing screen, which is the one it is true of. */
export const NO_INSTALLATION = 'This build can’t pair with a project. You can only try the demo.';

/** What the reviewer is about to enter, in one sentence, before they tap. */
export const DEMO_HINT = 'Built-in sample data: no account, no sign-in and no network.';

/**
 * Build the first screen.
 *
 * @param {object} options
 * @param {object} options.React React, with `createElement`
 * @param {Function} options.View react-native's View
 * @param {Function} options.Text react-native's Text
 * @param {Function} options.Pressable react-native's Pressable
 * @param {Function} options.onTryDemo called when the control is pressed; the
 *   demo controller's `enter`
 * @param {Function} [options.pairingScreen] **the seam for P6.8**: a function
 *   returning the pairing screen's element, or `null` while that task is not
 *   merged. It is rendered above the demo control, never instead of it.
 * @returns {(state: object) => object} the screen, as a function of the demo
 *   state the shell passes it (inactive here: pressing the control is what
 *   changes that)
 */
export function createFirstScreen(options) {
  if (options === null || typeof options !== 'object' || Array.isArray(options)) {
    throw new TypeError('createFirstScreen needs its options');
  }
  for (const name of Object.keys(options)) {
    if (!OPTIONS.includes(name)) throw new TypeError(`createFirstScreen: unknown option "${name}"`);
  }
  const { React, View, Text, Pressable, onTryDemo, pairingScreen = null } = options;
  if (React === null || typeof React !== 'object' || typeof React.createElement !== 'function') {
    throw new TypeError('createFirstScreen needs React (with createElement)');
  }
  for (const [name, part] of [['View', View], ['Text', Text], ['Pressable', Pressable]]) {
    if (typeof part !== 'function' && typeof part !== 'object') {
      throw new TypeError(`createFirstScreen needs react-native's ${name}`);
    }
  }
  if (typeof onTryDemo !== 'function') {
    throw new TypeError('createFirstScreen needs what the demo control does');
  }
  if (pairingScreen !== null && typeof pairingScreen !== 'function') {
    throw new TypeError('createFirstScreen: the pairing seam is a function or nothing');
  }
  return function FirstScreen() {
    return React.createElement(
      View,
      { type: FIRST_SCREEN.ROOT },
      // The place P6.8's pairing screen will occupy. Empty today, and rendered
      // anyway: an empty slot a test can see is a seam, and a `null` a reader
      // has to trust is a comment.
      React.createElement(
        View,
        { type: FIRST_SCREEN.PAIRING_SLOT },
        pairingScreen === null ? null : pairingScreen(),
      ),
      // The spec's step 5, drawn FIRST and unconditionally: whoever has no
      // installation is owed the name of the person who can change that, and it
      // is above the demo's sentences so that it is read before them -- never
      // instead of the control below (the header's "What the sentence may never
      // do").
      React.createElement(Text, { type: FIRST_SCREEN.ASK_YOUR_ADMIN }, ASK_YOUR_ADMIN),
      pairingScreen === null ? React.createElement(Text, { type: FIRST_SCREEN.HINT }, NO_INSTALLATION) : null,
      React.createElement(Text, { type: FIRST_SCREEN.HINT }, DEMO_HINT),
      React.createElement(
        Pressable,
        { type: FIRST_SCREEN.TRY_DEMO, onPress: onTryDemo },
        // The one copy of the owner's words (the demo module's `TRY_DEMO`), so
        // the control a reviewer taps and the string the tests name cannot
        // drift apart.
        TRY_DEMO,
      ),
    );
  };
}
