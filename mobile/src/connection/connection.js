// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// One connection per paired project: while the app is in front, its database is
// read every few seconds, and a screen draws the snapshot.
//
// **The token is in the URL**, because the database takes a Firebase ID token as
// `?auth=` and in no header. So no URL, and nothing `fetch` threw, leaves this
// file, and the address is held to a database's own hosts before one is built.

import { projectPlan, readProject } from '../feed/index.js';
import { HTTP_CODES, bounded } from '../identity/http.js';
import { STORE_CODES } from '../mailbox/index.js';
import { SESSION_CODES } from '../session/index.js';

/** What a snapshot's `status` can be. */
export const CONNECTION = Object.freeze({
  /** Nothing has answered yet. */
  LOADING: 'loading',
  LIVE: 'live',
  /** No answer came. The last data stays, with the time it was read. */
  OFFLINE: 'offline',
  /** The project answers, but not for its runs: it needs `fugaro update`. */
  NEEDS_UPDATE: 'needs-update',
  /** An answer came that is not one, or the database refuses a new token. */
  UNREACHABLE: 'unreachable',
  /** The phone's own store refused, as a locked phone's does. */
  LOCKED: 'locked',
  /** The project ended this phone's access. */
  REVOKED: 'revoked',
  /** Phone access is off for the whole project. */
  MOBILE_OFF: 'mobile-off',
  /** This phone holds no session that works, and why is not known: a person brings the project back. */
  RENEW: 'renew',
});

const STATUS_OF = Object.freeze({
  [SESSION_CODES.NETWORK]: CONNECTION.OFFLINE,
  [SESSION_CODES.DEVICE_REVOKED]: CONNECTION.REVOKED,
  [SESSION_CODES.MOBILE_DISABLED]: CONNECTION.MOBILE_OFF,
  [SESSION_CODES.SIGNED_OUT]: CONNECTION.RENEW,
  [SESSION_CODES.ABSENT]: CONNECTION.RENEW,
  [SESSION_CODES.UNREADABLE]: CONNECTION.RENEW,
  [SESSION_CODES.STORE_FAILED]: CONNECTION.LOCKED,
  [SESSION_CODES.SIGN_FAILED]: CONNECTION.LOCKED,
});

/** The statuses that drop the data and end the polling. */
const OVER = Object.freeze([CONNECTION.REVOKED, CONNECTION.MOBILE_OFF, CONNECTION.RENEW]);

const POLL_MS = 5_000;
const POLL_MAX_MS = 60_000;

/** A registry of hundreds of runs, each entry's strings held to 200 characters by the rules. */
const MAX_NODE_BYTES = 2 << 20;

/** `internal/rtdb`'s rule for a database's address. */
const DATABASE_RE = /^https:\/\/[a-z0-9][a-z0-9-]*\.(firebaseio\.com|[a-z0-9-]+\.firebasedatabase\.app)\/?$/;

const LOADING = Object.freeze({ status: CONNECTION.LOADING, data: null, readAt: null });

/** One node: `{ value }`, `{ denied: true }`, or `{ status }` for no usable answer. With `write`, a `{ method, body }`, it is written. */
async function askNode({ databaseUrl, idToken }, path, fetch, signal, write) {
  const url = `${databaseUrl.replace(/\/$/, '')}/${path}.json?auth=${encodeURIComponent(idToken)}`;
  const answer = await bounded(
    (abort) => fetch(url, { method: 'GET', ...write, redirect: 'error', credentials: 'omit', cache: 'no-store', signal: abort }),
    { signal, maxBytes: MAX_NODE_BYTES },
  );
  if (!answer.ok) return { status: answer.code === HTTP_CODES.BAD_RESPONSE ? CONNECTION.UNREACHABLE : CONNECTION.OFFLINE };
  if (answer.status === 401 || answer.status === 403) return { denied: true };
  if (answer.status !== 200) return { status: CONNECTION.UNREACHABLE };
  try {
    return { value: JSON.parse(answer.body) };
  } catch {
    return { status: CONNECTION.UNREACHABLE };
  }
}

/** One round: `{ status }`, with `data` when there is new data. */
async function readRound({ projectId, access, fetch, now, signal }) {
  for (const fresh of [false, true]) {
    const held = await access(projectId, { fresh });
    if (signal.aborted) break;
    if (!held.ok) return { status: STATUS_OF[held.code] ?? CONNECTION.UNREACHABLE };
    if (!DATABASE_RE.test(held.databaseUrl)) break;
    const { day, paths } = projectPlan(now());
    const names = Object.keys(paths);
    const answers = await Promise.all(names.map((name) => askNode(held, paths[name], fetch, signal)));
    const failed = answers.map(({ status }) => status).filter((status) => status !== undefined);
    if (failed.length > 0) return { status: failed.includes(CONNECTION.OFFLINE) ? CONNECTION.OFFLINE : CONNECTION.UNREACHABLE };
    const denied = names.filter((_, i) => answers[i].denied);
    // The token is good when another node was read with it.
    if (denied.some((name) => name !== 'agents')) continue;
    const data = readProject(day, Object.fromEntries(names.map((name, i) => [name, answers[i].value])));
    if (data === null) break;
    return { status: denied.length > 0 ? CONNECTION.NEEDS_UPDATE : CONNECTION.LIVE, data };
  }
  return { status: CONNECTION.UNREACHABLE };
}

