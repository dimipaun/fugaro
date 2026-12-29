// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.

// The build-time guard for the two native config files (D260, plan Task P7.1b).
//
// The guard refuses a build whose **resolved config carries no readable native
// config file**. So the cases below plant a path that names no file, and a file
// that exists.

import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { after } from 'node:test';

import { IDENTITY_API_KEY_VARIABLE, ID_VARIABLES, NATIVE_CONFIG_VARIABLES, resolveConfig } from '../app.config.js';
import {
  builtPlatforms,
  nativeConfigMissing,
} from '../native-config-guard.js';

const EXPO = JSON.parse(readFileSync(new URL('../app.json', import.meta.url), 'utf8')).expo;

// A fictional sample identity: one reverse-DNS name for both stores, the shape
// the patterns accept, and nobody's real value.
const IOS = 'com.example.sample';
const ANDROID = 'com.example.sample';

// A real directory with two real files in it: the guard's question is "does the
// path name a file", and only the filesystem can answer it.
const dir = mkdtempSync(join(tmpdir(), 'fugaro-native-config-'));
const androidFile = join(dir, 'google-services.json');
const iosFile = join(dir, 'GoogleService-Info.plist');
writeFileSync(androidFile, '{}\n');
writeFileSync(iosFile, '<plist/>\n');
after(() => rmSync(dir, { recursive: true, force: true }));

/** An override of the identity project's API key, synthetic. */
const API_KEY = { [IDENTITY_API_KEY_VARIABLE]: `AIza${'x'.repeat(35)}` };

/** An environment as EAS's build servers present it to `app.config.js`. */
const build = (extra = {}) => ({
  EAS_BUILD: 'true',
  [ID_VARIABLES.ios]: IOS,
  [ID_VARIABLES.android]: ANDROID,
  ...API_KEY,
  ...extra,
});

/** The message a call refuses with (see the ids test's `refusal`). */
function refusal(fn) {
  let thrown;
  assert.throws(fn, (error) => {
    thrown = error;
    return true;
  });
  return thrown.message;
}

test('nativeConfigMissing names exactly the platforms whose file is missing', () => {
  const both = {
    ios: { googleServicesFile: iosFile },
    android: { googleServicesFile: androidFile },
  };
  assert.deepEqual(nativeConfigMissing(both, ['android', 'ios']), []);

  // One planted control per failure shape the guard exists to catch.
  assert.deepEqual(
    nativeConfigMissing({ ios: { googleServicesFile: iosFile } }, ['android', 'ios']),
    ['android'],
    'an unset path is missing',
  );
  assert.deepEqual(
    nativeConfigMissing(
      { ios: { googleServicesFile: '' }, android: { googleServicesFile: androidFile } },
      ['android', 'ios'],
    ),
    ['ios'],
    'an empty path is missing',
  );
  assert.deepEqual(
    nativeConfigMissing({ android: { googleServicesFile: join(dir, 'never-written.json') } }, ['android']),
    ['android'],
    'a path that names no file is missing',
  );

  // The predicate is injected, so the "exists" half is provable on its own:
  // with everything reported absent, an existing file is still reported missing.
  assert.deepEqual(nativeConfigMissing(both, ['android', 'ios'], () => false), ['android', 'ios']);
});

test('a build whose resolved files exist resolves, and does not throw', () => {
  // The owner's builds: the two paths arrive in the environment and name files
  // that are there, so the guard has nothing to say.
  const resolved = resolveConfig(
    EXPO,
    build({
      [NATIVE_CONFIG_VARIABLES.android]: androidFile,
      [NATIVE_CONFIG_VARIABLES.ios]: iosFile,
    }),
  );
  assert.equal(resolved.android.googleServicesFile, androidFile);
  assert.equal(resolved.ios.googleServicesFile, iosFile);
});

test('a build whose file is absent refuses, and the message carries no value', () => {
  // Planted: a distinctive path that names no file. If the message echoed it,
  // the assertion below fails -- an error that repeats a build's environment is
  // an error that prints a path into a public log.
  const planted = join(dir, 'a-planted-path-that-must-not-be-printed.json');
  const message = refusal(() =>
    resolveConfig(
      EXPO,
      build({
        [NATIVE_CONFIG_VARIABLES.ios]: iosFile,
        [NATIVE_CONFIG_VARIABLES.android]: planted,
      }),
    ),
  );
  assert.match(message, /android/, 'the platform being built is named');
  assert.match(message, new RegExp(NATIVE_CONFIG_VARIABLES.android), 'the variable is named');
  assert.ok(message.length <= 160, message);
  assert.equal(message.includes(planted), false, 'no path is echoed');
  assert.equal(message.includes(IOS), false, 'no identity is echoed');
  assert.equal(message.includes(NATIVE_CONFIG_VARIABLES.ios), false, 'the platform that was fine is not named');
});

