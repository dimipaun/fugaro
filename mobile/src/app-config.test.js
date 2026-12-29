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
//     somebody else builds. The check is that no field of the tuple appears,
//     and that the release identities (the iOS bundle identifier and the
//     Android package) are absent too: those are the owner's, and they differ
//     per installation (D125's release path, check 89 is owner-run).
//
// The property the checks are walked with is tested against a planted secret
// first, so a green run means the walk can fail.
//
// **P4.4's half (added 2026-10-19).** "No identity in `app.json`" is only half
// a fence: a store build cannot exist without the two identities, so the file
// below it -- `mobile/app.config.js`, Expo's dynamic config -- resolves them
// from EAS environment variables at build time. The last test here reads the
// RESOLVED config through that file in both modes: a build carries the two
// identities and nothing else new, a dev/lint run gets the static config
// unchanged. `src/app-config.ids.test.js` owns the refusals, and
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
import { IDENTITY_API_KEY_VARIABLE, ID_VARIABLES, INVITE_HOST, NATIVE_CONFIG_VARIABLES, resolveConfig } from '../app.config.js';

const HERE = import.meta.dirname;
const APP_JSON = join(HERE, '..', 'app.json');
const RAW = readFileSync(APP_JSON, 'utf8');
const CONFIG = JSON.parse(RAW);
const MANIFEST = JSON.parse(readFileSync(join(HERE, '..', 'package.json'), 'utf8'));

/**
 * A real file for each native config variable, in a temp directory: the
 * build-time guard (D260) asks whether the path a build resolved names a file,
 * and only the filesystem can answer that. The paths are synthetic and are
 * removed after the suite; neither is the owner's own file, which is never in a
 * checkout.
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
 * that produces it. The identities are the only thing a resolution adds that is
 * not here, because they come from the environment and are per-installation.
 */
const DECLARED = Object.freeze({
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
});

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
  // ... and the release identities are the owner's (check 89 is owner-run):
  // they are per-installation and per-store, and nothing here guesses one.
  assert.equal('bundleIdentifier' in (CONFIG.expo.ios ?? {}), false);
  assert.equal('package' in (CONFIG.expo.android ?? {}), false);
  assert.equal(RAW.includes('com.'), false, 'no reverse-DNS identity is committed here');
});

// --- ... and the same rule on the files the app's own tasks hold -------------
//
// The line above is `app.json`'s half of D125's fence. The fence itself is
// wider than one file -- the identity is the owner's, it is set in the EAS
// project (`eas env:set`) and resolved at build time by `app.config.js`
// precisely so that no copy of the app built from this tree ships with one
// baked in -- and a *source* file is the other place an identity would sit
// without anything looking wrong (an App Links host, a store package named in a
// comment, a deep link's scheme). So the task that adds the first screen's
// ask-your-admin state and the pairing payload's refusal of an identity
// (docs/mobile-auth, Task P4; D228's refusal is cheap partly because no
// reverse-DNS string is committed for App Links) holds its own files to the
// rule it asserts of the config.
//
// **Two questions, deliberately not one.** `src/app-config.ids.test.js` walks
// every tracked file under `mobile/` and `docs/mobile/` for the OWNER'S exact
// value, assembled from parts; this is the SHAPE, on the files this part
// touches. The first catches the real identity wherever it is pasted; the
// second is what fails the moment one of these files grows a plausible-looking
// one that is nobody's yet -- and it can therefore be pinned by a mutation in
// the file it is about.

/** A reverse-DNS identity: the shape iOS's bundle identifier and Android's
 * package name share, and the one a store account or an App Links host is
 * written in. It is the tree's own pattern for the phrase
 * (`internal/cli/docs_mobile_auth_test.go` scans the mobile-auth documents for
 * exactly this shape), with one character of context added: the store prefix
 * has to START a name, so a hostname that happens to carry one inside it --
 * `…firebaseio.com.evil.example`, which `payload.test.js` refuses a URL for --
 * is not read as an identity. */
const REVERSE_DNS = /(?<![\w.])(?:com|org|net|io|ai|dev|co)\.[A-Za-z0-9]/;

/** The files this part adds or changes, app-relative. `src/app-config.ids.test.js`
 * is deliberately not one of them: it is that walk's own file, and it writes
 * the owner's value nowhere. */
const PART_FILES = Object.freeze([
  'src/app/first-screen.js',
  'src/app/first-screen.test.js',
  'src/boundary.test.js',
  'src/pairing/payload.test.js',
]);

