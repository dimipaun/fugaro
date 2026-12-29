// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The app config's tests (mobile plan, Task P3.1; D111, D114, D125).
//
// `app.json` is the one file in the app that is read by a build machine rather
// than by the app, and it is the one file a reviewer is least likely to read
// twice. Two things must be true of it, and neither is checkable by looking:
//
//   * **no credential is in it.** Not a token, not a key, not a service
//     account, not a credential-shaped value under any name. The check is the
//     same `secretShaped` list `settings.js` refuses with, so the config file
//     and the settings file cannot disagree about what a credential looks
//     like -- one list, in one place, asked about both.
//   * **no installation is in it.** D114's account is typed by the owner into
//     the app; an app that shipped with a Firebase project baked into its
//     config would not be "the list is owner-maintained, not discovered" -- it
//     would be an installation every build of the app has, including one
//     somebody else builds. The check is that no field of the tuple appears.
//     The app's store name is not in it either: it is `APP_ID` in
//     `app.config.js`, once for both stores.
//
// The property the checks are walked with is tested against a planted secret
// first, so a green run means the walk can fail.
//
// `app.config.js` adds that name to it, and nothing a build could not publish.
// `src/app-config.ids.test.js` owns its refusals, and
// `src/eas-config.test.js` owns the profiles the build is made from. What
// `app.json` must **point at** -- the two icons and the splash, the fields a
// build resolves and no test here reads -- is `src/app-config.icons.test.js`'s.

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { after } from 'node:test';

import { secretShaped } from './accounts/index.js';
import { APP_ID, IDENTITY_API_KEY_VARIABLE, ID_VARIABLES, INVITE_HOST, NATIVE_CONFIG_VARIABLES, resolveConfig } from '../app.config.js';

const HERE = import.meta.dirname;
const APP_JSON = join(HERE, '..', 'app.json');
const RAW = readFileSync(APP_JSON, 'utf8');
const CONFIG = JSON.parse(RAW);
const MANIFEST = JSON.parse(readFileSync(join(HERE, '..', 'package.json'), 'utf8'));

/**
 * A real file for each native config variable, in a temp directory: the
 * build-time guard (D260) asks whether the path a build resolved names a file,
 * and only the filesystem can answer that. The paths are synthetic and are
 * removed after the suite; both are overrides of the committed files.
 */
const NATIVE_DIR = mkdtempSync(join(tmpdir(), 'fugaro-app-config-'));
const NATIVE_FILES = {
  [NATIVE_CONFIG_VARIABLES.android]: join(NATIVE_DIR, 'google-services.json'),
  [NATIVE_CONFIG_VARIABLES.ios]: join(NATIVE_DIR, 'GoogleService-Info.plist'),
};
writeFileSync(NATIVE_FILES[NATIVE_CONFIG_VARIABLES.android], '{}\n');
writeFileSync(NATIVE_FILES[NATIVE_CONFIG_VARIABLES.ios], '<plist/>\n');
after(() => rmSync(NATIVE_DIR, { recursive: true, force: true }));

/** The identity project's API key a build requires, synthetic. */
const API_KEY = { [IDENTITY_API_KEY_VARIABLE]: `AIza${'x'.repeat(35)}` };

/** `resolved` without the two native config paths -- and the two share-extension
 * names derived from a bundle identifier -- so a comparison is about what
 * something else added, not about the files a build carried (D260) or the
 * identity-derived names X3's plugin entry carries. */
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

const INVITE_INTENT_FILTER = {
  action: 'VIEW',
  autoVerify: true,
  data: [{ scheme: 'https', host: 'join.fugaro.dev', path: '/' }],
  category: ['BROWSABLE', 'DEFAULT'],
};

/**
 * The static config as **a resolution** carries it: `app.json`'s `expo` object
 * plus the export-compliance declaration `app.config.js` merges into
 * `ios.infoPlist` (the owner's ruling of 2026-10-20, below). Written out field
 * for field rather than by calling the file's own merge, so this is a statement
 * about what a resolved config should carry and not a second copy of the code
 * that produces it. The store name is the only thing a resolution adds that is
 * not here.
 */
