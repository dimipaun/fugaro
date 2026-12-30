// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Email and password through the real store, over a fake Firebase. The store is
// the only caller of `password.js`, so its rules are tested where they hold.

import assert from 'node:assert/strict';
import test from 'node:test';

import { passwordProject } from './fake.js';
import { IDENTITY_CODES, PASSWORD_CODES as C } from './index.js';
import { refreshTokens } from './providers.js';
import { IDENTITIES_KEY, IdentityStore } from './store.js';

const EMAIL = 'dana@example.test';
const WORD = 'synthetic-word';
const person = (confirmed = true) => ({ [EMAIL]: { password: WORD, confirmed } });
const heldIn = async (identities) => (await identities.list()).identities.map(({ id }) => id);

/** A refusal is a code and a field, and repeats nothing it was given or told. */
function refused(result, code) {
  assert.deepEqual(result, { ok: false, code, field: result.field });
  assert.doesNotMatch(JSON.stringify(result), /dana|synthetic|EMAIL_|INVALID_/);
}

test('a confirmed address signs in, is held under its uid, and may pair', async (t) => {
  const { identities, calls } = passwordProject(t, person());
  const signed = await identities.signInWithPassword({ email: EMAIL, password: WORD });
  assert.equal(signed.identity.id, 'password.uid-0');
  assert.equal(signed.identity.email, EMAIL);
  assert.equal((await identities.forPairing('password.uid-0')).ok, true);
  const [{ url, init, body }] = calls;
  assert.equal(url, 'https://identitytoolkit.googleapis.com/v1/accounts:signInWithPassword?key=synthetic-api-key');
  assert.deepEqual(body, { email: EMAIL, password: WORD, returnSecureToken: true });
  assert.deepEqual([init.redirect, init.credentials], ['error', 'omit']);
});

test('neither the password nor a token is in what is stored or answered', async (t) => {
  const { identities, settings } = passwordProject(t, person(false));
  const pending = await identities.signInWithPassword({ email: EMAIL, password: WORD });
  assert.equal(await settings.getItem(IDENTITIES_KEY) ?? null, null, 'an unconfirmed address is not written down');
  assert.doesNotMatch(JSON.stringify(pending), /dana|synthetic/);
});

test('an unconfirmed address is held only once a renewal says it is confirmed', async (t) => {
  const { identities, people, mails, methods } = passwordProject(t);
  const created = await identities.signInWithPassword({ email: EMAIL, password: WORD, create: true });
  assert.equal(created.identity, null);
  assert.deepEqual(await created.unconfirmed.sendMail(), { ok: true });
  assert.deepEqual(mails, [['VERIFY_EMAIL', EMAIL]]);
  const still = await created.unconfirmed.recheck();
  assert.equal(still.identity, null);
  assert.deepEqual(await heldIn(identities), []);
  people[EMAIL].confirmed = true;
  assert.equal((await still.unconfirmed.recheck()).identity.id, 'password.uid-0');
  assert.deepEqual(await heldIn(identities), ['password.uid-0']);
  assert.deepEqual(methods(), ['signUp', 'token', 'sendOobCode', 'token', 'token']);
});

test('a sign-in refuses an unknown address and a wrong password alike', async (t) => {
  const project = passwordProject(t, person());
  const unknown = await project.identities.signInWithPassword({ email: 'nobody@example.test', password: WORD });
  const wrong = await project.identities.signInWithPassword({ email: EMAIL, password: 'other' });
  refused(unknown, C.WRONG_CREDENTIALS);
  assert.deepEqual(unknown, wrong);
  for (const reason of ['INVALID_LOGIN_CREDENTIALS', 'USER_DISABLED', 'PASSWORD_DOES_NOT_MEET_REQUIREMENTS : Missing']) {
    project.refuse.signInWithPassword = reason;
    assert.deepEqual(await project.identities.signInWithPassword({ email: EMAIL, password: WORD }), wrong, reason);
  }
});

