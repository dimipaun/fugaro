// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects' trees: the first screen's list and offers (`home`) and one
// project's page (`page`), in the pairing screens' style and in the phone's own scheme.

import { RESTORE_CODES } from '../continuity/index.js';
import { REMEMBERED, STYLES, createKit } from '../pairing-screen/index.js';
import { PROJECT_STATES, stateOf } from './controller.js';

/** The element names, in one place so a test can look them up. */
export const PROJECTS_SCREEN = Object.freeze({
  HOME: 'projects-home',
  ROW: 'projects-row',
  RESTORE: 'projects-restore',
  RESTORE_ALL: 'projects-restore-all',
  FORGET: 'projects-forget',
  FORGET_CONFIRM: 'projects-forget-confirm',
  FORGET_CANCEL: 'projects-forget-cancel',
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
  [PROJECT_STATES.ENDED]: ['Access ended', 'This phone has no working session for this project. If you’re still on it, try to bring it back.', 'Bring it back'],
  [PROJECT_STATES.MOBILE_OFF]: ['Mobile access is off', 'This project has turned the mobile app off. Ask an admin to turn it on, then try again.', 'Try again'],
  [PROJECT_STATES.NO_ANSWER]: ['Can’t reach it', 'The project didn’t answer. Check your connection and try again.', 'Try again'],
  [PROJECT_STATES.UNAVAILABLE]: ['Not available', 'The project’s service isn’t working right now. Try again later.', 'Try again'],
  [PROJECT_STATES.LOCKED]: ['Couldn’t read it', 'The phone couldn’t read this project’s keys. Unlock the phone and try again.', 'Try again'],
  [PROJECT_STATES.DAMAGED]: ['Damaged', 'This phone’s record of the project is damaged. Remove it, then ask your admin for a new invitation.', null],
});

const ENDED_SIGNED_OUT = ['Access ended', 'This phone has no working session for this project. Sign in again, then try to bring it back.', 'Sign in again'];

/** The words of one row's state. */
const wordsOf = (row) => (row.session === PROJECT_STATES.ENDED && row.signedOut ? ENDED_SIGNED_OUT : WORDS[stateOf(row)]);

const OFFERS = 'Your account has these projects too. Bring back the ones you want on this phone.';
const LIST_FULL = 'Your account’s list of projects is full, so a new phone can’t bring this one back.';
const TAKEN = 'This project can’t be saved to your account: another one is saved under its name. If that one is wrong, forget it.';
const ALSO_SAVED = 'Your account has another project saved under this name. If it’s wrong, forget it.';
const UNCHECKED = 'The app couldn’t check whether your account has other projects. Try again.';
const UNCHECKED_SIGNED_OUT = 'An account is signed out, so the app can’t look for its projects. Sign in to it again in Accounts.';
const UNREADABLE = 'Your projects couldn’t be read. Unlock the phone and try again.';
const OFFLINE = 'No project could be reached. You may be offline; this is what the phone last knew.';
const LOST = 'Part of the project list on this phone is damaged. To clear it, sign out everywhere in Accounts.';
/** What removing does, and whether it can be undone here: only a project the account's list has can come back by itself. */
const removeQuestion = ({ id, remembered }) => `Remove ${id} from this phone only? ${remembered === REMEMBERED.KEPT
  ? 'It stays in your account. You can bring it back, unless an admin must approve each phone.'
  : 'To use it here again, you may need a new invitation or code.'}`;

const forgetQuestion = ({ id, host }) => `Forget ${id} at ${host} for all your phones? A phone that still has it keeps working, and can save it again.`;

