<!-- SPDX-License-Identifier: LicenseRef-Fugaro-Subscription -->
<!-- See mobile/LICENSE.md for the terms. -->
# `text/` — the text screen

The phone's text fallback (mobile plan, task **P6.9**; decisions **D167**,
**D164**, **D169**, **D162**, **D170**;
`docs/design/functional-spec-reconciliation.md` §3.4 and §3.5). D167's second
half is this directory in one sentence: *"a text screen listing pending prompts
and recent summaries per installation, accepting typed input and typed answers
— the same pipeline with a keyboard instead of STT."*

```js
import { createTypedInput, createTextScreen } from './index.js';

const typed = createTypedInput({
  mailbox,            // P3.6's client -- the SAME one the voice path is built on
  now,                // D117's server-anchored now, in ms
  newId,              // the ids the confirmation machine spends
  router: { aliases, projects, agents },   // P6.1's configuration
  confirm: { timeoutMs },                  // P6.2's, if the defaults are wrong
});

await typed.submit('ship the release notes');    // routed, then sent by the client
await typed.propose({ text: 'cancel run 42', verb: 'cancel', target: runTarget });
await typed.submit('Fugaro, confirm', { actionId });   // the typed phrase
typed.awaiting();                                // the read-backs still live

const TextScreen = createTextScreen({ React, View, Text, TextInput });
```

## It is the same pipeline, not a second one

D167's word is "same", and it is meant literally. Nothing in this directory
routes, signs, writes, times or decides anything for itself:

| The half of the pipeline | Whose it is | How it is reached |
| --- | --- | --- |
| routing an utterance | P6.1, `shared/command` | `routeUtterance` with the same aliases, projects and agents the voice path passes |
| sending agent text | P3.6, `src/mailbox` | `client.send` — the app's **one** write path, one signed inbox message per utterance |
| confirming a destructive command | P6.2, `shared/confirm` | `step` with the same `command`, `confirm` and `abort` events |
| the waiting questions | P6.5, `shared/prompts` | the caller's queue; the screen draws `pending`'s listing entries |

Every refusal a caller sees is the code of the module that refused — P6.1's
`not-understood` sentence, P3.6's `write-failed`, P6.2's `confirmation-expired`
— with `INPUT_CODES`' four additions for the faults that are this file's own
(`bad-text`, `bad-clock`, `unknown-route`, `no-action-write`). One fault, one
code, wherever it is found.

## The three routes, and what a typed line does with each