test('a relative path is read from the app’s folder, as prebuild reads it', () => {
  const cwd = process.cwd();
  try {
    process.chdir(tmpdir());
    assert.doesNotThrow(() => resolveConfig(EXPO, { EAS_BUILD: 'true' }), 'the committed files, with nothing set');
  } finally {
    process.chdir(cwd);
  }
});

test('EAS_BUILD_PLATFORM narrows the check to the platform being built', () => {
  assert.deepEqual(builtPlatforms({ EAS_BUILD_PLATFORM: 'android' }), ['android']);
  assert.deepEqual(builtPlatforms({ EAS_BUILD_PLATFORM: 'ios' }), ['ios']);
  assert.deepEqual(builtPlatforms({}), ['android', 'ios'], 'no platform named: check both');

  // Android is being built and the iOS file is nowhere: not this build's problem.
  const missing = join(dir, 'never-written');
  const one = (platform, other) => build({ EAS_BUILD_PLATFORM: platform, [NATIVE_CONFIG_VARIABLES[other]]: missing });
  assert.doesNotThrow(() => resolveConfig(EXPO, one('android', 'ios')));
  assert.doesNotThrow(() => resolveConfig(EXPO, one('ios', 'android')));
  assert.throws(() => resolveConfig(EXPO, one('ios', 'ios')));
});

test('a platform name EAS does not use checks both, never one', () => {
  // The unrecognised value is treated as "none named" rather than as a
  // platform: an environment this file did not expect makes the guard check
  // more and never less. Mutation: take any non-empty value as a platform name
  // and the two shapes below become a check of one platform nobody builds.
  for (const named of ['web', 'Android', 'android,ios', 'true']) {
    assert.deepEqual(builtPlatforms({ EAS_BUILD_PLATFORM: named }), ['android', 'ios'], named);
  }

  // ... and the refusal that follows is real.
  const env = build({ EAS_BUILD_PLATFORM: 'web', [NATIVE_CONFIG_VARIABLES.ios]: join(dir, 'never-written') });
  assert.match(refusal(() => resolveConfig(EXPO, env)), /ios/);
});

test('a missing file stops a build, and not a local resolution', () => {
  const env = { [NATIVE_CONFIG_VARIABLES.ios]: join(dir, 'never-written') };
  assert.doesNotThrow(() => resolveConfig(EXPO, { ...env, EAS_BUILD: '', FUGARO_REQUIRE_IDS: '0' }));
  assert.throws(() => resolveConfig(EXPO, { ...env, FUGARO_REQUIRE_IDS: '1' }));
});

test('the share target is registered, and its iOS names derive from the app’s own bundle identifier', () => {
  // X3: the share plugin is an entry in every resolution, and the two iOS names
  // it needs are derived from the identity the app already sets -- `<bundle>.share`
  // and `group.<bundle>` -- rather than from a new environment variable.
  const entryOf = (resolved) =>
    (resolved.plugins ?? []).find((entry) => (Array.isArray(entry) ? entry[0] : entry) === 'expo-share-intent');

  const resolved = resolveConfig(EXPO, build({
    [NATIVE_CONFIG_VARIABLES.android]: androidFile,
    [NATIVE_CONFIG_VARIABLES.ios]: iosFile,
  }));
  const options = entryOf(resolved)[1];
  assert.equal(options.iosAppGroupIdentifier, `group.${IOS}`);
  assert.equal(options.iosShareExtensionBundleIdentifier, `${IOS}.share`);
  assert.equal(options.iosActivationRules.NSExtensionActivationSupportsFileWithMaxCount, 1, 'a shared file is accepted');
  assert.equal(options.iosActivationRules.NSExtensionActivationSupportsText, true, 'and so is a selection');
  assert.deepEqual(options.androidIntentFilters, ['text/*']);

  // ... and the app carries the URL scheme the extension reopens it with. The
  // iOS share extension hands a share back by opening `<scheme>://dataUrl=...`,
  // so a build with no `scheme` has an extension that captures a share and
  // cannot return it (the M0 spike set `fugarospike733` for exactly this,
  // `mobile/spike/app.json`). It is the app's own fact and not the
  // environment's, so it is on every resolution -- a build and a dev/lint run
  // alike -- and it is non-reverse-DNS: a reverse-DNS string is the identity
  // `app.json` must not hold (`src/app-config.test.js`).
  for (const [what, env] of [
    ['a build', build({ [NATIVE_CONFIG_VARIABLES.android]: androidFile, [NATIVE_CONFIG_VARIABLES.ios]: iosFile })],
    ['a dev/lint run', {}],
  ]) {
    const scheme = resolveConfig(EXPO, env).scheme;
    assert.equal(scheme, 'fugaro', what);
    assert.equal(typeof scheme, 'string', what);
    assert.equal(/^[a-z][a-z0-9+.-]*$/.test(scheme), true, `${what}: a scheme is lower-case and carries no dot`);
    assert.equal(scheme.includes('.'), false, `${what}: not reverse-DNS, which is the identity app.json must not hold`);
  }
});
