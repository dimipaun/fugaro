// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The dynamic config's tests (mobile plan, Task P4.4; D120, D125; Check 89).
//
// `mobile/app.config.js` holds the app's one store name, `APP_ID`, and two
// variables override it. What is held here:
//
//   * **the committed name is what a build gets** with neither variable set, so
//     `eas-cli` needs nothing exported.
//   * **a typo is refused in every state**, by each store's own rule: the Android
//     package is a Java package name (a letter starts every segment, no hyphen),
//     the iOS identifier is Apple's (no underscore). The Android package can
//     never change once the app exists on Play.
//   * **no value leaks.** The messages describe the shape a value must have and
//     **never repeat the value**, and no environment value other than the two
//     identities reaches the resolved config.
//   * **only a build requires the API key**, so `eas credentials` runs without it.
//
// And one thing this file adds that is **not** an environment value: the
// export-compliance declaration the owner ruled on 2026-10-20
// (`ios.infoPlist.ITSAppUsesNonExemptEncryption: false`, see `app.config.js`
// and `mobile/README.md`). It is a constant, not a third variable -- the same
// answer for every copy of the app -- and `resolveConfig` merges it in **both**
// states, a build and a dev/lint run alike, because it is a fact about the app
// rather than about the environment. So "the static config, unchanged" below
// means `app.json`'s `expo` object plus that one key: the constant `DECLARED`
// is what a resolution is compared with, and it is spelled out rather than
// built by the same merge the file under test does. The key's own tests are in
// `src/app-config.test.js`, beside the rest of the boundary between `app.json`
// and the config the build reads.
//
// Every refusal below is mutation-proven the same way the tree's other guards
// are: the property is stated as a table, the mutation that breaks it is named
// in the test's own comment, and the mutated run fails. The scans carry
// positive controls (a planted value the pattern must flag), so a green run
// means the walk can fail rather than meaning the walk found nothing.

import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { after } from 'node:test';

import appConfig, {
  APP_ID,
  IDENTITY_API_KEY_VARIABLE,
  ID_PATTERNS,
  ID_VARIABLES,
  NATIVE_CONFIG_VARIABLES,
  isBuild,
  isIdentifier,
  resolveConfig,
} from '../app.config.js';

const APP_JSON = JSON.parse(readFileSync(new URL('../app.json', import.meta.url), 'utf8'));
const EXPO = APP_JSON.expo;
const SOURCE = readFileSync(new URL('../app.config.js', import.meta.url), 'utf8');
const GUARD_SOURCE = readFileSync(new URL('../native-config-guard.js', import.meta.url), 'utf8');

/**
 * A real file for each native config variable, in a temp directory: the
 * build-time guard (D260) asks whether the path a build resolved names a file,
 * and only the filesystem can answer that. The paths are synthetic, they are
 * removed after the suite, and neither is the owner's own file -- which is
 * never in a checkout (see `src/app-config.test.js`).
 */
const NATIVE_DIR = mkdtempSync(join(tmpdir(), 'fugaro-app-config-ids-'));
const NATIVE_FILES = {
  [NATIVE_CONFIG_VARIABLES.android]: join(NATIVE_DIR, 'google-services.json'),
  [NATIVE_CONFIG_VARIABLES.ios]: join(NATIVE_DIR, 'GoogleService-Info.plist'),
};
writeFileSync(NATIVE_FILES[NATIVE_CONFIG_VARIABLES.android], '{}\n');
writeFileSync(NATIVE_FILES[NATIVE_CONFIG_VARIABLES.ios], '<plist/>\n');
after(() => rmSync(NATIVE_DIR, { recursive: true, force: true }));

/** A sample override, so that a test can tell it from the committed name. */
const IOS = 'com.example.sample';
const ANDROID = 'com.example.sample';

/**
 * The static config as **a resolution** carries it: `app.json`'s `expo` object
 * plus the one thing `app.config.js` merges into it in every state -- the
 * export-compliance declaration (the owner's ruling of 2026-10-20). Written
 * out field for field rather than by calling the file's own merge, so the
 * expectation is a statement about what the config should carry and not a
 * second copy of the code that produces it. `app.json`'s `ios` section sets no
 * `infoPlist` of its own: the merge has this key to add and no key to keep, and
 * the "a key that is already there survives the merge" case is
 * `src/app-config.test.js`'s (it needs a config that sets one).
 */