const DECLARED = Object.freeze(withoutNativeConfig({
  ...CONFIG.expo,
  // The Firebase wiring every resolution carries (P7.1a): the plugin entries
  // `app.config.js` appends to the two `app.json` already lists, and Android's
  // advertising-id permission removal. The entries are spelled out here rather
  // than taken from the file, for the reason above.
  plugins: [
    ...CONFIG.expo.plugins,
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
    ...CONFIG.expo.ios,
    infoPlist: { ITSAppUsesNonExemptEncryption: false },
    associatedDomains: ['applinks:join.fugaro.dev'],
  },
  android: {
    ...CONFIG.expo.android,
    blockedPermissions: ['com.google.android.gms.permission.AD_ID', 'android.permission.RECORD_AUDIO'],
    intentFilters: [INVITE_INTENT_FILTER],
  },
}));

/** Every string in a JSON value, with the path it was found at. */
function stringsIn(value, path = '$') {
  if (typeof value === 'string') return [[path, value]];
  if (Array.isArray(value)) return value.flatMap((item, i) => stringsIn(item, `${path}[${i}]`));
  if (value !== null && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, nested]) => stringsIn(nested, `${path}.${key}`));
  }
  return [];
}

/** Every key path in a JSON value. */
function keyPaths(value, path = '$') {
  if (Array.isArray(value)) return value.flatMap((item, i) => keyPaths(item, `${path}[${i}]`));
  if (value !== null && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, nested]) => [
      `${path}.${key}`,
      ...keyPaths(nested, `${path}.${key}`),
    ]);
  }
  return [];
}

/** The keys a credential might hide UNDER, whatever its value looks like. */
const CREDENTIAL_NAMES = /(token|secret|password|credential|privatekey|apikey|serviceaccount)/i;

test('the walk finds a planted credential, so the rest of this file can fail', () => {
  // The positive control. Without it, "no secret-shaped value in app.json"
  // would be an assertion that a broken walk also satisfies.
  const planted = {
    expo: { extra: { firebase: { apiKey: `AI${'za'}${'y'.repeat(35)}` } } },
    ios: { bundleIdentifier: 'com.example.app' },
  };
  const found = stringsIn(planted).filter(([, value]) => secretShaped(value) !== null);
  assert.deepEqual(found.map(([path, value]) => [path, secretShaped(value)]), [
    ['$.expo.extra.firebase.apiKey', 'google-api-key'],
  ]);
});

test('no credential-shaped value, and no credential-shaped name, in app.json', () => {
  for (const [path, value] of stringsIn(CONFIG)) {
    assert.equal(secretShaped(value), null, `${path} is ${secretShaped(value)}`);
    // A value that looks like nothing but sits under `apiKey` is still a
    // credential by intent; the name list is the second half of the fence.
    assert.equal(CREDENTIAL_NAMES.test(path), false, path);
  }
  assert.equal(RAW.includes('fugaro.account.'), false, 'the secure store\'s namespace is not config');
  assert.equal(RAW.includes('fugaro.settings.'), false, 'the settings namespace is not config either');
});

test('the config ships with no installation in it', () => {
  // D114: the account is typed by the owner in the app. A project id, an
  // operator uid or a Fugaro project name in the build config would be an
  // installation baked into every copy of the app.
  // Against the KEYS, not the raw text: `android` contains `id`, and a
  // substring search over the JSON would fail on the word for the platform.
  const keys = keyPaths(CONFIG);
  for (const field of ['id', 'firebaseProjectId', 'authUid', 'fugaroProject']) {
    assert.equal(keys.some((key) => key.split('.').at(-1) === field), false, field);
  }
  // ... and the store name has one home, `APP_ID` in `app.config.js`.
  assert.equal('bundleIdentifier' in (CONFIG.expo.ios ?? {}), false);
  assert.equal('package' in (CONFIG.expo.android ?? {}), false);
  assert.equal(RAW.includes('com.'), false, 'no reverse-DNS identity is committed here');
});

/** An account's email address, Apple's ten-character ids (a team's, an API key's), and a path to a key. */
const ACCOUNT_SHAPES = [/\S+@\S+\.\S+/, /^[A-Z0-9]{10}$/, /\.(p8|p12|pem|cer|keystore|jks|mobileprovision)$/i];

