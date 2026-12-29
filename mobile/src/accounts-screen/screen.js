// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The accounts screen's tree, as the approved mock-up lays it out.
//
// **The confirmation is on the screen, not in a system dialog.** The app has no
// dialog anywhere; its one confirmation (`src/demo/screen.js`) reads the command
// back beside a control that confirms it, and this follows it.

import { ACCOUNT_STATES } from './controller.js';

/** The element names, in one place so a test can look them up. */
export const ACCOUNTS_SCREEN = Object.freeze({
  ROOT: 'accounts-root',
  BACK: 'accounts-back',
  TITLE: 'accounts-title',
  ROW: 'accounts-row',
  SIGN_IN_AGAIN: 'accounts-sign-in-again',
  REMOVE: 'accounts-remove',
  ADD: 'accounts-add',
  SIGN_OUT: 'accounts-sign-out',
  QUESTION: 'accounts-question',
  CONFIRM: 'accounts-confirm',
  CANCEL: 'accounts-cancel',
  NOTICE: 'accounts-notice',
  UNCONFIRMED: 'accounts-unconfirmed',
  EMPTY: 'accounts-empty',
  RETRY: 'accounts-retry',
});

const INK = '#e6eef5';
const MUTED = '#9fb2c4';
const WARN = '#f5a524';
const DANGER = '#ff9d94';

// Plain objects and not `StyleSheet`, which this file could not import: no
// module under `src/` imports react-native.
const STYLES = Object.freeze({
  page: { flex: 1, backgroundColor: '#0a0e16' },
  content: { flexGrow: 1, padding: 16, gap: 10 },
  top: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between' },
  // The smallest target both platforms' guidelines accept.
  target: { minWidth: 48, minHeight: 48, justifyContent: 'center' },
  back: { color: '#6fd8f5', fontSize: 26 },
  title: { color: INK, fontSize: 17, fontWeight: '700' },
  card: { backgroundColor: '#121a26', gap: 8, borderRadius: 13, paddingVertical: 8, paddingHorizontal: 12 },
  row: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  who: { flex: 1 },
  name: { color: INK, fontSize: 14, fontWeight: '700' },
  detail: { color: MUTED, fontSize: 13 },
  states: { alignItems: 'flex-end', maxWidth: '44%' },
  state: { fontSize: 13, fontWeight: '600', textAlign: 'right' },
  text: { color: INK, fontSize: 14, lineHeight: 20 },
  spacer: { flexGrow: 1 },
  button: { minHeight: 48, borderRadius: 13, borderWidth: 1, alignItems: 'center', justifyContent: 'center', paddingHorizontal: 12 },
  quiet: { backgroundColor: '#121a26', borderColor: '#24303f' },
  primary: { backgroundColor: '#17a8e6', borderColor: '#17a8e6' },
  label: { fontSize: 15, fontWeight: '600' },
  off: { opacity: 0.4 },
});

function detailOf({ provider, projects }) {
  if (projects === null || projects === 0) return provider;
  return `${provider} · ${projects} ${projects === 1 ? 'project' : 'projects'}`;
}

function removeQuestion({ title, projects }) {
  const kept = projects === 0 ? '' : ' Its projects stay paired; Sign out everywhere ends those too.';
  return `Remove ${title} from this phone?${kept}`;
}

const SIGN_OUT_QUESTION = 'Sign this phone out of every account and every paired project? Other phones stay signed in.';

/**
 * Build the screen, as a function of the controller's state.
 *
 * `ScrollView` is here, unlike in the other screens, because a list long enough
 * to push "Sign out everywhere" off the display must still reach it.
 */
