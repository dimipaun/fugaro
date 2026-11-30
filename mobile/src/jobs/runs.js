// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The read J2's view is handed: one paired project's runs, over its session
// (mobile identity-pairing plan, task I2; F30, D112, D2797).
//
// **Why the client is a file of its own.** `running.js` judges a reading and
// builds no client: it decides what a running run is from what it is handed,
// and `list.js` wires it. I2 is the task where a real session arrives, so this
// is where the client is built -- per paired project, the run's outcome entry
// (`outcomes/$day/$slug/$run`, J1's one granted node) beside its share of the
// day the app already reads (`spend/$day/runs/$slug/$run`, D112's grant) --
// answering exactly the reading `running.js` documents, and nothing else.
//
// **The credential is the session's and the URL is the app's.** The port
// carries no database URL, deliberately: it is the pairing answer's config and
// not something a surface may hold (`src/continuity/restore.js` and
// `internal/mobilesession/contract.go` both record that the session has no such
// member). So the Realtime Database URL is handed in with the paired project --
// it is what the app paired with -- while the token comes from
// `session.idToken()` and from nowhere else. A rotation the session performs is
// therefore invisible here: this file never holds a token, and the one thing it
// does with one is put it in the one header it builds.
//
// **Where a run id comes from is part of this read.** A device may read
// `spend/$day/runs/$slug/$run` and **not** the nodes above it, so a day's runs
// cannot be enumerated: the ids are what the app already holds (the launch it
// made, the reply it read) and the caller hands them in, each with the
// repository slug the two paths are composed from. The timeout J2's row may
// carry is handed in the same way, from what the app knows (`running.js` says
// why it is optional: no readable node carries a repository's `timeouts.total`).
//
// **An absent node is a fact; a read that failed is not.** An absent outcome
// entry means the run may still be going, and an absent day share means the
// spend is `unavailable()` and prints `n/a` (`lines.js`). A request that could
// not be made, a project that refused the token, or an answer that is not a
// value the tree writes refuses the project's **whole** reading instead:
// `list.js` draws that refusal as the project's `unreachable` row, which is
// what it is -- this phone could not read this project, and "nothing is running
// here" is the one thing the view must not say about one.

import { assertSessionPort } from '../../../shared/mobile-session/port.js';
import { measured, unavailable, usd } from '../feed/index.js';
import { runDay } from './running.js';

/**
 * The refusals of the wiring and of the read. The first group `createRunsRead`
 * answers with, and they are the app's data (the projects it paired, the run
 * ids it holds); the second group `readRuns` answers with, and `list.js` draws
 * every one of them as an unreachable row.
 */
export const RUNS_CODES = Object.freeze({
  /** The paired projects are not a list. */
  BAD_PROJECTS: 'bad-projects',
  /** A project's entry is not one: no id, no URL, or the same project twice. */
  BAD_PROJECT: 'bad-project',
  /** A project's database URL is not one a read can be built from. */
  BAD_DATABASE_URL: 'bad-database-url',
  /** A project's held runs are not a list, or name the same run twice. */
  BAD_RUNS: 'bad-runs',
  /** A held run is not one: no id, or an id that is not a run id. */
  BAD_RUN: 'bad-run',
  /** A held run's repository slug is not a slug. */
  BAD_SLUG: 'bad-slug',
  /** A held run's repository timeout is present and not whole milliseconds. */
  BAD_TIMEOUT: 'bad-timeout',
  /** The session names a project the app has no database URL for. */
  UNKNOWN_PROJECT: 'unknown-project',
  /** The session answered an access token that is not one. */
  BAD_TOKEN: 'bad-token',
  /** The database answered the read with something other than 200. */
  REFUSED: 'refused',
  /** The request could not be made at all. */
  NETWORK: 'network',
  /** A 200 whose body is not the value the node holds. */
  BAD_ANSWER: 'bad-answer',
});

/** A slug, as `feed/paths.js` reads one off `internal/task`: `[a-z0-9-]`, at
 * most 63 characters. Restated rather than imported because that module's gate
 * **denies** the `outcomes` family and keeps its judgements off its own door,
 * and this read composes the one path the gate would refuse. */
const SLUG_RE = /^[a-z0-9-]{1,63}$/;

/** The longest database URL, in characters: `shared/mobile-session/port.js`'s
 * own bound for an endpoint, and a URL longer than it names no project. */
const MAX_DATABASE_URL_LENGTH = 2048;

/** The scheme a database URL must spell: the token is a credential, and one
 * sent over a cleartext scheme is a credential disclosed. */
const SCHEME = 'https://';

/** A frozen refusal, in the shape the app's modules use. */
function refuse(code, field) {
  return Object.freeze({ ok: false, code, field });
}