| P6.1's route | What happens | What comes back |
| --- | --- | --- |
| `agent-text` | the utterance goes to `client.send`, verbatim | `sent` with the client's id and `at` |
| `not-understood` | **nothing is sent** (D164's fail-closed rule) | `not-understood` with P6.1's own sentence |
| `app-command` | `confirm` and `cancel-that` are stepped through P6.2; `what's pending` is answered by the screen; the other four belong to P6.8's switcher and P3.3's list | `confirmed`, `discarded` / `nothing-pending`, `pending`, `elsewhere` |

A bare **"confirm"** is agent text and is sent to the agent: there is
deliberately no string-level predicate for a confirmation (P6.1 says so, and
D164 is why), so the fixed phrase — `Fugaro, confirm`, routed like anything
else — is the only spelling that reaches the machine.

**The cue is swapped where the sentence is built, not where it is drawn.** P6.2
builds one sentence *and* one spoken cue: every read-back it hands out ends
`… Say "Fugaro, confirm" to confirm.` (`shared/confirm`'s `CONFIRM_CUE`), which
is right for the spoken path and wrong for a keyboard. So `typedReadBack` — used
by `propose` and by `awaiting`, and exported for a caller that draws the same
read-back somewhere else — replaces that final instruction with `TYPE_CUE`
(`Type "Fugaro, confirm" to confirm.`) and touches nothing else: the sentence
naming the resolved target is P6.2's and survives character for character, and a
read-back that does not end in `CONFIRM_CUE` is returned **unmodified**, because
the only safe edit is one that provably touches nothing but the instruction. The
screen then draws **one** line, verbatim. Drawing P6.2's read-back on the screen
and putting `TYPE_CUE` under it — which this module did in its first round — put
a "Say" instruction and a "Type" instruction on the same screen, on the screen
that exists because the user cannot speak to it; that is the contradiction the
swap removes, and `screen.test.js` now pins the absence of it.

**The phrase needs no action id from the caller.** `submit('Fugaro, confirm')`
with no context confirms the one live read-back — the one the screen is drawing
— taking its id and re-stating its target; `submit('Fugaro, confirm', {
actionId, target })` is for the case where the app is holding a read-back past
its deadline or re-reading a merge's head, and the machine then judges the
deadline and the target. Two read-backs outstanding is the machine's
`ambiguous-pending`, never a guess between them.

**A wake word P6.2 cannot confirm with is refused as a wiring failure.** The
machine decides whether an utterance is the fixed phrase by routing it with the
router's *default* aliases (`isConfirmPhrase`), while this screen routes with
the caller's, so `aliases: ['Hey']` would route `Hey, confirm` as the command
and then have the machine refuse it `not-a-confirmation` — every command but
the one that authorises an action. That is fail-closed, and it is refused at
construction (`no configured wake word can confirm`) rather than discovered by
a person mid-action.

## The destructive target is the app's resolution, not a parse

`propose({ text, verb, target, actionId })` takes an action the **app** has
resolved — the run id it looked up, the repository, PR number and head it read.
That is the merged tree's own shape and not a shortcut:

* P6.1's grammar has **no destructive rows at all**, deliberately (its README:
  "free text cannot reach one"), so "Fugaro, cancel run 42" is
  `not-understood` and there is no typed spelling of a cancel to match;
* P6.2's machine takes the resolved target from its **caller** and builds the
  read-back from it and from nothing else, which is what makes the read-back
  name the run id that was resolved and never the transcript;
* nothing in the merged tree resolves a verb and a target from an utterance,
  and inventing one here would be exactly the paraphrase the read-back is
  forbidden to be.

The **typed** half of D169's rule is the phrase, and the phrase is typed here:
the read-back is drawn on the screen, the human types `Fugaro, confirm`, and
the machine — not this module — decides whether the phrase confirms anything,
whether it is inside its timeout, whether the target still matches and whether
the action id was already spent.

`actionId` is minted from `newId` for P6.2's destructive verbs (its exported
`DESTRUCTIVE_VERBS`, imported rather than respelled) and for nothing else: a
destructive command without an action id is `missing-field` to the machine,
while a **launch** carrying one is `verb-target-mismatch`, because a launch is
not read back at all. D162's launch therefore passes straight through and goes
to the agent as text, through the same client.

## What a confirmed action does NOT do yet, and who owns it

`propose` → typed `Fugaro, confirm` produces P6.3's **action record**, and the
record is **returned by this module, not delivered**: every `confirmed` answer
carries `delivered: false` and `code: 'no-action-write'`.

