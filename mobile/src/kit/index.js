// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The one look of the app: the colours, in the phone's own scheme, and the
// pieces every screen is made of.

const DARK = Object.freeze({
  page: '#0a0e16', card: '#121a26', line: '#24303f', ink: '#e6eef5', muted: '#9fb2c4', accent: '#6fd8f5',
  ok: '#43c08a', warn: '#f5a524', bad: '#ff9d94',
  ask: '#2b2110', askLine: '#f5a524', askInk: '#f8c877',
});
const LIGHT = Object.freeze({
  page: '#f4f7fa', card: '#ffffff', line: '#c3ced9', ink: '#0d1722', muted: '#4a5a69', accent: '#00607f',
  ok: '#14703f', warn: '#8a5200', bad: '#b3261e',
  ask: '#fff3dc', askLine: '#b87503', askInk: '#6f4300',
});

/** The colours of a scheme. Anything but `light` is dark, as the brand is. */
export const paletteOf = (scheme) => (scheme === 'light' ? LIGHT : DARK);

/** What is written on the two filled colours, which are the same in both schemes. */
export const ON_PRIMARY = '#04121c';
const ON_DANGER = '#2a0705';

// Plain objects and not `StyleSheet`, which this file could not import: no
// module under `src/` imports react-native.
export const STYLES = Object.freeze({
  page: { flex: 1 },
  content: { flexGrow: 1, padding: 16, gap: 10 },
  group: { gap: 10 },
  top: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between' },
  // The smallest target both platforms' guidelines accept.
  target: { minWidth: 48, minHeight: 48, justifyContent: 'center' },
  end: { alignItems: 'flex-end' },
  back: { fontSize: 26 },
  title: { flexShrink: 1, fontSize: 17, fontWeight: '700', textAlign: 'center' },
  card: { gap: 8, borderRadius: 13, borderWidth: 1, padding: 12 },
  // Wraps, so that large text puts the state under the name instead of cutting either.
  row: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', columnGap: 12, rowGap: 4, minHeight: 48 },
  who: { flexShrink: 1, gap: 2 },
  name: { fontSize: 13 },
  value: { fontSize: 15, fontWeight: '600' },
  state: { fontSize: 13, fontWeight: '600' },
  label: { fontSize: 15, fontWeight: '600' },
  section: { fontSize: 13, fontWeight: '600', marginTop: 6, marginHorizontal: 2 },
  text: { fontSize: 14, lineHeight: 20 },
  middle: { flexGrow: 1, alignItems: 'center', justifyContent: 'center', gap: 10, paddingVertical: 16 },
  heading: { fontSize: 19, fontWeight: '700', textAlign: 'center' },
  centred: { textAlign: 'center' },
  spacer: { flexGrow: 1 },
  camera: { height: 320 },
  button: { minHeight: 48, borderRadius: 13, borderWidth: 1, alignItems: 'center', justifyContent: 'center', paddingHorizontal: 12 },
  primary: { backgroundColor: '#17a8e6', borderColor: '#17a8e6' },
  danger: { backgroundColor: '#ff9d94', borderColor: '#ff9d94' },
});

/** Build the pieces. `status` is the type name an announced sentence carries; only `page` needs `ScrollView`. */
export function createKit({ React, View, Text, Pressable, ScrollView, status }) {
  const h = React.createElement;
  return function kit(scheme) {
    const C = paletteOf(scheme);
    const press = (type, label, onPress, spoken, fill, color) => h(
      Pressable,
      { type, key: type, onPress, accessibilityRole: 'button', accessibilityLabel: spoken, style: [STYLES.button, fill] },
      h(Text, { style: [STYLES.label, STYLES.centred, { color }] }, label),
    );
    return {
      C,
      /** A whole screen, which scrolls when the text is too large for the phone. */
      page: (type, ...children) => h(
        ScrollView,
        { type, key: type, style: [STYLES.page, { backgroundColor: C.page }], contentContainerStyle: STYLES.content },
        ...children,
      ),
      button: (type, label, onPress, primary = false, spoken = label) => press(
        type, label, onPress, spoken,
        primary ? STYLES.primary : { backgroundColor: C.card, borderColor: C.line },
        primary ? ON_PRIMARY : C.ink,
      ),
      /** A button that can't be pressed now. Its page says why. */
      off: (type, label) => h(
        Pressable,
        { type, key: type, disabled: true, accessibilityRole: 'button', accessibilityLabel: label, accessibilityState: { disabled: true }, style: [STYLES.button, { backgroundColor: C.page, borderColor: C.line }] },
        h(Text, { style: [STYLES.label, STYLES.centred, { color: C.muted }] }, label),
      ),
      /** The button that stops or deletes something, on a page that asked first. */
      danger: (type, label, onPress) => press(type, label, onPress, label, STYLES.danger, ON_DANGER),
      say: (key, sentence) => h(Text, { key, style: [STYLES.text, { color: C.ink }] }, sentence),
      /** A quieter sentence, centred under what it explains. */
      note: (type, sentence) => h(Text, { type, key: type, style: [STYLES.text, STYLES.centred, { color: C.muted }] }, sentence),
      /** A sentence that appears on its own, so a screen reader is told of it. */
      announce: (sentence) => h(
        Text,
        { type: status, key: status, accessibilityRole: 'alert', accessibilityLiveRegion: 'polite', style: [STYLES.text, { color: C.ink }] },
        sentence,
      ),
      /** A page's top: its title between the back control, unless `onBack` is null, and `end` or as much space. */
      header: (types, title, onBack, end = h(View, { style: STYLES.target })) => h(
        View,
        { key: 'top', style: STYLES.top },
        onBack === null ? h(View, { style: STYLES.target }) : h(
          Pressable,
          { type: types.back, onPress: onBack, accessibilityRole: 'button', accessibilityLabel: 'Back', style: STYLES.target },
          h(Text, { style: [STYLES.back, { color: C.accent }] }, '‹'),
        ),
        h(Text, { type: types.title, accessibilityRole: 'header', style: [STYLES.title, { color: C.ink }] }, title),
        end,
      ),
      menu: (type, onPress) => h(
        Pressable,
        { type, key: type, onPress, accessibilityRole: 'button', accessibilityLabel: 'Menu', style: [STYLES.target, STYLES.end] },
        h(Text, { style: [STYLES.back, { color: C.accent }] }, '⋯'),
      ),
      /** The title of a group of cards. */
      section: (title) => h(Text, { key: title, accessibilityRole: 'header', style: [STYLES.section, { color: C.muted }] }, title),
      /** A card of one thing and its state. `detail` may be several, it is a control only with `onPress`, and `color` is the state's. */
      row: ({ type, key = type, name, detail = null, state = null, color = C.muted, onPress, role = 'button' }) => h(
        onPress === undefined ? View : Pressable,
        {
          type,
          key,
          ...(onPress === undefined ? { accessible: true } : { onPress, accessibilityRole: role }),
          accessibilityLabel: [name, detail, state].flat().filter((part) => part !== null).join(', '),
          style: [STYLES.card, STYLES.row, { backgroundColor: C.card, borderColor: C.line }],
        },
        h(
          View,
          { style: STYLES.who },
          h(Text, { style: [STYLES.value, { color: C.ink }] }, name),
          detail === null ? null : h(Text, { style: [STYLES.name, { color: C.muted }] }, [detail].flat().join(' · ')),
        ),
        state === null ? null : h(Text, { style: [STYLES.state, { color }] }, state),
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
