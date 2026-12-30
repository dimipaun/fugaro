// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The projects' trees: the home screen of a phone with a paired project (`list`),
// what the first screen of one without says of them (`saved`), and one project's
// page (`page`), in the phone's own scheme.

import { CONNECTION } from '../connection/index.js';
import { RESTORE_CODES } from '../continuity/index.js';
import { STYLES, createKit } from '../kit/index.js';
import { REMEMBERED } from '../pairing-screen/index.js';
import { PROJECT_STATES, stateOf } from './controller.js';
import { createLive, isOld, killWords } from './live.js';

/** The element names, in one place so a test can look them up. */
export const PROJECTS_SCREEN = Object.freeze({
  SAVED: 'projects-saved',
  LIST: 'projects-list',
  LIST_TITLE: 'projects-list-title',
  MENU: 'projects-menu',
  PAIR: 'projects-pair',
  HOW: 'projects-how',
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
  KILL: 'projects-kill',
  RUN: 'projects-run',
  SPEND: 'projects-spend',
});

/** What each state is called, what it says on the project's page, and its one action. */
const WORDS = Object.freeze({
  [PROJECT_STATES.CHECKING]: ['Checking…', null, null],
  [PROJECT_STATES.OK]: ['Connected', null, null],
  [PROJECT_STATES.SIGNED_OUT]: ['Account signed out', 'This project still works, but its account is signed out on this phone.', 'Sign in again'],
  [PROJECT_STATES.ENDED]: ['Access ended', 'This phone has no working session for this project. If you’re still on it, try to bring it back.', 'Bring it back'],
  [PROJECT_STATES.MOBILE_OFF]: ['Phone access is off', 'Phone access is turned off for this project. Ask an admin.', 'Try again'],
  [PROJECT_STATES.NO_ANSWER]: ['Can’t reach it', 'The project didn’t answer. Check your connection; the app keeps trying.', null],
  [PROJECT_STATES.UNAVAILABLE]: ['Not available', 'The project’s service isn’t working right now. The app keeps trying.', null],
  [PROJECT_STATES.LOCKED]: ['Couldn’t read it', 'The phone couldn’t read this project’s keys. Unlock the phone; the app keeps trying.', null],
  [PROJECT_STATES.DAMAGED]: ['Damaged', 'This phone’s record of the project is damaged. Remove it, then ask your admin for a new invitation.', null],
  [CONNECTION.NEEDS_UPDATE]: ['Needs an update', 'Runs can’t be shown yet. Someone needs to run “fugaro update” on a computer.', null],
  [CONNECTION.REVOKED]: ['Access ended', 'This phone was removed from the project. If you’re still on it, try to bring it back.', 'Bring it back'],
  [CONNECTION.RENEW]: ['Not connected', 'This phone is no longer connected to the project. Bring it back to connect again.', 'Bring it back'],
});

/** The connection's statuses that are a row's state too. The others have words of their own. */
const STATE_OF = Object.freeze({
  [CONNECTION.LOADING]: PROJECT_STATES.CHECKING,
  [CONNECTION.LIVE]: PROJECT_STATES.OK,
  [CONNECTION.OFFLINE]: PROJECT_STATES.NO_ANSWER,
  [CONNECTION.UNREACHABLE]: PROJECT_STATES.UNAVAILABLE,
  [CONNECTION.LOCKED]: PROJECT_STATES.LOCKED,
  [CONNECTION.MOBILE_OFF]: PROJECT_STATES.MOBILE_OFF,
});

/** What a row knows better than the connection. Of all else the connection's word is the newer. */
const ROW_KNOWS = Object.freeze([PROJECT_STATES.ENDED, PROJECT_STATES.MOBILE_OFF, PROJECT_STATES.DAMAGED]);

/** What only bringing the project back mends. */
const ENDED = Object.freeze([PROJECT_STATES.ENDED, CONNECTION.REVOKED, CONNECTION.RENEW]);

/** The kit's colour of a state: what is over for good is not what may pass. */
const COLORS = Object.freeze({ [PROJECT_STATES.OK]: 'ok', [PROJECT_STATES.CHECKING]: 'muted', [PROJECT_STATES.ENDED]: 'bad', [PROJECT_STATES.DAMAGED]: 'bad' });

const HOW_TO_PAIR = 'To pair a project, open the invitation link your admin sent you.';

const ENDED_SIGNED_OUT = ['Access ended', 'This phone has no working session for this project. Sign in again, then try to bring it back.', 'Sign in again'];

/** The words of one row's state, or of what its page found. */
const wordsOf = (row, state = stateOf(row)) => (ENDED.includes(state) && row.signedOut ? ENDED_SIGNED_OUT : WORDS[state]);

/** What the open project's page is about: the row's state or its connection's, and the data to draw, or null. */
function openState(row, connection, now) {
  if (ROW_KNOWS.includes(row.session)) return { state: row.session, data: null, old: false };
  const { status, data } = connection;
  const old = isOld(connection, now);
  if (status === CONNECTION.LIVE) return { state: old ? PROJECT_STATES.CHECKING : stateOf({ ...row, session: PROJECT_STATES.OK }), data, old };
  return { state: STATE_OF[status] ?? status, data, old };
}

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

