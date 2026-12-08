// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The usage meter: the five-hour and weekly windows of the operator's Claude
// Code accounts (mobile identity and pairing plan, task Z3; D2789).
//
// **What the meter draws, and why every window is `unknown`.** The spec gives
// the context screen a meter listing "the five-hour and weekly limits for each
// named OAuth token or account, and which account is currently active, given
// failover between accounts". Z0 (Check 732,
// `docs/mobile-identity-pairing/context-spike.md`, re-run 2026-12-08) found the
// one machine route -- `GET api.anthropic.com/api/oauth/usage` with the session
// token -- answering HTTP 403, on 2026-11-24 and again on 2026-12-08. Reading it
// is within Anthropic's terms (the owner's answer); the route refuses all the
// same, and the windows reach a person through the status line and no reader. So
// every window here has one state today, `unknown`, and the meter carries no
// figure for it: a meter that drew `0%` or `100%` for a window nobody read would
// be the bug §1's first rule names (`src/feed/availability.js`), a number on a
// screen that nothing measured.
//
// **Why there is no second state, where Z1's gauge has one.** The gauge keeps a
// `fullness` state because `/context` really reports a fullness when it is run,
// so a caller can hand one reading in. Nothing reports a usage window: Z0 found
// the route that would refuses, so there is no reading to hand in and no shape to
// define for one -- defining one would be inventing a reading, which is the
// mistake the plan's Z3 acceptance guards against ("if Z0 found them readable
// within Anthropic's terms"). What the meter does instead is carry the reason
// (`USAGE_REASONS`) beside the state, so a screen says which window is unread and
// why rather than drawing a blank or a nought; the day a readable source appears,
// its shape and its measured state are added here beside the one below.
//
// **The accounts are the operator's, not a project's.** The spec names OAuth
// tokens and accounts and the failover between them, and that failover happens at
// the operator's own Claude Code -- it is not a paired project's fact. So this
// module, unlike the gauge and the compaction beside it, takes no session and
// names no project: a screen that draws it still has its session, and the meter
// has nothing about a project to say. A screen mounts one meter over the accounts
// and draws one row per account, marking the active one.
//
// **One meter, several accounts, one of them active.** `usageMeter` takes the
// named accounts (`{ id, label }`: the id the app keys them by, the label it
// shows) and the id of the active one, and answers a frozen meter carrying both
// the id and, per account, a boolean, so a screen draws the row without searching
// for the id it was told. The accounts are judged fail-closed like every value
// this module's neighbours take: an entry this app did not build, a duplicate
// id, or an active id that names no account is refused, never repaired.

/**
 * The two windows the spec names, and the only field names an account's windows
 * carry: a window is per account, read as `account[USAGE_WINDOWS.FIVE_HOUR]`.
 */
export const USAGE_WINDOWS = Object.freeze({
  FIVE_HOUR: 'five_hour',
  WEEKLY: 'weekly',
});

/** The window field names, in the order a screen draws them. */
const WINDOW_FIELDS = Object.freeze([USAGE_WINDOWS.FIVE_HOUR, USAGE_WINDOWS.WEEKLY]);

/**
 * The states a window has. One today, and it is the one the app is in: Z0 found
 * the usage route refuses, so nothing has read a window and none is measured.
 * Nothing else is a state -- a screen that renders an unlisted string is
 * rendering something this module never returns.
 */
export const USAGE_STATES = Object.freeze({
  /** No machine reading exists: the route that would carry one answers 403. */
  UNKNOWN: 'unknown',
});

/**
 * Why a window has no figure. One value today, from Z0's finding: the usage
 * route is the only machine reader and it refuses.
 */
export const USAGE_REASONS = Object.freeze({
  NOT_READABLE: 'not-readable',
});

/**
 * The refusals, one code per distinct way an account list or an active account
 * can fail to be one. `field` names the part that failed (`accounts[0].id`), and
 * no code carries a value: a label is a name a person reads, and a refusal is
 * not a place to echo one.
 */
export const USAGE_CODES = Object.freeze({
  /** `accounts` is not an array, is empty, or names more than `MAX_ACCOUNTS`. */
  BAD_ACCOUNTS: 'bad-accounts',
  /** An entry of `accounts` is not a plain object. */
  BAD_ACCOUNT: 'bad-account',
  /** A field an account does not carry is present. Fail closed, not ignore. */
  UNKNOWN_ACCOUNT_FIELD: 'unknown-account-field',
  /** A field an account must carry is absent. */
  MISSING_ACCOUNT_FIELD: 'missing-account-field',
  /** `id` is not a short, printable account id. */
  BAD_ACCOUNT_ID: 'bad-account-id',
  /** `label` is not a short, printable name. */
  BAD_ACCOUNT_LABEL: 'bad-account-label',
  /** Two accounts carry one id: a meter cannot key two rows on it. */
  DUPLICATE_ACCOUNT: 'duplicate-account',
  /** `active` is not a name at all -- absent included: absence is never a default. */
  BAD_ACTIVE: 'bad-active',
  /** `active` is a name, and no account carries it. */
  UNKNOWN_ACCOUNT: 'unknown-account',
});

