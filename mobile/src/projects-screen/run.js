// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// One run's page, from the snapshot its project's page is drawn from.
//
// **It knows what a run is doing, and not how it ended.** A project lists a run
// only while it goes, and says no more than its current stage. So a run that left
// the list is said to be no longer running, over what was last known of it.

import { validateExternalUrl } from '../../../shared/url/index.js';
import { confirmIds } from '../connection/index.js';
import { STYLES, createKit } from '../kit/index.js';
import { blockedOf, buttonOf, effectOf, outcomeOf } from './cancel.js';
import { costOf, doingOf, lasted, stageOf, titleOf } from './live.js';

/** The element names, in one place so a test can look them up. */
export const RUN_SCREEN = Object.freeze({
  ROOT: 'run-root',
  BACK: 'run-back',
  TITLE: 'run-title',
  NAME: 'run-name',
  STATUS: 'run-status',
  STAGE: 'run-stage',
  LATEST: 'run-latest',
  PULL: 'run-pull',
  CANCEL: 'run-cancel',
  AGAIN: 'run-cancel-again',
  CONFIRM: 'run-cancel-confirm',
  KEEP: 'run-cancel-keep',
  QUESTION: 'run-cancel-question',
});

const GONE = 'This run is no longer running.';
/** Said when some entries could not be read, and the run may be one of them. */
const NOT_FOUND = 'This run can’t be found any more. It may have finished.';

/** The hosts the CLI opens pull requests on, as the console's own list has them. */
const PULL_HOSTS = Object.freeze(['bitbucket.org', 'github.com']);
/** A page of a pull request and no other, so that no link here leads to a host's sign-in or consent page. */
const PULL_RE = /^https:\/\/(github\.com\/[\w.-]+\/[\w.-]+\/pull|bitbucket\.org\/[\w.-]+\/[\w.-]+\/pull-requests)\/[1-9]\d*$/;

/** Why the budget stopped a run (`internal/budget`'s reasons). One this build does not know is not said. */
const HALTS = Object.freeze({
  kill_switch: 'A stop switch was on',
  run_cap: 'It reached its cost cap',
  repo_daily_cap: 'The repository reached its daily cap',
  global_daily_cap: 'The project reached its daily cap',
  no_cap: 'No cost cap is set for it',
  budget_unavailable: 'The budget couldn’t be reached',
  budget_token_expired: 'Its access to the budget ran out',
  creds_rules_denied: 'The project’s database refused its writes',
});

/** The run's pull request, or null for none that may be opened. */
export function pullOf({ prUrl }) {
  const verdict = validateExternalUrl(prUrl, PULL_HOSTS);
  return verdict.ok && PULL_RE.test(verdict.url) && !verdict.url.includes('..') ? verdict.url : null;
}

/**
 * Build the page, a component. It is drawn while its project's data may be shown.
 * `opened` is the run that was pressed and when it was read; `found` is the
 * projects' `found`, and `readAt` its data's. `cancel` is what `createRunCancels`
 * knows of the run, its `state`, with the `project`'s name, `onConfirm` and `onRetry`.
 *
 * @param {object} options React, react-native's primitives and, besides them:
 * @param {Function} options.Page the page component of `src/app/page.js`
 * @param {Function} options.openUrl react-native's `Linking.openURL`
 */
