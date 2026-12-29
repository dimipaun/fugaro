// The mobile session port's tests (mobile identity and pairing plan, Task C2;
// its stub deleted by I2).
//
// Written BEFORE the modules they import, on purpose: that is this task's red
// step, and it is the plan's own words -- "the shape test fails with no port".
// `npm test` from `shared/` discovers this file through P0.1's glob and fails
// with ERR_MODULE_NOT_FOUND until `shared/mobile-session/port.js` exists, so
// the run is red for the right reason and not because no test was found -- the
// one way this package's runner can lie (see `shared/README.md`).
//
// What the tests pin, from the plan's C2 and the documents it reads:
//
//   * the port names what an app surface may rely on and nothing else: the
//     project's opaque id, its endpoint, the roster's role, the three policy
//     values C1's session response carries (J3 reads `costly_modes` and
//     `biometric_on_costly`, Z2 reads `compaction_threshold`), an `idToken()`
//     that refreshes, a `signMessage(bytes)` that signs with the device key
//     (O6), and the one event a surface may rely on, `signedOut`;
//   * the member list is CLOSED and that is the security property: a session
//     carrying a refresh token -- the Firebase refresh token D2783 forbids the
//     app to keep -- is refused rather than read, so no surface can reach one
//     through the port;
//   * a role here is a display claim and never an authorisation (F14, D2791):
//     the port carries the roster's three roles and nothing that could be read
//     as a grant;
//   * fail closed: every way a value can fail to be this session has its own
//     code, and a refusal names the member, never the value;
//   * the entry point imports nothing, so React Native's bundler (which
//     resolves no `node:` builtin) can load it;
//   * the fixed fake C2 shipped beside the port is GONE: I2 deletes
//     `shared/mobile-session/stub.js`, because the surfaces mount M3's own
//     session, and `mobile/src/session/fake.js` -- `createProjectSession` over
//     a variable store and a deterministic key -- is what a surface test mounts
//     now. Nothing in this package stands in for a session any more;
//   * `docs/mobile-identity-pairing/session-port.md` says all of it: every
//     member, role, policy value and code is checked against the document, so
//     the prose cannot drift from the module.
//
// No value here is a secret, and no literal is secret-shaped.

import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import test from 'node:test';

import {
  PORT_CODES,
  SESSION_EVENTS,
  SESSION_MEMBERS,
  SESSION_POLICY_FIELDS,
  SESSION_ROLES,
  SessionPortError,
  assertSessionPort,
  isEndpoint,
} from './port.js';

/** A session built here rather than by the app, so the port's own shape is
 * pinned without an implementation in the picture. */
function conforming(overrides = {}) {
  return {
    project_id: 'prj-opaque-7',
    endpoint: 'https://pairing.fugaro.example',
    role: SESSION_ROLES.OPERATOR,
    policy: {
      costly_modes: ['pro', 'critical'],
      biometric_on_costly: false,
      compaction_threshold: 0.4,
      crash_reports: true,
    },
    idToken: async () => 'a-project-id-token',
    signMessage: async () => new Uint8Array(64),
    on: () => () => {},
    ...overrides,
  };
}

/** The code and member a refusal carries, or null when nothing was thrown. */
function refusalOf(build) {
  try {
    assertSessionPort(build());
  } catch (error) {
    assert.ok(error instanceof SessionPortError, `expected a SessionPortError, got ${error}`);
    return { code: error.code, member: error.member };
  }
  return null;
}

test('the port names the roster three roles', () => {
  assert.deepEqual(SESSION_ROLES, { VIEWER: 'viewer', OPERATOR: 'operator', ADMIN: 'admin' });
  assert.ok(Object.isFrozen(SESSION_ROLES), 'the roles are data, and frozen');
});

test('the port names the one event a surface may rely on', () => {
  assert.equal(SESSION_EVENTS.SIGNED_OUT, 'signedOut');
  assert.ok(Object.isFrozen(SESSION_EVENTS));
});

