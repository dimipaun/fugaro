// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The email and password controller, over the real identity store and a fake Firebase.

import assert from 'node:assert/strict';
import test from 'node:test';

import { passwordProject } from '../identity/fake.js';
import { NOTICES, STEPS, createPasswordSignIn } from './index.js';

const EMAIL = 'dana@example.test';
const WORD = 'synthetic-word';
const person = (confirmed = true) => ({ [EMAIL]: { password: WORD, confirmed } });
const tick = () => new Promise((resolve) => setImmediate(resolve));

function visit(t, people, again) {
  const project = passwordProject(t, people);
  const done = [];
  const seen = [];
  const signIn = createPasswordSignIn({ identities: project.identities, again, onDone: (identity) => done.push(identity) });
  signIn.subscribe(() => seen.push(signIn.state()));
  const type = (password = WORD, email = EMAIL) => {
    signIn.setEmail(email);
    signIn.setPassword(password);
  };
  return { ...project, signIn, done, seen, type };
}

test('a confirmed account signs in once, however often the button is pressed', async (t) => {
  const { signIn, done, seen, type, methods, identities } = visit(t, person());
  type(WORD, ` ${EMAIL} `);
  await Promise.all([signIn.submit(), signIn.submit()]);
  assert.deepEqual(methods(), ['signInWithPassword']);
  assert.deepEqual(done.map(({ email }) => email), [EMAIL]);
  assert.equal((await identities.list()).identities.length, 1);
  assert.equal(seen.filter(({ busy }) => busy).some(({ password }) => password !== ''), false, 'gone once it is sent');
  assert.equal(signIn.state().email, '');
  signIn.close();
  assert.equal(done.length, 1, 'the unmount after it reports nothing');
});

test('a second press of any control sends nothing more', async (t) => {
  const { signIn, type, methods } = visit(t, person(false));
  signIn.go(STEPS.RESET);
  type();
  await Promise.all([signIn.submit(), signIn.submit()]);
  type();
  await signIn.submit();
  await Promise.all([signIn.recheck(), signIn.recheck(), signIn.resend()]);
  assert.deepEqual(methods(), ['sendOobCode', 'signInWithPassword', 'token']);
});

test('a new account is mailed its link, waits, and is held once confirmed', async (t) => {
  const { signIn, done, type, people, mails, identities } = visit(t, {});
  signIn.go(STEPS.CREATE);
  type();
  await signIn.submit();
  assert.equal(signIn.state().step, STEPS.CONFIRM);
  assert.equal(signIn.state().notice, NOTICES.MAIL_SENT);
  await signIn.recheck();
  assert.equal(signIn.state().notice, NOTICES.NOT_CONFIRMED);
  await signIn.resend();
  assert.equal(mails.length, 2);
  assert.deepEqual((await identities.list()).identities, []);
  people[EMAIL].confirmed = true;
  await signIn.recheck();
  assert.equal(done[0].email, EMAIL);
});

test('an unconfirmed account that signs in is asked to confirm, and mailed only on request', async (t) => {
  const { signIn, type, mails, refuse } = visit(t, person(false));
  type();
  await signIn.submit();
  assert.equal(signIn.state().step, STEPS.CONFIRM);
  assert.deepEqual(mails, []);
  refuse.sendOobCode = 'TOO_MANY_ATTEMPTS_TRY_LATER';
  await signIn.resend();
  assert.equal(signIn.state().notice, NOTICES.RATE_LIMITED);
  refuse.token = 'TOKEN_EXPIRED';
  await signIn.recheck();
  assert.deepEqual([signIn.state().step, signIn.state().notice], [STEPS.SIGN_IN, NOTICES.SIGN_IN_AGAIN]);
});

test('a sign-in and a reset read the same for an address with no account', async (t) => {
  const { signIn, type } = visit(t, person());
  const ending = async (step, email) => {
    signIn.go(step);
    type('other', email);
    await signIn.submit();
    return { ...signIn.state(), email: null };
  };
  for (const [step, notice] of [[STEPS.SIGN_IN, NOTICES.WRONG_CREDENTIALS], [STEPS.RESET, NOTICES.RESET_SENT]]) {
    const known = await ending(step, EMAIL);
    assert.equal(known.notice, notice);
    assert.deepEqual(known, await ending(step, 'nobody@example.test'));
  }
});