test('a reset answers alike whether or not the address has an account', async (t) => {
  const project = passwordProject(t, person());
  assert.deepEqual(await project.identities.resetPassword({ email: EMAIL }), { ok: true });
  assert.deepEqual(await project.identities.resetPassword({ email: 'nobody@example.test' }), { ok: true });
  assert.deepEqual(project.mails, [['PASSWORD_RESET', EMAIL]]);
  project.refuse.sendOobCode = 'USER_DISABLED';
  assert.deepEqual(await project.identities.resetPassword({ email: EMAIL }), { ok: true });
});

test('every other refusal is typed, and none repeats Firebase’s reason', async (t) => {
  const project = passwordProject(t, person());
  const { identities, refuse } = project;
  const ask = (create) => identities.signInWithPassword({ email: EMAIL, password: WORD, create });
  refused(await ask(true), C.NOT_CREATED);
  for (const [reason, code] of [
    ['WEAK_PASSWORD : Password should be at least 6 characters', C.TOO_SHORT],
    ['PASSWORD_DOES_NOT_MEET_REQUIREMENTS : Missing password requirements', C.TOO_WEAK],
    ['INVALID_EMAIL', C.BAD_EMAIL],
    ['TOO_MANY_ATTEMPTS_TRY_LATER : later', C.RATE_LIMITED],
    [['', 429], C.RATE_LIMITED],
    ['toString', C.FAILED],
    ['OPERATION_NOT_ALLOWED', C.FAILED],
    [['<html>', 502], C.FAILED],
  ]) {
    refuse.signUp = reason;
    refused(await ask(true), code);
  }
  refuse.sendOobCode = 'TOO_MANY_ATTEMPTS_TRY_LATER';
  refused(await identities.resetPassword({ email: EMAIL }), C.RATE_LIMITED);
  globalThis.fetch = async () => {
    throw new Error(`${EMAIL} ${WORD}`);
  };
  refused(await ask(false), C.NETWORK);
  refused(await identities.resetPassword({ email: EMAIL }), C.NETWORK);
});

test('a session that ended while it waited for the mail asks for a new sign-in', async (t) => {
  const { identities, refuse } = passwordProject(t, person(false));
  const { unconfirmed } = await identities.signInWithPassword({ email: EMAIL, password: WORD });
  refuse.token = 'TOKEN_EXPIRED';
  refused(await unconfirmed.recheck(), C.SIGN_IN_AGAIN);
  refused(await unconfirmed.sendMail(), C.SIGN_IN_AGAIN);
});

test('a renewal the service rate-limits says so, whatever its body', async (t) => {
  const { identities, refuse } = passwordProject(t, person(false));
  const { unconfirmed } = await identities.signInWithPassword({ email: EMAIL, password: WORD });
  for (const reason of ['', 'RESOURCE_EXHAUSTED']) {
    refuse.token = [reason, 429];
    refused(await unconfirmed.recheck(), C.RATE_LIMITED);
  }
});

test('a renewal that answers for another person is refused, and holds nobody', async (t) => {
  const { identities, people } = passwordProject(t, person(false));
  const { unconfirmed } = await identities.signInWithPassword({ email: EMAIL, password: WORD });
  // The fake's uid is the address's place in the list, so this one moves.
  delete people[EMAIL];
  Object.assign(people, { 'sam@example.test': {}, ...person() });
  refused(await unconfirmed.recheck(), C.BAD_RESPONSE);
  assert.deepEqual(await heldIn(identities), []);
});

test('only a claim that is true confirms an address', async (t) => {
  for (const claim of ['true', 'false', 1]) {
    const { identities } = passwordProject(t, person(claim));
    assert.equal((await identities.signInWithPassword({ email: EMAIL, password: WORD })).identity, null, JSON.stringify(claim));
  }
});

test('an answer that is not a session is refused', async (t) => {
  const { identities } = passwordProject(t, person());
  for (const body of ['null', '[]', '<html>', '{}', '{"idToken":"a.b.c","refreshToken":"x","expiresIn":"3600"}']) {
    globalThis.fetch = async () => ({ status: 200, text: async () => body });
    refused(await identities.signInWithPassword({ email: EMAIL, password: WORD }), C.BAD_RESPONSE);
  }
});

