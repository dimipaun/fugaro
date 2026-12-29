// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing screens' tree: the first screen's part (`home`) and one page per
// step (`page`), in the accounts screen's style and in the phone's own scheme.

import { ACTIONS, STEPS } from './controller.js';

/** The element names, in one place so a test can look them up. */
export const PAIRING_SCREEN = Object.freeze({
  HOME: 'pairing-home',
  SCAN: 'pairing-scan',
  ACCOUNTS: 'pairing-accounts',
  ROOT: 'pairing-root',
  BACK: 'pairing-back',
  TITLE: 'pairing-title',
  STATUS: 'pairing-status',
  CAMERA: 'pairing-camera',
  SETTINGS: 'pairing-settings',
  PROCEED: 'pairing-proceed',
  ADD: 'pairing-add',
  ACCEPT: 'pairing-accept',
  ACT: 'pairing-act',
  CANCEL: 'pairing-cancel',
  DONE: 'pairing-done',
});

const DARK = Object.freeze({ page: '#0a0e16', card: '#121a26', line: '#24303f', ink: '#e6eef5', muted: '#9fb2c4', accent: '#6fd8f5' });
const LIGHT = Object.freeze({ page: '#f4f7fa', card: '#ffffff', line: '#c3ced9', ink: '#0d1722', muted: '#4a5a69', accent: '#00607f' });

// Plain objects and not `StyleSheet`, which this file could not import: no
// module under `src/` imports react-native.
const STYLES = Object.freeze({
  page: { flex: 1 },
  content: { flexGrow: 1, padding: 16, gap: 10 },
  home: { padding: 16, gap: 10 },
  top: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between' },
  // The smallest target both platforms' guidelines accept.
  target: { minWidth: 48, minHeight: 48, justifyContent: 'center' },
  back: { fontSize: 26 },
  title: { flexShrink: 1, fontSize: 17, fontWeight: '700', textAlign: 'center' },
  card: { gap: 8, borderRadius: 13, borderWidth: 1, padding: 12 },
  name: { fontSize: 13 },
  value: { fontSize: 15, fontWeight: '600' },
  text: { fontSize: 14, lineHeight: 20 },
  camera: { height: 320 },
  button: { minHeight: 48, borderRadius: 13, borderWidth: 1, alignItems: 'center', justifyContent: 'center', paddingHorizontal: 12 },
  primary: { backgroundColor: '#17a8e6', borderColor: '#17a8e6' },
  label: { fontSize: 15, fontWeight: '600' },
});

const TITLES = Object.freeze({
  [STEPS.SCAN]: 'Scan a code',
  [STEPS.CAMERA_OFF]: 'The camera is off',
  [STEPS.CAMERA_FAILED]: 'The camera didn’t start',
  [STEPS.OFFER]: 'You have an invitation',
  [STEPS.ACCOUNT]: 'Add the invited account',
  [STEPS.CHECKING]: 'Checking the invitation',
  [STEPS.ACCEPT]: 'Pair this phone',
  [STEPS.PAIRING]: 'Pairing this phone',
  [STEPS.PAIRED]: 'This phone is paired',
});

const ACTION_LABELS = Object.freeze({
  [ACTIONS.RETRY]: 'Try again',
  [ACTIONS.SIGN_IN_AGAIN]: 'Sign in again',
  [ACTIONS.ADD]: 'Add an account',
});

const localTime = (time) => new Date(time).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });

/**
 * Build the two trees, as functions of the controller's state and the phone's
 * scheme. `Camera` is the scanner's own component, or null when the build has none.
 */