test('a slip is caught before anything is sent, and keeps what was typed', async (t) => {
  const { signIn, type, calls } = visit(t, {});
  signIn.go(STEPS.CREATE);
  for (const [email, password, notice] of [['dana', WORD, NOTICES.BAD_EMAIL], [EMAIL, '', NOTICES.NO_PASSWORD], [EMAIL, 'short', NOTICES.TOO_SHORT]]) {
    type(password, email);
    await signIn.submit();
    assert.equal(signIn.state().notice, notice);
    assert.equal(signIn.state().password, password);
  }
  assert.equal(calls.length, 0);
});

test('offline and a password the project refuses are said, and can be tried again', async (t) => {
  const { signIn, type, refuse } = visit(t, {});
  signIn.go(STEPS.CREATE);
  refuse.signUp = 'PASSWORD_DOES_NOT_MEET_REQUIREMENTS : Missing';
  type();
  await signIn.submit();
  assert.equal(signIn.state().notice, NOTICES.TOO_WEAK);
  const online = globalThis.fetch;
  globalThis.fetch = async () => {
    throw new Error('offline');
  };
  type();
  await signIn.submit();
  assert.equal(signIn.state().notice, NOTICES.OFFLINE);
  globalThis.fetch = online;
  delete refuse.signUp;
  type();
  await signIn.submit();
  assert.equal(signIn.state().step, STEPS.CONFIRM);
});

test('leaving during a request holds nothing, whenever its answer comes', { timeout: 5_000 }, async (t) => {
  const { signIn, done, seen, type, hold, calls, identities } = visit(t, person());
  let release;
  hold.signInWithPassword = new Promise((resolve) => {
    release = resolve;
  });
  type();
  const sent = signIn.submit();
  signIn.close();
  const drawn = seen.length;
  assert.equal(calls[0].init.signal.aborted, true);
  release();
  await sent;
  await tick();
  assert.deepEqual(done, [null]);
  assert.equal(seen.length, drawn, 'a late answer draws nothing');
  assert.deepEqual((await identities.list()).identities, []);
  type();
  await signIn.submit();
  assert.equal(calls.length, 1, 'a closed visit sends nothing');
  assert.deepEqual([signIn.state().email, signIn.state().password], ['', '']);
});

test('leaving during the re-check of a confirmed address holds nothing', { timeout: 5_000 }, async (t) => {
  const { signIn, done, type, hold, people, identities } = visit(t, person(false));
  type();
  await signIn.submit();
  people[EMAIL].confirmed = true;
  let release;
  hold.token = new Promise((resolve) => {
    release = resolve;
  });
  const asked = signIn.recheck();
  signIn.close();
  release();
  await asked;
  await tick();
  assert.deepEqual(done, [null]);
  assert.deepEqual((await identities.list()).identities, []);
});

test('signing in again keeps the address, and creates nothing', async (t) => {
  const { identities, signIn: first, type } = visit(t, person());
  type();
  await first.submit();
  const [held] = (await identities.list()).identities;
  const done = [];
  const signIn = createPasswordSignIn({ identities, again: held, onDone: (identity) => done.push(identity) });
  signIn.setEmail('sam@example.test');
  signIn.go(STEPS.CREATE);
  assert.deepEqual([signIn.state().step, signIn.state().email], [STEPS.SIGN_IN, EMAIL]);
  signIn.setPassword(WORD);
  await signIn.submit();
  assert.equal(done[0].id, held.id);
});

test('missing wiring is refused at construction', () => {
  assert.throws(() => createPasswordSignIn({}), TypeError);
  const identities = { signInWithPassword() {}, resetPassword() {} };
  assert.throws(() => createPasswordSignIn({ identities }), TypeError);
  assert.throws(() => createPasswordSignIn({ identities, again: { id: 'x' }, onDone() {} }), TypeError);
});
