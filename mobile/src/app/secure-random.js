// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The secure random source a device key is drawn from. The phone's engine has no
// `crypto.getRandomValues`, which is where `@noble/curves` looks for one, so
// `expo-crypto`'s is put there. **It fails closed**: with no source that works,
// the answer is false and the entry mounts no pairing.

const SEED_BYTES = 32;

/** Enough that a working source leaves a byte the same in all of them once in 2^51 starts. */
const DRAWS = 8;

/** Whether `fill` fills every byte: a native half that failed leaves zeros, in all or a part, or repeats itself. */
function works(fill) {
  const draws = Array.from({ length: DRAWS }, () => new Uint8Array(SEED_BYTES));
  for (const draw of draws) fill(draw);
  return new Set(draws.map(String)).size === DRAWS
    && draws.every((draw) => draw.some((byte) => byte !== 0))
    && draws[0].every((byte, i) => draws.some((draw) => draw[i] !== byte));
}

/**
 * Make sure `scope.crypto.getRandomValues` is there and works, and answer whether
 * it is. One the engine brought is used as it is and never replaced, so a broken
 * one is a false. `load` answers expo-crypto's `getRandomValues`, and may throw:
 * its import does in a build that lacks the native module.
 */
export function ensureSecureRandom(scope, load) {
  try {
    const { crypto } = scope;
    if (typeof crypto?.getRandomValues === 'function') return works((bytes) => crypto.getRandomValues(bytes));
    const getRandomValues = load();
    if (!works(getRandomValues)) return false;
    if (crypto === undefined || crypto === null) Object.defineProperty(scope, 'crypto', { value: { getRandomValues } });
    else Object.defineProperty(crypto, 'getRandomValues', { value: getRandomValues });
    return true;
  } catch {
    return false;
  }
}
