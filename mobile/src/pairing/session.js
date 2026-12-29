// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The pairing flow: scan to paired session, in one sequence (task M2; F4, O6,
// O16).
//
// **What a pairing is.** A person scans the code an admin sent, and the phone
// turns it into one paired project's session and nothing else. The order is the
// security property, and it is the order below: the code is judged first (as
// hostile input, `payload.js`), then the one identity whose address matches the
// invite is chosen and **only it is used** -- the person does not reveal their
// other accounts to the workspace (the spec's own rule); then the identity
// project signs an assertion bound to the QR's nonce (F39, M2's port) and the
// phone sends it with the new device's public key; then the answer is read and
// its consumer key accepted only if it hashes to the fingerprint the QR carried
// (O16); and only then is a session stored.
//
// **The device key is generated before the project is known, and adopted
// after.** A pair request carries the device's Ed25519 public key -- the one
// that will sign every later refresh and revoke (O6) -- but the QR names an
// endpoint and no project id, so the phone has no id to store the key under
// until the project answers. So the seed is drawn here, its public half travels
// in the request, and `DeviceKeyStore.adopt` stores the same seed once the
// answer names the project. `create` cannot serve that order, and a second
// writer of the device-key item would be a second place a key could be lost.
//
// **The assertion is a port.** The identity project's `/assertion` route is the
// identity client's, and restore asks it for one too (K3): what arrives here is
// `async ({ audience, challenge, identityId }) => assertion | { ok: false, code }`, and the
// `identityId` it is handed is the matched identity's alone. Writing a second
// client for one route would be a second place an identity's ID token leaves the
// phone.
//
// **Re-pairing names the device it replaces.** When the phone already holds the
// project (the caller knows, by the endpoint), it passes the old device's
// Firebase ID token as `priorDeviceIdToken`, and the service retires that device
// node as it writes the new one (C1's `PriorDeviceIDToken`). Resolving that
// token from the held session is the caller's, which is the only side that knows
// what the phone holds. The old *seed* is this module's to retire with it: the
// code names no project, so the key it replaces is only known once the answer
// names the project, and it is deleted there before the new seed is adopted --
// otherwise the adopt is refused and the phone keeps a key for a node the
// service has already deleted.

import { REFUSAL_CODES, ROUTES, audienceOf } from '../../../shared/mobile-session/index.js';
import { consumerKeyFingerprint, isHttpsEndpoint, isPairedProjectId } from '../continuity/index.js';
import { ASSERTION_REFUSALS, HTTP_CODES, bounded } from '../identity/index.js';
import { SESSION_CODES, createProjectSession } from '../session/index.js';

import { encodeBase64url } from './base64url.js';
import { BAD_LINK, readInvite } from './link.js';
import { PAYLOAD_CODES } from './payload.js';

/** The bytes a device's Ed25519 public key is: C1's `DevicePublicKeySize`. */
export const DEVICE_PUBLIC_KEY_BYTES = 32;

/** The bytes a device key's seed is, which is what `DeviceKeyStore.adopt` takes. */
const DEVICE_KEY_SEED_BYTES = 32;

/** The longest a project id may be, in characters: C2's own bound. */
const PROJECT_ID_MAX = 128;

/** The service's refusals, read from C1 rather than respelled. */
const CONTRACT_CODES = Object.freeze(
  Object.fromEntries(REFUSAL_CODES.map((code) => [code.toUpperCase(), code])),
);

/**
 * The refusals a caller of this module switches on: the payload's, C1's, the
 * session's own (which carry the store's and the port's), and this flow's.
 */