function isNode(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

/** A project's database URL, one trailing slash removed, or a refusal. */
function judgeDatabaseUrl(url) {
  if (typeof url !== 'string' || url.length === 0 || url.length > MAX_DATABASE_URL_LENGTH || /\s/.test(url)) {
    return refuse(RUNS_CODES.BAD_DATABASE_URL, 'databaseUrl');
  }
  const host = url.startsWith(SCHEME) ? url.slice(SCHEME.length) : '';
  if (host.length === 0 || host.startsWith('/')) return refuse(RUNS_CODES.BAD_DATABASE_URL, 'databaseUrl');
  return Object.freeze({ ok: true, url: url.endsWith('/') ? url.slice(0, -1) : url });
}

/** One held run: its id (which names the day), its repository's slug, and the
 * repository's total timeout where the app knows it. */
function judgeRun(held) {
  if (!isNode(held)) return refuse(RUNS_CODES.BAD_RUN, 'runs[]');
  const day = typeof held.run === 'string' ? runDay(held.run) : null;
  if (day === null) return refuse(RUNS_CODES.BAD_RUN, 'runs[].run');
  if (typeof held.slug !== 'string' || !SLUG_RE.test(held.slug)) return refuse(RUNS_CODES.BAD_SLUG, 'runs[].slug');
  const timeoutMs = held.timeoutMs;
  const bounded = timeoutMs !== null && timeoutMs !== undefined;
  if (bounded && (typeof timeoutMs !== 'number' || !Number.isInteger(timeoutMs) || timeoutMs <= 0)) {
    return refuse(RUNS_CODES.BAD_TIMEOUT, 'runs[].timeoutMs');
  }
  return Object.freeze({ ok: true, run: Object.freeze({ run: held.run, slug: held.slug, day, timeoutMs: bounded ? timeoutMs : null }) });
}

/** One paired project's entry: the id the session addresses it by, its database
 * URL, and the runs the app already holds for it. */
function judgeProject(entry) {
  if (!isNode(entry)) return refuse(RUNS_CODES.BAD_PROJECT, 'projects[]');
  const projectId = entry.projectId;
  if (typeof projectId !== 'string' || projectId.length === 0) return refuse(RUNS_CODES.BAD_PROJECT, 'projectId');
  const url = judgeDatabaseUrl(entry.databaseUrl);
  if (!url.ok) return url;
  if (!Array.isArray(entry.runs)) return refuse(RUNS_CODES.BAD_RUNS, 'runs');
  const runs = [];
  const seen = new Set();
  for (const held of entry.runs) {
    const run = judgeRun(held);
    if (!run.ok) return run;
    // One run, one row: two entries for one id would read the same two nodes
    // twice and draw the run twice, which is a wiring defect and not a list.
    if (seen.has(run.run.run)) return refuse(RUNS_CODES.BAD_RUNS, 'runs');
    seen.add(run.run.run);
    runs.push(run.run);
  }
  return Object.freeze({ ok: true, project: Object.freeze({ projectId, databaseUrl: url.url, runs: Object.freeze(runs) }) });
}

/** Every paired project, judged once, or the refusal that names the defect. */
function judgeProjects(projects) {
  if (!Array.isArray(projects)) return refuse(RUNS_CODES.BAD_PROJECTS, 'projects');
  const judged = [];
  const seen = new Set();
  for (const entry of projects) {
    const project = judgeProject(entry);
    if (!project.ok) return project;
    if (seen.has(project.project.projectId)) return refuse(RUNS_CODES.BAD_PROJECT, 'projectId');
    seen.add(project.project.projectId);
    judged.push(project.project);
  }
  return Object.freeze({ ok: true, projects: Object.freeze(judged) });
}

/**
 * One node of the database, read with the session's token.
 *
 * The token travels in a header and never in the URL: a URL is the thing this
 * app logs, shares and shows, and this tree's rule is that a credential is not
 * in one. `null` is the database's own answer for a node that is not there, and
 * it is a value here and not a failure -- the caller decides what an absent
 * node means (see the header).
 */
async function readNode(url, token, fetch) {
  let response;
  try {
    response = await fetch(url, { method: 'GET', headers: Object.freeze({ Authorization: `Bearer ${token}` }) });
  } catch {
    return refuse(RUNS_CODES.NETWORK, 'network');
  }
  if (!isNode(response) || typeof response.text !== 'function') return refuse(RUNS_CODES.BAD_ANSWER, 'response');
  let body;
  try {
    body = await response.text();
  } catch {
    return refuse(RUNS_CODES.NETWORK, 'network');
  }
  // A refusal's own sentence is the database's and is not carried: what the
  // caller branches on is that this project did not answer the read.
  if (response.status !== 200) return refuse(RUNS_CODES.REFUSED, 'response');
  try {
    return Object.freeze({ ok: true, value: JSON.parse(body) });
  } catch {
    return refuse(RUNS_CODES.BAD_ANSWER, 'response');
  }
}

/**
 * The run's spend, as a figure: its `spent` micro-dollars of the day.
 *
 * `spent` and not `reserved`: what a person asks of a running job is what it
 * has cost, and the reservation is a ceiling the budget holds rather than money
 * spent. An absent `spent` is zero -- the tree's own `omitempty`, the same rule
 * `feed/nodes.js` reads a counter with -- and a node that is not there at all is
 * `unavailable()`, which prints `n/a` rather than a zero this phone did not
 * read.
 */
function spendFigure(node) {
  if (!isNode(node)) return unavailable();
  const micros = node.spent;
  if (micros === undefined || micros === null) return measured(0);
  const dollars = usd(micros);
  return dollars === null ? unavailable() : measured(dollars);
}

/** One held run's reading: its two nodes, read together. */
async function readRun(project, held, token, fetch) {
  const base = `${project.databaseUrl}/`;
  const [outcome, share] = await Promise.all([
    readNode(`${base}outcomes/${held.day}/${held.slug}/${held.run}.json`, token, fetch),
    readNode(`${base}spend/${held.day}/runs/${held.slug}/${held.run}.json`, token, fetch),
  ]);
  if (!outcome.ok) return outcome;
  if (!share.ok) return share;
  // `null` is an absent node; anything else has to be a node. A number or a
  // list is not a value this tree writes at either path, and a reading built
  // from one would be a reading of something nobody stored.
  if (outcome.value !== null && !isNode(outcome.value)) return refuse(RUNS_CODES.BAD_ANSWER, 'outcome');
  if (share.value !== null && !isNode(share.value)) return refuse(RUNS_CODES.BAD_ANSWER, 'spend');
  return Object.freeze({
    ok: true,
    entry: Object.freeze({
      run: held.run,
      spend: spendFigure(share.value),
      outcome: outcome.value,
      timeoutMs: held.timeoutMs,
    }),
  });
}

/**
 * One paired project's reading, in the shape `running.js` documents: the
 * project, `reachable: true`, and one entry per run the app holds.
 *
 * The session is asserted through the port first, and `idToken()` is called
 * outside any `catch`: a session that has ended refuses `signed-out`, and that
 * refusal is the session's own -- it travels through `list.js` (which passes a
 * port refusal on rather than drawing a row for it) so a screen that signs out
 * stops rather than accusing a project of an outage it did not have.
 */
async function readRuns({ projects, fetch }, session) {
  assertSessionPort(session);
  const project = projects.find((entry) => entry.projectId === session.project_id);
  // A project the app paired and has no URL for is one this phone cannot read,
  // and the refusal says so where the wiring can be looked at.
  if (project === undefined) return refuse(RUNS_CODES.UNKNOWN_PROJECT, 'project_id');
  const token = await session.idToken();
  if (typeof token !== 'string' || token === '') return refuse(RUNS_CODES.BAD_TOKEN, 'idToken');
  const readings = await Promise.all(project.runs.map((held) => readRun(project, held, token, fetch)));
  const failed = readings.find((reading) => !reading.ok);
  if (failed !== undefined) return failed;
  return Object.freeze({
    ok: true,
    project: session.project_id,
    reachable: true,
    runs: Object.freeze(readings.map((reading) => reading.entry)),
  });
}

/**
 * The read `JobList` is handed for the paired projects.
 *
 *     const read = createRunsRead({ projects, fetch });
 *     if (!read.ok) …                    // a wiring or a paired-list defect
 *     const list = createJobList({ …, sessions, readRuns: read.readRuns });
 *
 * Returns `{ ok: true, readRuns }` or a refusal naming the field of the app's
 * own data that is not one (`RUNS_CODES`'s first group) -- the shape
 * `refresh.js` uses for the config it is handed. A missing `fetch` is a
 * `TypeError` instead, because that is a wiring defect and not data
 * (`createProjectSession`'s rule).
 *
 * `projects` is one entry per paired project, in the order the sessions are
 * handed to the list: `{ projectId, databaseUrl, runs }`, where `runs` is what
 * the app already holds for that project -- `{ run, slug, timeoutMs? }` each.
 */
export function createRunsRead({ projects = [], fetch } = {}) {
  if (typeof fetch !== 'function') throw new TypeError('a fetch port is required');
  const judged = judgeProjects(projects);
  if (!judged.ok) return judged;
  const held = judged.projects;
  return Object.freeze({ ok: true, readRuns: (session) => readRuns({ projects: held, fetch }, session) });
}
