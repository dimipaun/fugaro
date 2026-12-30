// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What is live on a project's page: its stop switch, the runs that are going and
// the day's spend, drawn from its connection's snapshot (`src/connection/`).
//
// **Everything is measured from when it was read**, so that a figure that is no
// longer fresh says how old it is and never grows as if it were.

import { STALE_AFTER_MS, percent, usd } from '../feed/index.js';
import { CONNECTION } from '../connection/index.js';
import { STYLES } from '../kit/index.js';

/** What is said of the stop switch. */
export const killWords = (old) => (old ? 'The stop switch was on at the last check' : 'The stop switch is on: runs stop and none can start');

/** `watch.LostAfter`: the silence after which `fugaro watch` calls a run lost. */
const QUIET_AFTER_MS = 180_000;

/** The runner's stages, as a person reads them. */
const STAGES = Object.freeze({
  bootstrap: 'Starting',
  plan: 'Planning',
  implement: 'Writing',
  review: 'Reviewing',
  review_first: 'Reviewing',
  adversarial: 'Reviewing',
  triage: 'Reviewing',
  fix: 'Fixing',
  render: 'Rendering',
  diagnose: 'Diagnosing',
});

const BAR = Object.freeze({ height: 8, borderRadius: 4, overflow: 'hidden' });

/** Whether a snapshot's data may no longer be what the project holds. */
export const isOld = ({ status, readAt }, now) => readAt !== null
  && (![CONNECTION.LIVE, CONNECTION.NEEDS_UPDATE].includes(status) || now - readAt > STALE_AFTER_MS);

export function lasted(ms) {
  const minutes = Math.floor(ms / 60_000);
  if (minutes < 1) return 'under 1 min';
  if (minutes < 60) return `${minutes} min`;
  if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} h`;
  return `${Math.floor(minutes / (24 * 60))} days`;
}

const money = (dollars) => `$${Number.isInteger(dollars) ? dollars : dollars.toFixed(2)}`;

/** A run's cost, or null when it is not known. */
export function costOf({ spent }) {
  const cost = usd(spent);
  return cost === null ? null : money(cost);
}

/** A run without a title is known by the last four characters of its id. */
export const titleOf = ({ title, run }) => title ?? `Run ${run.slice(-4)}`;

/** A stage this build does not know is drawn by its own name. */
export function stageOf({ stage }) {
  if (stage === null) return 'Running';
  if (Object.hasOwn(STAGES, stage)) return STAGES[stage];
  const words = stage.replaceAll('_', ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** What a run was doing at `readAt`: its state, the kit's colour for it, and how long. */
export function doingOf(run, readAt) {
  const age = run.startedAt === null ? null : lasted(readAt - run.startedAt);
  const heard = run.updatedAt ?? run.startedAt;
  if (run.halted !== null) return ['Stopped', 'warn', age];
  if (heard !== null && readAt - heard > QUIET_AFTER_MS) return ['Gone quiet', 'warn', `last heard ${lasted(readAt - heard)} ago`];
  if (run.waitingUntil !== null && run.waitingUntil > readAt) return ['Waiting', 'warn', `resumes in ${lasted(run.waitingUntil - readAt)}`];
  return [stageOf(run), 'accent', age];
}

/** Build the sections, as a function of a snapshot that has data. `types` names the elements. */
export function createLive({ React, View, Text, types }) {
  const h = React.createElement;

  function rowOf(run, readAt, old, { C, row }, onOpen) {
    const [state, color, since] = doingOf(run, readAt);
    return row({
      type: types.RUN,
      key: `${run.slug}/${run.run}`,
      name: titleOf(run),
      detail: [run.repo, since, costOf(run)].filter((part) => part !== null),
      state,
      color: old ? C.muted : C[color],
      onPress: onOpen && (() => onOpen(run)),
    });
  }

  function spendOf({ countedUsd, dailyCapUsd }, { C }) {
    const used = percent(countedUsd, dailyCapUsd);
    let amount = 'The spend couldn’t be read';
    if (countedUsd !== null) amount = dailyCapUsd === null ? money(countedUsd) : `${money(countedUsd)} of ${money(dailyCapUsd)}`;
    const share = used === null ? null : `${Math.floor(used)}% of the daily cap`;
    const color = used !== null && used >= 100 ? C.bad : STYLES.primary.backgroundColor;
    return h(
      View,
      {
        type: types.SPEND,
        key: types.SPEND,
        accessible: true,
        accessibilityLabel: `${countedUsd === null ? '' : 'Spent '}${amount}${dailyCapUsd === null ? ', no daily cap is set' : ''}`,
        ...(share !== null && { accessibilityRole: 'progressbar', accessibilityValue: { text: share } }),
        style: [STYLES.card, { backgroundColor: C.card, borderColor: C.line }],
      },
      h(Text, { style: [STYLES.value, { color: C.ink }] }, amount),
      dailyCapUsd === null ? h(Text, { style: [STYLES.name, { color: C.muted }] }, 'No daily cap is set') : null,
      used === null ? null : h(View, { style: [BAR, { backgroundColor: C.line }] }, h(View, { style: { height: '100%', width: `${Math.min(used, 100)}%`, backgroundColor: color } })),
    );
  }

  function killOf({ by, reason }, old, { C }) {
    const why = [by, reason].filter((part) => part !== null).join(': ');
    return h(
      View,
      { type: types.KILL, key: types.KILL, accessible: true, accessibilityLiveRegion: 'polite', style: [STYLES.card, { gap: 2, backgroundColor: C.ask, borderColor: C.askLine }] },
      h(Text, { style: [STYLES.value, { color: C.ink }] }, killWords(old)),
      why === '' ? null : h(Text, { style: [STYLES.name, { color: C.askInk }] }, why),
    );
  }

  // shortcut: every run is a mounted row, a list that recycles them when a project has hundreds live.
  return function live({ data, readAt }, pieces, { old, now, onOpen }) {
    const { C, section } = pieces;
    const { runs, skipped, kill } = data;
    const quietly = (sentence) => h(Text, { key: sentence, style: [STYLES.text, { color: C.muted, marginHorizontal: 2 }] }, sentence);
    return [
      // Not announced: it changes by the minute, and what went wrong was said.
      old ? h(Text, { key: 'old', style: [STYLES.text, { color: C.ink }] }, `These figures are ${lasted(now - readAt)} old.`) : null,
      kill === null ? null : killOf(kill, old, pieces),
      ...(runs === null ? [] : [
        section(old ? 'Running at the last check' : 'Running now'),
        ...runs.map((run) => rowOf(run, readAt, old, pieces, onOpen)),
        runs.length === 0 && skipped === 0 ? quietly(old ? 'Nothing was running.' : 'Nothing is running.') : null,
        skipped === 0 ? null : quietly(`${skipped} ${skipped === 1 ? 'run' : 'runs'} can’t be shown here.`),
      ]),
      section(old ? 'Spend at the last check' : 'Today'),
      spendOf(data, pieces),
    ];
  };
}
