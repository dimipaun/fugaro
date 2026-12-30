// How a cancel or a merge the phone asked for ended. The consumer answers with
// one of these exact sentences, so a phone tells the ends apart by comparing the
// whole text and never by reading prose. `vectors.json` is the contract with
// the Go half (internal/mailbox/answers.go).

/** Code to sentence. A sentence never changes meaning: a new meaning is a new code. */
export const ACTION_ANSWERS = Object.freeze({
  cancelled: 'The run has stopped.',
  merged: 'The pull request was merged.',
  'already-finished': 'The run had already finished. Nothing was cancelled.',
  'never-started': 'The run had not started, and now it will not.',
  'cancel-unconfirmed': 'The cancel was sent, but the run is not confirmed stopped.',
  'merge-unconfirmed': 'The merge was sent, but it is not confirmed.',
  'role-refused': 'Nothing was done: your role does not allow it. Ask an admin of the project.',
  'role-unchecked': 'Nothing was done: your role could not be checked. Try again, or pair this phone again.',
  'login-refused': 'Nothing was done: the login on the computer may not do this.',
  expired: 'Nothing was done: the confirmation has expired. Ask again.',
  invalid: 'Nothing was done: the confirmation is not valid. Ask again.',
  'already-used': 'Nothing more was done: this confirmation was already used.',
  'head-moved': 'Nothing was merged: the pull request has changed. Look at it and ask again.',
  failed: 'It failed. The computer that runs the mailbox shows why.',
});

/**
 * The code a verified outbox message answers the action `actionMessageId` with,
 * or null: another message's answer, or a sentence this build does not know,
 * which the caller shows as it is.
 */
export function actionAnswerCode(message, actionMessageId) {
  if (message?.kind !== 'answer' || message.reply_to !== actionMessageId) return null;
  const found = Object.entries(ACTION_ANSWERS).find(([, text]) => text === message.text);
  return found ? found[0] : null;
}