test('the committed store name is the only identity a resolution adds', () => {
  const findings = (config) => stringsIn(config)
    .filter(([path, value]) => secretShaped(value) !== null || CREDENTIAL_NAMES.test(path) || ACCOUNT_SHAPES.some((shape) => shape.test(value)))
    .map(([path]) => path);
  assert.deepEqual(
    findings({ ios: { appleTeamId: 'AB12XYZ34S', key: './asc-api-key.p8' }, owner: 'owner@example.com', extra: { apiKey: 'x' }, id: APP_ID }),
    ['$.ios.appleTeamId', '$.ios.key', '$.owner', '$.extra.apiKey'],
  );
  const resolved = resolveConfig(CONFIG.expo, {});
  assert.deepEqual(findings(resolved), []);
  assert.deepEqual([resolved.ios.bundleIdentifier, resolved.android.package], ['dev.fugaro.app', 'dev.fugaro.app']);
});

test('the config is a config, and the entry it needs exists', () => {
  assert.equal(typeof CONFIG.expo, 'object');
  assert.equal(CONFIG.expo.name, 'Fugaro');
  assert.equal(CONFIG.expo.slug, 'fugaro');
  assert.equal(CONFIG.expo.version, MANIFEST.version, 'the config and the manifest agree on the version');
  // Expo resolves the app's entry through the manifest's `main`, so the two
  // files have to agree: a config pointing at a file that is not there is an
  // app that fails to start on a device, which no test here could see.
  assert.equal(MANIFEST.main, 'index.js');
  assert.equal(existsSync(join(HERE, '..', MANIFEST.main)), true, 'the entry exists');
  assert.equal(existsSync(join(HERE, 'app', 'root.js')), true, 'the root the entry imports exists');
});

// --- what app.config.js adds (P4.4, D120, D125) ------------------------------
//
// **The export-compliance answer (added 2026-10-20).** `eas build` printed that
// it cannot write `ITSAppUsesNonExemptEncryption` into a **dynamic** config --
// `app.config.js` is a function, so there is no object in it for the CLI to
// edit -- and asked for it by hand. The owner ruled on 2026-10-20 ("write it,
// it's OK"): the app uses only standard/exempt encryption, so the answer is
// declared in the config a build reads, and the store submission no longer
// stops on the question. The test below is that declaration's, and it is here
// rather than in `app-config.ids.test.js` because it is the other half of this
// file's boundary: what `app.json` must NOT carry (an identity, a credential,
// an installation) and what the config a build reads must.

test('the identities are resolved through app.config.js, in both modes', () => {
  // A build: `EAS_BUILD` is what EAS's build servers set. The sample is an
  // override, so that it can be told from the committed name.
  const SAMPLE = 'com.example.sample';
  const resolved = resolveConfig(CONFIG.expo, {
    EAS_BUILD: 'true',
    [ID_VARIABLES.ios]: SAMPLE,
    [ID_VARIABLES.android]: SAMPLE,
    ...NATIVE_FILES, ...API_KEY,
  });
  assert.equal(resolved.ios.bundleIdentifier, SAMPLE);
  assert.equal(resolved.android.package, SAMPLE);
  // ... and they are the only difference the IDENTITIES make to the committed
  // file: strip them, and the two native config paths the build carried (D260;
  // the test below is the one about those), and what is left is the static
  // config plus the declaration every resolution carries (`DECLARED`, and the
  // test below owns it), field for field.
  assert.deepEqual(withoutNativeConfig(resolved), {
    ...DECLARED,
    ios: { ...DECLARED.ios, bundleIdentifier: SAMPLE },
    android: { ...DECLARED.android, package: SAMPLE },
  });

  // A dev/lint run (a developer's `expo start`, and this suite): the committed
  // name, and nothing else the environment could give.
  assert.deepEqual(withoutNativeConfig(resolveConfig(CONFIG.expo, {})), {
    ...DECLARED,
    ios: { ...DECLARED.ios, bundleIdentifier: APP_ID },
    android: { ...DECLARED.android, package: APP_ID },
  });
  assert.equal('bundleIdentifier' in CONFIG.expo.ios, false, 'and the static file never grew one');
  assert.equal('package' in CONFIG.expo.android, false);
  // ... and a value that is set is used without a switch, which is how
  // `eas-cli` resolves the file locally.
  assert.deepEqual(
    withoutNativeConfig(
      resolveConfig(CONFIG.expo, { [ID_VARIABLES.ios]: SAMPLE, [ID_VARIABLES.android]: SAMPLE }),
    ),
    withoutNativeConfig(resolved),
  );
});

// --- the export-compliance answer the owner ruled on (2026-10-20) -----------