export const PAIR_CODES = Object.freeze({
  ...PAYLOAD_CODES,
  ...SESSION_CODES,
  ...CONTRACT_CODES,
  /** An opened link that is not an invitation. */
  BAD_LINK,
  /** No held identity's address matches the invite (see `no_identity`'s screen). */
  NO_IDENTITY: 'no_identity',
  /** The address matches only an Apple private-relay identity (D2785). */
  RELAY_IDENTITY: 'relay_identity',
  /** The identity store refused to list the held identities. */
  IDENTITY_UNAVAILABLE: 'identity_unavailable',
  /** The identity project answered no assertion for the nonce. */
  ASSERTION_ABSENT: 'assertion_absent',
  /** The account's session is over, so it can prove nothing until it signs in again. */
  SIGN_IN_AGAIN: 'sign_in_again',
  /** This phone holds the project at another address, which an invitation may not replace. */
  HELD_ELSEWHERE: 'held_elsewhere',
  /** The returned consumer key does not hash to the QR's fingerprint (O16). */
  CONSUMER_KEY_MISMATCH: 'consumer_key_mismatch',
  /** A 200 whose body is not the shape this module reads. */
  BAD_RESPONSE: 'bad_response',
  /** The request could not be made at all. */
  NETWORK: 'network',
  /** A refusal code C1's set does not carry. Never shown: it is not a screen. */
  UNKNOWN_CODE: 'unknown_code',
  /** A piece of wiring the caller did not hand in. */
  BAD_CONFIG: 'bad_config',
  /** The platform store refused a write. */
  STORE_FAILED: 'store_failed',
});

/** A frozen refusal, in the shape the tree's modules use. */
function refuse(code, field) {
  return Object.freeze({ ok: false, code, field });
}

