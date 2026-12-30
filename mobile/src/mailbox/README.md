<!-- SPDX-License-Identifier: LicenseRef-Fugaro-Subscription -->
<!-- See mobile/LICENSE.md for the terms. -->
# `mailbox/` — the app's mailbox client

The phone's end of the mailbox (mobile plan, task **P3.6**, decisions **D111**,
**D113**, **D113b**, **D118**; `docs/design/functional-spec-reconciliation.md`
§3.5). `createMailboxClient` is **the only place in the app that writes to the
database**, and this directory is where the app's write set is decided and
tested.

```js
import { createMailboxClient } from './index.js';

const client = createMailboxClient({
  account,                    // D114's tuple: { id, firebaseProjectId, authUid, fugaroProject }
  keys,                       // a SecretStore (the Keychain port)
  store,                      // { write(path, value), read(path) } -- the database, behind a port
  connection,                 // { isOnline() } -- the SDK's own "would this be sent" flag (P6.10)
  licence,                    // { at(now) } -- the app's licence state (S6.3; optional, see "The lapse")
  speaker,                    // { speak(text, speech?) } -- P3.4's seam (see "The audio stub" below)
  now,                        // D117's server-anchored now, in ms
  newId,                      // a fresh message id per call
  secrets,                    // P1.3's secret list (D118)
  heartbeatIntervalMs,        // D117's interval; P1.4's floor and ceiling apply
});

await client.send('run 42 finished');   // ONE signed inbox message, fresh id
await client.flush();                   // re-deliver what the outbox has not answered
await client.poll();                    // reads, verifies, speaks, acks, reports presence
client.pending();                       // the records the outbox has not answered, still retried
client.unsent();                        // D167's unsent text: what the gate or the licence refused
client.licenceRefusal('run it', { verb: 'launch' });   // one write's answer, and NO write
client.sendJob(session, { verb: 'cancel', text, record }); // J4: a start or a cancel, through this path
```

## The write set is exactly two paths (D113)

| Path | When | Rule |
| --- | --- | --- |
| `mailbox/<uid>/inbox/<id>` | one write per utterance | `!data.exists()`: never an overwrite, and a denied re-write is read as **landed**, not as a failure |
| `mailbox/<uid>/outbox/<id>/acked` | after the message was **spoken** | exactly `true`, and only for a message that is there (`data.parent().exists()`) |

`<uid>` is the **Firebase Auth uid** -- the rules' `$mb == auth.uid` -- and not
the installation id from D114's tuple. The client takes the tuple and uses
both: `authUid` addresses the mailbox and is the message `sender` (P2.1's
template holds `sender == $mb`), `id` addresses the Keychain item.

**There is no third path, and the heartbeat is not one of them** (D113b): the
heartbeat is the orchestrator's write and this client only reads it.
`client.test.js` asserts the whole write set of a mixed scenario against this
table, rather than asserting each call's path on its own.