test('signing in again replaces the session of the same person only', async (t) => {
  const other = 'sam@example.test';
  const { identities } = passwordProject(t, { ...person(), [other]: { password: WORD, confirmed: true } });
  await identities.signInWithPassword({ email: EMAIL, password: WORD });
  refused(await identities.signInWithPassword({ email: EMAIL, password: WORD }), IDENTITY_CODES.DUPLICATE_IDENTITY);
  const again = 'password.uid-0';
  assert.equal((await identities.signInWithPassword({ email: EMAIL, password: WORD, again })).identity.id, again);
  refused(await identities.signInWithPassword({ email: other, password: WORD, again }), IDENTITY_CODES.IDENTITY_CHANGED);
  assert.deepEqual(await heldIn(identities), [again]);
});

test('a cancel at any point of the write leaves no account and no session item', async (t) => {
  for (const [port, method] of [['settings', 'getItem'], ['settings', 'setItem'], ['secrets', 'setItem']]) {
    const project = passwordProject(t, person());
    const life = new AbortController();
    const real = project[port][method].bind(project[port]);
    project[port][method] = async (...args) => {
      life.abort();
      return real(...args);
    };
    refused(await project.identities.signInWithPassword({ email: EMAIL, password: WORD, signal: life.signal }), IDENTITY_CODES.CANCELLED);
    assert.deepEqual(await heldIn(project.identities), [], `${port}.${method}`);
    assert.equal(await project.secrets.getItem('fugaro.identity-session.password.uid-0') ?? null, null, `${port}.${method}`);
  }
});

test('a cancel while it waits behind another account writes nothing', { timeout: 5_000 }, async (t) => {
  const project = passwordProject(t, { ...person(), 'sam@example.test': { password: WORD, confirmed: true } });
  const { identities, settings } = project;
  const life = new AbortController();
  let release;
  const held = new Promise((resolve) => {
    release = resolve;
  });
  let writes = 0;
  const real = settings.setItem.bind(settings);
  settings.setItem = async (...args) => {
    writes += 1;
    await held;
    return real(...args);
  };
  const first = identities.signInWithPassword({ email: 'sam@example.test', password: WORD });
  const second = identities.signInWithPassword({ email: EMAIL, password: WORD, signal: life.signal });
  await new Promise((resolve) => setImmediate(resolve));
  life.abort();
  release();
  await first;
  refused(await second, IDENTITY_CODES.CANCELLED);
  assert.equal(writes, 1);
  assert.deepEqual(await heldIn(identities), ['password.uid-1']);
});

test('a stalled renewal is refused in time, and the next account is served', { timeout: 5_000 }, async (t) => {
  const project = passwordProject(t, { ...person(), 'sam@example.test': { password: WORD, confirmed: true } });
  const identities = new IdentityStore({
    settings: project.settings,
    sessions: { put: async () => ({ ok: true }), delete: async () => ({ ok: true }), get: async (id) => ({ ok: true, token: id }) },
    apiKey: 'synthetic-api-key',
    refresh: (args) => refreshTokens({ ...args, timeoutMs: 5 }),
    // Every cached token is spent, so both accounts renew.
    now: (() => {
      let at = 0;
      return () => (at += 1e9);
    })(),
  });
  for (const email of Object.keys(project.people)) await identities.signInWithPassword({ email, password: WORD });
  globalThis.fetch = (url, { body }) => (body.includes('uid-0')
    ? new Promise(() => {})
    : Promise.resolve({ status: 200, text: async () => '{"id_token":"fresh","refresh_token":"next","expires_in":"3600"}' }));
  const [stalled, served] = await Promise.all([identities.idToken('password.uid-0'), identities.idToken('password.uid-1')]);
  refused(stalled, C.TIMEOUT);
  assert.deepEqual(served, { ok: true, idToken: 'fresh' });
});