/**
 * One project's database as the mailbox client's store. A node the rules let the
 * phone create once is denied when it is there, as when the network layer resent a
 * write that had landed, and the phone cannot tell that from another refusal: so a
 * denied write is `unknown`, and only one that was never asked for has failed.
 *
 * @param {object} options
 * @param {Function} options.access asks for `{ ok, databaseUrl, idToken }`, as `createPairedProjects`' does for one project
 * @param {Function} options.fetch the platform's `fetch`
 */
export function createProjectStore({ access, fetch }) {
  /** The last answer, or null when no request could be made. */
  async function ask(path, write) {
    let answer = null;
    for (const fresh of [false, true]) {
      const held = await access({ fresh });
      if (!held.ok || !DATABASE_RE.test(held.databaseUrl)) break;
      answer = await askNode(held, path, fetch, undefined, write);
      if (!answer.denied) break;
    }
    return answer;
  }
  const refuse = (code) => Object.freeze({ ok: false, code, field: 'store' });
  return Object.freeze({
    async read(path) {
      const answer = await ask(path);
      return answer !== null && 'value' in answer ? { ok: true, value: answer.value } : refuse(STORE_CODES.READ_FAILED);
    },
    async write(path, value) {
      const answer = await ask(path, { method: 'PUT', body: JSON.stringify(value) });
      if (answer === null) return refuse(STORE_CODES.WRITE_FAILED);
      return 'value' in answer ? { ok: true } : refuse(STORE_CODES.UNKNOWN);
    },
  });
}

/**
 * The connections of the paired projects, by project id. A snapshot is
 * `{ status, data, readAt }`: one of `CONNECTION`, `readProject`'s answer or
 * null, and when that was read, in epoch milliseconds, or null.
 *
 * @param {object} options
 * @param {Function} options.access `createPairedProjects`' `access`
 * @param {Function} options.fetch the platform's `fetch`
 * @param {object} options.AppState react-native's
 * @param {Function} [options.now] the clock
 * @param {Function} [options.setTimer] `setTimeout`
 * @param {Function} [options.clearTimer] `clearTimeout`
 */
export function createProjectConnections({ access, fetch, AppState, now = Date.now, setTimer = setTimeout, clearTimer = clearTimeout }) {
  /** The running connections, and the ones that are over and still say why. */
  const held = new Map();
  const listeners = new Set();
  let watched = null;
  let front = true;

  function publish() {
    for (const listener of [...listeners]) listener();
  }

  async function poll(projectId, one) {
    if (one.round !== null || OVER.includes(one.snapshot.status)) return;
    clearTimer(one.timer);
    const round = new AbortController();
    one.round = round;
    let read;
    try {
      read = await readRound({ projectId, access, fetch, now, signal: round.signal });
    } catch {
      // Not carried: it may quote the token.
      read = { status: CONNECTION.UNREACHABLE };
    }
    // Stopped, or in the background, meanwhile.
    if (one.round !== round) return;
    one.round = null;
    const { status, data } = read;
    if (OVER.includes(status)) one.snapshot = Object.freeze({ status, data: null, readAt: null });
    else {
      one.snapshot = Object.freeze({ ...one.snapshot, status, ...(data && { data, readAt: now() }) });
      one.delay = status === CONNECTION.LIVE ? POLL_MS : Math.min(one.delay * 2, POLL_MAX_MS);
      one.timer = setTimer(() => poll(projectId, one), one.delay);
    }
    publish();
  }

  function pause(one) {
    clearTimer(one.timer);
    one.round?.abort();
    one.round = null;
  }

  function onAppState(state) {
    front = state === 'active';
    for (const [projectId, one] of held) {
      if (front) {
        one.delay = POLL_MS;
        poll(projectId, one);
      } else pause(one);
    }
  }

  function stop(projectId) {
    const one = held.get(projectId);
    if (one === undefined) return;
    pause(one);
    held.delete(projectId);
    if (held.size === 0) {
      watched.remove();
      watched = null;
    }
    publish();
  }

  return Object.freeze({
    /** Read a project from now on. One that is being read is left as it is; one that is over is tried again. */
    start(projectId) {
      if (held.has(projectId) && !OVER.includes(held.get(projectId).snapshot.status)) return;
      if (watched === null) {
        front = AppState.currentState !== 'background';
        watched = AppState.addEventListener('change', onAppState);
      }
      const one = { snapshot: LOADING, round: null, timer: undefined, delay: POLL_MS };
      held.set(projectId, one);
      publish();
      if (front) poll(projectId, one);
    },
    /** Stop reading a project, and drop what was read of it. */
    stop,
    stopAll() {
      for (const projectId of [...held.keys()]) stop(projectId);
    },
    /** A project's snapshot: `loading` for one that is not started. */
    state: (projectId) => held.get(projectId)?.snapshot ?? LOADING,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  });
}
