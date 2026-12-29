// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { createScanner } from './index.js';

/** One mounted component over the two hooks the scanner uses. */
function build({ appState = 'active', granted = true } = {}) {
  const asked = [];
  let listener = null;
  let value;
  let cleanup = null;
  const React = {
    createElement: (type, props) => ({ type, props }),
    useState: (initial) => {
      value ??= initial;
      return [value, (next) => { value = next; }];
    },
    useEffect: (effect) => { cleanup ??= effect(); },
  };
  const AppState = {
    currentState: appState,
    addEventListener: (name, given) => {
      assert.equal(name, 'change');
      listener = given;
      return { remove: () => { listener = null; } };
    },
  };
  const CameraView = () => {};
  const camera = {
    CameraView,
    Camera: new Proxy({}, {
      get: (_, name) => async () => {
        asked.push(name);
        return { granted };
      },
    }),
  };
  const Linking = { openSettings: () => asked.push('settings') };
  const scanner = createScanner({ React, AppState, Linking, load: () => camera });
  return {
    scanner,
    asked,
    CameraView,
    draw: (props = {}) => scanner.View(props),
    move: (state) => { AppState.currentState = state; listener(state); },
    unmount: () => cleanup(),
    listening: () => listener !== null,
  };
}

test('only ask() asks, for the camera alone', async () => {
  for (const granted of [true, false]) {
    const { scanner, asked, draw } = build({ granted });
    draw();
    assert.deepEqual(asked, []);
    assert.equal(await scanner.ask(), granted);
    assert.deepEqual(asked, ['requestCameraPermissionsAsync']);
    scanner.openSettings();
    assert.equal(asked.at(-1), 'settings');
  }
});

test('the camera reads QR codes, muted, and hands on what the code holds', () => {
  const { draw, CameraView } = build();
  const codes = [];
  let failed = 0;
  const { type, props } = draw({ onCode: (text) => codes.push(text), onFail: () => { failed += 1; } });
  assert.equal(type, CameraView);
  assert.deepEqual(props.barcodeScannerSettings, { barcodeTypes: ['qr'] });
  assert.equal(props.mute, true);
  props.onBarcodeScanned({ type: 'qr', data: 'shown', raw: 'held' });
  props.onBarcodeScanned({ type: 'qr', data: 'ios' });
  assert.deepEqual(codes, ['held', 'ios']);
  props.onMountError({ message: 'no camera' });
  assert.equal(failed, 1);
});

test('the camera is off while the app is not in front, and nothing listens after it is left', () => {
  const { draw, move, unmount, listening } = build({ appState: 'inactive' });
  assert.equal(draw(), null);
  move('active');
  assert.notEqual(draw(), null);
  for (const state of ['inactive', 'background']) {
    move(state);
    assert.equal(draw(), null, state);
  }
  unmount();
  assert.equal(listening(), false);
});

test('a build without the native module offers no scan', () => {
  assert.equal(createScanner({ load: () => { throw new Error('Cannot find native module'); } }), null);
});

test('the entry hands the scanner to the controller and its camera to the screens', () => {
  const entry = readFileSync(new URL('../../index.js', import.meta.url), 'utf8');
  assert.match(entry, /createScanner\(\{[^;]*load: \(\) => require\('expo-camera'\)/);
  assert.match(entry, /createPairing\(\{[^;]*\n\s+scanner,\n/);
  assert.match(entry, /Camera: scanner\?\.View/);
});