/** The most accounts one meter lists: the operator's are a handful. */
export const MAX_ACCOUNTS = 16;

/** The longest account id, in code units: a short key the app makes. */
export const ACCOUNT_ID_MAX = 64;

/** The longest account label, in code points: a name a person reads. */
export const ACCOUNT_LABEL_MAX = 64;

/**
 * The account id's alphabet and ceiling: what the app accepts in an id it uses
 * to key a row. Deliberately narrow -- no space, no `.`, no control character --
 * so two ids that print alike cannot be two rows, and a value that has to be
 * quoted or escaped can never be one.
 */
const ACCOUNT_ID_RE = new RegExp(`^[A-Za-z0-9_-]{1,${ACCOUNT_ID_MAX}}$`);

/**
 * The characters an account label may not carry: the Unicode categories that
 * would make the label lie -- **Cc** (the C0 controls, DEL, the C1 block), **Cf**
 * (zero-width and direction-changing characters, the soft hyphen, the BOM) and
 * the two line separators **Zl** and **Zp**. Interior spaces are ordinary (a
 * label is a name, "Claude Pro"), so the set is these four and not
 * `\p{White_Space}`; leading and trailing whitespace is caught earlier as
 * padding.
 */
const UNSAFE_LABEL_RE = /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u;

/** The fields an account is handed in with, and no others. */
const ACCOUNT_FIELDS = Object.freeze(['id', 'label']);

/** The fields a built account carries, and no others. */
const ACCOUNT_VALUE_FIELDS = Object.freeze(['id', 'label', 'active', ...WINDOW_FIELDS]);

/** The fields a meter carries, and no others -- `isMeter` checks exactly these. */
const METER_FIELDS = Object.freeze(['active_account', 'accounts']);

/** The fields a window carries, and no others -- `isWindow` checks exactly these. */
const WINDOW_VALUE_FIELDS = Object.freeze(['state', 'reason']);

/** A frozen refusal, in the shape the app's modules use. */
function refuse(code, field) {
  return Object.freeze({ ok: false, code, field });
}