**The claim is enforced, not only observed** (the PR #604 review asked for
this). `write-path.test.js` is a scan over the app's source in the style of
P3.1's `src/boundary.test.js`: no file but `client.js` may call the store's
`write`, no file but the entry may import a `firebase` module or name a path
through `.ref(`. **What the controls actually are** (this paragraph named them
wrongly until the review's last round): every rule is proved against a planted
line in real code and against the same line as prose, and the not-vacuous
control -- "the allow-list is not empty for a pattern that matches nothing" --
covers the FIRST rule only, where `client.js` really does call `.write(`.
The other two rules match nothing in the tree at all today, which is the
test's own finding and not a claim of coverage: their allow-list names
`index.js`, the entry that will wire the adapter (P3.2/P3.3), and the test
asserts that emptiness rather than pretending it is a control. A second write
path added later fails this file rather than review.

## What every message carries

`{ id, sender, text, at, mac }` -- and nothing else. The text is **redacted
before it is signed** (D118) and before anything is written, so a secret in the
utterance is in neither the message nor the tag. The tag is P6.3's:
`hmacSha256(key, canonicalBytes(record, direction))` as lowercase hex, over the
record without `mac` and without `acked`, with the **direction** (`inbox` here)
inside the covered bytes, so a message reflected from another node does not
verify.

**Which of the two tags a record carries is the wiring's answer, not the
message's** (O6, task J5b). A client built with C2's `session` port signs with
the **device key**, through the port's `signMessage`, and writes `sig` -- the
same canonical bytes, the same direction, spelled as unpadded base64url of the
64 bytes Ed25519 produces (`{ id, sender, text, at, sig }`). A client built
without one writes D171's per-pairing `mac`, out of the keychain. Both are real
pairings -- a phone paired the old way has no session -- so the absence is not a
fault and does not throw; a session that **is** given and cannot sign is a wiring
bug and is refused at construction. The choice is made once, at the wiring, and
never per record, because the consumer's device node is what says which tag it
accepts: a phone that could pick per message would be a phone that could fall
back to the scheme O6 retires. A session whose `signMessage` fails (it signed
out, its key is gone) writes nothing and refuses as `key-unreadable` with the
field `session` -- the same code the unreadable Keychain gets, because it is the
same fault, and the field is what says which material to look at.

**The same wiring decides what the phone VERIFIES with** (O12, task J5c). A
session-paired phone holds no MAC key at all, so the consumer's replies and its
heartbeat are checked with the consumer's public key the pairing returned and the
app pinned, through an Ed25519 port (`verifySignature`, the same
`(signature, message, publicKey)` shape the licence verifier takes) --
`verifySig` in `mac.js`, `verifyMac`'s twin. The two arrive **with the session**:
a session without the key, or the key without the port, or either on a client
with no session, is a wiring bug and is refused at construction, because a phone
that signed one way and verified the other would drop every reply silently. A
forgery is reported against the field this phone's scheme reads -- `sig` for a
session-paired phone, `mac` for the old way -- so the owner is never sent to a
field their phone never writes. A MAC-tagged reply read by a session-paired phone
is a valid message the schema accepts and the pinned key cannot vouch for, and it
is dropped like any other forgery.

The **key is still never held by this directory's code.** It is read out of
platform secure storage through `SecretStore.use(accountId, 'macKey', fn)`, used
inside `fn` and never returned: `use` refuses a callback whose *result* carries
the material (`leaked`). No code path here has a variable holding the key, and
the read path is therefore the same one P3.1 already fenced. The device key is
not even a value here: `sigOf` is handed the session's own `signMessage`, so the
module sees a signature and never the material behind it. Nothing in this
directory prints anything (`console.` appears in no production file, and
`src/boundary.test.js` keeps it that way), and `client.test.js` asserts that no
write, report, refusal or pending entry contains the key -- and that a
session-signed write never asks the keychain at all.

**No unsigned write is ever ATTEMPTED.** With no key in the store (`no-key`) or
an unreadable one (`key-unreadable`), `send` refuses *before* the store is
called: the test asserts the store's write log is empty, not merely that the
write failed.

**A text nobody can sign is not a key problem** (the PR #604 review's finding).
`canonicalBytes` throws for the characters the two languages spell differently
-- U+2028 and U+2029, which Go's encoder escapes and JavaScript's does not, and
an unpaired surrogate -- so no tag can be computed for them at all. Inside the
key's callback that throw is indistinguishable from a Keychain that would not
open, and the owner would be sent to re-pair over a character in their own
sentence. `send` therefore asks `canonicalBytes` **before the key is touched**
and refuses with `unsignable` and the field it is about; the test asserts the
key was never asked for, nothing was written, and no id was recorded as used.
The neighbouring case is the schema's and keeps the schema's code: a control
character (U+0007, DEL) *is* signable, so the tag is made and
`validateMessage` refuses the record as `bad-character`, which is the reason
the sentence cannot be sent.

## What it verifies before it speaks

Every outbox message and the heartbeat are verified under the pairing's key
before a word is spoken or an ack written (the (b) tension's resolution):

* a message whose tag does not cover it -- a changed `text`, `at`, `kind`,
  `options`, `reply_to` or `agent` -- is **dropped**: not spoken, not acked;
* a message with no tag, or a tag that is not the schema's shape, is dropped
  with the **schema's own code**, because it is not a message;
* a node whose key and whose record's `id` disagree is dropped
  (`mismatched-id`): the template holds them equal, and a disagreement is the
  shape of a renamed write;
* a record whose `sender` is another mailbox is dropped (`wrong-sender`), which
  the phone checks itself rather than trusting the rules to have done it;
* an **unverified `reply_to` does not clear** the message being re-delivered:
  otherwise a forger could make the phone give up by naming the id.

`acked: true` is deliberately **outside** the signed bytes (`canonicalBytes`
omits it), so it is not a tamper case: the rules grant that child to this
mailbox's own writer, and the phone reads it as "I have already spoken this",
including after a restart, when it has no memory of its own.

## The double's read: a node named `__proto__` is a node

`store.js` is the thing every rule above is asserted against, so it has to
answer the way the database does, and one legal key is where plain assignment
quietly stops doing that. `__proto__` is a legal Realtime Database key --
`isDatabaseKey('__proto__')` accepts it and the schema's `keyField` does too,
and `paths.test.js` holds those two rules to each other -- and a listener hands
a subtree back with it as an **own** key, because the value it hands over is
what `JSON.parse` builds. An accumulator that assigned the child would instead
write *through* the key: one level up the node lands on `Object.prototype`,
polluting the whole test process and vanishing from the read; as a leaf it sets
the result's **prototype**, so the map has no own keys, `Object.entries` sees no
message, and the phone would never speak one the database had returned. The
double now defines every child (`own()` in `store.js`) and replaces a slot that
does not hold a container, which is what the database does when a write puts a
child under a scalar. Two tests in `store.test.js` and the consequence test in
`client.test.js` (a message in a `__proto__` node is read, spoken and acked),
with three mutations in the proof.

## Presence, and the one mapping between two modules

`poll({ awaited })` reads only the answers to those message ids, and checks no
other record's signature; what it returns is verified as ever.

`poll()` returns `presence: { state, verified, reason, ageMs, agents }`. A
heartbeat that is signed and fresh is `live`; stale and offline follow P1.4's
bands. A heartbeat that is **unsigned, wrongly signed or signed for another
node** is `offline` with `verified: false` and **no agent list** -- which is why
the tag covers `agents` too: an orchestrator that could announce itself without
a tag could announce itself as the agent the owner talks to.

Every `reason` is either P1.4's own or one of `PRESENCE_REASON`, and **P1.4's
refusal codes are neither** -- a caller that switches on `reason` never meets a
string the two lists do not contain. That is not a formality: `at: 0` is
schema-legal (`timestampField` refuses a *negative* timestamp and not zero) and
P1.4 refuses it as the shape of an unset counter, so a heartbeat this client has
validated and verified can still be one P1.4 will not judge. It is `offline`
(never `live`, and `verified: true`, because the tag is the orchestrator's) with
the reason `heartbeat-refused`. The last review round found the branch doing
that commented "unreachable" and handing out P1.4's `state.code`.

**The mapping is named and tested.** P1.4's rule reads `{ at, bootId }` and
refuses any other field; P6.3's schema writes `{ at, boot, agents?, mac }`.
`shared/mailbox-schema/README.md` records the difference as a **conflict for the
owner** and names a caller-side mapping as one resolution, so this module
exports `toPresenceHeartbeat(heartbeat)` -- `boot` to `bootId` and nothing else
-- and tests both sides of it: P1.4 refuses the schema's own fields, and the
same heartbeat is readable through the mapping. When the owner rules, this
function is the one place that changes.

## One pass at a time

`send`, `flush` and `poll` run on one queue, in call order, and never overlap.
The reason is the ack's own rule: the ack is written only **after** the speak, so
a second pass that starts while the first is still running reads the same
message unacked and would speak it again -- the owner hears the sentence twice,
which is the thing the order exists to prevent. A screen that polls on a timer
and again on a reconnect does that without meaning to. The queue is the client's
whole concurrency control and it carries no state of its own: a refusal comes
back to its own caller and leaves the queue settled.

## Retry, reconnect, and D118's TTL

`send` keeps the record it wrote. `flush` (and `poll`, which flushes first)
re-writes the **same record**, id and `at` included, until the outbox answers or
the message is older than `MAILBOX_TTL_MS` (72 h, the plan's O5 number). The
re-send being verbatim is the whole point: P1.1's ledger answers the second
arrival as a **duplicate** -- and a re-stamped record would be an `id-conflict`
instead, which `client.test.js` demonstrates with both. A message still pending
at the TTL is dropped and reported (`expired`), never retried for ever.

**The phone's 72 h is not the consumer's window** (corrected in the review's
last round, where this file and `client.js` both claimed the two were the same
number). `MAILBOX_TTL_MS` is D118's retention TTL and the phone's own bound on
how long it keeps trying. What the consumer **accepts** is P1.1's per-kind
window (D173): a prompt inside the prompt TTL (72 h), a command inside
`windowMs` -- the **6-hour replay window**, P1.1's own default. The records this
client **retries** carry no `kind`, so the consumer reads them as commands: a
retry made ten hours after the utterance is still attempted by the phone and
refused at the other end as a **replay**. (An action record is the exception,
and it is one because P6.10 never retries it: `send(text, {action})` writes it
with `kind: 'action'` and forgets it, so no second attempt of it ever meets
this window -- the consumer judges it by its action rules, not by the replay
one. So the sentence above is about what `flush` re-sends, and an action record
is never one of those.) The phone cannot know the consumer's window
(P1.1 takes it per state, and the phone is not its reader), which is why the
number here is the mailbox's and not the consumer's -- and why the test asserts
both numbers against their own modules rather than one window against the other.

**The id source's contract, stated because the client cannot enforce it across
runs.** Within one run an id that has already been minted is refused
(`id-conflict`) before anything is signed. Across runs (a restart, a second
client) the client cannot tell a re-used id from a lost acknowledgement: the
inbox is not readable by the phone, and the rules deny the re-write either way.
The write is then reported as landed and **the first message stands** -- so a
fresh id per utterance across restarts is the id source's job, and an id source
that repeats one silently loses the second utterance. That is a real limit, not
a footnote: the app's id source is D117/P3.2's, and this is the contract it must
meet.

## The offline gate (P6.10; D167, G21)

The SDK queues a write made while the device is offline and sends it on
reconnect. That is the hazard the functional-spec reconciliation names **G21**
-- "accepting messages into the void": a command spoken in a tunnel runs an hour
later, or arrives past the consumer's replay window and is refused silently --
and **D167** (the owner's, 2026-10-17) is that the app **never relies on that
queue**. `gate.js` is the decision; this file is what it does with it.

```js
connection.setOnline(false);
await client.send('cancel the docs refactor');
// { ok: false, code: 'no-connection', field: 'connection',
//   message: 'No connection. I have not sent that.', told: true }
client.unsent();   // [{ text: 'cancel the docs refactor', at: …, code: 'no-connection' }]
client.pending();  // [] -- nothing was queued
```

**Three rules, and each has its own test.**

* **Nothing is written, and the owner is told.** `send`, `flush` and `poll` ask
  the connection gate **before** any read, write, key read or speak, so nothing
  reaches the SDK and nothing reaches its queue -- and `send` asks it once more
  at the write, for the reason the M1 note gives below the three rules. **A `message` is present
  exactly when the GATE or the LICENCE refused and nowhere else, and that is the
  shape a screen may rely on.** A gated or lapsed `send` -- and only those --
  answers `{ ok: false, code, field, message, told }`: the sentence from
  `OFFLINE_SPEECH` for a `GATE_CODES` code, or from `LICENCE_SPEECH` for the
  licence's `licence-lapsed` (S6.3), one table per refuser, so this module and
  the screens that render it cannot end up saying two different things about one
  reason -- plus whether it was spoken. A refused `flush` or `poll` answers the bare
  `{ ok: false, code, field }` (`refuse` in `client.js`), with **no `message`
  and no `told`**: there is nothing honest to say and nothing to speak. A poll
  is a read and may run with no screen in front of it, so a sentence spoken
  from it would talk to the owner because a refresh failed; a flush reports by
  the pending records it could not deliver, and `OFFLINE_SPEECH`'s sentences
  ("I have not sent **that**") have no referent for a re-send of a record the
  owner already spoke. **And the bare shape is not the flush/poll shape alone**:
  every `send` refusal that the gate did not make is bare too -- `bad-text`,
  `too-long`, the redactor's **`redact-failed`**, `bad-clock`, `bad-id`,
  `id-conflict`, `unsignable`, `no-key`, `key-unreadable` (which is where the
  secure store's own `leaked` surfaces, through `keyRefusal` -- so the code a
  screen sees is never `leaked`), the schema's and the store's all come
  from `refuse` with no sentence attached, because those are failures this
  module has no decided sentence for and inventing one here would be this
  directory speaking for a screen. So the rule a screen must follow is: render
  `refusal.message` **only for a `GATE_CODES` code or for the licence's
  `licence-lapsed`**, and switch on `refusal.code` for everything else -- a
  screen that renders `refusal.message` for a refused flush, or for a refused
  too-long utterance, renders nothing, which is the bug this paragraph exists to
  prevent. The licence's sentence is `licence/state.js`'s and not this
  directory's, for the reason `gate.js`'s is not: the state module owns what the
  owner is told about a lapse, and two tables that render one reason are two
  tables that drift.
* **`send` asks the presence gate too**, over the **last poll's heartbeat,
  re-judged at the moment the owner speaks** -- not the verdict the poll
  computed. **It is asked twice, the second time at the write** (the review's
  M1): the first ask keeps the id, the key and the tag from happening at all,
  and the second one catches a connection that went while the Keychain was up.
  An unobserved consumer (`null`) is a refusal with its own code -- see the M2
  note below. A consumer that was live five minutes ago and has gone quiet since
  is `stale` now, and the sentence is refused. `flush` and `poll` deliberately
  do **not** ask it: presence is what a poll *observes*, and refusing to look
  until the observation is good is a circle. Re-delivering a record already in
  the outbox is not the hazard -- P1.1's ledger answers it as a duplicate, and
  its window refuses it if it is too old.
* **An action record is never queued.** `send(text, { action })` writes D169's
  record once: it is not in `outbound`, so `flush` cannot re-send it, `pending()`
  cannot offer it and `unsent()` does not keep its text. A write that did not
  land is reported, with the message's id. Only a person tries again: sending the
  same action id writes the same record, so it is carried out at most once.

**Where the presence half of the gate comes from.** `poll()` is the only thing
in the app that looks at the heartbeat, and it leaves the **raw look** behind
(the read's result, the validated heartbeat and the tag verdict), not the
presence it produced. `send` re-runs `presenceOf` over it with the current time,
which is why a stale consumer is caught by an ordinary send and not only by a
`poll` that happens to be in flight.

**An action that is gated offline is refused and NOT kept** -- the two rules meet
there: nothing is written, and there is no unsent text either, because resending
a destructive command means confirming it again.

## The lapse (S6.3; D436, T12)

The licence has its own refuser here, and it is the only one that is not about
the network. `docs/lapse-read-only/spec.md` §4.2 is the table, `state.js` owns
it, and this client is where it is enforced -- because `send` is the app's one
write path (D113), a lapse enforced anywhere else would be one a caller could
walk around. It runs **before the connection gate**: both can be true of one
utterance, and the licence's sentence names the way out (the key screen, which
is never gated) while "try again when you are online" cannot help someone whose
next launch is refused whatever the connection does.

```js
licence = { at: async (now) => ({ state: 'lapsed', claims: null }) };   // S6.3's port
await client.send('launch the docs task', { verb: 'launch' });
// { ok: false, code: 'licence-lapsed', field: 'licence',
//   message: 'The Fugaro subscription has lapsed. I have not sent that. …', told: true }
client.unsent();    // [{ text: 'launch the docs task', … }] -- kept, and never queued
await client.send('cancel the docs refactor', { action: actionRecord });
// { ok: true, … }  -- T12 keeps the cancel, and the kill switch, and every message
```

* **What it refuses is a CLASS, not a command.** The client asks `writeOf` what
  the utterance will do -- the `verb` a caller classified a message as, or the
  action record it carries -- and `state.js` answers, so a command nobody has
  written yet cannot slip past. **The verb has to be handed in** (`options.verb`)
  because D162's launch travels as an ordinary message: at this layer a launch
  and a question are the same bytes.
* **A kept write is never read at all.** A message, a cancel and the kill switch
  are kept at every state, so the licence store is not opened for them
  (`lapseRefusalAt` in `state.js` decides that, beside the set it is about).
* **No port is the unenforced product, and it is the default.** A client built
  without `licence` refuses nothing: there is nothing to enforce with until the
  app has a verifier and a key service (D523), and a release that had not wired
  one must not refuse a launch on a state it never read. A port that cannot be
  asked (anything but `{ at }`) throws in the constructor, like every other port.
* **A screen with a refusal of its own ASKS first, and the licence's answer
  wins.** `licenceRefusal(text, options)` is the licence's answer for one write
  and nothing else: it mints no id, touches no key and does not reach the store,
  and it answers `null` -- "the licence has no opinion" -- for a kept class, a
  state that keeps this write, or a client built with no port. It exists for the
  voice screen, whose own offline pre-check sits in FRONT of `send` (it has to,
  or a write would escape while P1.4 says offline) and would otherwise answer
  "the orchestrator is offline" for a licence's reason -- the masking §5.7 and
  §4.4 forbid, which sends the owner to wait for a network that is not the
  problem. A screen cannot make the licence's refusal itself (the lapse is
  decided here and nowhere else), so it asks the write path and returns what it
  is told, recorded as the client's refusal rather than as its own. The question
  classifies the write it is asked about exactly as `send` does, and reports a
  refusal the same way -- spoken, and the text kept as `unsent()` for a message.
* **A refusal is a sentence, from the licence's table** -- see the gate's
  refusal-shape rule above, which now names both refusers.

## A job command from the phone (J4; D2787, D162, D169; typed by O10, J5b)

`sendJob(session, request)` sends a **start** or a **cancel** and nothing else:

```js
await client.sendJob(session, { verb: 'launch', text: 'fix the flaky test', record: launchRecord });
await client.sendJob(session, { verb: 'cancel', text: 'Cancel run run-42.', record: actionRecord });
```

The composition is `shared/command`'s `jobWrite`, which makes a start O10's **typed launch action**
-- the mode it would start in, the repository alone, no confirmation -- and a cancel D169's action
record, each passed through as its builder built it (`{ action: record }`). It is pure, so a screen
can ask it what to draw; the write is here, so redaction, the lapse, the gate, the tag, the schema
and the store stay in one place and there is still one write path. A refusal from `jobWrite` comes
back in `send`'s own shape (`{ ok, code, field }`).

The **record is the caller's**: for a cancel, P6.2's confirmation machine's; for a start, the start
button's, which is the only place that knows the repository (the session carries an opaque project
id, not a repository name). J4 sent a start as an ordinary message, because J5a had not landed; a
start now always carries the typed record, so a reader that predates the verb refuses it
fail-closed.

The `session` is C2's port value and only its `role` is read: a viewer's start and cancel are
refused before anything is minted, which is the phone hiding what its session cannot do. That is a
display claim and not an authorisation (F14, D2791) -- the P5.1 consumer refuses a viewer
independently with `internal/access`, and nothing a role claims here can grant what the roster has
not. **The port the CLIENT is wired with is a different question** and may be the same value: O6's
`signMessage` is what this client signs its own records with, and the role is what a screen may
send.

## The limits of the gate, named

**No observation is not a licence to send, and this is the review's M2.** D167's
two conditions are "no connection" and "the consumer stale or offline", and
`presence === null` -- no poll has looked yet -- is neither of them. **The gate
fails closed on it anyway, with its own code** (`consumer-unobserved`, and its
own sentence: "I have not heard from the orchestrator yet"), because a gate that
sends on "probably fine" is the gate G21 is about and D167 is SECURITY-SENSITIVE
precisely so that the doubtful case is the refusing one. The cost is named and
is the whole of it: a phone must have completed **one poll** before it can
speak, which is the state it is in within one heartbeat interval of pairing --
and `poll` is a read, so it asks for no permission the phone does not already
have. The unobserved refusal is `send`'s alone, like the presence half it
belongs to: `flush` and `poll` ask the connection half only
(`evaluateConnection`), because presence is what a poll *makes*.

**What the gate cannot do, and does not claim to do.** It is an observation of
the connection and of the heartbeat, not a lock. The gap between the gate and
the write is therefore closed as far as a port can close it: the gate is asked
**twice**, once at the top of `send` (so that an offline phone mints no id, reads
no key and makes no tag) and **again immediately before the write** (the review's
M1), because the key read in between is a Keychain on a device and a connection
can go while it is up. A connection that drops between the second ask and the
write is still a write the SDK will hold -- there is no port method that could
see that, and the plan's own wording is "pending writes are cancelled **or never
issued**": this module takes the second half, by never issuing. The
alternative -- a `cancelPending()` on the database port, and the client calling
it before every write -- would widen P3.6's two-method port to guard against a
race it cannot detect anyway, and `store.js` keeps the SDK's cancel on the double
(`cancelPending`, tested) precisely to show what is NOT being relied on. An
unobserved phone that has not polled is refused by the same pair of asks: the
second one is not a second chance for a state the first one refused.

**The unsent list grows, and nothing retires an entry.** `unsent` is an
append-only array in the client's closure: one entry per gated utterance, for
the life of the process, with no bound and no way for a screen to drop one --
the client object is frozen to eight names (P3.6's contract test holds it
there), and none of them removes an entry. It is named here rather than left to
be found, and the bound that exists is only a practical one: an entry is one
utterance's text (`TEXT_MAX`, 4096 characters, one entry per push), the list is
in memory and dies with the app, and it only grows while the phone is offline
and the owner keeps speaking. Two things follow. First, this is a **screen's
decisions and not this module's**: P6.9's text screen and P6.12's voice screen
own what "resend" and "discard" do, and a retire affordance added here would be
this module inventing an owner-facing verb nobody asked it for -- P6.10's write
set is the plan's two paths and nothing else. Second, the accumulation is
genuine and is the reason `pending()` (bounded by D118's TTL and drained by
`flush`) is a different list from this one: `pending` is the phone's retry
queue, and `unsent` is the owner's text, which this module deliberately never
sends on its own. If a later task wants a bound here, the honest one is a
retire method beside `unsent()` -- not a cap that silently drops the sentence
the owner was about to resend.

## Two known limits, named rather than left to be found

**The phone does not check how old a message in its outbox is.** A message that
verifies under the pairing's key is spoken whenever it arrives, whatever its
`at` says -- a correctly signed outbox record stamped a year ago is read out
(probed, not assumed, in the PR #604 review). The client does not drop it, and
that is a decision rather than an oversight: `at` is D117's server-anchored
time; P1.1's ledger is the authority on what is too old for the consumer to act
on, and its window is per-kind (D173: `windowMs`, 6 h by default, for a
command; the prompt TTL for a prompt); and the mailbox's own retention is
D118's 72 h, which is `MAILBOX_TTL_MS` and this phone's retry bound rather than
anybody's acceptance window (the number this file and `client.js` both
mis-stated until the review's last round), so an age rule here would be a
number this module has no authority for: the phone reads what the consumer
wrote, and nothing in the mailbox says which window that record's own kind is
under. **What a replay actually requires is the consumer's identity**:
P2.1's template lets only `CONSUMER` write `outbox`, and only with
`!data.exists()`, so a message cannot be planted or re-planted there by anyone
who can read the phone's mailbox. If the owner wants the age rule on this side
as well, it is a small change (drop an outbox message older than
`MAILBOX_TTL_MS`) and it belongs to whoever owns D118's window next.

**`acked` is outside the signed bytes** (P6.3/D171: `canonicalBytes` omits
`mac` and `acked`, and the phone reads `acked: true` as "I have already spoken
this"). The rules grant that one boolean child to the mailbox's own writer, so
anyone who can mint a token for this uid -- the launcher, which by D114's design
holds the same operator identity -- can pre-ack a genuine message and the phone
will never speak it. **That is a limit of the design, and it is the shallow one
on purpose**: pre-acking *hides* a message; it cannot make the phone act, speak
a sentence of the attacker's, or make the consumer do anything, because every
record the phone reads is verified under the pairing's key and every write it
makes is signed by it. The alternative -- putting `acked` inside the tag -- is
not available: the ack is written after the tag was made, and a launcher that
could not ack could not release a prompt either.

## The audio stub (P3.4 has merged; P3.5 wired this client to it)

P3.4 (`mobile/src/audio/`, the AudioIn/STT/TTS interfaces and their fakes, PR
#592) landed after this task: it had no directory in the tree when P3.6 was
written, and this task may not depend on code that is not on `main`. **It has
since merged with this change** -- `mobile/src/audio/` is the tree's now -- and
**P3.5 has since wired the two together**: `mobile/src/voice/speaker.js`'s
`createPipelineSpeaker({ pipeline })` is the adapter the voice screen hands the
client, so a built app speaks through P3.4's pipeline and the client never
learns what is behind the port. The port itself stays this module's own -- the
mailbox module keeps its `MemorySpeaker`, and merging the two into one would be
a second way to speak. So `speaker.js` is a one-method seam of this
task's own -- `speak(text, speech?)` returning
`{ ok: true }`, or `{ ok: false, code, field }` with a code from
`SPEAK_CODES` (`bad-text`, `speak-failed`) -- with `MemorySpeaker` as its
double. The optional `speech` is the client's word on WHAT it is saying, and it
is provenance rather than audio: the client speaks two things over this one
port, a reply it read out of the outbox and -- when the owner's message was not
sent -- the refusal sentence it looked up in `gate.js` or `licence/state.js`
(S6.3), and `REFUSAL_SPEECH` is how a port that keeps the conversation
(`src/text/transcript.js`, X1/D2788) tells them apart without reaching into
either table. A port that keeps no conversation ignores it, as the pipeline
adapter and `MemorySpeaker` do. (The refusal shape was written as `{ id, code }` here until the
review's last round; that is the shape of the client's own `unspoken` list,
which names the message the refusal is about, not the port's.) What
P3.6 needs from it is exactly one thing: **whether the utterance was spoken**,
because the ack is written only after it was. Voices, queues, barge-in,
interruption and latency are P3.4's and P3.5's, and none of them is here.
`speaker.js` is the file that goes, and its `MemorySpeaker` is what the P3.4
fakes replace in a built app -- P3.5 did that wiring; this module still defines
the port and does not reach for the pipeline itself.

The **secure store is not stubbed**: P3.1 is merged and its `SecretStore` is
reused, with one addition (below).

## The one file outside this directory this task touched

`mobile/src/accounts/secure-store.js` gained `SecretStore.use(accountId, item,
fn)`. The reason is the boundary fence rather than convenience: `reveal(` is
allowed in only three files (`secret.js`, `secure-store.js` and
`src/session/devicekey.js`), none under `src/mailbox/`, so this directory
**cannot** read the MAC key itself, and widening that allow-list to a file that
signs inbox messages would be the wrong trade. `use` is the narrow
alternative -- the material is handed over for the duration of one callback and
a result that carries it is refused (`leaked`), with seven tests of its own.
P3.6 is the task that needed it; the PR says so.

**What that fence counts as a leak was fixed in the last review round.** It
searched every result for the material as a substring, and the value this
directory's callback returns is the 64-hex tag it made *with* the key -- so a
short key's characters turn up inside it by chance and every send was refused
as `leaked`, which `keyRefusal` reports to the owner as `key-unreadable`. The
fence now searches for material of at least 16 characters anywhere and, below
that, only for an occurrence that stands on its own rather than inside a longer
word: a coincidence is always inside the run the value is made of. Both halves
are tested there, and the coincidence case again in `client.test.js`, where the
cost of the false refusal is a phone that cannot speak.

## The mutation proof

```sh
mobile/src/mailbox/mutation-proof.sh     # 76 guards, one planted bug each
```

Every mutation disables exactly one guard and must make that guard's own suite
fail: `client.js` and `client.test.js` for most of them -- and, since S6.3,
`src/licence/state.js` with `state.test.js` for the lapse's table (the kept set
that closes, the kept write that is never read, and a key state the table has
not learned) and `src/licence/index.js`
with `verify.test.js` for the door (the rules it must not hand a screen) --
and, since the fix round for PR #604, `mac.js` with `mac.test.js` (the tag
comparison), `store.js` with `store.test.js` and, for the read's own-key rule,
with `client.test.js` (its consequence for the outbox), and `src/app/root.js`
with `write-path.test.js` (the one-write-path scan), each mutation naming its
file and its suite. **Since P6.10 two more files carry guards of their own**:
`gate.js` with `gate.test.js` (a connection that is not `true`, a consumer that
is not verified, the unobserved refusal, and `clock-differs` keeping its own
reason) and `connection.js` with `connection.test.js` (the double's constructor
is no more generous than the gate). **Three more carry the launch's
classification**, which is the one thing a lapse cannot recover on its own: a
launch and an ordinary message are the same bytes in `send`, so the verb the
confirm machine decided is threaded from the screen to the write path --
`src/text/input.js` with `input.test.js` (the typed launch) and
`src/voice/dialogue.js` and `src/voice/screen.js` with `screen.test.js` (the
spoken one, through P6.12's dialogue) -- and **the fourth is that same screen's
offline door**, where the licence's answer has to beat the screen's own (the
masking §5.7 forbids), with `screen.test.js` again. (The licence question's
own classification is a `client.js` guard, proved against `client.test.js`.)
The store's SDK-queue guard is the one
mutation proved **twice** -- against `store.test.js` and against
`client.test.js` -- because "the SDK queue would have noticed" is the control
the client's own claim rests on. It finds a working node rather than assuming
one (the base carries no node: it comes from PATH or mise), runs a positive
control (the
pristine suite passes, over tests that ran) and a negative control (a `refuse()`
that always succeeds must be caught) before any verdict is trusted, and asserts
each pattern matched exactly once so a stale script is `APPLY-FAILED` rather
than a claim.

| Mutation | Went red |
| --- | --- |
| `refuse()` always succeeds (negative control) | most of the file |
| the fresh-id guard drops (`minted.has(id)`) | `an id that has already been used is not used twice` |
| the tag is made for `outbox` instead of `inbox` | `the message it writes is exactly the five fields, tagged over the schema's bytes` |
| the tag is a placeholder `'f'.repeat(64)` | the same test |
| the registration's tag is a placeholder too | `a registration is one signed message in the inbox, and it queues nothing` |
| the text is signed **before** redaction | `the tag is over the REDACTED text` |
| the message is written to the outbox path | `one utterance is one message, with a fresh id each time` |
| `exists` is treated as a failure in `send` | `a send whose message is already there is landed, even after a restart` |
| `flush` re-stamps the record with `now` | `a write that does not land is kept, reported, and re-sent byte for byte` |
| D118's TTL check drops | `a message still pending at D118's TTL is dropped and reported` |
| the outbox tag is not verified | the six tamper cases and `a tag made for another node` |
| the heartbeat tag is not verified | `an unsigned heartbeat ... is offline with no agents` |
| a read for awaited answers checks every record | `a read for awaited answers verifies those alone, and still believes only a signed one` |
| the sender is not checked | `a record whose key and id disagree, or whose sender is another mailbox` |
| a failed speak still acks (the `continue` drops) | `it acks nothing it has not spoken` |
| the `spoken` set stops suppressing a second speak | `an ack that did not land is retried, and the message is not spoken a second time` |
| the `acked === true` guard drops | `a message this phone acked in an earlier run is not spoken again after a restart` |
| the queue is bypassed (`serial` calls the pass directly) | `two polls in flight together speak the message once, not twice` |
| the pre-key `unsignable` check drops | `a text nobody can sign is refused as unsignable, and never as key-unreadable` |
| the schema validation before the write drops | `a control character is refused with the schema's reason, and nothing is written` |
| a `raw` write function is added to the client object | `the client object is exactly its eight names, and nothing else is on it` |
| `sameTag` compares only the first eight hex characters (in `mac.js`) | `a tag that differs only past the eighth character is refused too` |
| a read's node is assigned instead of defined (in `store.js`) | `a node named `__proto__` is an own key of the read, and pollutes nothing` -- and, run against `client.test.js`, `a message in a node named `__proto__` is read, spoken and acked like any other` |
| an intermediate container is assigned instead of defined (in `store.js`) | the same test (the pollution half of it) |
| a second write path is planted in `src/app/root.js` | the three rules of `write-path.test.js` |
| `flush`'s clock refusal drops (last review round) | `a clock that is not a time is refused by flush and by poll, and nothing is done first` |
| `poll`'s clock refusal drops | the same test |
| `poll`'s key refusal drops (`!verdicts.ok`) | `poll without a usable key is refused before it speaks or acks` |
| the `exists`-as-landed guard drops in `flushMutating` | `a message that is already there is a landed write, not a failure` (its planted-value half is what shows the re-write landed) |
| the read's `validateMessage` drops (a record the schema refuses is verified anyway) | `a message with no tag, and a tag of the wrong shape, are dropped` |
| the heartbeat mapping's field guard drops | `the one mapping between the schema's heartbeat and P1.4's rule is named and tested` |
| a P1.4 refusal is handed out as the reason (`state.code`) | `a signed heartbeat P1.4 will not judge is offline for this module's own reason` |
| the double's ack is classified by suffix alone (in `store.js`) | `only a message's own `acked` child is an ack: an id of `acked` is a message` -- and, run against `client.test.js`, `a message whose id is `acked` is a message in both directions` |
| the leak fence treats any occurrence as a leak (in `secure-store.js`) | `the fence catches the material coming out, not its characters coinciding` -- and, run against `client.test.js`, `a pairing key short enough to turn up inside its own tag still speaks` |
| **The offline gate (P6.10)** | |
| the connection gate in `send` is asked at all | `with no connection nothing is written, and the owner is told why` -- and, for the other half of D167 (nothing is delivered LATER either), `a gated utterance is not delivered when the connection comes back` |
| `send` judges the last poll's heartbeat again, at the time the owner speaks | `a consumer that has gone quiet since the last poll refuses the sentence` |
| the poll keeps its observation for the gate | the same test |
| the refusal speaks the sentence (the owner is TOLD) | `with no connection nothing is written, and the owner is told why` |
| a gated utterance is kept as unsent text | the same test |
| a gated ACTION is not kept as unsent text | `a gated action is not kept as unsent text either` |
| an action record is recognised as one | `an action record is written once and never queued` |
| an action that landed is not put in the outbox queue | the same test |
| an action whose write failed is not queued for a retry | `an action whose write did not land is not retried by itself` |
| an action sent again is the same record | `the same action sent again is the same record, and another under its id is refused` |
| `flush` writes nothing with no connection | `flush writes nothing while the connection is down, and keeps what it has` |
| `poll` does nothing at all with no connection | `an offline poll does nothing at all, and hears nothing` |
| a send refusal the gate did not make carries no sentence either | `a sentence comes from the gate alone, and every other refusal is bare` |
| a refused `flush` carries no sentence to render or to speak | the same test |
| a refused `poll` carries no sentence to render or to speak | the same test |
| the double's constructor is no more generous than the gate (in `connection.js`) | `the constructor is no more generous than the gate` |
| a connection that is not `true` is offline (in `gate.js`) | `no connection refuses whatever the consumer looks like` |
| a live consumer must be a VERIFIED one (in `gate.js`) | `a presence that is not evidence of a live consumer refuses` |
| an unobserved consumer IS a refusal (the review's M2, in `gate.js`) | `a connected phone that has observed nothing refuses, and says which nothing it is` -- and, at the client, `before anything has been observed the phone refuses, and then sends once it has looked` |
| the connection half can be asked on its own (what `flush` and `poll` ask) | `the connection half can be asked on its own: it is what flush and poll ask` |
| the gate is asked at all before the key and the id, and nothing is written | `the connection is asked before the key is, and before anything is written` |
| the gate is asked AGAIN at the write (the review's M1): a connection that goes while the Keychain is up is caught | `a connection that goes while the key is being read is caught at the write` |
| a client with no connection port is built, and refuses to send (the review's BLOCKER) | `a client built without a connection refuses to send, and says why (the review's BLOCKER)` |
| a clock that disagrees is its own reason, not offline's (in `gate.js`) | `a live, verified consumer may be sent to, and nothing else may` |
| the store's SDK holds a write made with no connection (in `store.js`) | `a write made with no connection is held, not refused, and not stored` -- and, run against `client.test.js`, `the client never relies on the SDK's offline queue: nothing is ever issued` |
| **The lapse (S6.3)** | |
| the lapse refuses the writes it does not keep | `after the grace a launch is refused, and nothing is minted, signed or written` |
| the lapse is asked about the ACTION RECORD, not only about the verb | `after the grace a merge is refused, and a confirm of one, while a cancel is written` |
| the licence's refusal is spoken in the licence's own words | `after the grace a launch is refused, and nothing is minted, signed or written` |
| a refused action is not kept as unsent text at a lapse either | `after the grace a merge is refused, and a confirm of one, while a cancel is written` |
| the lapse is asked BEFORE the connection | `after the grace a launch is refused, and nothing is minted, signed or written` |
| a licence port that cannot be asked is a wiring failure | `a licence port that cannot be asked is a wiring failure, like every other port` |
| a kept write is kept without reading the licence store (in `src/licence/state.js`) | `the write path reads the port for the writes a lapse could refuse, and never for the ones it keeps` -- run against `src/licence/state.test.js` |
| the kept set is closed: a write it does not name is refused at a lapse (in `src/licence/state.js`) | `a lapse keeps the message, the cancel and the kill switch, and refuses the launch, the merge and the configuration` -- run against `src/licence/state.test.js` |
| a key state the table has not learned is read as working (in `src/licence/state.js`) | `a key state this table has not learned reads as the lapse, and refuses the launch` -- run against `src/licence/state.test.js` |
| the lapse's rules are reached from a second file (a plant in `src/app/root.js`) | `the lapse's rules are reached by the write path alone` |
| the door hands a rule out to every screen (a plant in `src/licence/index.js`) | `the door hands out the state's names and none of the write path's rules` -- run against `src/licence/verify.test.js` |
| the typed launch does not take its classification to the write path (in `src/text/input.js`) | `a launch on a lapsed licence is refused by the client, and never written` -- run against `src/text/input.test.js` |
| the spoken launch is handed to the sink without its classification (in `src/voice/dialogue.js`) | `a spoken launch on a lapsed licence is refused by the client, and never written` -- run against `src/voice/screen.test.js` |
| the screen swallows the classification it was given (in `src/voice/screen.js`) | the same test -- run against `src/voice/screen.test.js` |
| the licence question classifies nothing, so every write reads as chatter | `the licence can be asked about one write without writing it, which is what a screen asks first` |
| the offline pre-check answers before the licence does (in `src/voice/screen.js`) | `offline and lapsed at once: the licence answers this door, and the network does not` -- run against `src/voice/screen.test.js` |

Two of those mutations **survived** when the proof was first run, and both were
fixed rather than argued away -- the two guards had no test that could tell them
from their absence:

* `exists`-as-landed in `send`: the case only arises after a **restart** (a
  fresh client with an empty `minted` set re-asking for an id whose write
  landed, which the rules then deny). That test now exists. Within one run the
  `minted` guard makes it unreachable, which is why the first pass of tests
  missed it;
* the `spoken` set: a message is only re-spoken in the same run when the ack
  write **failed**, since the ack is otherwise the `acked` flag the next poll
  reads. That test now exists too, and it is the one that says why the set is
  there at all -- the owner must not hear the same sentence twice.

## What is not verified here

* **No real database and no deployed rules.** Everything runs against the port's
  double (`store.js`), which models the two rules that a re-send meets
  (`!data.exists()` on a message, `data.parent().exists()` on the ack, at the
  one position the template has that rule -- `outbox/$msg/acked`, so an id of
  `acked` is an ordinary message) and, since P6.10, the SDK's **offline write
  queue** (`setOffline`, `pendingWrites`, `flushQueue`, `cancelPending`), which
  is not a rule of the tree at all but a behaviour of the client library -- and
  nothing else -- no auth, no durability, no listeners, no quota. The deployed
  rules are checks **81/82**, owner-run, and none of them is run here.
* **No deployment, and the template's allow-list is newer than any deployed
  one.** This client signs every message because the plan's P3.6 entry requires
  it (P6.3 and P6.4 "require `mac` on every inbox message, so P3.6 must
  sign"), and `shared/mailbox-schema` is the merged authority for the record's
  shape. The template in `internal/budget/rules/rules.json.tmpl` now agrees
  with it: P6.4 merged on 2026-10-18 and its inbox and outbox message nodes
  require `id`, `sender`, `text`, `at` **and `mac`**, and carry `kind`,
  `agent`, `options`, `reply_to` and the action record with `$other: false`.
  What is *not* true is that anything is running it -- the template is a
  template, and the deployed rules are checks **81/82**, owner-run and not run
  here -- so a reader pointing this client at a project whose rules predate
  P6.4 would still see the write refused. That is a sequencing fact about a
  deployment, not a defect in this module. `store.js`'s double deliberately
  does not model a field allow-list either: the shape is the schema's rule,
  and P6.3's tests hold it.
* **The Realtime Database adapter does not exist yet, and neither does the
  connection's.** `store.js` is the port and its double, and `connection.js` is
  the second port P6.10 adds; both real adapters are `mobile/index.js`'s wiring,
  and there is no test for either because there is no file. What the connection
  adapter owes is stated in `connection.js`: it must be the SDK's own "would this
  write be sent" flag, and not a second opinion from the network stack.
* **Metro, and the `shared/` imports.** This directory imports
  `../../../shared/mailbox-schema/index.js`, `../../../shared/presence/index.js`
  and `../../../shared/digest/redact.js` -- the app's own modules and the shared
  package, which `src/boundary.test.js`'s D119 rule allows. Node resolves them
  (the tests run) and **Metro does too**: `mobile/metro.config.cjs` adds the
  repository root to `watchFolders`, so `npx expo export` bundles them -- the
  entry the earlier revision of this bullet said no task had added. Still not
  seen: **`expo start`**, so the dev server's half of that wiring is unverified
  (`mobile/README.md`, "What is not verified here").
* **The simulator (P1.5) is not used as this client's other end.** P1.5 signs
  nothing (`PLACEHOLDER_MAC`) and sets no `reply_to` (`replyId(id) = 'r-' + id`),
  so it can neither produce a message this client will speak nor answer one it
  sent. Its ledger is used where it is the right authority -- P1.1's `step`, in
  the reconnect test -- and the outbox fixtures here are signed by this
  directory's own `macOf`, which is P6.3's implementation and vector-tested.
  **A message this client sends is therefore never answered end to end in CI**:
  the "clears the pending message" path is tested with a locally signed `answer`
  record, not with the consumer.
* **Demo mode (the owner's ruling of 2026-10-19) reuses this module and forks
  nothing.** `src/demo/` drives THIS client over THIS port double, with the
  consumer's side delivered into the tree by `MemoryMailboxStore.deliver` --
  the other end's write, which is not a phone write, is not recorded in
  `writes()`, and so keeps the one-write-path scan (`write-path.test.js`) a
  statement about the client. Its tags are made by this directory's own
  `macOf`, for the reason the bullet above gives: the simulator signs nothing,
  so it cannot be the demo's other end either (`src/demo/transport.js` says
  so at the code). Nothing in this directory knows the demo exists.
* **P3.4's audio and P3.5's voice screen are not here.** `speaker.js` is the
  stub described above -- the interface P3.6 needs and no more. Nothing in this
  directory records audio, transcribes, or decides when to speak.
* **The rendering.** `pending()` (what the outbox has not answered) and
  `unsent()` (what the offline gate refused, D167's "unsent text the user can
  resend") are what a screen shows. The text screen (**P6.9**) and the voice
  screen's offline state (**P3.5**, **P6.12**) are other tasks; nothing here
  draws anything. What the gate DOES give them is the sentence, in
  `OFFLINE_SPEECH`/`offlineSpeech`, so that a screen says the same thing the
  phone said out loud.
* **The key's own handling on a device.** That `expo-secure-store` returns the
  item, that the Keychain is locked when the app is backgrounded, and that a
  read fails then, are P3.1's port and P3.1's tests; here the key arrives
  through a `SecretStore`, and the "never logged, never in plain storage" claim
  is P3.1's, re-asserted at this seam (no write, report, refusal or pending
  entry carries it).