test('a resolved config declares that the app uses only exempt encryption', () => {
  // The plist key Apple asks about, and the answer the owner gave: `false` --
  // the app uses only standard/exempt encryption -- so a store submission does
  // not stop on the question. It is the **app's** answer and not the
  // environment's, so it is in **every** resolution: a build, and the dev/lint
  // run `eas-cli` makes locally before it uploads one.
  const SAMPLE = 'com.example.sample';
  for (const [what, env] of [
    ['a build', { EAS_BUILD: 'true', [ID_VARIABLES.ios]: SAMPLE, [ID_VARIABLES.android]: SAMPLE, ...NATIVE_FILES, ...API_KEY }],
    ['a dev/lint run', {}],
  ]) {
    const { infoPlist } = resolveConfig(CONFIG.expo, env).ios;
    // The value is the **boolean** `false`, not the string `'false'`: a plist
    // value is typed, Apple reads a boolean, and a string is a different value
    // -- and a different answer. Mutation: write `'false'` in
    // `app.config.js`'s `EXPORT_COMPLIANCE` and the `typeof` line goes red.
    assert.equal(infoPlist.ITSAppUsesNonExemptEncryption, false, what);
    assert.equal(typeof infoPlist.ITSAppUsesNonExemptEncryption, 'boolean', what);
    // ... and it is the only key this file merges in, spelled as Apple spells
    // it. Mutation: delete the declaration from `app.config.js` and the first
    // assertion finds `undefined`; rename the key and the two assertions above
    // find `undefined` too, and this line is the one that says which key was
    // expected.
    assert.deepEqual(Object.keys(infoPlist), ['ITSAppUsesNonExemptEncryption'], what);
  }
  // The declaration is **merged** into `ios.infoPlist` and does not replace it:
  // `infoPlist` is a shared object -- the base config sets keys in it, and an
  // Expo config plugin writes its own into it at prebuild time -- so a key that
  // is already there survives. Mutation: assign `infoPlist` instead of spreading
  // it in `app.config.js`'s `declaring` and the first key below is gone.
  const base = {
    ...CONFIG.expo,
    ios: { ...CONFIG.expo.ios, infoPlist: { UIStatusBarHidden: false } },
  };
  assert.deepEqual(resolveConfig(base, {}).ios.infoPlist, {
    UIStatusBarHidden: false,
    ITSAppUsesNonExemptEncryption: false,
  });
  // ... and resolving does not write it back into the object it was handed: the
  // declaration lives on the resolution, so the fixture here keeps the one key
  // it came with. Mutation: mutate `section.infoPlist` in place instead of
  // returning a new object and this goes red.
  assert.deepEqual(Object.keys(base.ios.infoPlist), ['UIStatusBarHidden']);
  // ... and the declaration is not in `app.json`, which is the file a reviewer
  // reads and the file a build reads only through `app.config.js`: one site,
  // and it is the dynamic config. Mutation: add the key to `app.json` as well
  // (the other place `eas build` offered) and this goes red.
  assert.equal(
    RAW.includes('ITSAppUsesNonExemptEncryption'),
    false,
    'the declaration lives in app.config.js, not in the static config',
  );
});

// --- the Firebase config plugin, and the two native files (P7.1a) ------------
//
//   * **the two files are the app's own.** `mobile/google-services.json` and
//     `mobile/GoogleService-Info.plist` are committed, and name Fugaro's project
//     and app (the owner's ruling of 2026-12-29). They are public: every copy of
//     the app carries them. What must still never be committed is a service
//     account, a private key, or a config of another project.
//   * **the resolved config wires the plugin**, in both modes, once each.

/** Fugaro's Firebase project, and its two registered apps. */
const FIREBASE_PROJECT = 'fugaro-prod';
const FIREBASE_APPS = Object.freeze({
  android: '1:764432650196:android:926c05bdd09e1fbf09d041',
  ios: '1:764432650196:ios:9a66aca228a1cc6d09d041',
});

/** One string of a property list. */
function plistString(text, key) {
  return text.match(new RegExp(`<key>${key}</key>\\s*<string>([^<]*)</string>`))?.[1];
}

/** The app a native config file configures: its project, its registration and its store name. */
function configured(platform, text) {
  if (platform === 'ios') return [plistString(text, 'PROJECT_ID'), plistString(text, 'GOOGLE_APP_ID'), plistString(text, 'BUNDLE_ID')];
  const { project_info: project, client } = JSON.parse(text);
  assert.equal(client?.length, 1, 'one app');
  return [project.project_id, client[0].client_info.mobilesdk_app_id, client[0].client_info.android_client_info.package_name];
}

