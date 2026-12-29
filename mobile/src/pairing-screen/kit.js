// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pieces the pairing and the projects pages are made of, in the phone's own
// scheme.

const DARK = Object.freeze({ page: '#0a0e16', card: '#121a26', line: '#24303f', ink: '#e6eef5', muted: '#9fb2c4', accent: '#6fd8f5' });
const LIGHT = Object.freeze({ page: '#f4f7fa', card: '#ffffff', line: '#c3ced9', ink: '#0d1722', muted: '#4a5a69', accent: '#00607f' });

// Plain objects and not `StyleSheet`, which this file could not import: no
// module under `src/` imports react-native.
export const STYLES = Object.freeze({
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

/** Build the pieces. `status` is the type name an announced sentence carries. */
export function createKit({ React, View, Text, Pressable, status }) {
  const h = React.createElement;
  return function kit(scheme) {
    const C = scheme === 'light' ? LIGHT : DARK;
    return {
      C,
      button: (type, label, onPress, primary = false, spoken = label) => h(
        Pressable,
        {
          type,
          key: type,
          onPress,
          accessibilityRole: 'button',
          accessibilityLabel: spoken,
          style: [STYLES.button, primary ? STYLES.primary : { backgroundColor: C.card, borderColor: C.line }],
        },
        h(Text, { style: [STYLES.label, { color: primary ? '#04121c' : C.ink }] }, label),
      ),
      say: (key, sentence) => h(Text, { key, style: [STYLES.text, { color: C.ink }] }, sentence),
      /** A sentence that appears on its own, so a screen reader is told of it. */
      announce: (sentence) => h(
        Text,
        { type: status, key: status, accessibilityRole: 'alert', accessibilityLiveRegion: 'polite', style: [STYLES.text, { color: C.ink }] },
        sentence,
      ),
      /** A page's top: its title between the back control, unless `onBack` is null, and as much space. */
      header: (types, title, onBack) => h(
        View,
        { key: 'top', style: STYLES.top },
        onBack === null ? h(View, { style: STYLES.target }) : h(
          Pressable,
          { type: types.back, onPress: onBack, accessibilityRole: 'button', accessibilityLabel: 'Back', style: STYLES.target },
          h(Text, { style: [STYLES.back, { color: C.accent }] }, '‹'),
        ),
        h(Text, { type: types.title, accessibilityRole: 'header', style: [STYLES.title, { color: C.ink }] }, title),
        h(View, { style: STYLES.target }),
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
  };
}