export function createRunPage({ React, View, Text, Pressable, ScrollView, Page, openUrl }) {
  const { createElement: h, useEffect, useState } = React;
  const S = RUN_SCREEN;
  const kit = createKit({ React, View, Text, Pressable, ScrollView, status: S.STATUS });

  return function RunPage({ scheme, opened, found: { data, old, trouble }, readAt, now, cancel, onBack }) {
    const [seen, setSeen] = useState(opened);
    const [failed, setFailed] = useState(false);
    /** The question that is open: the run it is about and its ids, as they were when it was asked. */
    const [asking, setAsking] = useState(null);
    const listed = data.runs?.find(({ slug, run }) => slug === opened.run.slug && run === opened.run.run);
    useEffect(() => {
      if (listed !== undefined) setSeen({ run: listed, readAt });
    }, [listed, readAt]);
    const last = listed === undefined ? seen : { run: listed, readAt };
    const { run } = last;
    const { C, page, header, section, row, facts, button, danger, off, note, say, announce } = kit(scheme);

    // Runs that could not be read say nothing of this one.
    const gone = data.runs !== null && listed === undefined;
    const goneWords = data.skipped > 0 ? NOT_FOUND : GONE;
    const aged = old || listed === undefined;
    const [state, color, since] = doingOf(run, last.readAt);
    const stage = `${stageOf(run)}${run.round > 1 ? `, round ${run.round}` : ''}`;
    const special = color === 'accent' ? null : state;
    let why = null;
    if (run.halted !== null) why = Object.hasOwn(HALTS, run.halted) ? HALTS[run.halted] : null;
    else if (special !== null && !gone) why = since;

    const about = [run.repo, run.startedAt === null ? null : `started ${lasted(now - run.startedAt)} ago`, costOf(run)].filter((part) => part !== null);
    const pull = pullOf(run);
    const notOpened = pull === null ? '' : `It couldn’t be opened. In your browser, go to ${pull.slice('https://'.length)}`;
    const open = async () => {
      setFailed(false);
      try {
        await openUrl(pull);
      } catch {
        // A phone with no browser: the address is said.
        setFailed(true);
      }
    };
    const blocked = gone ? goneWords : blockedOf(cancel.state, run, aged);
    if (asking !== null) {
      const { run: named, ids } = asking;
      const question = `Cancel ${named.title === null ? titleOf(named) : `“${named.title}”`}?`;
      const effect = effectOf(run.waitingUntil !== null && run.waitingUntil > now);
      const keep = () => setAsking(null);
      return h(Page, { key: 'confirm', onBack: keep, spoken: [question, effect, blocked].filter((part) => part !== null).join(' ') }, page(
        S.QUESTION,
        header({ back: S.BACK, title: S.TITLE }, 'Confirm', keep),
        h(
          View,
          { key: 'question', style: STYLES.middle },
          h(Text, { accessibilityRole: 'header', style: [STYLES.heading, { color: C.ink }] }, question),
          note('which', `${named.repo} · run ${named.run.slice(-4)} · ${cancel.project}`),
          note('effect', effect),
        ),
        blocked === null ? null : h(View, { key: 'blocked' }, announce(blocked)),
        blocked === null ? danger(S.CONFIRM, 'Cancel the run', () => {
          keep();
          cancel.onConfirm(named.run, ids);
        }) : off(S.CONFIRM, 'Cancel the run'),
        button(S.KEEP, 'Keep it running', keep),
      ));
    }
    const outcome = outcomeOf(cancel.state, gone);
    const action = gone ? null : buttonOf(cancel.state);
    const [type, label, press] = action === 'again'
      ? [S.AGAIN, 'Try again', () => cancel.onRetry(run.run)]
      : [S.CANCEL, 'Cancel this run', () => setAsking({ run, ids: confirmIds() })];
    let footer = [];
    if (action !== null) footer = blocked === null ? [danger(type, label, press)] : [off(type, label), note('why', blocked)];
    let heading = 'Now';
    if (gone) heading = 'Last known';
    else if (aged) heading = 'At the last check';
    const said = [trouble, gone ? goneWords : null].filter((sentence) => sentence !== null);
    const spoken = [`${titleOf(run)}.`, special === null || gone ? null : `${special}.`, ...said, failed && pull !== null ? notOpened : null, outcome].filter((part) => part !== null).join(' ');

    return h(Page, { key: 'run', onBack, spoken }, page(
      S.ROOT,
      header({ back: S.BACK, title: S.TITLE }, 'Run', onBack),
      ...said.map((sentence) => h(View, { key: sentence }, announce(sentence))),
      // Not announced: it changes by the minute.
      aged ? say('old', gone ? `Last seen ${lasted(now - last.readAt)} ago.` : `These figures are ${lasted(now - last.readAt)} old.`) : null,
      h(
        View,
        { key: 'about', style: { gap: 2, marginHorizontal: 2 } },
        h(Text, { type: S.NAME, accessibilityRole: 'header', style: [STYLES.heading, { color: C.ink, textAlign: 'left' }] }, titleOf(run)),
        h(Text, { accessibilityLabel: about.join(', '), style: [STYLES.text, { color: C.muted }] }, about.join(' · ')),
      ),
      section(heading),
      row({ type: S.STAGE, name: stage, detail: why, state: special, color: aged ? C.muted : C[color] }),
      ...(run.action === null ? [] : [
        section(aged ? 'Latest then' : 'Latest'),
        h(
          View,
          { type: S.LATEST, key: S.LATEST, accessible: true, style: [STYLES.card, { backgroundColor: C.card, borderColor: C.line }] },
          h(Text, { style: [STYLES.text, { color: C.ink }] }, run.action),
        ),
      ]),
      run.requestedBy === null ? null : facts([['Started by', run.requestedBy]]),
      failed && pull !== null ? h(View, { key: 'failed' }, announce(notOpened)) : null,
      pull === null ? null : button(S.PULL, 'Open the pull request', open),
      outcome === null ? null : h(View, { key: 'outcome' }, announce(outcome)),
      ...footer,
    ));
  };
}
