// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// Cancelling a run, in words: why it can't be asked now, what it does, and what
// came of it. Only the project's own answer says that a run was cancelled.

import { CANCEL, COMPUTER } from '../connection/index.js';

const MAYBE_GOING = 'The run may still be going.';

/** What each answer means here: the words, and whether the run may still be going. */
const ANSWERS = Object.freeze({
  cancelled: ['Cancelled. The run has stopped.'],
  'never-started': ['Cancelled. The run had not started, and now it won’t.'],
  'already-finished': ['Nothing was cancelled. The run had already finished.'],
  'cancel-unconfirmed': ['The cancel was sent, but the run isn’t confirmed stopped.', true],
  'role-refused': ['Not cancelled. Your role doesn’t allow it. Ask an admin of the project.'],
  'role-unchecked': ['Not cancelled. Your role couldn’t be checked. Try again, or pair this phone again.'],
  'login-refused': ['Not cancelled. The login on the computer may not do this.'],
  expired: ['Not cancelled. The request reached the computer too late.'],
  invalid: ['Not cancelled. The computer didn’t accept the request.'],
  'already-used': ['The computer had already used this request, and did nothing more.', true],
  failed: ['The cancel failed. The computer shows why.', true],
});
/** Also an answer to something else, as a merge's would be. */
const UNCLEAR = ['The computer gave no clear answer.', true];

const PHASES = Object.freeze({
  [CANCEL.SENDING]: ['Sending the cancel…'],
  [CANCEL.FAILED]: ['The cancel couldn’t be sent.', true],
  [CANCEL.UNKNOWN]: ['The phone can’t tell whether the cancel was sent. It may still be carried out.'],
  [CANCEL.WAITING]: ['Asked the computer to cancel it. This can take a few minutes.'],
  [CANCEL.UNCONFIRMED]: ['The cancel wasn’t confirmed.', true],
});
const LEFT = ['Asked the computer to cancel it, but it’s no longer listening. It may still be carried out.'];

/** The answers after which there is nothing left to cancel. */
const ENDED = Object.freeze(['cancelled', 'never-started', 'already-finished']);

/** What came of a cancel, or null when none was sent. A run that is `gone` from the list is not said to be going. */
export function outcomeOf({ sent, computer }, gone) {
  if (sent === null) return null;
  let words = PHASES[sent.phase];
  if (sent.phase === CANCEL.ANSWERED) words = Object.hasOwn(ANSWERS, sent.code) ? ANSWERS[sent.code] : UNCLEAR;
  else if (sent.phase === CANCEL.WAITING && computer === COMPUTER.NONE) words = LEFT;
  const [sentence, maybe = false] = words;
  return maybe && !gone ? `${sentence} ${MAYBE_GOING}` : sentence;
}

/** What the button does: ask first, send the same request again, or nothing, and then there is none. */
export function buttonOf({ sent }) {
  if (sent === null || sent.phase === CANCEL.UNCONFIRMED) return 'ask';
  if (sent.phase === CANCEL.FAILED || sent.phase === CANCEL.UNKNOWN) return 'again';
  return sent.phase === CANCEL.ANSWERED && !ENDED.includes(sent.code) ? 'ask' : null;
}

const COMPUTERS = Object.freeze({
  [COMPUTER.CHECKING]: 'Checking for a computer that can cancel it…',
  [COMPUTER.NONE]: 'No computer seems to be listening. To cancel from here, run “fugaro mailbox” on a computer.',
  [COMPUTER.CLOCK]: 'The clocks of this phone and the computer differ. Set them, then try again.',
});

/** Why a listed run can't be cancelled now, or null when it can. `aged` is whether its data is old. */
export function blockedOf({ may, canSign, computer }, run, aged) {
  if (run.halted !== null) return 'This run is already stopped.';
  if (!may) return 'Your role can’t cancel runs. Ask an admin of the project.';
  if (!canSign) return 'Pair this phone again to cancel runs.';
  if (aged) return 'It can’t be cancelled until the project answers again.';
  return COMPUTERS[computer] ?? null;
}

/** What `fugaro cancel` does to a run: one that waits has nothing at work, and only its return is called off. */
export const effectOf = (waiting) => (waiting
  ? 'The run won’t start again. Work it already pushed stays on its branch.'
  : 'The run stops what it’s doing and tries to leave a draft pull request. If that takes too long, it’s stopped anyway. Work it already pushed stays on its branch.');