/** A Google API key anywhere in a text. */
const KEY_IN_TEXT = /AIza[0-9A-Za-z_-]{35}/g;

/** What no file here may hold: a private key, or a service account's. */
const PRIVATE_MATERIAL = /-----BEGIN [A-Z ]*PRIVATE KEY-----|"private_key(_id)?"\s*:|"type"\s*:\s*"service_account"/;

/** The three packages, in the order the config registers them. The Analytics
 * entry that sat second here left the app with its package (T3.1, D731), so
 * this list is also what says the package is not merely unimported. */
const FIREBASE_PACKAGES = Object.freeze([
  '@react-native-firebase/app',
  '@react-native-firebase/crashlytics',
  '@react-native-firebase/messaging',
]);

/** The plugin's name, whether the entry is a bare string or a `[name, options]` pair. */
function pluginName(entry) {
  return Array.isArray(entry) ? entry[0] : entry;
}

/** The repository root, asked of git rather than walked up to. */
function repositoryRoot() {
  return execFileSync('git', ['rev-parse', '--show-toplevel'], { encoding: 'utf8' }).trim();
}

test('the two committed Firebase config files are Fugaro’s own, and app.json names them', () => {
  for (const platform of ['android', 'ios']) {
    const text = readFileSync(join(HERE, '..', CONFIG.expo[platform].googleServicesFile), 'utf8');
    assert.deepEqual(configured(platform, text), [FIREBASE_PROJECT, FIREBASE_APPS[platform], APP_ID]);
    // The control: another project's file is told apart.
    assert.notEqual(configured(platform, text.replaceAll(FIREBASE_PROJECT, 'another-project'))[0], FIREBASE_PROJECT);
  }
});

test('three public Google keys are committed, each in its one file, and no private material is', () => {
  assert.equal(PRIVATE_MATERIAL.test('{ "type": "service_account" }'), true, 'the control');
  assert.equal(PRIVATE_MATERIAL.test(`-----BEGIN ${'PRIVATE'} KEY-----`), true, 'the control');
  const root = repositoryRoot();
  const tracked = execFileSync('git', ['ls-files', '-z', '--', 'mobile', 'join', 'shared'], { cwd: root, encoding: 'utf8' }).split('\0').filter(Boolean);
  const read = (path) => (existsSync(join(root, path)) ? readFileSync(join(root, path), 'latin1') : '');
  const keys = tracked.flatMap((path) => (read(path).match(KEY_IN_TEXT) ?? []).map(() => path));
  assert.deepEqual(keys.sort(), ['mobile/GoogleService-Info.plist', 'mobile/google-services.json', 'mobile/src/identity/config.js']);
  assert.deepEqual(tracked.filter((path) => !path.endsWith('.test.js') && PRIVATE_MATERIAL.test(read(path))), []);
  assert.deepEqual(tracked.filter((path) => /\.(p8|p12|pem|key|keystore|jks|mobileprovision)$/i.test(path)), []);
});

test('a resolved config registers the three @react-native-firebase plugins', () => {
  const SAMPLE = 'com.example.sample';
  const staticPlugins = (CONFIG.expo.plugins ?? []).map(pluginName);
  for (const [what, env] of [
    ['a build', { EAS_BUILD: 'true', [ID_VARIABLES.ios]: SAMPLE, [ID_VARIABLES.android]: SAMPLE, ...NATIVE_FILES, ...API_KEY }],
    ['a dev/lint run', {}],
  ]) {
    const { plugins } = resolveConfig(CONFIG.expo, env);
    const names = plugins.map(pluginName);
    for (const pkg of FIREBASE_PACKAGES) {
      assert.equal(names.includes(pkg), true, `${what} does not register ${pkg}`);
    }
    // ... once each: `withPlugins` runs a plugin twice for two entries, and the
    // second run is a second application of the same prebuild edit.
    assert.equal(new Set(names).size, names.length, `${what} registers a plugin twice`);
    // ... and the plugins `app.json` already lists are still there: this file
    // appends, and an append that replaced the list would drop the app's own
    // secure-store and splash configuration.
    for (const name of staticPlugins) {
      assert.equal(names.includes(name), true, `${what} dropped the ${name} plugin app.json lists`);
    }
  }
});

