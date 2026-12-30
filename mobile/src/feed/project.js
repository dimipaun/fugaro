// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What one paired project's page is drawn from: the four nodes it is read off,
// each through the gate, and those nodes read into the phone's own shape.

import { isEndpoint } from '../../../shared/mobile-session/port.js';
import { cleanText } from './document.js';
import { epochMs, readCaps, readCounters, readKill } from './nodes.js';
import { RUN_RE, SLUG_RE, dayDate, dayKey, request } from './paths.js';

/** The most runs a snapshot carries: the newest. */
export const MAX_RUNS = 500;

const isNode = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);

/** A whole number from the wire: absent is zero (the tree's `omitempty`), anything else is null. */
function whole(value) {
  if (value === undefined || value === null) return 0;
  return Number.isSafeInteger(value) && value >= 0 ? value : null;
}

/** The nodes to read at `nowMs`: `{ day, paths }`. The day is UTC's, as the tree's is. */
export function projectPlan(nowMs) {
  const day = dayKey(nowMs);
  const paths = { agents: 'agents', caps: 'config/caps/global', spend: `spend/${day}/global`, kill: 'config/kill/global' };
  for (const path of Object.values(paths)) if (!request(path).ok) throw new TypeError(`${path} is not granted`);
  return Object.freeze({ day: dayDate(day), paths: Object.freeze(paths) });
}

/** One `agents/$slug/$run` entry, or null when it is not one. Only the members named here leave it. */
function readRun(slug, run, entry) {
  if (!SLUG_RE.test(slug) || !RUN_RE.test(run) || !isNode(entry)) return null;
  const repo = cleanText(entry.repo);
  if (repo === null) return null;
  return Object.freeze({
    slug,
    run,
    repo,
    title: cleanText(entry.title),
    stage: cleanText(entry.stage),
    round: whole(entry.round),
    action: cleanText(entry.action),
    /** Integer micro-dollars, as on the wire. */
    spent: whole(entry.spent),
    // Whether it may be opened is still `shared/url`'s to judge.
    prUrl: isEndpoint(entry.prUrl) ? entry.prUrl : null,
    requestedBy: cleanText(entry.requestedBy),
    startedAt: epochMs(entry.startedAt),
    updatedAt: epochMs(entry.updatedAt),
    halted: cleanText(entry.halted),
    waitingUntil: epochMs(entry.waiting_until),
  });
}

/** Every run of the `agents` node, the newest first, and how many entries are not among them. */
function readRuns(agents) {
  const runs = [];
  let entries = 0;
  for (const [slug, held] of Object.entries(agents ?? {})) {
    for (const [run, entry] of isNode(held) ? Object.entries(held) : [[null, null]]) {
      entries += 1;
      const read = run === null ? null : readRun(slug, run, entry);
      if (read !== null) runs.push(read);
    }
  }
  // A run id begins with its instant.
  runs.sort((a, b) => (a.run < b.run ? 1 : -1));
  const shown = Object.freeze(runs.slice(0, MAX_RUNS));
  return { runs: shown, skipped: entries - shown.length };
}

/**
 * The nodes `projectPlan` names, as a screen draws them, or null when `agents`
 * holds what is not a registry. `agents` is undefined when it was refused, and
 * `runs` is then null: not known, which is not "none".
 */
export function readProject(day, { agents, caps, spend, kill }) {
  if (agents !== undefined && agents !== null && !isNode(agents)) return null;
  const { counters } = readCounters(spend);
  const { kill: held } = readKill(kill);
  return Object.freeze({
    day,
    ...(agents === undefined ? { runs: null, skipped: 0 } : readRuns(agents)),
    dailyCapUsd: readCaps({ global: caps }).caps.globalDaily,
    /** What the cap is compared with. */
    countedUsd: counters?.counted ?? null,
    spentUsd: counters?.spent ?? null,
    notionalUsd: counters?.notional ?? null,
    kill: held === null ? null : Object.freeze({ ...held, by: cleanText(held.by), reason: cleanText(held.reason) }),
  });
}