test("the port names the policy values C1's session response carries", () => {
  assert.deepEqual(SESSION_POLICY_FIELDS, [
    'costly_modes',
    'biometric_on_costly',
    'compaction_threshold',
    'crash_reports',
  ]);
  assert.ok(Object.isFrozen(SESSION_POLICY_FIELDS));
});

test('the port names its members, and only its members', () => {
  assert.deepEqual(SESSION_MEMBERS, [
    'project_id',
    'endpoint',
    'role',
    'policy',
    'idToken',
    'signMessage',
    'on',
  ]);
  assert.ok(Object.isFrozen(SESSION_MEMBERS));
});

test('every refusal code is a distinct token', () => {
  const codes = Object.values(PORT_CODES);
  assert.equal(new Set(codes).size, codes.length, 'two refusals share a code');
  for (const code of codes) assert.equal(typeof code, 'string');
  assert.ok(Object.isFrozen(PORT_CODES));
});

test('a conforming session passes, and is returned as it was given', () => {
  const session = conforming();
  assert.equal(assertSessionPort(session), session, 'the port validates, it does not copy or wrap');
});

test('the fixed fake C2 shipped beside the port is deleted', () => {
  // I2's acceptance in one line: the surfaces mount M3's session, so the fake
  // that answered the port's shape and nothing else goes with it. A file put
  // back here would be a second session every surface could be tested against,
  // and the tests below would go on passing against a shape M3 does not have.
  assert.equal(existsSync(new URL('./stub.js', import.meta.url)), false, 'stub.js is back');
});

test('a value that is not a plain object is refused', () => {
  const notSessions = [null, undefined, 'a session', 42, true, [], () => {}, new Date(0)];
  class Session {}
  notSessions.push(new Session());
  for (const value of notSessions) {
    let thrown = null;
    try {
      assertSessionPort(value);
    } catch (error) {
      thrown = error;
    }
    assert.ok(thrown instanceof SessionPortError, `${String(value)} was not refused`);
    assert.equal(thrown.code, PORT_CODES.NOT_A_SESSION);
  }
});

test('a member outside the port is refused, so a refresh token cannot travel through it', () => {
  const refused = refusalOf(() => conforming({ refresh_token: 'a-device-bound-refresh-token' }));
  assert.deepEqual(refused, { code: PORT_CODES.UNKNOWN_MEMBER, member: 'refresh_token' });
});

test('a symbol-keyed member is refused too', () => {
  const session = conforming();
  session[Symbol('id_token')] = 'a-project-id-token';
  const refused = refusalOf(() => session);
  assert.deepEqual(refused, { code: PORT_CODES.UNKNOWN_MEMBER, member: '$' });
});

test('a member the port does not name is refused even when it is not enumerable', () => {
  // `Object.keys` sees enumerable own string keys only, so a member hidden from
  // it would pass a check built on it while still being a member the session
  // carries and a surface can read. Both objects the port closes -- the session
  // and the policy -- are checked on this.
  const session = conforming();
  Object.defineProperty(session, 'refresh_token', { value: 'a-device-bound-refresh-token' });
  assert.deepEqual(refusalOf(() => session), { code: PORT_CODES.UNKNOWN_MEMBER, member: 'refresh_token' });

  const policy = conforming();
  Object.defineProperty(policy.policy, 'refresh_token', { value: 'a-device-bound-refresh-token' });
  assert.deepEqual(refusalOf(() => policy), {
    code: PORT_CODES.UNKNOWN_POLICY_FIELD,
    member: 'policy.refresh_token',
  });
});

test('a symbol-keyed policy member is refused too', () => {
  const session = conforming();
  session.policy[Symbol('refresh_token')] = 'a-device-bound-refresh-token';
  assert.deepEqual(refusalOf(() => session), { code: PORT_CODES.UNKNOWN_POLICY_FIELD, member: 'policy' });
});