**What changed, and this section used to say the opposite.** It said the client
"has exactly one send — `send(text)`" and "has no way to carry a `kind` and an
`action`". That was P3.6's client; it is not the merged one. **P6.10 added that
write** — `client.send(text, { action })`, which writes P6.3's action record and
keeps it out of the retry queue on purpose (D167's "an action record is never
queued at all", which is the clause of P6.10's verification the send exists for).
So the capability is in the tree and what is missing is the **wiring**: nothing
under `src/text/` calls it. That call belongs to the screens that own a confirm
path — **P6.9's own remaining half** for this one and **P6.12** for the voice
one — because it decides what the owner is shown when the gate refuses the
record (it is then dropped: an action is never queued, so there is nothing to
retry) and that the confirmation is spent either way. Neither plan line names
the delivery, so this is a gap in the plan rather than a task the plan assigns,
and the pull request that added the send says so in its body.

What did not change: sending a destructive command as its own text would be
precisely what D169 forbids ("typed action records … not text to the agent"), so
this module writes nothing rather than writing the wrong thing. Until the wiring
lands, a confirmed action is a value the app holds and can act on, and the
screen shows it as confirmed with the reason it was not sent. `input.test.js`
asserts the gap rather than leaving it to prose: a confirmation writes nothing
at all to the store.

## The screen

`createTextScreen({ React, View, Text, TextInput })` is a **function of
react-native**, like `src/app/root.js` and for the same reason: the Expo
toolchain is not installed in this environment and no test here may need a
device (Global Constraint 10). `screen.test.js` walks the tree against a fake
React, which is also how "the screen draws no secret" stays a fact in CI.

`confirmation` is `{ readBack, deadline }` as `awaiting()` and `propose()`
return it, and it is drawn **verbatim and once**: the read-back already ends in
the typed cue (see above), so the screen adds no second instruction under it.

It takes `{ installations, conversation, confirmation, unsent, notice, draft,
onChangeText }` and draws, per installation, its id (D114's label), its waiting
questions in P6.5's listing order with the destructive ones marked, and its
recent summaries newest first and capped at `RECENT_SUMMARY_LIMIT`. **Per
installation and never summed** (D170): nothing counts across sections, and
`screen.test.js` asserts that no total appears on screen. P6.5's `stage` (the
reminder escalation) is **not** drawn — nothing here reads it, and the header
says so rather than implying it. `conversation` is the one transcript below.

The unsent text from `client.pending()` is drawn too — D167's first half is
that it is *shown* rather than queued by the SDK, so a user who typed into a
dead connection can see it is still theirs — but **only `landed: false`**:
D167(a) and P3.6's `pending()` reserve that word for text the database has not
received, and drawing a landed message the same way would invite the owner to
retype a sentence the consumer is already acting on.

The row guards are the same shape as `recentSummaries`': an entry that is not a
P6.5 listing entry with a usable prompt is **dropped**, never drawn — a
malformed value would otherwise be a render crash (`null.prompt`) on the very
screen that exists for when the voice path is not working. A malformed
installation is skipped for the same reason.

The component is pure and holds no state: the draft and its handler are the
caller's, and there is no element in the tree that could write anything.

**The spend disclosure is drawn last** (P5.4.8; D116): `src/mailbox/spend.js`'s
`SPEND_STATEMENT` — held clause for clause to the privacy page by that module's
own test — sits under the keyboard whatever the screen is showing, because a
conversation with a front agent is a second model session the run caps do not
bound and its spend is the operator's own model account.

**What is not here.** No answer buttons and no launch button: matching a typed
line to the question it answers ("the active installation's oldest question",
§3.4) is the caller's, because it is state this screen does not hold.

## One transcript for voice and text

X1 (mobile identity and pairing plan; **D2788**, the spec's *"one session, two
modes"*). Voice and text are two views of one conversation with the operator's
session, and `transcript.js` is the conversation: an append-only list of lines a
view can be built, torn down and built again around without losing one.

```js
import { createTranscript, recordingMailbox, transcriptSpeaker } from './index.js';

const transcript = createTranscript({ session, now, newId });   // one per project session

createVoiceScreen({ pipeline, client, now, holder, transcript });   // the voice view records
const typed = createTypedInput({ mailbox: recordingMailbox({ transcript, mailbox: client }), now, newId });

// the reply, through the client's own speaker port: the mailbox outbox, and no other door
createMailboxClient({ ..., speaker: transcriptSpeaker({ transcript, speaker: pipelineSpeaker }) });

// and the text view draws the same list
TextScreen({ conversation: transcript.entries() });
```

A line is `{ id, at, who, source, text, engine, agent }`, closed and checked
fail-closed the way the session port is: `who` is `operator` or `agent`, `source`
is `voice`, `text` or `outbox`, `engine` is the tag of the engine that produced a
spoken line (`null` for a typed one), `agent` is the agent whose turn it is
(`{ id, name }` as the installation advertised it, D161; `null` for the owner's
own words and for a session that advertises none), and an unknown field is
refused rather than ignored. The name is what the screen draws above an agent's
words, so a front agent's turn and an orchestrator's prompt are two speakers on
one screen.
The store carries the session's opaque project id and **ends at `signedOut`**: a
later line is refused, and the lines already there stay — the conversation
happened.

**What is a line, and what is not.** A line is what reached the session: a send
the client refused appends nothing (D167's `unsent` is where refused text stays
visible), and a reply the speaker could not speak appends nothing either (the
client leaves the message unacked and the next poll says it again). The
transcript is not a history of what the owner attempted. Nor is the **app's own
speech** a line: the client says its refusal — "No connection. I have not sent
that." — over the same speaker port it speaks replies through (S6.3), marks it
as a refusal, and the transcript records nothing for it, because the agent never
said it. What the owner heard is the voice and text views' own `refused` state,
not a reply. And the words on a line are the **redacted** ones: `send` answers
with the text it signed (D118) as `sent.text`, and both wrappers record that
string rather than the raw sentence they were handed, so a secret is in neither
the message nor the conversation.

**Who writes it, and why there are four seams and not one.** The voice view
records its own spoken words (the engine tag is a fact only it holds at that
moment); `recordingMailbox` wraps the client handed to `input.js`, so the typed
door needs no change and the write is still the client's (D113); `transcriptSpeaker`
wraps the port the client speaks replies through — and reads the **agent** off
that port's own provenance argument, so the client resolves the name once,
against the agent list of the heartbeat it verified (D161), and the transcript
resolves nothing; and the voice screen's snapshot carries `conversation` beside
the text view's `conversation` prop. Nothing here
writes anything anywhere: the transcript holds what a view or the client
produced, and a refused line is a refusal, not an append.

## Long paste, and detail to the screen

X2 (mobile identity and pairing plan; the spec's "Long text input" and "Detail
goes to the screen"). Two halves of the same text interface, one file each.

**The draft outlives the view.** `composer.js` holds the one string the owner
has typed or pasted and not sent, and it is a store rather than a `useState`
because a phone rebuilds a view for reasons that have nothing to do with the
draft: a switch to the voice view and back, a rotation. A draft held in the
view's own state is a draft the rebuild loses. The wiring is two props:

```js
const composer = createComposer();

TextScreen({ draft: composer.text(), onChangeText: composer.change });
```

**No cap, on purpose.** The plan's default is *"long paste 100000 characters
without loss"*; `LONG_PASTE_CHARS` names that figure as the size the tests drive
and the bar the module is held to, **not** as a limit. A limit is the very loss
the sentence is about: a paste silently shortened, or refused with "too long",
is the one thing the composer exists to prevent. The store trims nothing,
normalises nothing and re-encodes nothing, and a value that is not a string is
refused with the draft kept, so a caller's mistake cannot wipe what somebody
pasted. `clear()` is the caller's call **after** a send the client accepted --
the composer cannot see a send and must not guess one happened. It writes
nothing: the send is `src/mailbox`'s client (D113) and this module holds no
client, no store and no path.

**A reply too dense to follow by ear goes to the screen.** `detail.js` is the
spec's *"the agent says it has put the details on screen and shows them in the
text view"*. Two shapes are dense and they are the two the spec names -- a
**list of ids** (run ids like `20260926-221530-a1b2`, pull-request ids like
`#1234`) and a **table** (the pipe table an agent writes, rule row and all) --
and everything else is read out. The rule is deliberately narrow, and the
reason is which way a mistake costs: a reply wrongly called dense is *hidden*
from an owner who is listening, so a list counts only when it is nothing but
ids, and a table only when its rule row is really there.

```js
// one speaker on the client, chosen once: the client is built once, so the
// mode switch changes nothing about the port.
createMailboxClient({ ..., speaker: detailOnScreen({ transcript, speaker: pipelineSpeaker }) });
```

`detailOnScreen` is a drop-in for `transcriptSpeaker`: an ordinary reply is
spoken and recorded exactly as that port does, and a dense one is spoken as
`DETAIL_SPEECH` ("The details are on screen.") with the detail appended to the
transcript -- the agent's line, through the outbox, which is the list the text
view already draws. Two lines, in the order it happened: the agent announced,
then showed. A reply the speaker could not speak shows nothing (the client
leaves it unacked and the next poll says it again, so a table appended here
would be the same table twice), and the app's own refusal sentence (S6.3) is
not a reply and is not classified.