function isNode(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

/**
 * Is this string usable as an account id? The shape is the app's own -- a short,
 * printable key -- and not the Fugaro installation tuple's (`src/accounts/`,
 * D114): these are the operator's Claude Code accounts, a different concept, and
 * reusing that module's key alphabet would tie two unrelated things together.
 */
function isAccountId(value) {
  return typeof value === 'string' && ACCOUNT_ID_RE.test(value);
}

/** Is this string usable as an account label: a short, printable, unpadded name. */
function isAccountLabel(value) {
  return (
    typeof value === 'string' &&
    value.length > 0 &&
    [...value].length <= ACCOUNT_LABEL_MAX &&
    value === value.trim() &&
    !UNSAFE_LABEL_RE.test(value)
  );
}

/**
 * Judge one candidate account. Returns `{ ok: true, id, label }` or a refusal,
 * and every field is judged: an extra key is an account this app did not build,
 * and an account is read once so a getter cannot answer the check and the meter
 * two different values.
 */
function judgeAccount(value, where) {
  if (!isNode(value)) return refuse(USAGE_CODES.BAD_ACCOUNT, where);
  if (Object.getOwnPropertySymbols(value).length > 0) return refuse(USAGE_CODES.UNKNOWN_ACCOUNT_FIELD, where);
  for (const field of Object.getOwnPropertyNames(value)) {
    if (!ACCOUNT_FIELDS.includes(field)) return refuse(USAGE_CODES.UNKNOWN_ACCOUNT_FIELD, `${where}.${field}`);
  }
  for (const field of ACCOUNT_FIELDS) {
    if (!Object.hasOwn(value, field)) return refuse(USAGE_CODES.MISSING_ACCOUNT_FIELD, `${where}.${field}`);
  }
  // Read each field once, into a local, before judging it: a getter that answers
  // a clean value to the check and another to the copy would otherwise let an
  // unsafe label reach the meter past `isAccountLabel`.
  const id = value.id;
  const label = value.label;
  if (!isAccountId(id)) return refuse(USAGE_CODES.BAD_ACCOUNT_ID, `${where}.id`);
  if (!isAccountLabel(label)) return refuse(USAGE_CODES.BAD_ACCOUNT_LABEL, `${where}.label`);
  return Object.freeze({ ok: true, id, label });
}

/**
 * One window with no reading: its state and the reason, and no figure. Built per
 * call so no two windows share an identity a caller could come to rely on, and
 * frozen because a screen must not edit the one value this module answers with.
 */
function unknownWindow() {
  return Object.freeze({ state: USAGE_STATES.UNKNOWN, reason: USAGE_REASONS.NOT_READABLE });
}

/** One account's row: its id, its label, whether it is active, and its windows. */
function accountRow(account, active) {
  const windows = {};
  for (const field of WINDOW_FIELDS) windows[field] = unknownWindow();
  return Object.freeze({ id: account.id, label: account.label, active: account.id === active, ...windows });
}

/**
 * The meter over `accounts`, one of which is `active`.
 *
 * Returns `{ ok: true, meter }` or a refusal. The meter names the active
 * account's id and carries one row per account, each row carrying its two
 * windows with no figure and the reason (`not-readable`), because Z0 found no
 * machine reader. The accounts are judged before the active id is: an active id
 * naming a list that was itself refused would be a refusal about the wrong
 * thing.
 */
export function usageMeter({ accounts, active } = {}) {
  if (!Array.isArray(accounts) || accounts.length === 0 || accounts.length > MAX_ACCOUNTS) {
    return refuse(USAGE_CODES.BAD_ACCOUNTS, 'accounts');
  }
  const judged = [];
  const seen = new Set();
  for (let i = 0; i < accounts.length; i += 1) {
    const account = judgeAccount(accounts[i], `accounts[${i}]`);
    if (!account.ok) return account;
    if (seen.has(account.id)) return refuse(USAGE_CODES.DUPLICATE_ACCOUNT, `accounts[${i}].id`);
    seen.add(account.id);
    judged.push(account);
  }
  if (typeof active !== 'string') return refuse(USAGE_CODES.BAD_ACTIVE, 'active');
  if (!seen.has(active)) return refuse(USAGE_CODES.UNKNOWN_ACCOUNT, 'active');
  return Object.freeze({
    ok: true,
    meter: Object.freeze({
      active_account: active,
      accounts: Object.freeze(judged.map((account) => accountRow(account, active))),
    }),
  });
}

/**
 * Read a candidate window once: the two fields into locals, each judged from
 * the value read, and `{ state, reason }` -- or `null` when it is not a window
 * this module built. Each field is read once for the same reason
 * `judgeAccount` reads an account's: a getter that answered a check one value
 * and its caller another would put a state this module never returns on a
 * screen.
 */
function readWindow(value) {
  if (!isNode(value)) return null;
  // A symbol-keyed member has no name to check and would travel with the value:
  // the port refuses one for the same reason.
  if (Object.getOwnPropertySymbols(value).length > 0) return null;
  if (Object.getOwnPropertyNames(value).length !== WINDOW_VALUE_FIELDS.length) return null;
  if (!WINDOW_VALUE_FIELDS.every((field) => Object.hasOwn(value, field))) return null;
  const state = value.state;
  const reason = value.reason;
  if (!Object.values(USAGE_STATES).includes(state)) return null;
  if (!Object.values(USAGE_REASONS).includes(reason)) return null;
  return { state, reason };
}

/**
 * Judge a value somebody else built as a window: the two fields above, each of
 * the kind above, and no others. `windowLabel` refuses what this refuses, so the
 * one function a screen prints with cannot be handed a value it would print as
 * something this module never returns.
 */
export function isWindow(value) {
  return readWindow(value) !== null;
}

/** One row is a row this module built: its fields, its windows, its kinds. */
function isAccountRow(value) {
  if (!isNode(value)) return false;
  if (Object.getOwnPropertySymbols(value).length > 0) return false;
  if (Object.getOwnPropertyNames(value).length !== ACCOUNT_VALUE_FIELDS.length) return false;
  if (!ACCOUNT_VALUE_FIELDS.every((field) => Object.hasOwn(value, field))) return false;
  if (!isAccountId(value.id) || !isAccountLabel(value.label)) return false;
  if (typeof value.active !== 'boolean') return false;
  return WINDOW_FIELDS.every((field) => isWindow(value[field]));
}

/**
 * Judge a value somebody else built as a meter: the fields above, each of the
 * kind above, and no others -- and exactly one active row, the one
 * `active_account` names. The consistency is checked and not assumed: a meter
 * whose id and flags disagree would draw two active accounts, or none.
 */
export function isMeter(value) {
  if (!isNode(value)) return false;
  if (Object.getOwnPropertySymbols(value).length > 0) return false;
  if (Object.getOwnPropertyNames(value).length !== METER_FIELDS.length) return false;
  if (!METER_FIELDS.every((field) => Object.hasOwn(value, field))) return false;
  // Both fields are read once, into locals, as `judgeAccount` reads an
  // account's: a getter that answered the row checks one list and the row
  // search below another would pass a value whose rows nothing judged.
  const activeAccount = value.active_account;
  const accounts = value.accounts;
  if (typeof activeAccount !== 'string') return false;
  if (!Array.isArray(accounts) || accounts.length === 0 || accounts.length > MAX_ACCOUNTS) return false;
  if (!accounts.every(isAccountRow)) return false;
  const ids = new Set(accounts.map((account) => account.id));
  if (ids.size !== accounts.length) return false;
  const actives = accounts.filter((account) => account.active);
  return actives.length === 1 && actives[0].id === activeAccount;
}

/**
 * How a window is printed: the word its state is named for. One function, so two
 * screens cannot spell the unread window differently -- and so the state is never
 * drawn as a blank or a nought. It prints the state the read judged, never a
 * second one: `isWindow` reads once, and a label read again would be a word this
 * module never returned.
 */
export function windowLabel(window) {
  const read = readWindow(window);
  if (read === null) throw new TypeError('not a usage window');
  return read.state;
}
