// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The email and password screen's tree.

import { ON_PRIMARY, STYLES, paletteOf } from '../kit/index.js';
import { STEPS } from './controller.js';

/** The element names, in one place so a test can look them up. */
export const PASSWORD_SCREEN = Object.freeze({
  ROOT: 'password-root',
  BACK: 'password-back',
  TITLE: 'password-title',
  EMAIL: 'password-email',
  PASSWORD: 'password-password',
  SUBMIT: 'password-submit',
  STATUS: 'password-status',
  CREATE: 'password-create',
  RESET: 'password-reset',
  SIGN_IN: 'password-sign-in',
  RECHECK: 'password-recheck',
  RESEND: 'password-resend',
});

const FIELD = Object.freeze({ minHeight: 48, borderRadius: 13, borderWidth: 1, fontSize: 16, paddingHorizontal: 12 });
const OFF = Object.freeze({ opacity: 0.4 });

const FORMS = Object.freeze({
  [STEPS.SIGN_IN]: { title: 'Sign in with email', submit: 'Sign in' },
  [STEPS.CREATE]: { title: 'Create an account', submit: 'Create account' },
  [STEPS.RESET]: { title: 'Reset the password', submit: 'Send reset mail' },
  [STEPS.CONFIRM]: { title: 'Confirm your address' },
});

/** Build the screen, as a function of the controller's state and the phone's scheme. */
export function createPasswordScreen({ React, View, Text, TextInput, Pressable, ScrollView, signIn }) {
  if (typeof React?.createElement !== 'function') throw new TypeError('createPasswordScreen needs React (with createElement)');
  for (const [name, part] of [['View', View], ['Text', Text], ['TextInput', TextInput], ['Pressable', Pressable], ['ScrollView', ScrollView]]) {
    if (part === null || (typeof part !== 'function' && typeof part !== 'object')) {
      throw new TypeError(`createPasswordScreen needs react-native's ${name}`);
    }
  }
  if (signIn === null || typeof signIn !== 'object') throw new TypeError('createPasswordScreen needs the sign-in controller');

  const S = PASSWORD_SCREEN;
  const h = React.createElement;
  const passwordField = { current: null };

  return function PasswordScreen(state, scheme) {
    const C = paletteOf(scheme);

    function button({ type, label, onPress, disabled, primary = false }) {
      return h(
        Pressable,
        {
          type,
          key: type,
          onPress,
          disabled,
          accessibilityRole: 'button',
          accessibilityLabel: label,
          accessibilityState: { disabled },
          style: [STYLES.button, primary ? STYLES.primary : { backgroundColor: C.card, borderColor: C.line }, disabled ? OFF : null],
        },
        h(Text, { style: [STYLES.label, { color: primary ? ON_PRIMARY : C.ink }] }, label),
      );
    }

    function field({ type, key = type, label, ...props }) {
      return h(
        View,
        { key },
        h(Text, { style: [STYLES.name, { color: C.muted }] }, label),
        h(TextInput, {
          type,
          accessibilityLabel: label,
          autoCapitalize: 'none',
          autoCorrect: false,
          spellCheck: false,
          style: [FIELD, { backgroundColor: C.card, borderColor: C.line, color: C.ink }],
          ...props,
        }),
      );
    }

    function formOf({ step, email, password, again, busy }) {
      const creating = step === STEPS.CREATE;
      const last = { returnKeyType: 'go', onSubmitEditing: () => signIn.submit() };
      return [
        field({
          type: S.EMAIL,
          label: 'Email',
          value: email,
          onChangeText: (text) => signIn.setEmail(text),
          editable: !busy && !again,
          keyboardType: 'email-address',
          autoComplete: 'email',
          // What iOS pairs with the password field to offer a saved login.
          textContentType: 'username',
          ...(step === STEPS.RESET ? last : {
            returnKeyType: 'next',
            // The keyboard stays up as the focus moves.
            submitBehavior: 'submit',
            onSubmitEditing: () => passwordField.current?.focus(),
          }),
        }),
        step === STEPS.RESET ? null : field({
          type: S.PASSWORD,
          // A new field per form: a platform reads the autofill kind once.
          key: `${S.PASSWORD}-${step}`,
          ref: passwordField,
          label: 'Password',
          value: password,
          onChangeText: (text) => signIn.setPassword(text),
          editable: !busy,
          secureTextEntry: true,
          autoComplete: creating ? 'new-password' : 'current-password',
          textContentType: creating ? 'newPassword' : 'password',
          ...last,
        }),
        button({ type: S.SUBMIT, label: FORMS[step].submit, onPress: () => signIn.submit(), disabled: busy, primary: true }),
      ];
    }

    function confirmOf({ email, busy }) {
      return [
        h(Text, { key: 'why', style: [STYLES.text, { color: C.ink }] }, 'Only a confirmed address can pair with a project.'),
        h(Text, { key: 'how', style: [STYLES.text, { color: C.ink }] }, `Open the link in the mail to ${email.trim()}, then come back here.`),
        button({ type: S.RECHECK, label: 'I’ve confirmed it', onPress: () => signIn.recheck(), disabled: busy, primary: true }),
        button({ type: S.RESEND, label: 'Send the mail again', onPress: () => signIn.resend(), disabled: busy }),
      ];
    }

    const { step, again, busy } = state;
    const status = busy ? 'One moment…' : state.notice;
    const link = (type, label, to) => button({ type, label, onPress: () => signIn.go(to), disabled: busy });
    return h(
      ScrollView,
      // `handled`: the first press reaches a button while the keyboard is up.
      { type: S.ROOT, style: [STYLES.page, { backgroundColor: C.page }], contentContainerStyle: STYLES.content, keyboardShouldPersistTaps: 'handled' },
      h(
        View,
        { key: 'top', style: STYLES.top },
        h(
          Pressable,
          { type: S.BACK, onPress: () => signIn.close(), accessibilityRole: 'button', accessibilityLabel: 'Back', style: STYLES.target },
          h(Text, { style: [STYLES.back, { color: C.accent }] }, '‹'),
        ),
        h(Text, { type: S.TITLE, accessibilityRole: 'header', style: [STYLES.title, { color: C.ink }] }, FORMS[step].title),
        // As wide as the back control, so the title is centred.
        h(View, { style: STYLES.target }),
      ),
      ...(step === STEPS.CONFIRM ? confirmOf(state) : formOf(state)),
      status === null ? null : h(
        Text,
        { type: S.STATUS, key: S.STATUS, accessibilityRole: 'alert', accessibilityLiveRegion: 'polite', style: [STYLES.text, { color: C.ink }] },
        status,
      ),
      step === STEPS.SIGN_IN ? link(S.RESET, 'Forgot the password?', STEPS.RESET) : null,
      step === STEPS.SIGN_IN && !again ? link(S.CREATE, 'Create an account', STEPS.CREATE) : null,
      step === STEPS.SIGN_IN ? null : link(S.SIGN_IN, 'Back to sign-in', STEPS.SIGN_IN),
    );
  };
}