test('each member the port names is required', () => {
  for (const member of SESSION_MEMBERS) {
    const refused = refusalOf(() => {
      const session = conforming();
      delete session[member];
      return session;
    });
    assert.deepEqual(refused, { code: PORT_CODES.MISSING_MEMBER, member }, `${member} was not required`);
  }
});

test('a member of the wrong kind is refused before it is used', () => {
  for (const member of ['project_id', 'endpoint', 'role']) {
    const refused = refusalOf(() => conforming({ [member]: 42 }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_TYPE, member });
  }
  for (const member of ['idToken', 'signMessage', 'on']) {
    const refused = refusalOf(() => conforming({ [member]: 'not-a-function' }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_TYPE, member });
  }
  assert.deepEqual(refusalOf(() => conforming({ policy: [] })), {
    code: PORT_CODES.BAD_TYPE,
    member: 'policy',
  });
  assert.deepEqual(refusalOf(() => conforming({ policy: 'pro' })), {
    code: PORT_CODES.BAD_TYPE,
    member: 'policy',
  });
});

test('a project id that cannot be one is refused', () => {
  for (const id of ['', ' ', 'has a space', 'a'.repeat(129), 'projéct', 'proj\nect']) {
    const refused = refusalOf(() => conforming({ project_id: id }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_PROJECT_ID, member: 'project_id' });
  }
});

test('an endpoint that is not an https URL is refused', () => {
  const long = `https://${'a'.repeat(2048)}`;
  for (const endpoint of ['http://pairing.fugaro.example', 'pairing.fugaro.example', 'https://', 'https://a b', long]) {
    const refused = refusalOf(() => conforming({ endpoint }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_ENDPOINT, member: 'endpoint' });
  }
});

test('a role outside the roster three is refused', () => {
  for (const role of ['owner', 'Operator', '', 'guest']) {
    const refused = refusalOf(() => conforming({ role }));
    assert.deepEqual(refused, { code: PORT_CODES.UNKNOWN_ROLE, member: 'role' });
  }
});

test('a policy with a field the port does not carry is refused', () => {
  const refused = refusalOf(() =>
    conforming({
      policy: {
        costly_modes: [],
        biometric_on_costly: false,
        compaction_threshold: null,
        crash_reports: true,
        model: 'the-policy-file-is-not-the-session',
      },
    }),
  );
  assert.deepEqual(refused, { code: PORT_CODES.UNKNOWN_POLICY_FIELD, member: 'policy.model' });
});

test('each policy value the port names is required', () => {
  for (const field of SESSION_POLICY_FIELDS) {
    const refused = refusalOf(() => {
      const session = conforming();
      delete session.policy[field];
      return session;
    });
    assert.deepEqual(refused, { code: PORT_CODES.MISSING_MEMBER, member: `policy.${field}` });
  }
});

test('a policy value outside its shape is refused', () => {
  const badModes = ['pro', ['pro', 'pro'], [''], ['pro', 7], ['pro', 'a'.repeat(65)], new Array(33).fill('m')];
  for (const costly_modes of badModes) {
    const refused = refusalOf(() => conforming({ policy: { ...conforming().policy, costly_modes } }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_POLICY_VALUE, member: 'policy.costly_modes' });
  }
  for (const biometric_on_costly of ['yes', 1, null]) {
    const refused = refusalOf(() => conforming({ policy: { ...conforming().policy, biometric_on_costly } }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_POLICY_VALUE, member: 'policy.biometric_on_costly' });
  }
  for (const compaction_threshold of [0, 1, 1.5, -0.1, '0.4', Number.NaN]) {
    const refused = refusalOf(() => conforming({ policy: { ...conforming().policy, compaction_threshold } }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_POLICY_VALUE, member: 'policy.compaction_threshold' });
  }
  // The crash-report switch is the one policy value with no closed set and no
  // range: it is a boolean, and a value that is neither is refused rather than
  // read as the fail-safe, because a surface that saw "on" for a stray string
  // would send a report the project did not admit.
  for (const crash_reports of ['yes', 1, null]) {
    const refused = refusalOf(() => conforming({ policy: { ...conforming().policy, crash_reports } }));
    assert.deepEqual(refused, { code: PORT_CODES.BAD_POLICY_VALUE, member: 'policy.crash_reports' });
  }
});

