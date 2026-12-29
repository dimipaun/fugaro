// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The front agent's spend, as the phone's screen says it (mobile plan, Task
// P5.4.8; D116).
//
// **Why this is a sentence and not a control.** D116 puts a front agent's
// conversation on the operator's own model account, outside Fugaro's caps, and
// answers that with a disclosure on the phone's screen rather than with a
// budget: the conversation is not a run, so it has no lease and no gateway, and
// no cap bounds it -- the installation's own cap is the design's recommendation
// (question 9) and is not built. The phone is exactly where a reader would
// otherwise assume the run caps cover it -- the app is where a run's own caps
// are visible -- so the sentence belongs on that screen.
//
// **Why the text is the privacy page's own, held to it here.** A second copy of
// a sentence is a second sentence, so this module does not paraphrase the page:
// `spend.test.js` reads `website/src/pages/privacy.astro` and refuses a clause
// the page no longer carries, the way `../telemetry/notice.js` holds the app's
// report statement to the same page. A rewrite of the page fails in the app
// rather than leaving it quoting a page that has moved; the two move together
// in the change that touches either.
//
// **Why the mailbox.** The conversation the sentence is about travels over the
// mailbox client and no second write path is added (D113), so the disclosure
// sits beside the module that carries the turns: what the screen is told about
// the front agent is read from where the front agent's turns are read.

/**
 * The disclosure the phone's screen shows, in the privacy page's own words: a
 * conversation with the front agent is a second model session rather than a
 * run, its spend is the operator's own model account and not Fugaro's caps, no
 * cap Fugaro enforces bounds it yet, and the turns expire with the mailbox
 * while the session's own record stays on the host.
 *
 * A constant and not a parameter, for the reason `../telemetry/notice.js`
 * gives: a caller that composed its own sentence would be a second statement
 * nobody held to the page.
 */
export const SPEND_STATEMENT = 'A conversation with the front agent is a second model session '
  + 'rather than a run: the run caps are not what bounds it, and its spend is billed to your '
  + 'own model account and not to Fugaro\'s caps. No cap of Fugaro\'s bounds it yet. Its turns '
  + 'live in your mailbox and expire with it, and the session\'s own record stays on the host.';

/** The same, as the About page says it in the owner's words of 2026-12-29. The privacy page has the whole of it. */
export const SPEND_NOTICE = 'It uses your own model account. Fugaro’s spending limits don’t cover it yet.';
