// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The screen a pairing refusal shows (task M2; F4, the pairing plan's §7.2).
//
// **Why one table.** C1's refusal codes are a closed set and the app renders one
// sentence per code: a code the service sends and the phone does not know is a
// refusal shown as a crash. So every code -- C1's seven, the payload's own and
// this flow's -- has a screen here, and `screenFor` never returns nothing.
//
// **What a screen says.** What happened, and what the person holding the phone
// can do about it. It never names a token, a key or an assertion; the one value
// it may carry is the list of providers this project accepts, which is C1's own
// `accepted_providers` and is there to be shown.

import { REFUSAL_CODES } from '../../../shared/mobile-session/index.js';

import { PROVIDERS } from '../identity/index.js';

import { BAD_LINK } from './link.js';
import { PAYLOAD_CODES } from './payload.js';

/** One screen: a short title and a sentence that tells the person what to do. */
function screen(code, title, body) {
  return Object.freeze({ code, title, body });
}

// The one screen every way a scanned value can fail to be a pairing payload
// shows: a person cannot act on which field was wrong, only on "this is not a
// code".
const NOT_A_CODE = screen('bad-payload', 'Not a pairing code', 'This code isn’t a Fugaro pairing code. Ask an admin to generate a new one.');

/**
 * The screens, one per code, keyed by the code itself. `provider_not_accepted`
 * is not a constant -- its sentence lists the providers -- so it is composed by
 * `screenFor` below.
 */
export const PAIRING_SCREENS = Object.freeze({
  ...Object.fromEntries(Object.values(PAYLOAD_CODES).map((code) => [code, NOT_A_CODE])),
  ...Object.fromEntries(REFUSAL_CODES.map((code) => [code, null])),

  // This flow's own outcomes, which are not C1 refusals: the phone's own state
  // (no matching identity, a relay address, an unreadable answer) and the
  // wiring it was handed.
  no_identity: screen(
    'no_identity',
    'Add the invited account',
    'You’re not signed in to the account this invitation was sent to. Add it, then try again.',
  ),
  relay_identity: screen(
    'relay_identity',
    'Add a full email identity',
    'An Apple private-relay address can’t be paired. Add a Google, Microsoft or verified email identity for this project, then try again.',
  ),
  identity_unavailable: screen(
    'identity_unavailable',
    'Accounts unavailable',
    'The app couldn’t read the signed-in accounts. Unlock the phone and try again.',
  ),
  assertion_absent: screen(
    'assertion_absent',
    'Couldn’t prove your sign-in',
    'The sign-in service couldn’t vouch for this account. Try again in a minute.',
  ),
  sign_in_again: screen(
    'sign_in_again',
    'Sign in again',
    'Your sign-in on this phone has ended. Sign in again to go on with this invitation.',
  ),
  held_elsewhere: screen(
    'held_elsewhere',
    'Already paired elsewhere',
    'This phone has this project at another address. To switch, remove the project from this phone, then ask for a new invitation.',
  ),
  list_full: screen(
    'list_full',
    'No room for another project',
    'This phone can’t list more projects for this account. Remove one from this phone, then open the invitation again.',
  ),
  signed_out_meanwhile: screen(
    'signed_out_meanwhile',
    'Not paired',
    'You signed out while this phone was pairing, so it didn’t keep the project. Sign in, then ask your admin for a new invitation.',
  ),
  held_damaged: screen(
    'held_damaged',
    'Damaged on this phone',
    'This phone’s record of the project is damaged, so nothing was sent. Remove the project from this phone, then open the invitation again.',
  ),
  held_unreadable: screen(
    'held_unreadable',
    'Couldn’t check this phone',
    'The projects on this phone couldn’t be read, so nothing was sent. Unlock the phone and try again.',
  ),
  [BAD_LINK]: screen(
    BAD_LINK,
    'Not an invitation',
    'This link isn’t a Fugaro invitation, or part of it is missing. Ask your admin to send it again.',
  ),
  consumer_key_mismatch: screen(
    'consumer_key_mismatch',
    'Project key didn’t match',
    'The app refused the key this project returned. Ask an admin for a new invitation.',
  ),
  bad_response: screen(
    'bad_response',
    'Project sent something unexpected',
    'The project’s answer wasn’t one the app could read. Try again, or ask your admin for a new invitation.',
  ),
  network: screen('network', 'Couldn’t reach the project', 'Check your connection and try again. The invitation is still here.'),
  unknown_code: screen(
    'unknown_code',
    'Something went wrong',
    'The project refused the pairing for a reason this app doesn’t know. Try again, and update the app if it repeats.',
  ),
  bad_config: screen(
    'bad_config',
    'App misconfigured',
    'The app is missing something it needs to pair. Update the app and try again.',
  ),
  store_failed: screen(
    'store_failed',
    'Couldn’t save the pairing',
    'The phone couldn’t save the pairing, and the invitation is used up. Unlock it and ask your admin for a new one.',
  ),
});