const DECLARED = {
  ...EXPO,
  // The Firebase wiring is the second thing a resolution carries in every state
  // (P7.1a, and P5.2.8 for `messaging`): `app.config.js` appends the three
  // `@react-native-firebase` plugins and `expo-build-properties` to the list
  // `app.json` already has, and removes Android's advertising-id permission.
  // Spelled out, like the declaration below it, so this stays a statement about
  // the config rather than a second copy of the code that produces it.
  plugins: [
    ...EXPO.plugins,
    ['expo-build-properties', { ios: { useFrameworks: 'dynamic' } }],
    '@react-native-firebase/app',
    '@react-native-firebase/crashlytics',
    '@react-native-firebase/messaging',
    ['expo-share-intent', {
      iosActivationRules: {
        NSExtensionActivationSupportsText: true,
        NSExtensionActivationSupportsFileWithMaxCount: 1,
        NSExtensionActivationSupportsWebURLWithMaxCount: 1,
      },
      iosShareExtensionName: 'Fugaro Share',
      androidIntentFilters: ['text/*'],
    }],
    ['expo-camera', {
      cameraPermission: 'Fugaro uses the camera to scan a pairing code.',
      microphonePermission: false,
      recordAudioAndroid: false,
    }],
    './with-optional-camera.js',
  ],
  ios: {
    ...EXPO.ios,
    infoPlist: { ITSAppUsesNonExemptEncryption: false },
    associatedDomains: ['applinks:join.fugaro.dev'],
  },
  android: {
    ...EXPO.android,
    blockedPermissions: ['com.google.android.gms.permission.AD_ID', 'android.permission.RECORD_AUDIO'],
    intentFilters: [
      {
        action: 'VIEW',
        autoVerify: true,
        data: [{ scheme: 'https', host: 'join.fugaro.dev', path: '/' }],
        category: ['BROWSABLE', 'DEFAULT'],
      },
    ],
  },
};

/** The identity project's web API key: a synthetic value of the shape a build requires. */
const API_KEY = `AIza${'x'.repeat(35)}`;

/** An environment as EAS's build servers present it to `app.config.js`. Both
 * native config variables name a real file: a build whose resolved config
 * carries no readable one is the stop D260 asks for (`src/native-config-guard.test.js`),
 * and every build fixture here is a build the guard lets through. */
const build = (extra = {}) => ({
  EAS_BUILD: 'true',
  [ID_VARIABLES.ios]: IOS,
  [ID_VARIABLES.android]: ANDROID,
  ...NATIVE_FILES,
  [IDENTITY_API_KEY_VARIABLE]: API_KEY,
  ...extra,
});

/** `resolved` without the two native config paths -- and the two share-extension
 * names X3's plugin entry derives from a bundle identifier -- so a comparison is
 * about what something ELSE added rather than about the files a build carried or
 * the identity-derived names. */
function withoutNativeConfig(resolved) {
  const ios = { ...resolved.ios };
  const android = { ...resolved.android };
  delete ios.googleServicesFile;
  delete android.googleServicesFile;
  const plugins = (resolved.plugins ?? []).map((entry) => {
    if (!Array.isArray(entry) || entry[0] !== 'expo-share-intent') return entry;
    const options = { ...(entry[1] ?? {}) };
    delete options.iosAppGroupIdentifier;
    delete options.iosShareExtensionBundleIdentifier;
    return [entry[0], options];
  });
  return { ...resolved, ios, android, plugins };
}

/** `resolved` without the two identity fields, so what is left can be compared
 * with `DECLARED` (the static config as a resolution carries it: the identities
 * and the two native config paths are the only fields this strips -- the
 * declaration is the other addition, and it is expected, so it stays in). */
function withoutIdentities(resolved) {
  const ios = { ...resolved.ios };
  const android = { ...resolved.android };
  delete ios.bundleIdentifier;
  delete android.package;
  return { ...resolved, ios, android };
}

/** The message a call refuses with, asserting that it refuses at all
 * (`assert.throws` returns nothing, so the error is captured here). */
function refusal(fn) {
  let thrown;
  assert.throws(fn, (error) => {
    thrown = error;
    return true;
  });
  return thrown.message;
}