export function createPairingScreen({ React, View, Text, Pressable, ScrollView, pairing, Camera = null }) {
  if (typeof React?.createElement !== 'function') throw new TypeError('createPairingScreen needs React (with createElement)');
  for (const [name, part] of [['View', View], ['Text', Text], ['Pressable', Pressable], ['ScrollView', ScrollView]]) {
    if (part === null || (typeof part !== 'function' && typeof part !== 'object')) {
      throw new TypeError(`createPairingScreen needs react-native's ${name}`);
    }
  }
  if (pairing === null || typeof pairing !== 'object') throw new TypeError('createPairingScreen needs the pairing controller');

  const S = PAIRING_SCREEN;
  const h = React.createElement;

  /** The pieces both trees are made of, in one scheme's colours. */
  function kit(scheme) {
    const C = scheme === 'light' ? LIGHT : DARK;
    return {
      C,
      button: (type, label, onPress, primary = false) => h(
        Pressable,
        {
          type,
          key: type,
          onPress,
          accessibilityRole: 'button',
          accessibilityLabel: label,
          style: [STYLES.button, primary ? STYLES.primary : { backgroundColor: C.card, borderColor: C.line }],
        },
        h(Text, { style: [STYLES.label, { color: primary ? '#04121c' : C.ink }] }, label),
      ),
      say: (key, sentence) => h(Text, { key, style: [STYLES.text, { color: C.ink }] }, sentence),
      /** A sentence that appears on its own, so a screen reader is told of it. */
      announce: (sentence) => h(
        Text,
        { type: S.STATUS, key: S.STATUS, accessibilityRole: 'alert', accessibilityLiveRegion: 'polite', style: [STYLES.text, { color: C.ink }] },
        sentence,
      ),
      facts: (rows) => h(
        View,
        { key: 'facts', style: [STYLES.card, { backgroundColor: C.card, borderColor: C.line }] },
        ...rows.map(([name, value]) => h(
          View,
          { key: name, accessible: true, accessibilityLabel: `${name}: ${value}` },
          h(Text, { style: [STYLES.name, { color: C.muted }] }, name),
          h(Text, { style: [STYLES.value, { color: C.ink }] }, value),
        )),
      ),
    };
  }

  /** What a step says on its own, or null. */
  function statusOf({ step, invite, refusal, paired }) {
    switch (step) {
      case STEPS.CAMERA_OFF: return 'Fugaro may not use the camera. Allow it in Settings, or open the invitation link instead.';
      case STEPS.ACCOUNT: return refusal?.body ?? `This invitation needs ${invite.email}, which isn’t signed in on this phone.`;
      case STEPS.CHECKING: return 'Asking the project about this invitation…';
      case STEPS.PAIRING: return 'Pairing… Keep the app open.';
      case STEPS.REFUSED: return refusal.body;
      case STEPS.PAIRED: return `This phone is paired with ${paired.projectId}.`;
      default: return null;
    }
  }

  const titleOf = ({ step, refusal }) => (step === STEPS.REFUSED ? refusal.title : TITLES[step]);

  function bodyOf(state, { button, say, announce, facts }) {
    const { step, invite, held, found, refusal, paired, sent: gone } = state;
    const status = () => announce(statusOf(state));
    const cancel = button(S.CANCEL, 'Cancel', () => pairing.back());
    const sent = () => [['Sent to', invite.email], ['Service', invite.host]];
    switch (step) {
      case STEPS.SCAN:
        return [
          say('how', 'Point the camera at the code your admin shows you.'),
          h(View, { type: S.CAMERA, key: S.CAMERA, style: STYLES.camera }, h(Camera, { onCode: (text) => pairing.scanned(text), onFail: () => pairing.cameraFailed() })),
          cancel,
        ];
      case STEPS.CAMERA_OFF:
        return [
          status(),
          button(S.SETTINGS, 'Open Settings', () => pairing.openSettings(), true),
          button(S.SCAN, 'Try again', () => pairing.scan()),
          cancel,
        ];
      case STEPS.CAMERA_FAILED:
        return [
          announce('Try again, or open the invitation link instead.'),
          button(S.SCAN, 'Try again', () => pairing.scan(), true),
          cancel,
        ];
      case STEPS.OFFER:
        return [
          facts(sent()),
          say('ask', 'Nothing has been sent yet. Go on only if you expected this invitation.'),
          button(S.PROCEED, invite.pairsAtOnce ? 'Pair this phone' : 'Continue', () => pairing.proceed(), true),
          cancel,
        ];
      case STEPS.ACCOUNT:
        return [
          facts(sent()),
          status(),
          held.length === 0 ? null : say('held', `Signed in: ${held.join(', ')}.`),
          button(S.ADD, refusal === null ? `Add ${invite.email}` : 'Add an account', () => pairing.addAccount(), true),
          cancel,
        ];
      case STEPS.CHECKING:
        return [facts(sent()), status(), cancel];
      case STEPS.ACCEPT:
        return [
          facts([['Project', found.projectId], ['Your role', found.role], ['Expires', localTime(found.expiresAt)], ...sent()]),
          button(S.ACCEPT, 'Accept', () => pairing.accept(), true),
          cancel,
        ];
      case STEPS.PAIRING:
        return [facts(sent()), status(), gone ? null : cancel];
      case STEPS.REFUSED:
        return [
          status(),
          refusal.action === null ? null : button(S.ACT, ACTION_LABELS[refusal.action], () => pairing.act(), true),
          refusal.action === null ? button(S.DONE, 'Done', () => pairing.back()) : cancel,
        ];
      default:
        return [
          status(),
          paired.saved ? null : say('unsaved', 'The phone couldn’t save it to its list. If the project is missing after a restart, pair again.'),
          button(S.DONE, 'Done', () => pairing.back(), true),
        ];
    }
  }

  return Object.freeze({
    /** The first screen's part: what to do with an invitation, and the way to the accounts. */
    home(scheme) {
      const { C, button, say } = kit(scheme);
      return h(
        View,
        { type: S.HOME, key: S.HOME, style: [STYLES.home, { backgroundColor: C.page }] },
        say('how', 'Have an invitation? Open its link on this phone.'),
        pairing.canScan ? button(S.SCAN, 'Scan a code', () => pairing.scan(), true) : null,
        button(S.ACCOUNTS, 'Accounts', () => pairing.openAccounts()),
      );
    },
    /** The same page as one sentence, for iOS, which does not read a live region. */
    spoken: (state) => (state.step === STEPS.HOME ? '' : [state.notice, titleOf(state), statusOf(state)].filter(Boolean).join('. ')),
    /** The page of the step the state is at. */
    page(state, scheme) {
      const pieces = kit(scheme);
      const { C, announce } = pieces;
      const busy = state.sent;
      return h(
        ScrollView,
        { type: S.ROOT, key: S.ROOT, style: [STYLES.page, { backgroundColor: C.page }], contentContainerStyle: STYLES.content },
        h(
          View,
          { key: 'top', style: STYLES.top },
          busy ? h(View, { style: STYLES.target }) : h(
            Pressable,
            { type: S.BACK, onPress: () => pairing.back(), accessibilityRole: 'button', accessibilityLabel: 'Back', style: STYLES.target },
            h(Text, { style: [STYLES.back, { color: C.accent }] }, '‹'),
          ),
          h(Text, { type: S.TITLE, accessibilityRole: 'header', style: [STYLES.title, { color: C.ink }] }, titleOf(state)),
          // As wide as the back control, so the title is centred.
          h(View, { style: STYLES.target }),
        ),
        state.notice === null ? null : h(View, { key: 'notice' }, announce(state.notice)),
        ...bodyOf(state, pieces),
      );
    },
  });
}