function isPlainObject(value) {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

/** The four methods this module needs of a project session store. */
function isProjectStore(store) {
  return (
    store !== null &&
    typeof store === 'object' &&
    typeof store.put === 'function' &&
    typeof store.delete === 'function'
  );
}

/** The two methods this module needs of a device key store. */
function isDeviceKey(deviceKey) {
  return (
    deviceKey !== null &&
    typeof deviceKey === 'object' &&
    typeof deviceKey.adopt === 'function' &&
    typeof deviceKey.delete === 'function'
  );
}

/** The two methods this module uses of the app's Ed25519. */
function isPrimitive(ed25519) {
  return (
    ed25519 !== null &&
    typeof ed25519 === 'object' &&
    typeof ed25519.utils?.randomSecretKey === 'function' &&
    typeof ed25519.getPublicKey === 'function'
  );
}

/**
 * The identity one invite names, chosen from the identities the phone holds:
 * the one whose address matches, ignoring case, and **only it is returned** so
 * that the flow discloses nothing of the others.
 *
 * A phone may hold two identities with one address (a personal Google and a work
 * Microsoft, say), so the most recently authenticated usable match wins -- the
 * one the person most likely just signed in with -- and a tie is broken by the
 * identity id, so the choice is deterministic. When no usable identity matches,
 * the answer says which prompt to show: a relay address cannot be paired
 * (D2785) and gets its own screen, anything else is "add the invited account".
 */
export function pickIdentity({ identities, email } = {}) {
  if (!Array.isArray(identities)) return refuse(PAIR_CODES.BAD_TYPE, 'identities');
  if (typeof email !== 'string' || email === '') return refuse(PAIR_CODES.BAD_TYPE, 'email');
  const wanted = email.toLowerCase();
  const matched = identities.filter(
    (identity) => isPlainObject(identity) && typeof identity.email === 'string' && identity.email.toLowerCase() === wanted,
  );
  const usable = matched.filter((identity) => identity.usableForPairing === true);
  if (usable.length === 0) {
    // A matching relay address is the one prompt that differs (D2785); every
    // other non-match is "add the invited account". The check is on the matched
    // identities, so an unrelated relay identity the phone happens to hold does
    // not send the person to the wrong prompt.
    if (matched.some((identity) => identity.relay === true)) return refuse(PAIR_CODES.RELAY_IDENTITY, 'email');
    return refuse(PAIR_CODES.NO_IDENTITY, 'email');
  }
  const best = usable.reduce((chosen, candidate) => {
    if (chosen === null) return candidate;
    const byTime = (candidate.authTime ?? 0) - (chosen.authTime ?? 0);
    if (byTime !== 0) return byTime > 0 ? candidate : chosen;
    return candidate.id < chosen.id ? candidate : chosen;
  }, null);
  return Object.freeze({ ok: true, identity: best });
}

/**
 * One pair request: the assertion, the endpoint it was signed for, the invite's
 * nonce, the new device's public key and -- when re-pairing a project the phone
 * already holds -- the old device's Firebase ID token. The body is C1's
 * `PairRequest` and names nothing else.
 */
export function buildPairRequest({ endpoint, assertion, nonce, devicePublicKey, priorDeviceIdToken } = {}) {
  if (!isHttpsEndpoint(endpoint)) return refuse(PAIR_CODES.BAD_ENDPOINT, 'endpoint');
  if (typeof assertion !== 'string' || assertion === '') return refuse(PAIR_CODES.ASSERTION_ABSENT, 'assertion');
  if (typeof nonce !== 'string' || nonce === '') return refuse(PAIR_CODES.BAD_NONCE, 'nonce');
  if (typeof devicePublicKey !== 'string' || devicePublicKey === '') {
    return refuse(PAIR_CODES.BAD_CONFIG, 'devicePublicKey');
  }
  if (priorDeviceIdToken !== undefined && (typeof priorDeviceIdToken !== 'string' || priorDeviceIdToken === '')) {
    return refuse(PAIR_CODES.BAD_CONFIG, 'priorDeviceIdToken');
  }
  const body = {
    assertion,
    endpoint,
    nonce,
    device_public_key: devicePublicKey,
    ...(priorDeviceIdToken === undefined ? {} : { prior_device_id_token: priorDeviceIdToken }),
  };
  return Object.freeze({
    ok: true,
    request: Object.freeze({
      url: `${endpoint}${ROUTES.PAIR}`,
      method: 'POST',
      headers: Object.freeze({ 'Content-Type': 'application/json' }),
      body: JSON.stringify(body),
    }),
  });
}

/**
 * The providers a `provider_not_accepted` refusal names, as the screen reads
 * them, or undefined for any other refusal. C1 carries the list only on that
 * code (`internal/mobilesession.Error`), and a value that is not a list of
 * names is dropped rather than shown.
 */
function acceptedProvidersOf(value) {
  if (!Array.isArray(value)) return undefined;
  const names = value.filter((name) => typeof name === 'string' && name !== '').slice(0, 32);
  return names.length === 0 ? undefined : Object.freeze(names);
}

/** The parsed JSON of a body, or null when it is not JSON at all. */
function safeJson(body) {
  if (typeof body !== 'string') return null;
  try {
    return JSON.parse(body);
  } catch {
    return null;
  }
}

/** C1's refusal, or `unknown_code` for a body that is not one. */
function serviceRefusal(parsed) {
  const code = parsed?.code;
  if (typeof code !== 'string' || !REFUSAL_CODES.includes(code)) return refuse(PAIR_CODES.UNKNOWN_CODE, 'code');
  const accepted = acceptedProvidersOf(parsed.accepted_providers);
  return Object.freeze({
    ok: false,
    code,
    field: 'response',
    // Carried so the screen can name them (`screenFor`'s acceptedProviders);
    // C1 sends the list only on this one code.
    ...(accepted === undefined ? {} : { acceptedProviders: accepted }),
  });
}

/**
 * One pair answer, read as the bootstrap values a session is built from -- or as
 * a refusal.
 *
 * **The consumer key is checked here and not by the caller**, because the check
 * is what makes the rest of the answer worth reading (O16): `pinned` is the
 * fingerprint the QR carried, and a key that does not hash to it is a refusal
 * whatever else the body says. Both values are hashes of a public key, so the
 * comparison leaks nothing.
 */
export function parsePairResponse({ status, body, consumerKeyFingerprint: pinned } = {}) {
  const parsed = safeJson(body);
  if (status !== 200) return serviceRefusal(parsed);
  if (!isPlainObject(parsed)) return refuse(PAIR_CODES.BAD_RESPONSE, 'response');
  if (typeof pinned !== 'string' || pinned === '') return refuse(PAIR_CODES.BAD_CONFIG, 'consumerKeyFingerprint');
  const derived = consumerKeyFingerprint(parsed.consumer_public_key);
  if (!derived.ok) return refuse(PAIR_CODES.BAD_RESPONSE, 'consumer_public_key');
  if (derived.fingerprint !== pinned) return refuse(PAIR_CODES.CONSUMER_KEY_MISMATCH, 'consumer_public_key');
  if (typeof parsed.project_id !== 'string' || parsed.project_id === '' || parsed.project_id.length > PROJECT_ID_MAX) {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'project_id');
  }
  if (!isHttpsEndpoint(parsed.endpoint)) return refuse(PAIR_CODES.BAD_RESPONSE, 'endpoint');
  if (typeof parsed.api_key !== 'string' || parsed.api_key === '') return refuse(PAIR_CODES.BAD_RESPONSE, 'api_key');
  if (typeof parsed.database_url !== 'string' || parsed.database_url === '') {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'database_url');
  }
  if (typeof parsed.role !== 'string' || parsed.role === '') return refuse(PAIR_CODES.BAD_RESPONSE, 'role');
  if (!isPlainObject(parsed.policy)) return refuse(PAIR_CODES.BAD_RESPONSE, 'policy');
  if (typeof parsed.refresh_token !== 'string' || parsed.refresh_token === '') {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'refresh_token');
  }
  if (typeof parsed.custom_token !== 'string' || parsed.custom_token === '') {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'custom_token');
  }
  if (!Number.isInteger(parsed.expires_in) || parsed.expires_in <= 0) {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'expires_in');
  }
  return Object.freeze({
    ok: true,
    projectId: parsed.project_id,
    endpoint: parsed.endpoint,
    databaseUrl: parsed.database_url,
    apiKey: parsed.api_key,
    role: parsed.role,
    policy: parsed.policy,
    refreshToken: parsed.refresh_token,
    customToken: parsed.custom_token,
    expiresIn: parsed.expires_in,
  });
}

