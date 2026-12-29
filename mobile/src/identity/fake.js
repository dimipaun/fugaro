// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Firebase's email and password methods, for tests: the answers the app reads,
// with email enumeration protection off, which is the harder case for it.

import { MemorySecureStore, MemorySettingsStore } from '../accounts/index.js';
import { IdentitySessionStore } from '../accounts/secure-store.js';
import { IdentityStore } from './store.js';

const AUTH_TIME = 1764000000;

function token(claims) {
  const part = (value) => Buffer.from(JSON.stringify(value)).toString('base64url');
  return `${part({ alg: 'none' })}.${part(claims)}.synthetic`;
}

/**
 * A fake project and an identity store over it. `people` maps an address to
 * `{ password, confirmed }`. `refuse[method]` answers that method with a reason,
 * and `hold[method]`, a promise, delays it. The global `fetch` is replaced for
 * the length of `t`.
 */
export function passwordProject(t, people = {}) {
  const calls = [];
  const mails = [];
  const refuse = {};
  const hold = {};
  const uidOf = (email) => `uid-${Object.keys(people).indexOf(email)}`;
  const answer = (status, body) => ({ status, text: async () => JSON.stringify(body) });
  const refused = (message, status = 400) => answer(status, { error: { code: status, message } });
  const tokensOf = (email) => ({
    idToken: token({ sub: uidOf(email), email, email_verified: people[email].confirmed === true, auth_time: AUTH_TIME }),
    refreshToken: `synthetic-refresh-${email}`,
    expiresIn: '3600',
  });
  const methods = {
    signUp({ email, password }) {
      if (email in people) return refused('EMAIL_EXISTS');
      people[email] = { password };
      return answer(200, tokensOf(email));
    },
    signInWithPassword({ email, password }) {
      if (!(email in people)) return refused('EMAIL_NOT_FOUND');
      if (people[email].password !== password) return refused('INVALID_PASSWORD');
      return answer(200, tokensOf(email));
    },
    sendOobCode({ requestType, email, idToken }) {
      if (requestType === 'PASSWORD_RESET' && !(email in people)) return refused('EMAIL_NOT_FOUND');
      mails.push([requestType, email ?? Object.keys(people).find((one) => tokensOf(one).idToken === idToken)]);
      return answer(200, {});
    },
    delete({ idToken }) {
      const email = Object.keys(people).find((one) => tokensOf(one).idToken === idToken);
      if (email === undefined) return refused('USER_NOT_FOUND');
      delete people[email];
      return answer(200, {});
    },
    token(body) {
      if (!(body.refresh_token.slice('synthetic-refresh-'.length) in people)) return refused('USER_NOT_FOUND');
      const { idToken, refreshToken, expiresIn } = tokensOf(body.refresh_token.slice('synthetic-refresh-'.length));
      return answer(200, { id_token: idToken, refresh_token: refreshToken, expires_in: expiresIn });
    },
  };
  const saved = globalThis.fetch;
  t.after(() => {
    globalThis.fetch = saved;
  });
  globalThis.fetch = async (url, init) => {
    const method = new URL(url).pathname.split(/[:/]/).at(-1);
    const body = method === 'token' ? Object.fromEntries(new URLSearchParams(init.body)) : JSON.parse(init.body);
    calls.push({ method, url, init, body });
    await hold[method];
    return refuse[method] === undefined ? methods[method](body) : refused(...[refuse[method]].flat());
  };

  const settings = new MemorySettingsStore();
  const secrets = new MemorySecureStore();
  const identities = new IdentityStore({ settings, sessions: new IdentitySessionStore(secrets), apiKey: 'synthetic-api-key' });
  return { identities, settings, secrets, people, calls, mails, refuse, hold, methods: () => calls.map(({ method }) => method) };
}
