// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The read J2's view is handed, over M3's real session (mobile identity-pairing
// plan, task I2).
//
// Hermetic: the two nodes are answered by a `fetch` this file holds, the session
// is `src/session/fake.js`'s (M3's own code over a variable store and a
// deterministic key), and nothing here opens a socket or reads the clock.

import assert from 'node:assert/strict';
import test from 'node:test';

import { STATE, dayKey } from '../feed/index.js';
import { PORT_CODES, SessionPortError } from '../../../shared/mobile-session/port.js';
import { FAKE_DATABASE_URL, FAKE_ID_TOKEN, FAKE_PROJECT_ID, endSession, pairedSession } from '../session/fake.js';
import { RUNS_CODES, createRunsRead } from './index.js';

const RUN = '20261124-101530-ab12';
const LATER_RUN = '20261124-235900-cd34';
const YESTERDAY_RUN = '20261123-101530-ef56';
const SLUG = 'fugaro';
const TIMEOUT_MS = 21_600_000;

const at = (run) => Date.parse(`${run.slice(0, 4)}-${run.slice(4, 6)}-${run.slice(6, 8)}T${run.slice(9, 11)}:${run.slice(11, 13)}:${run.slice(13, 15)}Z`);
const base = `${FAKE_DATABASE_URL}/`;

/** The two node URLs of one run, as this app composes them. */
function paths(run, { slug = SLUG, databaseUrl = FAKE_DATABASE_URL } = {}) {
  const root = `${databaseUrl}/`;
  const day = dayKey(at(run));
  return {
    outcome: `${root}outcomes/${day}/${slug}/${run}.json`,
    spend: `${root}spend/${day}/runs/${slug}/${run}.json`,
  };
}

/** An absent node: the database answers `200` with `null`, and that is a value
 * this read carries rather than a failure. */
const absent = { status: 200, body: 'null' };

/**
 * The database, answered from a table of `{ status, body }` per URL, with every
 * call recorded. A URL nobody answered for is an absent node, which is what the
 * database really answers for one; a test that wants a refusal seeds it.
 */
function databaseTable(answers = {}) {
  const calls = [];
  const fetch = async (url, init) => {
    calls.push({ url, init });
    const answer = answers[url] ?? absent;
    return { status: answer.status, text: async () => answer.body };
  };
  return { calls, fetch, urls: () => calls.map((call) => call.url).sort() };
}

/** The projects the read is built for, with everything in its defaults. */
function projects({ databaseUrl = FAKE_DATABASE_URL, runs = [{ run: RUN, slug: SLUG, timeoutMs: TIMEOUT_MS }] } = {}) {
  return [{ projectId: FAKE_PROJECT_ID, databaseUrl, runs }];
}

/** A port-conforming session that is not M3's, for the answers M3 cannot give. */
function bareSession({ projectId = FAKE_PROJECT_ID, idToken = async () => FAKE_ID_TOKEN } = {}) {
  return {
    project_id: projectId,
    endpoint: 'https://mobile-fake.invalid',
    role: 'operator',
    policy: { costly_modes: [], biometric_on_costly: false, compaction_threshold: null, crash_reports: false },
    idToken,
    signMessage: async () => new Uint8Array(64),
    on: () => () => {},
  };
}