/** The file's code, without its comments (this file's own header names the
 * variables, and a mention in prose is not a read). */
const code = (text) => text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1');

/** The environment-variable names a source file writes as string literals. */
function namedIn(source) {
  return [...code(source).matchAll(/['"]([A-Z][A-Z0-9_]{2,})['"]/g)].map((match) => match[1]).sort();
}

test('the two variables are the ones this task named, and a rename is deliberate', () => {
  assert.deepEqual({ ...ID_VARIABLES }, {
    ios: 'FUGARO_IOS_BUNDLE_ID',
    android: 'FUGARO_ANDROID_PACKAGE',
  });
});

test('each pattern accepts and refuses its own store’s shapes, and not the other’s', () => {
  // Every shape neither store accepts: one segment, an empty segment, a space,
  // a newline an env var picked up on the way in, a stray path character, a
  // port. Mutation: drop the `+` quantifier or the segment class and
  // 'com.example' starts passing.
  const refusedByBoth = [
    'comexample', // one segment: not a reverse-DNS name
    'com..example', // an empty segment
    '.com.example',
    'com.example.',
    'com example.sample', // a space
    'com.example.sample\n', // a newline an env var picked up on the way in
    'com/example.sample',
    '',
    'com.example.sample:443',
  ];
  for (const bad of refusedByBoth) {
    assert.equal(isIdentifier(bad, 'ios'), false, JSON.stringify(bad));
    assert.equal(isIdentifier(bad, 'android'), false, JSON.stringify(bad));
  }

  // Neither store requires lower case: an identifier in either case is a valid
  // one, and refusing it here would be this file inventing a rule neither
  // store has. Mutation: put the lower-case-only class back and every line
  // here goes red.
  for (const good of ['Com.Example.Sample', 'COM.EXAMPLE.SAMPLE', 'com.Example.sample']) {
    assert.equal(isIdentifier(good, 'ios'), true, good);
    assert.equal(isIdentifier(good, 'android'), true, good);
  }

  // iOS: Apple allows letters, digits, hyphens and periods, and **no
  // underscore**; a segment may start with a digit.
  for (const good of [IOS, 'a.b', 'x1.y2', 'com.example-sample.io', 'com.1sample']) {
    assert.equal(isIdentifier(good, 'ios'), true, good);
  }
  for (const bad of ['com.example_sample.io', 'com._sample.io']) {
    assert.equal(isIdentifier(bad, 'ios'), false, `${JSON.stringify(bad)}: Apple allows no underscore`);
  }

  // Android: the package is an application id -- a letter starts every
  // segment, an underscore is a Java identifier character, and a hyphen is
  // not. A digit-starting segment is what Play refuses, and this package can
  // never be changed once the app exists on Play, so it is refused here.
  for (const good of [ANDROID, 'a.b', 'x1.y2', 'com.example_sample.io']) {
    assert.equal(isIdentifier(good, 'android'), true, good);
  }
  for (const bad of [
    'com.1sample', // Play refuses a digit-starting segment ...
    '1com.example', // ... in the first segment as well as the last
    'com._sample.io', // a segment has to start with a letter
    'com.example-sample.io', // a hyphen is not a Java identifier character
  ]) {
    assert.equal(isIdentifier(bad, 'android'), false, JSON.stringify(bad));
  }

  // The two fences are different rules, not one rule with an exception: each
  // value below is the other platform's shape.
  assert.equal(ID_PATTERNS.android.source !== ID_PATTERNS.ios.source, true);
  assert.equal(isIdentifier('com.example-sample.io', 'android'), false);
  assert.equal(isIdentifier('com.example_sample.io', 'ios'), false);
  assert.equal(isIdentifier(IOS, 'windows'), false, 'an unknown platform is not an identity');
  assert.equal(isIdentifier(7, 'ios'), false, 'a non-string is not an identity');
});

test('a platform name inherited from Object.prototype is not an identity', () => {
  // These are not keys of ID_PATTERNS, but they ARE properties of every object
  // through `Object.prototype`: a lookup that only asked `pattern !== undefined`
  // read `Object`'s own constructor (or function) off the prototype and called
  // `.test` on it, so `isIdentifier('a.b', 'constructor')` threw a TypeError out
  // of a predicate whose whole job is to answer yes or no. Mutation: put the
  // prototype-chain lookup back and every line below throws instead of passing.
  for (const platform of ['constructor', 'toString', '__proto__', 'hasOwnProperty', 'valueOf']) {
    assert.equal(Object.hasOwn(ID_PATTERNS, platform), false, `${platform} is not a pattern this file has`);
    assert.equal(isIdentifier('com.example.sample', platform), false, platform);
    assert.equal(isIdentifier(undefined, platform), false, platform);
  }
  // ... and the two platforms it does have still answer.
  assert.equal(isIdentifier(IOS, 'ios'), true);
  assert.equal(isIdentifier(ANDROID, 'android'), true);
});

test('an EAS build, or the explicit local switch, is a build', () => {
  assert.equal(isBuild({ EAS_BUILD: 'true' }), true);
  assert.equal(isBuild({ EAS_BUILD: '' }), false, 'an empty EAS_BUILD is not a build');
  assert.equal(isBuild({ FUGARO_REQUIRE_IDS: '1' }), true);
  assert.equal(isBuild({ FUGARO_REQUIRE_IDS: '0' }), false);
  assert.equal(isBuild({ FUGARO_REQUIRE_IDS: 'true' }), false, 'the switch is `1`, exactly');
  assert.equal(isBuild({}), false);
});

for (const [platform, variable] of Object.entries(ID_VARIABLES)) {
  test(`a build refuses a malformed ${variable}, and the message never repeats the value`, () => {
    // Each of these is a value somebody could paste: a display name, a
    // one-segment name, a name in the *other* store's shape, and a
    // secret-looking string. Mutation: echo the value into the message and the
    // last assertion goes red -- which is the point, because a build log is the
    // last place a mistyped variable should print.
    // The value the OTHER store accepts and this one does not: an underscore
    // for iOS, a hyphen for Android.
    const otherShape = platform === 'ios' ? 'com.example_sample.io' : 'com.example-sample.io';
    for (const bad of ['Fugaro', 'devfugaro', 'not a package name', otherShape, 'sk-notAKeyButItLooksLikeOne123456']) {
      const env = build({ [variable]: bad });
      const message = refusal(() => resolveConfig(EXPO, env));
      assert.match(message, new RegExp(variable), 'the message names the variable');
      assert.match(message, /reverse-DNS/, 'and the shape the value must have');
      assert.equal(message.includes(bad), false, `the message repeats ${JSON.stringify(bad)}`);
      assert.match(message, /eas env:set/, 'and names the command that fixes it');
    }
    // The shape sentence is this platform's rule, not the shared half of it:
    // an owner told "no hyphen" while fixing an iOS identifier is looking for
    // a rule their store does not have. Mutation: one SHAPE for both and one
    // of these two lines goes red.
    const wrongRule = platform === 'ios' ? /no hyphen/ : /no underscore/;
    assert.equal(wrongRule.test(refusal(() => resolveConfig(EXPO, build({ [variable]: 'Fugaro' })))), false);
  });
}

test('a build with both variables resolves them onto the static config, and changes nothing else', () => {
  const resolved = resolveConfig(EXPO, build());
  assert.equal(resolved.ios.bundleIdentifier, IOS);
  assert.equal(resolved.android.package, ANDROID);
  // The identities and the two native config paths are the only fields ADDED
  // here: every other field of the static config survives untouched
  // (`supportsTablet`, `edgeToEdgeEnabled`, the name, the slug and the version
  // included), and what a resolution carries besides them is the
  // export-compliance declaration `DECLARED` names.
  assert.deepEqual(withoutIdentities(withoutNativeConfig(resolved)), DECLARED);
  // ... and the static object itself is not mutated by resolving it.
  assert.equal('bundleIdentifier' in EXPO.ios, false);
  assert.equal('package' in EXPO.android, false);
});

test('with neither variable set, every state resolves the committed name for both stores', () => {
  assert.equal(APP_ID, 'dev.fugaro.app', 'the name the app has on both stores: Play never lets it change');
  for (const env of [{}, { FUGARO_REQUIRE_IDS: '0' }, { EAS_BUILD: '' }, build({ [ID_VARIABLES.ios]: '', [ID_VARIABLES.android]: undefined })]) {
    const resolved = resolveConfig(EXPO, env);
    assert.equal(resolved.ios.bundleIdentifier, APP_ID);
    assert.equal(resolved.android.package, APP_ID);
    assert.deepEqual(withoutIdentities(withoutNativeConfig(resolved)), DECLARED);
  }
  // One that got into `app.json` by hand does not win over it.
  const planted = { ...EXPO, ios: { ...EXPO.ios, bundleIdentifier: 'com.example.app' }, android: { ...EXPO.android, package: 'com.example.app' } };
  assert.equal(resolveConfig(planted, {}).ios.bundleIdentifier, APP_ID);
  assert.equal(resolveConfig(planted, {}).android.package, APP_ID);
  assert.equal(planted.ios.bundleIdentifier, 'com.example.app', 'the static object is not mutated');
});

test('a local eas-cli run uses a variable that is set, and a typo is still refused', () => {
  // The state `eas-cli` resolves the file in: `EAS_BUILD` is set by the build
  // worker, not by the CLI. Mutation: skip validation when no switch is set and
  // the refusal below throws nothing.
  const onlyIos = resolveConfig(EXPO, { [ID_VARIABLES.ios]: IOS });
  assert.equal(onlyIos.ios.bundleIdentifier, IOS);
  assert.equal(onlyIos.android.package, APP_ID, 'one variable does not drag the other one in');
  assert.match(refusal(() => resolveConfig(EXPO, { [ID_VARIABLES.ios]: 'com.example_sample.io' })), /FUGARO_IOS_BUNDLE_ID/);
});

test('no environment value but the two identities reaches the config', () => {
  // Mutation: spread `env` into `extra` (or read a second variable) and this
  // goes red. The secret-shaped names below are values, not credentials: they
  // exist to prove that a variable this file does not know is a variable it
  // does not carry.
  const polluted = build({
    FIREBASE_TOKEN: 'not-a-real-token',
    FUGARO_SETTINGS_KEY: 'not-a-real-key',
    [ID_VARIABLES.ios + '_EXTRA']: 'com.example.extra',
    NODE_ENV: 'production',
  });
  assert.deepEqual(resolveConfig(EXPO, polluted), resolveConfig(EXPO, build()));
});

test('the config resolution names exactly the variables it reads, as literals', () => {
  // The positive control: a planted third variable is flagged, so the walk
  // below is known to be able to fail.
  assert.deepEqual(namedIn("const v = process.env['FIREBASE_TOKEN'];\n"), ['FIREBASE_TOKEN']);
  // ... and the two files the resolution reads the environment through --
  // `app.config.js` and the guard module it imports -- together name the two
  // identities, the **two native config file** variables (P7.1a: the path of
  // `google-services.json` and of `GoogleService-Info.plist` on a build
  // worker), the identity project's public API key (S1), and the platform EAS is
  // building for (P7.1b's guard), and nothing
  // else. A variable read in *either* file is a build dependency, so leaving
  // the guard outside the walk would make its read invisible to the pin whose
  // whole purpose is to make each one deliberate. Mutation: add a
  // `process.env['FIREBASE_TOKEN']` read to `native-config-guard.js` and this
  // goes red naming it.
  // The invitation link's Android intent words have a variable's shape and are
  // the only literals here that are not one.
  const intentWords = ['VIEW', 'BROWSABLE', 'DEFAULT'];
  const named = [...namedIn(SOURCE), ...namedIn(GUARD_SOURCE)];
  assert.deepEqual(named.filter((name) => !intentWords.includes(name)).sort(), [
    'EAS_BUILD_PLATFORM',
    'EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY',
    'FUGARO_ANDROID_PACKAGE',
    'FUGARO_IOS_BUNDLE_ID',
    'GOOGLE_SERVICES_JSON',
    'GOOGLE_SERVICE_INFO_PLIST',
  ]);
  // The two switches are read off `env` by name and are not values of their
  // own; the point above still reads them out of the source, so the property
  // is "the only names written as literals are the identities".
  assert.match(code(SOURCE), /isBuild/);
});

test('a build requires the identity project’s API key, and no message or config carries it', () => {
  for (const unset of [undefined, '']) {
    const message = refusal(() => resolveConfig(EXPO, build({ [IDENTITY_API_KEY_VARIABLE]: unset })));
    assert.match(message, /EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY is not set/);
    assert.match(message, /eas env:set/);
  }
  // A malformed one is refused outside a build too: the bundle would carry it.
  for (const bad of ['not-a-key', `${API_KEY}x`, `${API_KEY}\n`]) {
    for (const env of [build({ [IDENTITY_API_KEY_VARIABLE]: bad }), { [IDENTITY_API_KEY_VARIABLE]: bad }]) {
      const message = refusal(() => resolveConfig(EXPO, env));
      assert.match(message, /is not a Firebase web API key/);
      assert.equal(message.includes(bad), false);
    }
  }
  assert.equal(JSON.stringify(resolveConfig(EXPO, build())).includes(API_KEY), false);
  assert.deepEqual(resolveConfig(EXPO, { [IDENTITY_API_KEY_VARIABLE]: API_KEY }), resolveConfig(EXPO, {}));
});

test('the switches add the requirement, and only the requirement', () => {
  // The same variables, the switch apart, resolve to the same config, which is
  // what the local eas-cli phase depends on.
  const asked = resolveConfig(EXPO, { EAS_BUILD: 'true', ...build() });
  const local = resolveConfig(EXPO, {
    [ID_VARIABLES.ios]: IOS,
    [ID_VARIABLES.android]: ANDROID,
    ...NATIVE_FILES,
  });
  assert.deepEqual(asked, local);
  assert.doesNotThrow(() => resolveConfig(EXPO, {}), 'no switch, no variables: nothing is required');
  assert.match(refusal(() => resolveConfig(EXPO, { EAS_BUILD: 'true' })), /GOOGLE_SERVICE/, 'a build stops on what it still lacks');
});

test("Expo's entry reads process.env, and refuses a call with no static config", () => {
  const saved = {};
  const keys = [
    'EAS_BUILD',
    'FUGARO_REQUIRE_IDS',
    ID_VARIABLES.ios,
    ID_VARIABLES.android,
    NATIVE_CONFIG_VARIABLES.ios,
    NATIVE_CONFIG_VARIABLES.android,
    IDENTITY_API_KEY_VARIABLE,
  ];
  for (const key of keys) saved[key] = Object.prototype.hasOwnProperty.call(process.env, key) ? process.env[key] : undefined;
  try {
    for (const key of keys) delete process.env[key];
    // Local mode: the entry resolves over the real `process.env`. Mutation: `appConfig` passing a
    // frozen empty env, or ignoring `process.env`, and the build-mode assertion
    // below cannot go green.
    assert.equal(appConfig({ config: EXPO }).ios.bundleIdentifier, APP_ID);
    process.env.EAS_BUILD = 'true';
    process.env[ID_VARIABLES.ios] = IOS;
    process.env[ID_VARIABLES.android] = ANDROID;
    // ... and the two native config paths name real files, because a build
    // whose resolved config carries none is the stop D260 asks for.
    process.env[NATIVE_CONFIG_VARIABLES.ios] = NATIVE_FILES[NATIVE_CONFIG_VARIABLES.ios];
    process.env[NATIVE_CONFIG_VARIABLES.android] = NATIVE_FILES[NATIVE_CONFIG_VARIABLES.android];
    process.env[IDENTITY_API_KEY_VARIABLE] = API_KEY;
    assert.equal(appConfig({ config: EXPO }).ios.bundleIdentifier, IOS);
    assert.equal(appConfig({ config: EXPO }).android.package, ANDROID);
  } finally {
    for (const key of keys) {
      if (saved[key] === undefined) delete process.env[key];
      else process.env[key] = saved[key];
    }
  }
  // A caller that is not Expo gets a message about the config, not a config
  // built from an empty base: a nameless build is a bug nobody can read.
  for (const bad of [undefined, null, 'expo', []]) {
    const message = refusal(() => resolveConfig(bad, build()));
    assert.match(message, /static config/);
  }
  // ... and the entry reads `context?.config`, so a loader that calls it with
  // `null` gets that same sentence rather than a `TypeError` from
  // destructuring, which is what a build log would show without saying what is
  // wrong.
  for (const context of [undefined, null, {}, { config: null }]) {
    assert.match(refusal(() => appConfig(context)), /static config/);
  }
});
