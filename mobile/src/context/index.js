// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The context module's one door (mobile identity and pairing plan, tasks Z1-Z3;
// D2789).
//
// A screen imports `src/context/index.js` and draws `contextGauge` per paired
// session, printing `gaugeLabel`; the same screen's compact button and automatic
// compaction are `compactButton` and `autoCompaction`; its usage meter is
// `usageMeter`, printing `windowLabel`; and everything else here is the
// vocabulary those are written in.
//
// **The door is Z1's, Z2's and Z3's.** The gauge and the compaction take a
// session; the meter takes the operator's accounts and no session at all, because
// the five-hour and weekly windows fail over at the operator's own Claude Code
// and not at a paired project's -- `usage.js` says why.
//
// **What is deliberately NOT here.** A source of readings: `/context`'s output
// is what a fullness reading would be parsed from, and Z0 found no other
// reporter, so nothing this module exports reads a session, starts a turn or
// holds a cache. A screen hands the gauge what its own source produced, and with
// no source -- the app's state today -- the gauge says `unavailable`; its usage
// meter takes accounts and no reading, because Z0 found the usage route refuses,
// so every window says `unknown`. No send either: the compaction answers the
// command a screen sends with, and the app's one write path stays the mailbox
// client (D113). No port, for `src/jobs/index.js`'s reason: a session arrives as
// C2's value, and a module that could build one could open a second door to a
// project.

export { GAUGE_CODES, GAUGE_REASONS, GAUGE_STATES, contextGauge, gaugeLabel, isGauge } from './gauge.js';

export {
  AGENT_STATES,
  COMPACT_COMMAND,
  COMPACTION_CODES,
  COMPACTION_REASONS,
  COMPACTION_STATES,
  autoCompaction,
  compactButton,
  compactionCommand,
  isCompaction,
} from './compaction.js';

export {
  ACCOUNT_ID_MAX,
  ACCOUNT_LABEL_MAX,
  MAX_ACCOUNTS,
  USAGE_CODES,
  USAGE_REASONS,
  USAGE_STATES,
  USAGE_WINDOWS,
  isMeter,
  isWindow,
  usageMeter,
  windowLabel,
} from './usage.js';