test('the read is built from the paired projects, and refuses what is not one', () => {
  assert.throws(() => createRunsRead({ projects: [] }), TypeError, 'a fetch port is required');

  const built = createRunsRead({ projects: projects(), fetch: databaseTable().fetch });
  assert.equal(built.ok, true);
  assert.deepEqual(Object.keys(built), ['ok', 'readRuns']);

  const refused = (projects_, code) => {
    const read = createRunsRead({ projects: projects_, fetch: databaseTable().fetch });
    assert.equal(read.ok, false, JSON.stringify(projects_));
    assert.equal(read.code, code);
  };
  refused({}, RUNS_CODES.BAD_PROJECTS);
  refused([null], RUNS_CODES.BAD_PROJECT);
  refused([{ databaseUrl: FAKE_DATABASE_URL, runs: [] }], RUNS_CODES.BAD_PROJECT);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: 'http://plain.invalid', runs: [] }], RUNS_CODES.BAD_DATABASE_URL);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: 'https:///a', runs: [] }], RUNS_CODES.BAD_DATABASE_URL);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: 'https://good.example\\@evil.example', runs: [] }], RUNS_CODES.BAD_DATABASE_URL);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: FAKE_DATABASE_URL }], RUNS_CODES.BAD_RUNS);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: FAKE_DATABASE_URL, runs: [{ slug: SLUG }] }], RUNS_CODES.BAD_RUN);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: FAKE_DATABASE_URL, runs: [{ run: 'not-a-run', slug: SLUG }] }], RUNS_CODES.BAD_RUN);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: FAKE_DATABASE_URL, runs: [{ run: RUN, slug: 'Not A Slug' }] }], RUNS_CODES.BAD_SLUG);
  refused([{ projectId: FAKE_PROJECT_ID, databaseUrl: FAKE_DATABASE_URL, runs: [{ run: RUN, slug: SLUG, timeoutMs: 0 }] }], RUNS_CODES.BAD_TIMEOUT);
  // One project twice, and one run twice: a duplicate is a wiring defect, and
  // drawing it would read the same two nodes twice for one row.
  refused([...projects(), ...projects()], RUNS_CODES.BAD_PROJECT);
  refused(projects({ runs: [{ run: RUN, slug: SLUG }, { run: RUN, slug: SLUG }] }), RUNS_CODES.BAD_RUNS);

  // A URL's trailing slash is the app's spelling, not the database's.
  const trailing = createRunsRead({ projects: projects({ databaseUrl: `${FAKE_DATABASE_URL}/` }), fetch: databaseTable().fetch });
  assert.equal(trailing.ok, true);
});

test('the reading is the run’s two nodes, over the session’s own token', async () => {
  const table = databaseTable({});
  const read = createRunsRead({ projects: projects(), fetch: table.fetch });
  const answer = await read.readRuns(await pairedSession());

  assert.deepEqual(answer, {
    ok: true,
    project: FAKE_PROJECT_ID,
    reachable: true,
    runs: [{ run: RUN, spend: { state: STATE.UNAVAILABLE, value: null }, outcome: null, timeoutMs: TIMEOUT_MS }],
  });
  assert.deepEqual(table.urls(), [paths(RUN).outcome, paths(RUN).spend].sort());
  assert.equal(table.calls.length, 2);
  for (const call of table.calls) {
    assert.equal(call.init.method, 'GET');
    assert.equal(call.init.headers.Authorization, `Bearer ${FAKE_ID_TOKEN}`);
    // The credential is in the header and never in the URL: a URL is what this
    // app logs, shares and shows.
    assert.equal(call.url.includes(FAKE_ID_TOKEN), false);
  }
});

test('a run’s spend is what it has spent, and an absent field is zero', async () => {
  const spent = paths(RUN).spend;
  const spendOf = async (body) => {
    const read = createRunsRead({ projects: projects(), fetch: databaseTable({ [spent]: { status: 200, body } }).fetch });
    const answer = await read.readRuns(bareSession());
    return answer.runs[0].spend;
  };
  // Billed so far -- `spent` and not `reserved`, which is a ceiling and not money.
  assert.deepEqual(await spendOf(JSON.stringify({ spent: 1_250_000, reserved: 5_000_000 })), { state: STATE.MEASURED, value: 1.25 });
  // The tree's own `omitempty`: an absent counter is a measured zero.
  assert.deepEqual(await spendOf(JSON.stringify({ reserved: 5_000_000 })), { state: STATE.MEASURED, value: 0 });
  // A node that is not there is not a zero this phone read.
  assert.deepEqual(await spendOf('null'), { state: STATE.UNAVAILABLE, value: null });
  // A value that is not an amount is not a figure either.
  assert.deepEqual(await spendOf(JSON.stringify({ spent: -1 })), { state: STATE.UNAVAILABLE, value: null });
});

test('an outcome entry is carried through, whatever it says', async () => {
  const entry = { status: 'failed', requestedBy: 'mobile', finishedAt: '2026-11-24T11:02:00Z' };
  const table = databaseTable({ [paths(RUN).outcome]: { status: 200, body: JSON.stringify(entry) } });
  const read = createRunsRead({ projects: projects(), fetch: table.fetch });
  const answer = await read.readRuns(bareSession());
  assert.deepEqual(answer.runs[0].outcome, entry);
  assert.equal(answer.runs[0].run, RUN);
});

