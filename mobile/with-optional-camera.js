// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// A config plugin: the camera is optional on Android. Play reads the CAMERA
// permission as a camera the app cannot do without, and hides the app from the
// devices that have none; they can still pair by opening an invitation link.

import plugins from 'expo/config-plugins';

const FEATURES = ['android.hardware.camera', 'android.hardware.camera.autofocus'];

export default function withOptionalCamera(config) {
  return plugins.withAndroidManifest(config, (mod) => {
    const { manifest } = mod.modResults;
    const others = (manifest['uses-feature'] ?? []).filter(({ $ }) => !FEATURES.includes($['android:name']));
    const optional = FEATURES.map((name) => ({ $: { 'android:name': name, 'android:required': 'false' } }));
    manifest['uses-feature'] = [...others, ...optional];
    return mod;
  });
}