test('the policy values a project may really carry are accepted', () => {
  const accepted = [
    { costly_modes: [], biometric_on_costly: true, compaction_threshold: null, crash_reports: false },
    { costly_modes: ['critical'], biometric_on_costly: false, compaction_threshold: 0.01, crash_reports: true },
    { costly_modes: ['pro', 'critical'], biometric_on_costly: true, compaction_threshold: 0.99, crash_reports: false },
  ];
  for (const policy of accepted) {
    assertSessionPort(conforming({ policy }));
  }
});

test('the port imports nothing, so the phone can load it', () => {
  // React Native is one of this package's two designated consumers (D119), and
  // its bundler resolves no `node:` builtin. The port is pure data and pure
  // functions over values, so it needs no import at all -- and a static import
  // added here would make the module unloadable on the phone rather than merely
  // cost it something.
  const source = readFileSync(new URL('./port.js', import.meta.url), 'utf8');
  assert.equal(/^\s*import\b/m.test(source), false, 'no import statement in port.js');
});

test('session-port.md documents every member, role, policy value and code', () => {
  const doc = readFileSync(
    new URL('../../docs/mobile-identity-pairing/session-port.md', import.meta.url),
    'utf8',
  );
  for (const member of SESSION_MEMBERS) {
    assert.ok(doc.includes(`\`${member}`), `session-port.md does not document the member ${member}`);
  }
  for (const role of Object.values(SESSION_ROLES)) {
    assert.ok(doc.includes(`\`${role}\``), `session-port.md does not document the role ${role}`);
  }
  for (const field of SESSION_POLICY_FIELDS) {
    assert.ok(doc.includes(`\`${field}\``), `session-port.md does not document the policy value ${field}`);
  }
  for (const [name, code] of Object.entries(PORT_CODES)) {
    assert.ok(doc.includes(`\`${code}\``), `session-port.md does not document the code ${name} (${code})`);
  }
  assert.ok(doc.includes(SESSION_EVENTS.SIGNED_OUT), 'session-port.md does not name the signedOut event');
  // The page described the deleted stub in its own section; I2 takes that with
  // the file, and a page still naming it would send a reader looking for it.
  assert.equal(doc.includes('stubSession'), false, 'session-port.md still describes the deleted stub');
});

test('an endpoint is https, a plain host, a port and a plain path, and nothing two parsers could read apart', () => {
  for (const good of ['https://mobile-example.a.run.app', 'https://Example.com/', 'https://example.com:8443/mobile', 'https://a.example/x~y_z.1']) {
    assert.equal(isEndpoint(good), true, good);
  }
  for (const bad of [
    'https://good.example\\@evil.example/x', 'https://good.example\\.evil.example', 'https://good.example/\\evil.example',
    'https://user@evil.example', 'https://user:pass@evil.example', 'https://good.example:443@evil.example',
    ' https://good.example', 'https://good.example ', 'https://good.example\n', 'https://good\t.example', 'https://good.example/a b', 'https://good.example\u0000',
    'https://good%2eexample', 'https://%65vil.example', 'https://good.example/%2e%2e',
    'https://g\u00f6\u00f6d.example', 'https://good\u3002example', 'https://good.example/\u00e9',
    'http://good.example', 'HTTPS://good.example', 'https:good.example', 'https:/good.example', 'https:///good.example', 'https://',
    'https://good.example?x', 'https://good.example#x', 'https://good.example/a/../b', 'https://good.example/..', 'https://[::1]', 'https://.example', 'https://good.example:', 'https://good.example:123456',
    `https://good.example/${'a'.repeat(2048)}`, undefined, null, ['https://good.example'],
  ]) assert.equal(isEndpoint(bad), false, String(bad));
});