/** One request, one answer's status and body -- or a refusal that names the `step` it stopped. */
async function send(request, fetch, step) {
  const answer = await bounded((signal) => fetch(request.url, {
    method: request.method,
    headers: request.headers,
    body: request.body,
    // Another host's answer is not this project's, and no cookie goes with an assertion.
    redirect: 'error',
    credentials: 'omit',
    signal,
  }));
  if (answer.ok) return answer;
  return refuse(answer.code === HTTP_CODES.BAD_RESPONSE ? PAIR_CODES.BAD_RESPONSE : PAIR_CODES.NETWORK, step);
}

/**
 * The invited identity and one fresh assertion for it. A refusal after the
 * identity was chosen names it, so the person can sign in to that one again.
 */
async function prove({ payload, identities, assertionFor }) {
  const listed = await identities.list();
  if (!listed.ok) return refuse(PAIR_CODES.IDENTITY_UNAVAILABLE, 'identities');
  const picked = pickIdentity({ identities: listed.identities, email: payload.email });
  if (!picked.ok) return picked;
  const identityId = picked.identity.id;
  let assertion;
  try {
    assertion = await assertionFor({ audience: audienceOf(payload.endpoint), challenge: payload.nonce, identityId });
  } catch {
    // What the identity client threw is not carried: it may quote a token.
    assertion = null;
  }
  if (typeof assertion === 'string' && assertion !== '') return Object.freeze({ ok: true, identityId, assertion });
  let code = PAIR_CODES.ASSERTION_ABSENT;
  if (assertion?.code === ASSERTION_REFUSALS.NETWORK) code = PAIR_CODES.NETWORK;
  if (assertion?.code === ASSERTION_REFUSALS.SIGN_IN_AGAIN) code = PAIR_CODES.SIGN_IN_AGAIN;
  return Object.freeze({ ...refuse(code, 'assertion'), identityId });
}

/** The invitation's role, as C1 spells one: a newer project's own word is shown as it is. */
const ROLE_RE = /^[a-z][a-z_-]{0,31}$/;

/**
 * Ask the project what an invitation is for, before accepting it: the project,
 * the role and the expiry. It uses nothing up. `text` and the ports are
 * `pairProject`'s.
 */