export function createAccountsScreen({ React, View, Text, Pressable, ScrollView, accounts, onBack }) {
  if (typeof React?.createElement !== 'function') throw new TypeError('createAccountsScreen needs React (with createElement)');
  for (const [name, part] of [['View', View], ['Text', Text], ['Pressable', Pressable], ['ScrollView', ScrollView]]) {
    if (part === null || (typeof part !== 'function' && typeof part !== 'object')) {
      throw new TypeError(`createAccountsScreen needs react-native's ${name}`);
    }
  }
  if (accounts === null || typeof accounts !== 'object') throw new TypeError('createAccountsScreen needs the accounts controller');
  if (typeof onBack !== 'function') throw new TypeError('createAccountsScreen needs what the back control does');

  const S = ACCOUNTS_SCREEN;
  const h = React.createElement;

  function press({ type, label, hint = label, onPress, disabled = false, style, color, textStyle = STYLES.label }) {
    return h(
      Pressable,
      {
        type,
        key: type,
        onPress,
        disabled,
        accessibilityRole: 'button',
        accessibilityLabel: hint,
        accessibilityState: { disabled },
        style: [...style, disabled ? STYLES.off : null],
      },
      h(Text, { style: [textStyle, { color }] }, label),
    );
  }

  const button = (options) => press({ ...options, style: [STYLES.button, options.primary ? STYLES.primary : STYLES.quiet] });

  /** A sentence that appears after a press, so a screen reader is told of it. */
  const announced = (type, sentence, color = INK) => h(
    Text,
    { type, key: type, accessibilityRole: 'alert', accessibilityLiveRegion: 'polite', style: [STYLES.text, { color }] },
    sentence,
  );

  const question = (sentence, word) => [
    announced(S.QUESTION, sentence),
    button({ type: S.CONFIRM, label: word, onPress: () => accounts.confirm(), color: DANGER }),
    button({ type: S.CANCEL, label: 'Cancel', onPress: () => accounts.cancel(), color: INK }),
  ];

  function stateOf(row, disabled) {
    if (row.state === ACCOUNT_STATES.SIGN_IN_AGAIN) {
      return press({
        type: S.SIGN_IN_AGAIN,
        label: 'Sign in again',
        hint: `Sign in again as ${row.title}`,
        onPress: () => accounts.signInAgain(row.id),
        disabled,
        style: [STYLES.target],
        textStyle: STYLES.state,
        color: WARN,
      });
    }
    if (row.state === ACCOUNT_STATES.CANNOT_PAIR) {
      return h(Text, { key: 'state', style: [STYLES.state, { color: DANGER }] }, 'Can’t pair');
    }
    return null;
  }

  function rowOf(row, { confirming, signingOut }) {
    const disabled = signingOut || row.busy;
    const asked = confirming?.what === 'remove' && confirming.id === row.id;
    return h(
      View,
      { type: S.ROW, key: row.id, style: STYLES.card },
      h(
        View,
        { style: STYLES.row },
        h(
          View,
          { style: STYLES.who },
          h(Text, { style: STYLES.name }, row.title),
          h(Text, { style: STYLES.detail }, detailOf(row)),
        ),
        h(
          View,
          { style: STYLES.states },
          stateOf(row, disabled),
          asked ? null : press({
            type: S.REMOVE,
            label: 'Remove',
            hint: `Remove ${row.title}`,
            onPress: () => accounts.askRemove(row.id),
            disabled,
            style: [STYLES.target],
            textStyle: STYLES.state,
            color: MUTED,
          }),
        ),
      ),
      ...(asked ? question(removeQuestion(row), 'Remove') : []),
    );
  }

  function listOf(state) {
    if (state.status === 'loading') return [h(Text, { key: 'loading', style: STYLES.text }, 'Reading your accounts…')];
    if (state.status === 'unreadable') {
      return [
        announced('accounts-unreadable', 'Your accounts couldn’t be read. Unlock the phone and try again.', WARN),
        button({ type: S.RETRY, label: 'Try again', onPress: () => accounts.refresh(), color: INK }),
      ];
    }
    if (state.rows.length === 0) return [h(Text, { type: S.EMPTY, key: S.EMPTY, style: STYLES.text }, 'No account is signed in on this phone.')];
    return state.rows.map((row) => rowOf(row, state));
  }

  return function AccountsScreen(state) {
    const { signingOut, notice, unconfirmed } = state;
    return h(
      ScrollView,
      { type: S.ROOT, style: STYLES.page, contentContainerStyle: STYLES.content },
      h(
        View,
        { key: 'top', style: STYLES.top },
        press({ type: S.BACK, label: '‹', hint: 'Back', onPress: onBack, style: [STYLES.target], textStyle: STYLES.back, color: '#6fd8f5' }),
        h(Text, { type: S.TITLE, accessibilityRole: 'header', style: STYLES.title }, 'Accounts'),
        // As wide as the back control, so the title is centred.
        h(View, { style: STYLES.target }),
      ),
      ...listOf(state),
      h(View, { key: 'spacer', style: STYLES.spacer }),
      notice === null ? null : announced(S.NOTICE, notice),
      unconfirmed.length === 0 ? null : announced(
        S.UNCONFIRMED,
        `These projects didn’t confirm the sign-out: ${unconfirmed.join(', ')}. Ask an admin of each to revoke this phone.`,
        WARN,
      ),
      button({ type: S.ADD, label: 'Add an account', onPress: () => accounts.add(), disabled: signingOut, primary: true, color: '#04121c' }),
      ...(state.confirming?.what === 'sign-out'
        ? question(SIGN_OUT_QUESTION, 'Sign out')
        : [button({
          type: S.SIGN_OUT,
          label: signingOut ? 'Signing out…' : 'Sign out everywhere',
          onPress: () => accounts.askSignOut(),
          disabled: signingOut,
          color: DANGER,
        })]),
    );
  };
}