/** Build the three trees, as functions of the controller's state and the phone's scheme. */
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
  const kit = createKit({ React, View, Text, Pressable, ScrollView, status: S.STATUS });
  const live = createLive({ React, View, Text, types: S });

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

  const capital = (word) => word.charAt(0).toUpperCase() + word.slice(1);

  const rowOf = (project, { C, row }) => row({
    type: S.ROW,
    key: project.id,
    name: project.id,
    detail: project.role === null ? null : capital(project.role),
    state: wordsOf(project)[0],
    color: C[COLORS[stateOf(project)] ?? 'warn'],
    onPress: () => projects.open(project.id),
  });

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

  /** The offers, with their title and the controls of them all. */
  function offersOf(state, pieces) {
    const { C, button, say } = pieces;
    const offers = offersAtHome(state);
    return [
      ...(offers.length === 0 ? [] : [
        h(Text, { key: 'offers-title', accessibilityRole: 'header', style: [STYLES.value, { color: C.ink }] }, 'Bring back'),
        say('offers', OFFERS),
      ]),
      ...offers.map((offer) => offerOf(offer, state.rows.length === 0, state, pieces)),
      offers.filter(({ busy, refusal }) => !busy && !refusal?.signIn).length < 2 ? null : button(S.RESTORE_ALL, 'Bring them all back', () => projects.restoreAll()),
      state.status === 'unreadable' || state.offline || state.unchecked !== null ? button(S.RETRY, 'Try again', () => projects.refresh()) : null,
    ];
  }

  return Object.freeze({
    /** What the first screen says of the projects while none is here, or null for nothing. */
    saved(state, scheme) {
      const pieces = kit(scheme);
      const sentences = generalAtHome(state);
      if (offersAtHome(state).length === 0 && sentences.length === 0) return null;
      return h(View, { type: S.SAVED, key: S.SAVED, style: STYLES.group }, ...said(sentences, pieces.announce), ...offersOf(state, pieces));
    },
    /** The paired projects. `onPair` is null in a build that has no camera to scan a code with. */
    list(state, scheme, { onMenu, onPair }) {
      const pieces = kit(scheme);
      const { page, header, menu, button, note, announce } = pieces;
      return page(
        S.LIST,
        header({ title: S.LIST_TITLE }, 'Projects', null, menu(S.MENU, onMenu)),
        ...said(generalAtHome(state), announce),
        ...state.rows.map((project) => rowOf(project, pieces)),
        ...offersOf(state, pieces),
        h(View, { key: 'spacer', style: STYLES.spacer }),
        onPair === null ? note(S.HOW, HOW_TO_PAIR) : button(S.PAIR, 'Pair a project', onPair, true),
      );
    },
    /** What changed, as one sentence, for iOS, which does not read a live region. */
    spoken(state, connection, now) {
      const row = openRow(state);
      if (row === undefined) return [...generalAtHome(state), ...spokenOffers(state)].join(' ');
      const { state: shown, data } = openState(row, connection, now);
      const [word, body] = wordsOf(row, shown);
      const conflicts = conflictsOf(state, row);
      return [...general({ ...state, offline: false }), `${row.id}. ${word}.`, body, data?.kill ? `${killWords(isOld(connection, now))}.` : null, savedOf(row, conflicts), ...spokenOf(conflicts, state), state.confirming ? removeQuestion(row) : null].filter(Boolean).join(' ');
    },
    /** What a run's page is drawn from: the open project's data, or null when none may be shown, whether it is old, and what is wrong. */
    found(state, connection, now) {
      const row = openRow(state);
      const { state: shown, data, old } = openState(row, connection, now);
      return { data, old, trouble: shown === PROJECT_STATES.SIGNED_OUT ? null : wordsOf(row, shown)[1] };
    },
    /** The open project's page, over its connection's snapshot. `onOpen` is given a run that is pressed; without it no run is a control. */
    page(state, scheme, { connection, now, onOpen }) {
      const pieces = kit(scheme);
      const { C, button, announce, facts, header, section, say } = pieces;
      const row = openRow(state);
      const conflicts = conflictsOf(state, row);
      const { state: shown, data, old } = openState(row, connection, now);
      const [word, body, action] = wordsOf(row, shown);
      const known = [['Address', row.host], ['Your role', row.role], ['Account', accountOf(row)], ['State', word]].filter(([, value]) => value !== null);
      return h(
        ScrollView,
        { type: S.ROOT, key: S.ROOT, style: [STYLES.page, { backgroundColor: C.page }], contentContainerStyle: STYLES.content },
        header({ back: S.BACK, title: S.TITLE }, row.id, () => projects.close()),
        // Whether this project answers is said below, and by its own connection.
        ...said(general({ ...state, offline: false }), announce),
        ...said([body, savedOf(row, conflicts)].filter(Boolean), announce),
        ...conflicts.map((offer) => offerOf(offer, false, state, pieces)),
        action === null || row.busy ? null : button(S.ACT, action, () => projects.act(ENDED.includes(shown)), true),
        data === null && shown === PROJECT_STATES.CHECKING && !row.busy ? say('reading', 'Reading the project…') : null,
        ...(data === null ? [] : live(connection, pieces, { old, now, onOpen })),
        section('Your access'),
        facts(known),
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