// The C1 codes, spelled out rather than left to a fallback: each is a screen a
// person acts on differently, and a code that silently fell back would show the
// wrong one.
const CONTRACT_SCREENS = Object.freeze({
  provider_not_accepted: screen(
    'provider_not_accepted',
    'Provider not accepted',
    'This project doesn’t accept the provider you signed in with.',
  ),
  auth_too_old: screen(
    'auth_too_old',
    'Sign in again',
    'Your sign-in is older than this project accepts. Sign in again, then try once more.',
  ),
  not_a_member: screen(
    'not_a_member',
    'Not a member',
    'This address isn’t a member, or had another account before. Ask an admin to remove it from the project if it’s there, then invite it again.',
  ),
  nonce_expired: screen(
    'nonce_expired',
    'Code expired',
    'This invitation is past its ten minutes. Ask an admin to send another.',
  ),
  strict_new_device_needs_qr: screen(
    'strict_new_device_needs_qr',
    'Pair this phone',
    'This project pairs a new device only with a QR code. Ask an admin for one.',
  ),
  device_revoked: screen(
    'device_revoked',
    'Device signed out',
    'This device’s access was ended. Ask your admin for a new invitation.',
  ),
  mobile_disabled: screen(
    'mobile_disabled',
    'Mobile access is off',
    'This project hasn’t switched the mobile app on. Ask an admin to enable it.',
  ),
  invite_expired: screen('invite_expired', 'Invitation expired', 'This invitation has expired. Ask your admin for a new one.'),
  invite_used: screen(
    'invite_used',
    'Invitation already used',
    'This invitation has already been used. If that wasn’t you, tell your admin.',
  ),
  // Not C1's: `invite_used` for this phone's own second try, after the answer to
  // its first was lost.
  invite_used_here: screen(
    'invite_used_here',
    'Invitation already used',
    'This phone may have used it on the first try, whose answer never arrived. Ask your admin for a new one.',
  ),
  invite_wrong_account: screen(
    'invite_wrong_account',
    'Add the invited account',
    'This invitation or code is for an account you’re not signed in to. Add that account, then try again.',
  ),
  invite_void: screen(
    'invite_void',
    'Invitation no longer works',
    'This invitation no longer works. Ask your admin for a new one.',
  ),
  strict_needs_admin: screen(
    'strict_needs_admin',
    'Ask your admin',
    'This project needs an admin to approve each phone. Ask your admin for a code.',
  ),
  restore_needs_code: screen(
    'restore_needs_code',
    'Get a new code',
    'To use this project on this phone, get a new code or ask your admin for an invitation.',
  ),
});

/**
 * The providers C1's `accepted_providers` names, as a sentence fragment in this
 * app's own words: a name it does not know is the service's text, and is dropped.
 */
function providersSentence(acceptedProviders) {
  const names = Array.isArray(acceptedProviders)
    ? Object.keys(PROVIDERS).filter((provider) => acceptedProviders.includes(provider)).map((provider) => PROVIDERS[provider].label)
    : [];
  if (names.length === 0) return 'a provider this project accepts';
  if (names.length === 1) return names[0];
  return `${names.slice(0, -1).join(', ')} or ${names[names.length - 1]}`;
}

/**
 * The screen for one refusal code, or the generic "something went wrong" screen
 * for a code this build does not know -- never nothing, because a refusal with
 * no screen is a crash in the one moment a person needs to read.
 *
 * `acceptedProviders` is C1's own list on a `provider_not_accepted` refusal and
 * is used for that one code; every other code ignores it.
 */
export function screenFor(code, { acceptedProviders } = {}) {
  const found = Object.hasOwn(PAIRING_SCREENS, code) && PAIRING_SCREENS[code] !== null ? PAIRING_SCREENS[code] : CONTRACT_SCREENS[code];
  if (found === undefined) return PAIRING_SCREENS.unknown_code;
  if (code !== 'provider_not_accepted') return found;
  return screen(
    'provider_not_accepted',
    found.title,
    `${found.body} Sign in with ${providersSentence(acceptedProviders)} and try again.`,
  );
}
