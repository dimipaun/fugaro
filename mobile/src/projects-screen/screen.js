// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects' trees: the first screen's list (`home`) and one project's page
// (`page`), in the pairing screens' style and in the phone's own scheme.

import { STYLES, createKit } from '../pairing-screen/index.js';
import { PROJECT_STATES, stateOf } from './controller.js';

/** The element names, in one place so a test can look them up. */
export const PROJECTS_SCREEN = Object.freeze({
  HOME: 'projects-home',
  ROW: 'projects-row',
  RETRY: 'projects-retry',
  ROOT: 'projects-root',
  BACK: 'projects-back',
  TITLE: 'projects-title',
  STATUS: 'projects-status',
  ACT: 'projects-act',
  REMOVE: 'projects-remove',
  CONFIRM: 'projects-confirm',
  CANCEL: 'projects-cancel',
});

/** What each state is called, what it says on the project's page, and its one action. */
const WORDS = Object.freeze({
  [PROJECT_STATES.CHECKING]: ['Checking…', null, null],
  [PROJECT_STATES.OK]: ['Connected', null, null],
  [PROJECT_STATES.SIGNED_OUT]: ['Account signed out', 'This project still works, but its account is signed out on this phone.', 'Sign in again'],
  [PROJECT_STATES.ENDED]: ['Access ended', 'This phone has no working session for this project. To use it again, ask your admin for a new invitation.', null],
  [PROJECT_STATES.MOBILE_OFF]: ['Mobile access is off', 'This project has turned the mobile app off. Ask an admin to turn it on, then try again.', 'Try again'],
  [PROJECT_STATES.NO_ANSWER]: ['Can’t reach it', 'The project didn’t answer. Check your connection and try again.', 'Try again'],
  [PROJECT_STATES.UNAVAILABLE]: ['Not available', 'The project’s service isn’t working right now. Try again later.', 'Try again'],
  [PROJECT_STATES.LOCKED]: ['Couldn’t read it', 'The phone couldn’t read this project’s keys. Unlock the phone and try again.', 'Try again'],
  [PROJECT_STATES.DAMAGED]: ['Damaged', 'This phone’s record of the project is damaged. Remove it, then ask your admin for a new invitation.', null],
});

const UNREADABLE = 'Your projects couldn’t be read. Unlock the phone and try again.';
const OFFLINE = 'No project could be reached. You may be offline; this is what the phone last knew.';
const LOST = 'Part of the project list on this phone is damaged. To clear it, sign out everywhere in Accounts.';
const removeQuestion = (id) => `Remove ${id} from this phone? The project is asked to end this phone’s access. Your role and your other phones don’t change.`;

/** Build the two trees, as functions of the controller's state and the phone's scheme. */
export function createProjectsScreen({ React, View, Text, Pressable, ScrollView, projects }) {
  if (typeof React?.createElement !== 'function') throw new TypeError('createProjectsScreen needs React (with createElement)');
  for (const [name, part] of [['View', View], ['Text', Text], ['Pressable', Pressable], ['ScrollView', ScrollView]]) {
    if (part === null || (typeof part !== 'function' && typeof part !== 'object')) {
      throw new TypeError(`createProjectsScreen needs react-native's ${name}`);
    }
  }
  if (projects === null || typeof projects !== 'object') throw new TypeError('createProjectsScreen needs the projects controller');

  const S = PROJECTS_SCREEN;
  const h = React.createElement;
  const kit = createKit({ React, View, Text, Pressable, status: S.STATUS });

  /** What is said of the whole list, one sentence each. */
  const general = ({ status, offline, lost, notice }) => [
    notice,
    status === 'unreadable' ? UNREADABLE : null,
    offline ? OFFLINE : null,
    lost ? LOST : null,
  ].filter((sentence) => sentence !== null);

  const said = (sentences, announce) => sentences.map((sentence) => h(View, { key: sentence }, announce(sentence)));

  const accountOf = ({ account }) => account ?? 'Not signed in on this phone';
  const openRow = ({ rows, open }) => rows.find(({ id }) => id === open);

  function rowOf(row, C) {
    const [word] = WORDS[stateOf(row)];
    const detail = [row.role, accountOf(row)].filter((part) => part !== null).join(' · ');
    return h(
      Pressable,
      {
        type: S.ROW,
        key: row.id,
        onPress: () => projects.open(row.id),
        accessibilityRole: 'button',
        accessibilityLabel: `${row.id}, ${detail}, ${word}`,
        style: [STYLES.card, { backgroundColor: C.card, borderColor: C.line }],
      },
      h(Text, { style: [STYLES.value, { color: C.ink }] }, row.id),
      h(Text, { style: [STYLES.name, { color: C.muted }] }, detail),
      h(Text, { style: [STYLES.name, { color: C.ink }] }, word),
    );
  }

  return Object.freeze({
    /** The first screen's list, or null while there is nothing to say. */
    home(state, scheme) {
      const { C, button, announce } = kit(scheme);
      const sentences = general(state);
      if (state.rows.length === 0 && sentences.length === 0) return null;
      return h(
        View,
        { type: S.HOME, key: S.HOME, style: [STYLES.home, { backgroundColor: C.page }] },
        state.rows.length === 0 ? null : h(Text, { key: 'title', accessibilityRole: 'header', style: [STYLES.value, { color: C.ink }] }, 'Projects'),
        ...said(sentences, announce),
        ...state.rows.map((row) => rowOf(row, C)),
        state.status === 'unreadable' || state.offline ? button(S.RETRY, 'Try again', () => projects.refresh()) : null,
      );
    },
    /** What changed, as one sentence, for iOS, which does not read a live region. */
    spoken(state) {
      const row = openRow(state);
      if (row === undefined) return general(state).join(' ');
      const [word, body] = WORDS[stateOf(row)];
      return [...general(state), `${row.id}. ${word}.`, body, state.confirming ? removeQuestion(row.id) : null].filter(Boolean).join(' ');
    },
    /** The open project's page. */
    page(state, scheme) {
      const { C, button, announce, facts, header } = kit(scheme);
      const row = openRow(state);
      const [word, body, action] = WORDS[stateOf(row)];
      const known = [['Your role', row.role], ['Account', accountOf(row)], ['State', word]].filter(([, value]) => value !== null);
      return h(
        ScrollView,
        { type: S.ROOT, key: S.ROOT, style: [STYLES.page, { backgroundColor: C.page }], contentContainerStyle: STYLES.content },
        header({ back: S.BACK, title: S.TITLE }, row.id, () => projects.close()),
        ...said(general(state), announce),
        facts(known),
        ...said(body === null ? [] : [body], announce),
        action === null || row.busy ? null : button(S.ACT, action, () => projects.act(), true),
        ...(state.confirming
          ? [
            ...said([removeQuestion(row.id)], announce),
            button(S.CONFIRM, 'Remove', () => projects.confirm()),
            button(S.CANCEL, 'Cancel', () => projects.cancel()),
          ]
          : [row.busy ? h(View, { key: 'busy' }, announce('Removing…')) : button(S.REMOVE, 'Remove from this phone', () => projects.askRemove())]),
      );
    },
  });
}