test('no reverse-DNS identity in the files this part holds (D125, P4)', () => {
  /** The files whose text carries an identity-shaped literal. */
  const identities = (files) => files.filter(([, text]) => REVERSE_DNS.test(text)).map(([path]) => path);
  // The positive control: a planted identity is flagged, so the walk below is
  // not an assertion every file satisfies.
  assert.deepEqual(identities([['src/app/x.js', "const store = 'com.example.sample';"]]), ['src/app/x.js']);
  // ... and a database host is not an identity, including one that carries the
  // string inside it (`…firebaseio.com.evil.example`, which `payload.test.js`
  // refuses a URL for): the prefix has to start a name.
  assert.deepEqual(
    identities([['src/pairing/x.js', "const url = 'https://fp-1234-default-rtdb.firebaseio.com.evil.example';"]]),
    [],
  );

  // ... and the tree: the files this part owns, read from disk, carry none.
  // Mutation: paste any reverse-DNS identity into one of them and this fails
  // naming it.
  const files = PART_FILES.map((path) => [path, readFileSync(join(HERE, '..', path), 'utf8')]);
  for (const [path, text] of files) assert.ok(text.length > 0, `${path} was read, not skipped`);
  assert.deepEqual(identities(files), [], 'the identity is set in the EAS project, not in this app’s source');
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

// --- ... and the one file the identities come from (P4.4, D120, D125) -------
//
// The three tests above are what keeps the identities OUT of `app.json`. This
// one is the other half of the same fence: a build still needs them, so
// `mobile/app.config.js` -- Expo's dynamic config, the `({ config }) => ...`
// form Expo calls with the `expo` object it read from `app.json` -- resolves
// them from the environment at build time, and from nowhere else. Read
// together: `app.json` carries no identity, a build carries both, and the two
// facts are exactly one file apart.
//
// `app.config.js` and its own tests (`src/app-config.ids.test.js`) own the
// refusals (a missing or malformed variable under `EAS_BUILD`); what is pinned
// here is the boundary -- that the static config is what a dev/lint run gets
// back, the two identities apart, and that resolving a build config changes
// those two fields and nothing else.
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
  // A build: `EAS_BUILD` is what EAS's build servers set, and the two
  // variables are the ones the owner sets in the project's environments. The
  // value below is a **fictional sample** -- the owner's own identity is set in
  // the EAS project and is committed nowhere (the pin in `app-config.ids.test.js`
  // walks the tree for it).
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

  // A dev/lint run (a developer's `expo start`, and this suite): neither
  // switch is set, so the resolved config is the static one, with no identity
  // resolved onto it -- `npm test` needs no store account, and this is where
  // that is asserted rather than assumed. The declaration is there too: it is
  // the app's answer and not the environment's.
  assert.deepEqual(resolveConfig(CONFIG.expo, {}), DECLARED);
  assert.equal('bundleIdentifier' in CONFIG.expo.ios, false, 'and the static file never grew one');
  assert.equal('package' in CONFIG.expo.android, false);
  // ... a value that is set is used without being required: this is the state
  // `eas-cli` resolves the file in when it runs locally (`EAS_BUILD` is set by
  // the build worker, not by the CLI, and the CLI needs the identity to
  // configure credentials and to submit), so the switch decides whether the
  // identities are **required**, not whether they are read.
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
// The app gains Firebase (the mobile plan's Phase 7): `@react-native-firebase/app`
// puts the SDK in the app, `crashlytics` is the reporter it carries (T3.1
// removed `analytics` with D731, so it is the only one), P5.2.8's `messaging`
// is the third (the one that mints the push token
// an installation registers with), and the native config file that names the
// Firebase project is the
// **owner's** -- registered in the console, delivered to the build as an EAS file
// environment variable, and never committed (D259, §4.3). Two things follow, and
// both are checkable from the tree alone:
//
//   * **the two paths are ignored.** `mobile/google-services.json` (Android) and
//     `mobile/GoogleService-Info.plist` (iOS) are where the console's own output
//     goes and where the plugin looks for them, so they are the two paths a
//     later `git add -A` would commit. `mobile/.gitignore` names them; this test
//     reads that through `git check-ignore` rather than by reading the file, so
//     it asserts the rule git actually applies -- and proves the question can
//     answer "no" with a path that is not ignored.
//   * **the resolved config wires the plugin.** `app.config.js` is the one file
//     the three packages' config plugins are registered in, and a resolution is
//     what a build reads. What the plugin *options* mean -- the Android ad-ID
//     removal, the iOS dynamic frameworks -- is the build-time walk's (§7.4,
//     P7.1b); what is pinned here is that the entries exist, in both modes, once
//     each, and that the plugins `app.json` already lists survive.

/** The two native config files, by the names the Firebase console writes. */
const NATIVE_CONFIG_FILES = Object.freeze(['google-services.json', 'GoogleService-Info.plist']);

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

/** Is `path` (from the repository root) matched by an ignore rule? */
function ignoredByGit(path, root) {
  try {
    execFileSync('git', ['check-ignore', '-q', '--', path], { cwd: root, stdio: 'pipe' });
    return true;
  } catch {
    return false;
  }
}

test('the two native Firebase config files are untracked and ignored', () => {
  const root = repositoryRoot();
  // The control: the predicate below answers "no" for a file that is in the tree
  // and not ignored. Without it, an `ignoredByGit` that always returned true
  // would satisfy the assertions under it.
  assert.equal(ignoredByGit('mobile/app.json', root), false, 'the control: a tracked file is not ignored');

  for (const name of NATIVE_CONFIG_FILES) {
    const path = join('mobile', name);
    // Not tracked. `--error-unmatch` is the question "is this path in the index",
    // asked of git: an untracked file is what a checkout without the owner's
    // console output looks like, and a tracked one is the failure this rule is
    // about (a committed project id, a committed api key).
    assert.throws(
      () => execFileSync('git', ['ls-files', '--error-unmatch', '--', path], { cwd: root, stdio: 'pipe' }),
      `${path} is tracked: the native config file is the owner's, and it is never committed`,
    );
    // ... and ignored, so the next `git add -A` does not pick it up either.
    assert.equal(ignoredByGit(path, root), true, `${path} is not matched by mobile/.gitignore`);
  }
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
// The tests above are about the *entries*: the plugins are registered and the
// two paths are ignored. These are about the **values** those entries carry,
// which is where the plan's structural promises live: the app's builds point at
// the owner's Firebase project through a path the environment hands over, and
// the app links no advertising-id support at all. The build-time walk of §7.4
// -- the generated `AndroidManifest.xml`, the `Podfile.lock`, the planted
// controls -- is P7.1b's and is not here.

test('the native config paths come from the environment, and only when set', () => {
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

  // Unset, and no switch: the field is **absent**, and nothing throws -- a
  // developer's `expo start`, this suite, and the local `eas-cli` resolution
  // all run on a machine that has neither file. Mutation: make the field
  // unconditional (or default it to a path) and the assertions below find one.
  for (const env of [{}, { [ID_VARIABLES.ios]: SAMPLE, [ID_VARIABLES.android]: SAMPLE }]) {
    for (const platform of ['ios', 'android']) {
      assert.equal('googleServicesFile' in resolveConfig(CONFIG.expo, env)[platform], false, platform);
    }
  }
  // ... and an **empty** value is the same as an unset one in the dev/lint
  // state too: an EAS variable set to nothing is a variable nobody set, so the
  // field stays absent rather than becoming `''`. Mutation: test `=== undefined`
  // alone in `nativeConfigFile` and the assertions below find
  // `googleServicesFile: ''`.
  for (const env of [
    { [NATIVE_CONFIG_VARIABLES.android]: '', [NATIVE_CONFIG_VARIABLES.ios]: '' },
    { [ID_VARIABLES.ios]: SAMPLE, [ID_VARIABLES.android]: SAMPLE, [NATIVE_CONFIG_VARIABLES.android]: '', [NATIVE_CONFIG_VARIABLES.ios]: '' },
  ]) {
    for (const platform of ['ios', 'android']) {
      assert.equal('googleServicesFile' in resolveConfig(CONFIG.expo, env)[platform], false, `${platform} carries no empty path`);
    }
  }
  // ... while in a build the same unset-or-empty state is the stop D260 asks
  // for, not a resolution: prebuild would refuse a config whose
  // `googleServicesFile` is unset or `''`, from the plugin's own code and after
  // the upload, and this is the earlier stop on the same fact. That refusal is
  // `src/native-config-guard.test.js`'s own; what is pinned here is that this
  // file hands the guard nothing to pass on either value.
  for (const unset of [
    { [NATIVE_CONFIG_VARIABLES.android]: undefined, [NATIVE_CONFIG_VARIABLES.ios]: undefined },
    { [NATIVE_CONFIG_VARIABLES.android]: '', [NATIVE_CONFIG_VARIABLES.ios]: '' },
  ]) {
    assert.throws(() => resolveConfig(CONFIG.expo, { ...build, ...unset }));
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