test('only the invitation host opens the app, and it is the one the links are written with', () => {
  const contract = readFileSync(new URL('../../internal/mobilesession/contract.go', import.meta.url), 'utf8');
  assert.equal(contract.includes(`const InviteLinkBase = "https://${INVITE_HOST}/"`), true);
  // A base config that names another host does not widen the set.
  const base = {
    ...CONFIG.expo,
    ios: { associatedDomains: ['applinks:example.com'] },
    android: { intentFilters: [{ action: 'VIEW', data: [{ scheme: 'https', host: 'example.com' }] }] },
  };
  const resolved = resolveConfig(base, {});
  assert.deepEqual(resolved.ios.associatedDomains, ['applinks:join.fugaro.dev']);
  assert.deepEqual(resolved.android.intentFilters, [INVITE_INTENT_FILTER]);
});

// --- the two native config files, and the advertising-id settings (P7.1a) ----
//
// The tests above are about the *entries*. These are about the **values** they
// carry: the native config paths, and no advertising-id support at all. The
// build-time walk of the generated manifest is `src/ad-id.test.js`'s.

test('the native config paths are app.json’s, and the environment overrides them', () => {
  const SAMPLE = 'com.example.sample';
  // Two real files with synthetic names: this file holds no path the owner's
  // machine has, and the value is copied through unread anyway.
  const ANDROID_PATH = NATIVE_FILES[NATIVE_CONFIG_VARIABLES.android];
  const IOS_PATH = NATIVE_FILES[NATIVE_CONFIG_VARIABLES.ios];
  const build = {
    EAS_BUILD: 'true',
    [ID_VARIABLES.ios]: SAMPLE,
    [ID_VARIABLES.android]: SAMPLE,
    ...NATIVE_FILES, ...API_KEY,
  };
  const resolved = resolveConfig(CONFIG.expo, build);
  assert.equal(resolved.android.googleServicesFile, ANDROID_PATH);
  // ... the iOS file goes in `ios.googleServicesFile`, which is the field the
  // plugin reads -- not into `infoPlist`, where a path would be a plist value
  // nothing looks at.
  assert.equal(resolved.ios.googleServicesFile, IOS_PATH);
  assert.equal('googleServicesFile' in resolved.ios.infoPlist, false);
  // ... and the two are the only fields the two variables add: strip them --
  // and the identities, which the same test above is the one about -- and the
  // resolution is the one a build with no files makes, which is `DECLARED`.
  // The two native config paths and the identity-derived share names (X3) come
  // out with `withoutNativeConfig`; the identities themselves come out here.
  const bare = withoutNativeConfig(resolved);
  const ios = { ...bare.ios };
  const android = { ...bare.android };
  delete ios.bundleIdentifier;
  delete android.package;
  assert.deepEqual({ ...bare, ios, android }, DECLARED);

  // Unset or empty, in a build or not, the committed files stand.
  for (const env of [{}, { EAS_BUILD: 'true' }, { EAS_BUILD: 'true', [NATIVE_CONFIG_VARIABLES.android]: '', [NATIVE_CONFIG_VARIABLES.ios]: '' }]) {
    const { android: a, ios: i } = resolveConfig(CONFIG.expo, env);
    assert.deepEqual([a.googleServicesFile, i.googleServicesFile], ['./google-services.json', './GoogleService-Info.plist']);
  }
});

test('a resolved config removes the advertising-id permission Android reads', () => {
  const plugins = resolveConfig(CONFIG.expo, {}).plugins;
  const optionsOf = (name) => plugins.find((entry) => pluginName(entry) === name)?.[1];

  // The permission Play reads as "this app uses the advertising id" is
  // **removed** from the merged manifest, through Expo's own
  // `android.blockedPermissions` -- which is the route, because the pinned
  // `@react-native-firebase/app` plugin has no Android option at all (§4.2's
  // other VERIFY item).
  //
  // **This is the whole of the source-side ban now.** The iOS half used to sit
  // beside it, as the Analytics entry's `ios.withoutAdIdSupport` option; that
  // entry left the app with its package (T3.1, D731), and a key whose reader has
  // gone is not a ban, so what `src/ad-id.test.js` walks and what this file
  // pins is the permission removal and nothing else.
  assert.deepEqual(resolveConfig(CONFIG.expo, {}).android.blockedPermissions, [
    'com.google.android.gms.permission.AD_ID',
    'android.permission.RECORD_AUDIO',
  ]);
  // ... once, and without dropping a permission a later base config blocked:
  // the list is appended to, not replaced. Mutation: assign the array instead
  // and the first entry is gone.
  const base = { ...CONFIG.expo, android: { ...CONFIG.expo.android, blockedPermissions: ['android.permission.RECORD_AUDIO'] } };
  assert.deepEqual(resolveConfig(base, {}).android.blockedPermissions, [
    'android.permission.RECORD_AUDIO',
    'com.google.android.gms.permission.AD_ID',
  ]);
  // ... and the iOS dynamic-frameworks option is present, because the pinned
  // `@react-native-firebase/app` plugin's own source says the Firebase Apple
  // SDK is Swift-Package-Manager-only and a project built from it must use
  // dynamic frameworks. It is the one dependency this task added beyond the
  // three packages, and this is what it is for.
  assert.deepEqual(optionsOf('expo-build-properties'), { ios: { useFrameworks: 'dynamic' } });
});

