// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.

// The build-time guard for the two native config files (D260, plan Task P7.1b).
//
// The guard's subject is **the file** the resolved config names, whether that is
// the committed one or an override, and only for the platform being built.

import { existsSync } from 'node:fs';
import { resolve } from 'node:path';

/** The environment variable EAS sets to the platform it is building. */
export const BUILD_PLATFORM_VARIABLE = 'EAS_BUILD_PLATFORM';

/**
 * The field of `expo` a native config file path is written to. It is exported
 * rather than repeated because the two sites have to agree: the writer in
 * `mobile/app.config.js` puts the path there and the reader below looks for it
 * there, and a rename in one place alone would make the guard read a field
 * nothing writes.
 */
export const GOOGLE_SERVICES_FIELD = 'googleServicesFile';

/**
 * The platforms this resolution has to check: the one EAS named, or both when
 * it named none -- which is the state a local `eas-cli` resolution runs in, and
 * the state where checking only one platform would let the other's file be
 * absent through a store build. A value EAS does not use is treated as "none
 * named" rather than as a platform, so an unrecognised environment checks more
 * and never less.
 */
export function builtPlatforms(env = process.env) {
  const named = env[BUILD_PLATFORM_VARIABLE];
  if (named === 'android' || named === 'ios') return [named];
  return ['android', 'ios'];
}

/**
 * The platforms whose resolved config carries no readable native config file:
 * the field is unset, empty, or names a path that is not a file on this
 * machine. `exists` is injected so the file-system half of the rule can be
 * proved on its own; in a build it is `fs.existsSync`.
 */
export function nativeConfigMissing(resolvedConfig, platforms, exists = existsSync) {
  return platforms.filter((platform) => {
    const value = resolvedConfig?.[platform]?.[GOOGLE_SERVICES_FIELD];
    if (typeof value !== 'string' || value === '') return true;
    // Prebuild resolves a relative path against the app's folder, not the cwd.
    return !exists(resolve(import.meta.dirname, value));
  });
}

/** The refusal. It repeats no environment value: a build log can be public. */
export function nativeConfigError(platform, variableName) {
  return new Error(
    `The ${platform} build has no Firebase config file. Unset ${variableName} to use the committed one, ` +
      `or point it at a file (mobile/README.md).`,
  );
}
