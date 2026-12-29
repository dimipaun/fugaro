// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// What the camera asks of each platform, read off the config Expo resolves with
// every plugin applied: expo-camera's own plugin runs in any build that has the
// package, and asks for the microphone unless it is told not to.

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';

const ROOT = join(import.meta.dirname, '..');
const CLI = join(ROOT, 'node_modules', 'expo', 'bin', 'cli');

function introspect() {
  const { PATH, HOME } = process.env;
  const env = {
    PATH,
    HOME,
    EXPO_OFFLINE: '1',
    EXPO_NO_TELEMETRY: '1',
    FUGARO_IOS_BUNDLE_ID: 'com.example.sample',
    FUGARO_ANDROID_PACKAGE: 'com.example.sample',
  };
  const args = [CLI, 'config', '--type', 'introspect', '--json'];
  const out = execFileSync(process.execPath, args, { cwd: ROOT, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
  return JSON.parse(out);
}

test('the camera is asked for in one true sentence, the microphone never, and no device is shut out', {
  skip: existsSync(CLI) ? false : 'expo is not installed here, so there is no resolved config to read',
}, () => {
  const config = introspect();
  const { infoPlist } = config.ios;
  assert.equal(infoPlist.NSCameraUsageDescription, 'Fugaro uses the camera to scan a pairing code.');
  assert.equal('NSMicrophoneUsageDescription' in infoPlist, false);
  assert.equal(infoPlist.UIRequiredDeviceCapabilities.some((one) => one.includes('camera')), false);

  const { manifest } = config._internal.modResults.android.manifest;
  const permissions = manifest['uses-permission'].map(({ $ }) => $);
  const named = (name) => permissions.filter((one) => one['android:name'] === name);
  assert.equal(named('android.permission.CAMERA').length, 1);
  assert.equal(named('android.permission.CAMERA')[0]['tools:node'], undefined);
  assert.deepEqual(named('android.permission.RECORD_AUDIO').map((one) => one['tools:node']), ['remove']);
  assert.deepEqual(
    manifest['uses-feature'].map(({ $ }) => [$['android:name'], $['android:required']]),
    [['android.hardware.camera', 'false'], ['android.hardware.camera.autofocus', 'false']],
  );
});
