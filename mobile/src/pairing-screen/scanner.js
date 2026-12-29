// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The controller's `scanner`, over expo-camera: QR codes only, no picture, no
// video and no microphone. Nothing here asks for the camera before `ask()`,
// which only a tap on Scan calls.

/**
 * Build the scanner, or null when the build has no camera module: its import
 * throws, and then no scan is offered. `load` answers the `expo-camera` module;
 * `AppState` and `Linking` are react-native's.
 */
export function createScanner({ React, AppState, Linking, load }) {
  let camera;
  try {
    camera = load();
  } catch {
    return null;
  }
  const { Camera, CameraView } = camera;

  /** The camera, which runs only while this is mounted and the app is in front. */
  function View({ onCode, onFail }) {
    const [state, setState] = React.useState(AppState.currentState);
    React.useEffect(() => {
      const subscription = AppState.addEventListener('change', setState);
      // It may have changed between the first render and now.
      setState(AppState.currentState);
      return () => subscription.remove();
    }, []);
    if (state !== 'active') return null;
    return React.createElement(CameraView, {
      style: { flex: 1 },
      facing: 'back',
      mute: true,
      barcodeScannerSettings: { barcodeTypes: ['qr'] },
      // Android's `data` is a text for display, which may not be what the code holds; iOS has no `raw`.
      onBarcodeScanned: ({ raw, data }) => onCode(raw ?? data),
      onMountError: () => onFail(),
    });
  }

  return Object.freeze({
    ask: async () => (await Camera.requestCameraPermissionsAsync()).granted === true,
    openSettings: () => Linking.openSettings(),
    View,
  });
}