test('firebase.json carries the crash switch and messaging’s auto-registration, and nothing Analytics left behind', () => {
  // These keys are read by the SDK at **build time**, from `firebase.json` at
  // the app root, under `react-native`, and the pinned libraries turn each into
  // a manifest placeholder or a build-time default -- so this file, and not
  // `app.config.js`, is where they live (§4.2). `src/app-config.ids.test.js`'s
  // walk does not read this file, and §7.4's build-time walk (P7.1b) reads it
  // alongside the generated native project; what is pinned here is the file
  // itself.
  //
  // **What T3.1 changed here.** D731 drops Analytics from the app, so the three
  // keys its library read are gone -- `analytics_auto_collection_enabled` and
  // the two ad switches -- and the walk that planted the two ad switches is gone
  // with them. Crashlytics' own switch is now **false**: under D731 the app
  // sends nothing before it has read the project's published policy, and
  // `crashlytics_auto_collection_enabled: true` would collect from the first
  // frame of the first launch, which is exactly the "nothing is sent before the
  // switch is read" D734 forbids. Collection is turned on at runtime, by the one
  // call site in `src/telemetry/crash.js`, once the session carries the member.
  //
  // **The two messaging keys are P5.2.8's, and they are off** (Security review
  // finding on this change, 2026-11-21). On the pinned SDK a launch registers
  // the phone unless they say otherwise: iOS's
  // `messaging/ios/RNFBMessaging/RNFBMessaging+NSNotificationCenter.m:101` calls
  // `registerForRemoteNotifications` when
  // `messaging_ios_auto_register_for_remote_messages` is unset (`defaultValue:
  // YES`), and Android's `messaging/android/build.gradle:82-92` writes
  // `firebase_messaging_auto_init_enabled` -- the AndroidManifest meta-data
  // name -- from `messaging_auto_init_enabled`, which defaults to true. Both
  // false is what makes SECURITY.md's "an act rather than a default" true of
  // this build: nothing reaches FCM or APNs until `mobile/src/push/messaging.js`
  // calls `registerDeviceForRemoteMessages` and then `getToken`, which its own
  // tests pin in that order. Mutation: drop either key and this deepEqual goes
  // red, and a build with it would auto-register with no user act.
  //
  // The deepEqual is the whole file, which is the other half of the Analytics
  // removal: the object carries three keys, so a key typed back in -- by hand or
  // by a copied build doc -- fails here rather than sitting in the build
  // unreachable and unnoticed.
  const firebase = JSON.parse(readFileSync(join(HERE, '..', 'firebase.json'), 'utf8'));
  assert.deepEqual(firebase, {
    'react-native': {
      crashlytics_auto_collection_enabled: false,
      messaging_auto_init_enabled: false,
      messaging_ios_auto_register_for_remote_messages: false,
    },
  });
  // ... and named one at a time, so a key coming back says which reader it would
  // have had. These are the three the Analytics library's own build step reads
  // (`analytics/android/build.gradle:95` and `:113` for the ad switches), and
  // the deepEqual above is what would actually fail; this loop is what makes the
  // failure legible.
  for (const gone of [
    'analytics_auto_collection_enabled',
    'google_analytics_adid_collection_enabled',
    'analytics_default_allow_ad_personalization_signals',
  ]) {
    assert.equal(
      Object.hasOwn(firebase['react-native'], gone),
      false,
      `firebase.json carries ${gone}, and D731 dropped the package that reads it`,
    );
  }
});
