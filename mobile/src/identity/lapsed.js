// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Whether a refused ID token means "sign in again" rather than "try later".

import { SECURE_STORE_CODES } from '../accounts/secure-store.js';
import { PROVIDER_CODES } from './providers.js';
import { IDENTITY_CODES } from './store.js';

/**
 * Firebase's reasons that mean the stored session is over. Any other refusal (a
 * quota, an outage) says nothing about it, and a new sign-in would not help.
 */
const LAPSED_REASONS = Object.freeze(['TOKEN_EXPIRED', 'INVALID_REFRESH_TOKEN', 'USER_NOT_FOUND', 'USER_DISABLED']);

/** Judge an answer of `IdentityStore.idToken`. */
export function isLapsed(answer) {
  if (answer.ok) return false;
  if (answer.code === IDENTITY_CODES.SESSION_ABSENT || answer.code === SECURE_STORE_CODES.UNREADABLE) return true;
  return answer.code === PROVIDER_CODES.SIGN_IN_REFUSED && LAPSED_REASONS.includes(answer.reason);
}

/** Whether a refused ID token means that the account itself no longer exists. */
export function isDeleted(answer) {
  return !answer.ok && answer.code === PROVIDER_CODES.SIGN_IN_REFUSED && answer.reason === 'USER_NOT_FOUND';
}