test('the day the paths are composed from is the day the run id names', async () => {
  const table = databaseTable({});
  const read = createRunsRead({
    projects: projects({ runs: [{ run: LATER_RUN, slug: SLUG }, { run: YESTERDAY_RUN, slug: SLUG }] }),
    fetch: table.fetch,
  });
  const answer = await read.readRuns(bareSession());
  assert.deepEqual(answer.runs.map((entry) => entry.run), [LATER_RUN, YESTERDAY_RUN]);
  assert.deepEqual(table.urls(), [
    paths(LATER_RUN).outcome, paths(LATER_RUN).spend,
    paths(YESTERDAY_RUN).outcome, paths(YESTERDAY_RUN).spend,
  ].sort());
  assert.notEqual(dayKey(at(LATER_RUN)), dayKey(at(YESTERDAY_RUN)));
  assert.notEqual(paths(LATER_RUN).spend, paths(YESTERDAY_RUN).spend);
  // A run whose timeout the app does not know carries none, and that is not a
  // zero: `running.js` decides that run by the earlier-day bound alone.
  assert.equal(answer.runs[0].timeoutMs, null);
});

test('each session reads its own project, and a project with no URL is refused', async () => {
  const second = { projectId: 'other-project', databaseUrl: 'https://other-rtdb.firebaseio.com', runs: [] };
  const table = databaseTable({});
  const read = createRunsRead({ projects: [...projects(), second], fetch: table.fetch });

  const mine = await read.readRuns(await pairedSession());
  assert.equal(mine.project, FAKE_PROJECT_ID);

  const other = await read.readRuns(await pairedSession({ projectId: 'other-project' }));
  assert.deepEqual(other, { ok: true, project: 'other-project', reachable: true, runs: [] });

  const unknown = createRunsRead({ projects: projects(), fetch: table.fetch });
  assert.deepEqual(await unknown.readRuns(await pairedSession({ projectId: 'nobody-paired-this' })), {
    ok: false,
    code: RUNS_CODES.UNKNOWN_PROJECT,
    field: 'project_id',
  });
});

test('a read that did not happen refuses the project, and does not read as an empty project', async () => {
  const outcome = paths(RUN).outcome;
  const spend = paths(RUN).spend;
  const refuseWith = async (answer) => {
    const read = createRunsRead({ projects: projects(), fetch: databaseTable(answer).fetch });
    return read.readRuns(bareSession());
  };
  const shared = { [outcome]: absent, [spend]: absent };
  assert.equal((await refuseWith({ ...shared, [spend]: { status: 401, body: 'Permission denied' } })).code, RUNS_CODES.REFUSED);
  assert.equal((await refuseWith({ ...shared, [outcome]: { status: 500, body: '' } })).code, RUNS_CODES.REFUSED);
  assert.equal((await refuseWith({ ...shared, [outcome]: { status: 200, body: 'not json' } })).code, RUNS_CODES.BAD_ANSWER);
  // A value the tree does not write at either path.
  assert.equal((await refuseWith({ ...shared, [outcome]: { status: 200, body: '5' } })).code, RUNS_CODES.BAD_ANSWER);
  assert.equal((await refuseWith({ ...shared, [spend]: { status: 200, body: '[]' } })).code, RUNS_CODES.BAD_ANSWER);

  const broken = createRunsRead({
    projects: projects(),
    fetch: async () => {
      throw new Error('this phone is offline');
    },
  });
  assert.deepEqual(await broken.readRuns(bareSession()), { ok: false, code: RUNS_CODES.NETWORK, field: 'network' });
});

test('a session’s token is not read from a value this app did not build', async () => {
  const read = createRunsRead({ projects: projects(), fetch: databaseTable({}).fetch });
  const answer = await read.readRuns(bareSession({ idToken: async () => '' }));
  assert.deepEqual(answer, { ok: false, code: RUNS_CODES.BAD_TOKEN, field: 'idToken' });
});

test('a session that signed out stops the read with the port’s own refusal', async () => {
  const table = databaseTable({});
  const read = createRunsRead({ projects: projects(), fetch: table.fetch });
  const session = await pairedSession();
  await endSession(session);

  await assert.rejects(
    () => read.readRuns(session),
    (error) => error instanceof SessionPortError && error.code === PORT_CODES.SIGNED_OUT,
  );
  // The token comes first, so a signed-out session asks the database nothing.
  assert.deepEqual(table.calls, []);

  // ... and a session whose shape is not the port's is refused before that.
  await assert.rejects(
    () => read.readRuns({ project_id: FAKE_PROJECT_ID }),
    (error) => error instanceof SessionPortError && error.code === PORT_CODES.MISSING_MEMBER,
  );
});