export async function lookupInvite({ text, identities, assertionFor, fetch } = {}) {
  const read = readInvite(text);
  if (!read.ok) return read;
  const { payload } = read;
  if (typeof identities?.list !== 'function') return refuse(PAIR_CODES.BAD_CONFIG, 'identities');
  if (typeof assertionFor !== 'function') return refuse(PAIR_CODES.BAD_CONFIG, 'assertionFor');
  if (typeof fetch !== 'function') return refuse(PAIR_CODES.BAD_CONFIG, 'fetch');

  const proved = await prove({ payload, identities, assertionFor });
  if (!proved.ok) return proved;
  const { identityId, assertion } = proved;
  const answer = await send({
    url: `${payload.endpoint}${ROUTES.INVITE}`,
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ assertion, endpoint: payload.endpoint, nonce: payload.nonce }),
  }, fetch, 'lookup');
  if (!answer.ok) return answer;
  if (answer.status !== 200) return Object.freeze({ ...serviceRefusal(safeJson(answer.body)), identityId });

  const found = safeJson(answer.body);
  if (!isPlainObject(found)) return refuse(PAIR_CODES.BAD_RESPONSE, 'response');
  if (!isPairedProjectId(found.project_id) || (payload.projectId ?? found.project_id) !== found.project_id) {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'project_id');
  }
  if (typeof found.role !== 'string' || !ROLE_RE.test(found.role)) return refuse(PAIR_CODES.BAD_RESPONSE, 'role');
  const expiresAt = typeof found.expires_at === 'string' ? Date.parse(found.expires_at) : NaN;
  if (Number.isNaN(expiresAt)) return refuse(PAIR_CODES.BAD_RESPONSE, 'expires_at');
  return Object.freeze({ ok: true, projectId: found.project_id, role: found.role, expiresAt });
}

/**
 * Pair one project from an invitation, and hand back the session C2's port
 * describes -- or the refusal a screen is chosen by.
 *
 * `text` is the QR's own text or the link, judged first; `heldEndpoint` answers
 * where a project's key was last paired, or null, and a key held for the same
 * place (or for none on record) is replaced; `identities` is
 * M1's store (`list()`), of which only the matching identity is ever used;
 * `assertionFor` is the identity project's client (see the header); `deviceKey`
 * and `projectStore` are M3's stores; `ed25519` is M0's Ed25519 port, which
 * draws the device seed and derives the public key the request carries. Every
 * port is required: a missing one is a wiring defect, not data.
 *
 * The session is built without an ID token: the answer's custom token is
 * exchanged at the first `idToken()` call, which rotates the stored token it was
 * paired with. Nothing of the pairing's other identities is read, and no value
 * of the answer but the session's own is kept.
 */