/** What the page says of the account's list, or null. */
function savedOf({ remembered }, conflicts) {
  if (remembered === REMEMBERED.FULL) return LIST_FULL;
  if (remembered === REMEMBERED.TAKEN) return TAKEN;
  return conflicts.length > 0 ? ALSO_SAVED : null;
}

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

  /** The same, and what only the first screen says. */
  const generalAtHome = (state) => {
    const { offline, unchecked } = state;
    // Beside a list that is offline, this would say the same again.
    if (unchecked === null || offline) return general(state);
    return [...general(state), unchecked === RESTORE_CODES.SIGN_IN_AGAIN ? UNCHECKED_SIGNED_OUT : UNCHECKED];
  };

  const said = (sentences, announce) => sentences.map((sentence) => h(View, { key: sentence }, announce(sentence)));

  const accountOf = ({ account }) => account ?? 'Not signed in on this phone';
  const openRow = ({ rows, open }) => rows.find(({ id }) => id === open);

  function rowOf(row, C) {
    const [word] = wordsOf(row);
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

  /** One project an account has and this phone has not. It leads the screen only when nothing is here yet, `first`. */
  function offerOf(offer, first, { forgetting }, { C, button, announce }) {
    const { key, id, host, account, refusal } = offer;
    let ends;
    if (offer.busy) ends = [h(View, { key: 'busy' }, announce(offer.leaving ? 'Forgetting it…' : 'Bringing it back…'))];
    else if (forgetting === key) {
      ends = [
        h(View, { key: 'question' }, announce(forgetQuestion(offer))),
        button(S.FORGET_CONFIRM, 'Forget', () => projects.forget(), false, `Forget ${id} at ${host} for all your phones`),
        button(S.FORGET_CANCEL, 'Cancel', () => projects.cancel()),
      ];
    } else {
      ends = [button(S.FORGET, 'Forget', () => projects.askForget(key), false, `Forget ${id} at ${host}`)];
      if (refusal?.signIn) ends.unshift(button(S.RESTORE, `Sign in again as ${account}`, () => projects.restore(key), first));
      else if (!offer.conflict) ends.unshift(button(S.RESTORE, `Bring back ${id}`, () => projects.restore(key), first));
    }
    return h(
      View,
      { key, style: [STYLES.card, { backgroundColor: C.card, borderColor: C.line }] },
      h(Text, { style: [STYLES.value, { color: C.ink }] }, id),
      h(Text, { style: [STYLES.name, { color: C.muted }] }, host),
      h(Text, { style: [STYLES.name, { color: C.muted }] }, account),
      ...said(refusal === null ? [] : [refusal.sentence], announce),
      ...ends,
    );
  }

  /** The offers of the first screen, and those of one project's page. */
  const offersAtHome = ({ offers }) => offers.filter(({ conflict }) => !conflict);
  const conflictsOf = ({ offers }, { id }) => offers.filter((offer) => offer.conflict && offer.id === id);

  /** What is asked or was refused of `offers`, for iOS. */
  const spokenOf = (offers, { forgetting }) => [
    ...offers.filter(({ refusal }) => refusal !== null).map(({ id, refusal }) => `${id}: ${refusal.sentence}`),
    ...offers.filter(({ key }) => key === forgetting).map(forgetQuestion),
  ];

  /** The offers, for iOS: told on a phone with nothing yet, and otherwise only what did not come back. */
  const spokenOffers = (state) => {
    const offers = offersAtHome(state);
    const first = state.rows.length === 0 && offers.length > 0;
    return [...(first ? [`${OFFERS} ${offers.map(({ id, host }) => `${id} at ${host}`).join(', ')}.`] : []), ...spokenOf(offers, state)];
  };

  return Object.freeze({
    /** The first screen's list, or null while there is nothing to say. */
    home(state, scheme) {
      const pieces = kit(scheme);
      const { C, button, announce, say } = pieces;
      const sentences = generalAtHome(state);
      const offers = offersAtHome(state);
      if (state.rows.length === 0 && offers.length === 0 && sentences.length === 0) return null;
      return h(
        View,
        { type: S.HOME, key: S.HOME, style: [STYLES.home, { backgroundColor: C.page }] },
        state.rows.length === 0 ? null : h(Text, { key: 'title', accessibilityRole: 'header', style: [STYLES.value, { color: C.ink }] }, 'Projects'),
        ...said(sentences, announce),
        ...state.rows.map((row) => rowOf(row, C)),
        offers.length === 0 ? null : h(Text, { key: 'offers-title', accessibilityRole: 'header', style: [STYLES.value, { color: C.ink }] }, 'Bring back'),
        offers.length === 0 ? null : say('offers', OFFERS),
        ...offers.map((offer) => offerOf(offer, state.rows.length === 0, state, pieces)),
        offers.filter(({ busy, refusal }) => !busy && !refusal?.signIn).length < 2 ? null : button(S.RESTORE_ALL, 'Bring them all back', () => projects.restoreAll()),
        state.status === 'unreadable' || state.offline || state.unchecked !== null ? button(S.RETRY, 'Try again', () => projects.refresh()) : null,
      );
    },
    /** What changed, as one sentence, for iOS, which does not read a live region. */
    spoken(state) {
      const row = openRow(state);
      if (row === undefined) return [...generalAtHome(state), ...spokenOffers(state)].join(' ');
      const [word, body] = wordsOf(row);
      const conflicts = conflictsOf(state, row);
      return [...general(state), `${row.id}. ${word}.`, body, savedOf(row, conflicts), ...spokenOf(conflicts, state), state.confirming ? removeQuestion(row) : null].filter(Boolean).join(' ');
    },
    /** The open project's page. */
    page(state, scheme) {
      const pieces = kit(scheme);
      const { C, button, announce, facts, header } = pieces;
      const row = openRow(state);
      const conflicts = conflictsOf(state, row);
      const [word, body, action] = wordsOf(row);
      const known = [['Address', row.host], ['Your role', row.role], ['Account', accountOf(row)], ['State', word]].filter(([, value]) => value !== null);
      return h(
        ScrollView,
        { type: S.ROOT, key: S.ROOT, style: [STYLES.page, { backgroundColor: C.page }], contentContainerStyle: STYLES.content },
        header({ back: S.BACK, title: S.TITLE }, row.id, () => projects.close()),
        ...said(general(state), announce),
        facts(known),
        ...said([body, savedOf(row, conflicts)].filter(Boolean), announce),
        ...conflicts.map((offer) => offerOf(offer, false, state, pieces)),
        action === null || row.busy ? null : button(S.ACT, action, () => projects.act(), true),
        ...(state.confirming
          ? [
            ...said([removeQuestion(row)], announce),
            button(S.CONFIRM, 'Remove', () => projects.confirm()),
            button(S.CANCEL, 'Cancel', () => projects.cancel()),
          ]
          : [row.busy ? h(View, { key: 'busy' }, announce(row.restoring ? 'Bringing it back…' : 'Removing…')) : button(S.REMOVE, 'Remove from this phone', () => projects.askRemove())]),
      );
    },
  });
}
