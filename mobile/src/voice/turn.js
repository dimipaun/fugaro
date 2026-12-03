// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The phone's half of a go (mobile plan, Task P5.4.7; D2786, which amends D162
// for costly modes; P5.1g's re-authentication).
//
// **What this module is.** The conversation's spoken half is where the person
// says "go", and a go is the one utterance whose *consequences* are the
// phone's to confirm before it leaves: D2786 reads a start in a mode the
// session calls **costly** back like a cancel, and with `biometric_on_costly`
// it also needs the biometric re-authentication -- P5.1g's path, the phone's
// own lock. Everything else about a turn already has a home: the routing is
// P6.1's (`shared/command`), the machine that decides a verb, a read-back and a
// confirmation is P6.2's (`shared/confirm`), the turn record the front agent
// keeps is P5.4.4's (`shared/front-agent`), and the write is the mailbox
// client's (`src/mailbox`, D113). What none of them can do is raise the phone's
// own screen lock, and that is this file, and only this file.
//
// **Where the decision comes from.** `shared/confirm/policy.js`'s
// `costlyStart`, over the mode the utterance resolved to and the session's two
// policy values (`costly_modes`, `biometric_on_costly`, C2's own fields). This
// module does not re-invent that rule: it asks the merged policy the same
// question P5.4.4's turn asks it for the record it keeps, so the app has one
// answer to "is this start costly" and not two that could drift.
//
// **Fail closed, and total.** These values are handed through to `costlyStart`
// unread: a `costlyModes` that is not a list makes **every** start costly and a
// `biometricOnCostly` that is not exactly `false` asks for the re-auth, which
// is that module's own reading of a policy it cannot read -- an unreadable
// policy demands the stronger confirmation, never the weaker one. A costly go
// with **no port wired** is refused rather than passed: a screen that cannot
// ask the owner to unlock is a screen that cannot start a costly run. Anything
// the port answers that is not `ok` -- a cancel, a failed scan, a throw -- is a
// refusal too, and a throw is swallowed rather than carried because the app has
// no logger (`boundary.test.js` rule 4).
//
// **Where a go's mode comes from.** The go is the options the screen is about
// to hand the client, and a launch travels through it in one of the two shapes
// this tree sends (S6.3's classification, `shared/command`'s action record):
// D162's pass-through, a bare `{ verb: 'launch' }` with no mode chosen, and the
// record of a start the machine read back --
// `{ action: { verb: 'launch', mode, target } }` -- which is the only shape
// that names a mode. The gate reads the mode off whichever it is handed: a
// pass-through launch names none, so it is not a costly start and is not held
// up, and the gate never invents a mode to make one costly. An action record
// wins over the top-level verb, the way the lapse's own `writeOf` reads the
// two.
//
// **The deferral, recorded rather than read as a rule.** The half that delivers
// a confirmed action's record is P5.4.6's handoff, and it is not in the tree:
// `dialogue.js` answers `no-action-write` and returns the record. Until it
// lands, the only go any caller produces is a pass-through launch with no mode,
// so the lock is asked when a caller that already holds a costly mode hands one
// in -- which is the shape the handoff will send, and what these tests drive.
//
// **Nothing is written here, and nothing is spoken.** `allow` answers a verdict;
// the screen's own `accept` is what hands the go on, through `client.send` --
// the app's one write path (D113). A module that wrote would be a second path
// with the owner's most expensive action on it.

import { VERB } from '../../../shared/confirm/index.js';
import {
  DEFAULT_BIOMETRIC_ON_COSTLY,
  DEFAULT_COSTLY_MODES,
  costlyStart,
} from '../../../shared/confirm/policy.js';

/** The refusal codes, one per class of fault, each with a test that names it. */
export const TURN_CODES = Object.freeze({
  /** The value handed to `allow` is not a plain object at all. */
  BAD_GO: 'bad-go',
  /** The go needs the owner's re-authentication and no port is wired to ask. */
  NO_BIOMETRIC: 'no-biometric',
  /** The phone did not re-authenticate the owner: the go is not handed on. */
  BIOMETRIC_REFUSED: 'biometric-refused',
});

function refuse(code, field = null) {
  return Object.freeze({ ok: false, code, field });
}

function isPlainObject(value) {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

/**
 * Build the gate a go passes through.
 *
 * @param {object} [options]
 * @param {() => Promise<object>} [options.askBiometric] P5.1g's
 *   re-authentication: it resolves `{ ok: true }` once the phone has
 *   authenticated the owner, and anything else when it has not. **Optional, and
 *   the default refuses a costly go**: a screen wired without the phone's lock
 *   cannot ask for it, and starting a costly run anyway is exactly the hole
 *   D2786 closes.
 * @param {ReadonlyArray<string>} [options.costlyModes] the session's costly
 *   modes (C2's `costly_modes`); P6's default when the session names none
 * @param {boolean} [options.biometricOnCostly] whether a costly start also asks
 *   for the biometric (C2's `biometric_on_costly`); P6's default, off, when the
 *   session names none
 * @returns {object} the gate: `allow(go)`, answering `{ ok: true }` or a
 *   refusal this module's own codes name
 * @throws {TypeError} for a re-authentication port that is not a function
 */
export function createVoiceTurn({
  askBiometric = null,
  costlyModes = DEFAULT_COSTLY_MODES,
  biometricOnCostly = DEFAULT_BIOMETRIC_ON_COSTLY,
} = {}) {
  if (askBiometric !== null && typeof askBiometric !== 'function') {
    throw new TypeError('createVoiceTurn: askBiometric is a function, or absent');
  }

  return Object.freeze({
    /**
     * May this go be handed on?
     *
     * `go` is what the screen is about to send: a launch in either of the two
     * shapes the tree sends one (`{ verb: 'launch' }`, D162's pass-through, or
     * `{ action: { verb: 'launch', mode } }`, a start that was read back). A
     * verb that is not a launch is not this gate's business and is allowed
     * through untouched -- the screen asks it only for a go, and a gate that
     * judged other verbs would be a second confirmation machine.
     *
     * @param {unknown} go the utterance about to be handed on
     * @returns {Promise<{ok: true, costly: boolean, biometric: boolean} | {ok: false, code: string, field: string|null}>}
     */
    async allow(go) {
      if (!isPlainObject(go)) return refuse(TURN_CODES.BAD_GO, null);
      const action = isPlainObject(go.action) ? go.action : null;
      const launch = action !== null
        ? (action.verb === VERB.LAUNCH ? action : null)
        : (go.verb === VERB.LAUNCH ? go : null);
      if (launch === null) return Object.freeze({ ok: true, costly: false, biometric: false });
      const policy = costlyStart(launch.mode, costlyModes, biometricOnCostly);
      if (!policy.biometric) return Object.freeze({ ok: true, costly: policy.costly, biometric: false });
      if (askBiometric === null) return refuse(TURN_CODES.NO_BIOMETRIC, 'biometric');
      let answer = null;
      try {
        answer = await askBiometric();
      } catch {
        // Thrown values are not carried: what a lock screen threw may be
        // anything the phone holds, and a throw is a refusal like every other
        // answer that is not `ok`.
        answer = null;
      }
      if (!isPlainObject(answer) || answer.ok !== true) {
        return refuse(TURN_CODES.BIOMETRIC_REFUSED, 'biometric');
      }
      return Object.freeze({ ok: true, costly: true, biometric: true });
    },
  });
}