export async function pairProject({
  text,
  identities,
  assertionFor,
  deviceKey,
  projectStore,
  ed25519,
  fetch,
  now,
  priorDeviceIdToken,
  heldEndpoint = async () => null,
} = {}) {
  const read = readInvite(text);
  if (!read.ok) return read;
  const { payload } = read;

  if (identities === null || typeof identities !== 'object' || typeof identities.list !== 'function') {
    return refuse(PAIR_CODES.BAD_CONFIG, 'identities');
  }
  if (typeof assertionFor !== 'function') return refuse(PAIR_CODES.BAD_CONFIG, 'assertionFor');
  if (!isDeviceKey(deviceKey)) return refuse(PAIR_CODES.BAD_CONFIG, 'deviceKey');
  if (!isProjectStore(projectStore)) return refuse(PAIR_CODES.BAD_CONFIG, 'projectStore');
  if (!isPrimitive(ed25519)) return refuse(PAIR_CODES.BAD_CONFIG, 'ed25519');
  if (typeof fetch !== 'function') return refuse(PAIR_CODES.BAD_CONFIG, 'fetch');
  const audience = audienceOf(payload.endpoint);
  if (audience === null) return refuse(PAIR_CODES.BAD_ENDPOINT, 'endpoint');
  const heldElsewhere = async (projectId) => {
    const held = await heldEndpoint(projectId);
    return held !== null && audienceOf(held) !== audience;
  };
  // Asked before anything is sent, so the invitation is not used up for nothing.
  if (payload.projectId !== undefined && (await heldElsewhere(payload.projectId))) {
    return refuse(PAIR_CODES.HELD_ELSEWHERE, 'project_id');
  }

  // The device's own key first, because the request carries its public half: the
  // seed is drawn here and adopted under the project's id once the answer names
  // it. Every failure below forgets the seed, and until the adopt no item exists
  // to forget -- a pairing that stopped before the project answered leaves
  // nothing on the phone.
  let seed;
  try {
    seed = ed25519.utils.randomSecretKey();
  } catch {
    // An engine with no secure random source throws here.
    return refuse(PAIR_CODES.BAD_CONFIG, 'seed');
  }
  if (!(seed instanceof Uint8Array) || seed.length !== DEVICE_KEY_SEED_BYTES) {
    return refuse(PAIR_CODES.BAD_CONFIG, 'seed');
  }
  const devicePublicKey = ed25519.getPublicKey(seed);
  if (!(devicePublicKey instanceof Uint8Array) || devicePublicKey.length !== DEVICE_PUBLIC_KEY_BYTES) {
    return refuse(PAIR_CODES.BAD_CONFIG, 'devicePublicKey');
  }

  const proved = await prove({ payload, identities, assertionFor });
  if (!proved.ok) return proved;
  const { identityId, assertion } = proved;

  const built = buildPairRequest({
    endpoint: payload.endpoint,
    assertion,
    nonce: payload.nonce,
    devicePublicKey: encodeBase64url(devicePublicKey),
    priorDeviceIdToken,
  });
  if (!built.ok) return built;
  const answer = await send(built.request, fetch, 'pair');
  if (!answer.ok) return answer;

  const parsed = parsePairResponse({ ...answer, consumerKeyFingerprint: payload.consumerKeyFingerprint });
  if (!parsed.ok) return Object.freeze({ ...parsed, identityId });
  if (payload.projectId !== undefined && parsed.projectId !== payload.projectId) {
    return refuse(PAIR_CODES.BAD_RESPONSE, 'project_id');
  }
  if (await heldElsewhere(parsed.projectId)) return refuse(PAIR_CODES.HELD_ELSEWHERE, 'project_id');

  // A re-pair is the one case where a key for this project is already held: the
  // service retires the old device node as it writes the new one, so the local
  // seed has to go with it. Adopting over it would be refused (`already-held`)
  // and the phone would be left holding a key that signs for a node the project
  // just deleted -- a dead device and a new node whose key was discarded. After
  // a restart there is no ID token to name the old node with, and the same holds:
  // the invitation is used by now, so the only key worth keeping is the new one.
  await deviceKey.delete(parsed.projectId);

  const adopted = await deviceKey.adopt(parsed.projectId, seed);
  // The invitation is used by now, whatever the store's own code is.
  if (!adopted.ok) return refuse(PAIR_CODES.STORE_FAILED, 'deviceKey');
  const forget = async () => {
    await deviceKey.delete(parsed.projectId);
  };
  const stored = await projectStore.put(parsed.projectId, parsed.refreshToken);
  if (!stored.ok) {
    await forget();
    return refuse(PAIR_CODES.STORE_FAILED, 'refreshToken');
  }
  const created = createProjectSession({
    projectId: parsed.projectId,
    endpoint: parsed.endpoint,
    role: parsed.role,
    policy: parsed.policy,
    refreshToken: parsed.refreshToken,
    store: projectStore,
    deviceKey,
    apiKey: parsed.apiKey,
    fetch,
    now,
  });
  if (!created.ok) {
    await projectStore.delete(parsed.projectId);
    await forget();
    return refuse(PAIR_CODES.BAD_RESPONSE, created.field);
  }
  return Object.freeze({
    ok: true,
    session: created.session,
    identityId,
    entry: Object.freeze({
      project_id: parsed.projectId,
      endpoint: parsed.endpoint,
      identity: identityId,
      consumer_key_fingerprint: payload.consumerKeyFingerprint,
    }),
    databaseUrl: parsed.databaseUrl,
  });
}
