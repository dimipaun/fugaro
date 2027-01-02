# The published policy, across versions

The published policy node (`config/policy/shared` in the project's Realtime
Database) carries a `version`. That number is the shape its reader understands,
and it moves when a release changes what a reader must *enforce* — not when a
field is merely added. `internal/projectpolicy/version.go` holds the number, the
versions this Fugaro writes and the reader that reads them.

A node written in an older version is not a node this Fugaro can use: its
reader refuses it rather than acting on half of it. And until 0.15.0 the only
way forward was `fugaro project policy publish --delete` followed by a fresh
`fugaro project policy publish` — a deletion, and one that loses every field
the owner had edited into the node by hand (`allow_repos`, `clone_urls`,
`routing`, job shapes, accounts, blocks no release models).

## What `fugaro update` does to an older node

`fugaro update` migrates the node **in place**, never
deleting it:

1. it reads the node and the ETag it was read at;
2. it runs the migration chain (`projectpolicy.Migrate`), which moves the node
   forward one version at a time and reports, for each step, what it changes
   and what it keeps — every top-level key but the version is kept as it is,
   read off the node rather than listed by the step, so a block the owner wrote
   by hand comes back byte for byte;
3. a version this Fugaro does not understand is refused untouched: a node
   written by a *newer* Fugaro says so, and a node this Fugaro has no step for
   and no refusal for cannot happen (a release that raises the version ships
   its step — see `docs/release.md`'s checklist);
4. a step whose node needs a member the *node alone* cannot state says so in
   its report. That is the `bitbucket_token` block: it is derived at publish
   from `project_secrets.bitbucket-token.allow_data_to` in the project's local
   config, together with the `bitbucket_api_roots` allow-list. The stage
   derives both from the local config with the publisher's own functions and
   patches them into the node **before** migrating it, so the operator is not
   sent back to a republish they do not need. It does that whether or not the
   migration would have refused: a node whose job shapes mount no Bitbucket
   credential migrates cleanly without the block, and the runs that read the
   migrated node afterwards would fail closed on a block a publish would have
   written. Only a member the node does not already carry is written, so a
   block the owner narrowed by hand is not the local config's to replace. A
   project whose local config states none derives nothing, and a node that then
   cannot be read fails closed;
5. it prints **one diff** — what each step changes, what is kept as it is, what
   was derived from the local config — and writes the node back with the ETag
   it read. A person at a real terminal types nothing, and with no terminal and
   no coding agent (cron, a pipe) a write that loosens nothing is published with
   one line; on a managed project
   `--ask` puts the question back for a write that does not loosen. In the
   owner's own session `fugaro update` writes whatever runs are in flight
   (`docs/design/update-in-flight.md`); a coding agent's session is refused
   while runs are in flight. A write that leaves the node **looser**
   than the node it replaces — a ceiling raised or removed, a wider
   `budget.allowed_models` — is said apart, because that is the node every run
   of the project is admitted by. At a real terminal the stage names the member
   that loosens and writes it, with no prompt. With no terminal (cron, CI) it
   writes only the release's migration of the published node and prints one
   line naming `fugaro update` at a terminal, which publishes the rest; if the
   migrated node needs a block only the local config can derive, it writes
   nothing. A grant, and the account the owner just chose with the command they
   typed, are written either way; but a command with no terminal, outside a
   coding agent's session, publishes only the grant or the account choice it
   names (D4960). **In a managed project** a person at a real
   terminal reads one note line instead, and the member that loosens is read
   in the diff above it — the owner's ruling of 2026-11-06. A project's
   **first** node is that case too: the write replaces and deletes nothing, its
   document is entirely the person's own local config, and the diff above the
   note names every member the node is created with. The first publish that
   keeps its own confirmation is the one whose allow-list admits no
   repository, because that node stops every run of the project from the
   moment it lands: only `--ask` asks it, and a session with no terminal, a
   coding agent's, `--non-interactive` or `--json` is refused. The comparison
   `settings set` makes decides what loosens, so a ceiling raised is judged the
   same way whichever of the two doors writes it.

   Every other member that differs from the published node, put through the
   release's migrations alone, loosens too: a member with no comparison of its
   own (`model_prices`, `routing`, `review_floor`, `verifier_accounts`, a new
   one) fails closed, derived members included. The image members
   (`image_catalog`, `image_map`, `repo_images`, `workflow_images`) are exempt.

   With no terminal and outside a coding agent's session, a command publishes
   its own edit of such a member (D4960): what differs between the node the
   config it wrote over would publish and the one it now would, entry by entry,
   and a list is the node's, plus what the command adds, minus what it removes.
   What was already waiting is cut beside it, grants and the other fields of a
   waiting entry it edits included (but a new provider keeps its
   `allow_data_to`: an absent one admits every repository), and a ceiling
   or anything else a comparison reads is not waived, except the account choice
   for the command that makes it (D2097). `accounts pool add` publishes every member and field
   its command line states, already in the file or not, and keeps the node's other members (D5114);
   `accounts pool set` publishes the list as written. A pool the node does not
   hold yet, already in the file, waits for `fugaro update` at a terminal. In a coding agent's
   session, and in `fugaro update` or `fugaro apply` with no terminal, nothing
   of the kind is published: `fugaro update` at a terminal does. The project layer's
   publish is also cut with no terminal (`apply` and `--json` runs still
   publish). On an unmanaged project, `--ask` with no terminal writes.
   A raised craft effort (an unset one counts as `high`) is cut the same way,
   by the effort publish too.

## Who publishes the node

`fugaro update`'s policy stage publishes the node the local config states where
the published one does not carry it — the budget block, the model-price
overrides, the base branch, the routing switch and the review floor — and it does
so under one condition: the file records no `policy_generation` at all or records
the one the node carries now (`publishPlanFor`,
`internal/cli/init_policy_publish.go`). A file that records a generation the node
has moved past is refused there (D854, below), so the command that publishes from
such a file — and the one to run when an update has refused it — is **`fugaro
project policy publish`**, at the operator's own terminal: it builds the node from
the file, never consults the generation, and records the one it wrote. That it
builds the node from the file is also its precondition: run it once the file
states the node's own values, because a publish made first writes the file's
older values for those members over the node's — the re-seed has already written
every member it could splice, and the refusal names the members it could not. An
ordinary config edit therefore reaches every run of the project through the one
command the operator was going to run; the publish is the door for the file the
update refuses.

It is one write. The migration and the publish share one ownership read (the
database this installation adopted), one ETag and one write path, and the
document a publish writes is built on top of the migrated node, so a run that
has both to do does both in a single ETag-guarded write. `fugaro project policy
publish` builds its document through the same function, so the two doors cannot
drift into two shapes of one node.

What the publish writes is read and changed through `fugaro settings`, not by
hand: `fugaro settings 'budget.*'` prints each key with the value a run gets,
the layer that decided it and the built-in default, and `fugaro settings set
budget.per_run_usd 5 --layer local` writes the value the next `fugaro update`
publishes — or `fugaro project policy publish`, where that update refuses the
file (above). `settings set` and `unset` never write the node themselves — the
published node is written by `fugaro update` and by the commands that write it
by hand (`fugaro project policy publish`, and `repos add`, `rm` and `sync` for
its allow-list) — so a value the config states and the node does not carry yet
reads as `unpublished` until that run has made it, which is what tells the
operator an edit is still only local.

A pool this config states no `strategy` for keeps the published one. An empty pool is published with no
`members` key, and only once every reader can read it: while the job images or the credentials service
are older, a publish leaves the published pool as it is and says so. `fugaro update` publishes it after
it has moved them.

A publish never touches the allow-list (`allow_repos`): it is the node's own,
and re-seeding it is `--seed-repos` on the explicit door (P4 — removing an entry
is how a repository is un-enrolled). And a node that already carries what the
config states is not rewritten at all: the node stays as it is, byte for byte,
and the one write such a run may still make is the generation record in the
local file (below).

## A machine whose file is older than the node (D854)

The published node can be moved by *another* machine — a second operator's
laptop, or the console. That machine's config file, meanwhile, states what it
stated when it was last written from the node. Publishing from it would replace
a newer node with an older file.

So the local config records the generation its policy keys were last written
from (`policy_generation`, the ETag the node was read at), and a
`fugaro update` that finds the published node ahead of it refuses the publish
and says so: it prints the three-way state — the generation this file was
written from, the one the node carries now, and the members the two differ on —
and offers to **re-seed** the file from the published node instead, under the
stage's own confirmation, with a backup of the
file it replaces. Nothing of the older file is published. An installation whose
config records no generation adopts the one it reads: refusing once would ask a
question with no information in it, since the machine has no baseline to compare
against.

That record belongs to the agreement between the file and the node, not to one
run's write, so it is refreshed by every write: the migration, the publish, the
re-seed's own migration, the publish `fugaro project policy publish` makes from
the explicit door, and the allow-list edits `fugaro project repos add`,
`repos rm` and `sync` make — those three rewrite the whole node, so its
generation moves even though `allow_repos` is the only member that changed, and
a record left behind by one of them would refuse the operator's next config edit
with a re-seed offered over it, which is the overwrite this rule exists to
prevent. Each door records only when the file was written from the generation
that door wrote against: a record that already names another one is a file whose
keys are older than the node, and there the refusal is the answer, so nothing is
recorded and the next `fugaro update` still asks. A run that finds the file and
the node **agreeing** while the record names another generation — a
migration-only write of an earlier
release, a door that published without recording, a re-seed put right by hand —
writes the record and nothing else: no node, a backup of the file, and the next
edit of the config is the publish it asks for. A record left behind at an older
generation is what refuses that edit, and the re-seed offered in answer would
revert it — which is the overwrite this rule exists to prevent, one round later.
And the generation recorded is checked against the node before it is written: a
writer that published between this run's write and its read-back is **not**
adopted, so the file never names a generation this machine did not write.

`repo_images`, `image_map` and `image_catalog` (its entries by name, and its
scan allowances) are merged the same way (#6764): a publish sets this file's
entries over the node's and keeps the others, and the output counts them; under
`fugaro update` from a file older than the node the node wins. An entry leaves
the node when a command removes it (`image rm`, `image map rm`, `project repos
rm`): `node_removals` records it until the node no longer holds it, so the next
publish finishes an interrupted one. One deleted from the file by hand is judged
against the project config the file was last written from. Any other entry the
file lacks stays (#7883), one deleted by hand included when the project config
was published before the policy; that one is removed as a `workflow_images`
entry is, below. A leak-scan allowance also leaves when the published project
config does not list it. Where that config cannot be read nothing is merged. This replaces "a written map
is the whole map" (D1906, D3371, D1140). A file that states none of the block
keeps the node's whole.

`workflow_images` is merged and never waits for a re-seed: every publish sets
this file's entries over the node's map and keeps the entries other machines
published. A line still as it was in the project config the file was last written
from is not this file's change: where another machine changed that entry, the
change stays and the file takes it. Where both changed it, or there is no project
config to compare with, the file publishing wins, except under `fugaro update`
from a file older than the node, where the node wins and the file takes its value.
A change that reached only the node counts as another machine's only while the
file is older than the node. An entry leaves the node when its line is deleted from the
file (judged against the project config the file was last written from, so an entry
another machine changed since stays), when its repository is no longer enrolled, or
all at once with `workflow_images: {}`. `fugaro update` carries the `{}` out and
drops it from the file, but keeps what another machine added to the project config
since. From a file older than the node, it removes only the entries the file was
written with, or nothing where there is no project config to compare with. It says
how many entries it left. After `fugaro project policy publish` the `{}` stays in
the file and clears entries at every publish until `fugaro update` drops it.

Remove an entry with `fugaro update`, not `fugaro project policy publish` alone:
only `update` also takes it out of the project config, from which another machine
could publish it again. An update that was interrupted, or `fugaro config rollback`
past the generation that added an entry, takes it out of the project config alone:
the node keeps it and `fugaro update` says so. An entry the node holds and this file
does not name is removed by adding its line, running `fugaro update`, deleting the
line and running `fugaro update` again, outside a coding agent's session.

A member a single file edit cannot re-seed is refused **by name** rather than
skipped: a value the node leaves out, which the file would have to drop, a
value written inside a flow collection (`budget: { mode: enforce, per_run_usd: 2
}`, the shape the setup docs themselves use), which one edit cannot splice into,
and the account-choice keys (`default_claude_account` and
`claude_account_stages.<stage>`), the members whose only store the local config
is — the node takes them from the file and never the other way, so a re-seed
that wrote one of them would overwrite the newer node with the older file. The
members the re-seed **can** splice are written even behind that refusal, with a
backup of the file it replaces, and the refusal says which ones they were: the
publish below builds the node from this file, so a spliced member dropped there
would be this file's older value written back over the newer node the moment the
operator followed the refusal's advice. The generation is not recorded in that
state — the file still differs from the node on the members the refusal named,
and a baseline claiming otherwise is the overwrite D854 exists to prevent.
A member an edit can reach goes back by hand — a flow block rewritten as a block
mapping is one the edit can reach — and the next `fugaro update` re-seeds the
rest. An account-choice key has no edit that reaches it: the command that ends
this refusal for one is **`fugaro project policy publish`**, run at the
operator's own terminal, which builds the node from this file and never consults
`policy_generation` — so the file is the source, the publish is the write, and
the generation it records is what ends the refusal. Because it is the file that
is the source, run it only once the file states the node's own values: the
members the re-seed wrote are already there, and the ones the refusal named as
members it could **not** write are the ones to put in by hand first — a publish
made before those edits writes the file's older values for them over the node's.
`fugaro update` is the
upgrade, and in this state it publishes nothing: it refuses this file until that
publish has happened. Where the stage does publish — the ordinary state, a file
that records no generation or records the node's own — that is how a config edit
reaches the node, these members included; the publish here is the way out of the
refusal and not a second step of every edit. A re-seed that recorded the generation while leaving a member
behind is exactly the overwrite this rule exists to prevent.

A project policy is read under a deployed security rules generation, so the
migration's write is gated on it (`requirePolicyRules`): the same run deploys
the generation this Fugaro carries **before** the write — `fugaro update`'s
rules stage, one deploy of one document — so an installation whose deployed
rules predate the policy model
reaches the node with the one command, instead of meeting the gate and being
sent to a second one. A node already at this version is left alone whatever the
deployed rules are.

`fugaro update --check` does not read the node at all: the node lives in the
project's Realtime Database and reading it needs credentials, and `--check`'s
own promise is that it makes no cloud call. It says the policy step cannot tell
instead, and the update without `--check` is what migrates it.

A top-level key this Fugaro does not know stops neither this write nor a publish:
it is named, ignored and carried over unchanged. Fugaro up to v0.48.0 refuses such
a node instead and leaves it untouched; upgrade it, then run `fugaro update`.

Two refusals stay put on purpose. A coding agent's session never writes the
policy (every cloud write of this CLI is the operator's, in their own terminal):
`fugaro update` there exits 1 with the checkout left for the user, and its
rules and policy steps are skipped, each naming the command
to run in their own terminal — an expected exit, not a failure. The same holds
for every command that writes the node by hand: `fugaro project policy publish`
(including `--delete`, which takes the policy away), and `fugaro project repos
add`, `repos rm` and `sync`, which write its allow-list — a coding agent's
session is refused before the read, so nothing is written and, for `sync`, no
GitHub call is even made. And a
concurrent writer — a publish landing between the read and the write — makes
the write fail rather than overwrite: the diff the operator read was of a node
that is no longer there.

## When `--delete` is still the answer

- The node is one only a *newer* Fugaro can read: upgrade Fugaro first, then
  `fugaro update`; a `--delete` here would drop the fields that binary does
  know about, and the ones it does not.
- The node's version is **below the chain's first step**: 1 or 2, which 0.8.0
  and 0.8.5 wrote (`projectpolicy.VersionSince`), while the chain starts at 3,
  the version 0.9.0 introduced. No step reaches them — the chain holds the move
  0.14.0's bump needed, and a node older than the model the migrators read is
  not one they can carry over. Both doors refuse it with the sentence a publish
  uses for the same state, whose remedy is this row: `fugaro project policy
  publish --delete`, then a publish from this release.
- The node is malformed in a way no migration can fix (it is not a JSON object,
  its version is not an integer, no release ever wrote its version, a top-level
  key is written twice, or the migrated document is one the current reader
  still refuses): `fugaro project policy show` prints what it can, and
  `fugaro project policy publish --delete` removes the node and the per-repo
  children under it, with no prompt at the owner's terminal.
- The project wants the policy gone: `--delete` is the removal, and it is
  unchanged by this work.

Migrating is never a substitute for reading the diff: the node is what every
run of the project is admitted by, and the diff is where the operator
sees what their policy becomes.

## For operators (draft for the 0.15.0 release notes)

```markdown
### For operators

Run `fugaro update`. It brings the installation, the repository and — new in
this release — the published policy node up to this version: a node an earlier
release wrote is migrated in place, after a diff of what changes and what is
kept, with no prompt at the owner's own terminal. It also
now publishes the policy node from the local config — a config edit reaches
every run of the project through this one command, with no separate publish —
and `fugaro project policy publish`, which writes the same node by hand, is
refused in a coding agent's session. Nothing is deleted and nothing has to be
published again. Expect a write when the policy's version moved or when a
member of the local config is not what the node carries; a project whose node
is already current is told so and nothing is written.
```
