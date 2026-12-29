// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The demo's screen: a project as the app draws it, over the demo's own state
// (`createDemoMode().state()`), and the page that asks before a run is
// cancelled. What is cancelled is the target the confirmation machine resolved
// (P6.2), never the sentence that asked for it. The banner and the way out are
// the shell's (`src/app/root.js`).

import { STYLES, createKit } from '../kit/index.js';

/** The element types this screen uses, in one place so a test can name them. */
export const DEMO_SCREEN = Object.freeze({
  ROOT: 'fugaro.demo',
  TITLE: 'fugaro.demo.title',
  WAITING: 'fugaro.demo.waiting',
  RUN: 'fugaro.demo.run',
  STATUS: 'fugaro.demo.status',
  CONFIRM_PAGE: 'fugaro.demo.confirm',
  BACK: 'fugaro.demo.confirm.back',
  QUESTION: 'fugaro.demo.confirm.question',
  CONFIRM: 'fugaro.demo.confirm.go',
  KEEP: 'fugaro.demo.confirm.keep',
});

export const NOT_CANCELLED = 'The run wasn’t cancelled. Try again.';

/** A job state as a person reads it, and the kit's colour for it. */
const WORDS = Object.freeze({
  running: ['Running', 'accent'],
  succeeded: ['Done', 'ok'],
  failed: ['Failed', 'bad'],
  cancelled: ['Cancelled', 'muted'],
});

/**
 * Build the screen, a component of `{ state, scheme }`.
 *
 * @param {object} options React, react-native's primitives and, besides them:
 * @param {Function} options.Page the page component of `src/app/page.js`
 * @param {Function} options.onConfirm the controller's `confirm`
 * @param {Function} options.onLeave the controller's `leave`
 */
export function createDemoScreen({ React, View, Text, Pressable, ScrollView, Page, onConfirm, onLeave }) {
  for (const [name, does] of [['confirming', onConfirm], ['leaving', onLeave]]) {
    if (typeof does !== 'function') throw new TypeError(`createDemoScreen needs what ${name} does`);
  }
  const h = React.createElement;
  const S = DEMO_SCREEN;
  const kit = createKit({ React, View, Text, Pressable, ScrollView, status: S.STATUS });

  return function DemoScreen({ state, scheme }) {
    const [asking, setAsking] = React.useState(false);
    const { C, page, header, section, row, button, danger, note, announce } = kit(scheme);
    const { destructive, problems } = state;
    const asked = destructive === null ? undefined : state.jobs.find(({ runId }) => runId === destructive.target.runId);
    const cancelled = destructive !== null && destructive.confirmed !== null;

    if (asking && asked !== undefined && !cancelled) {
      const question = `Cancel “${asked.title}”?`;
      const failed = destructive.refusal !== null || problems.some(({ at }) => at === 'confirm-send');
      const keep = () => setAsking(false);
      return h(Page, { key: S.CONFIRM_PAGE, onBack: keep, spoken: failed ? NOT_CANCELLED : question }, page(
        S.CONFIRM_PAGE,
        header({ back: S.BACK, title: S.TITLE }, 'Confirm', keep),
        h(
          View,
          { key: 'question', style: STYLES.middle },
          h(Text, { type: S.QUESTION, accessibilityRole: 'header', style: [STYLES.heading, { color: C.ink }] }, question),
          note('what', `The run stops now, in ${asked.repo}. Work it already pushed stays on its branch.`),
        ),
        failed ? h(View, { key: 'failed' }, announce(NOT_CANCELLED)) : null,
        danger(S.CONFIRM, 'Cancel the run', onConfirm),
        button(S.KEEP, 'Keep it running', keep),
      ));
    }

    const jobs = state.jobs.map((job) => (cancelled && job === asked ? { ...job, state: 'cancelled' } : job));
    const rowsOf = (running) => jobs.filter((job) => (job.state === 'running') === running).map((job) => {
      const [word, color] = WORDS[job.state];
      return row({ type: S.RUN, key: job.runId, name: job.title, detail: job.repo, state: word, color: C[color] });
    });
    const orNothing = (rows, sentence) => (rows.length > 0 ? rows : [h(Text, { key: sentence, style: [STYLES.text, { color: C.muted, marginHorizontal: 2 }] }, sentence)]);
    const waiting = asked === undefined || cancelled ? [] : [h(
      Pressable,
      {
        type: S.WAITING,
        key: S.WAITING,
        onPress: () => setAsking(true),
        accessibilityRole: 'button',
        accessibilityLabel: `Cancel “${asked.title}”? It’s still running in ${asked.repo}`,
        style: [STYLES.card, { gap: 2, backgroundColor: C.ask, borderColor: C.askLine }],
      },
      h(Text, { style: [STYLES.value, { color: C.ink }] }, `Cancel “${asked.title}”?`),
      h(Text, { style: [STYLES.name, { color: C.askInk }] }, `It’s still running in ${asked.repo}`),
    )];
    const done = cancelled && asked !== undefined ? `“${asked.title}” was cancelled.` : '';
    return h(Page, { key: S.ROOT, onBack: onLeave, spoken: done }, page(
      S.ROOT,
      header({ title: S.TITLE }, state.account?.fugaroProject ?? '', null),
      done === '' ? null : h(View, { key: 'done' }, announce(done)),
      section('Waiting for you'),
      ...orNothing(waiting, 'Nothing is waiting for you.'),
      section('Running'),
      ...orNothing(rowsOf(true), 'Nothing is running.'),
      section('Finished today'),
      ...orNothing(rowsOf(false), 'Nothing has finished today.'),
    ));
  };
}
