# Repo settings

Design: [layered-config/spec.md](layered-config/spec.md). Plan: [layered-config/implementation-plan.md](layered-config/implementation-plan.md). The runs-bucket write access this design assumes is narrowed in a later release: [bucket-iam/spec.md](bucket-iam/spec.md) (§8).

## 1. What it is

The repo settings are one object per project, `fugaro/project-repos.yaml` in the runs bucket, holding project-wide `defaults:` and named workflow `templates:` with a `default_template`.

It applies to every repository whose `fugaro.yaml` names the project and its `gcp_project:`, and to no other. A project without one, and a repository without the line, behave as before 0.6.0.

## 2. The one rule

For each key, the narrowest layer that sets it wins: per-task flag, then repository, then the workflow's template, then project defaults, then Fugaro default. The budget ceiling is the owner's, outside every layer, and only tightens. A project that has published a project policy ([project-centric/spec.md](project-centric/spec.md)) has no `budget.mode: off`: a run reads the policy from the project's database, so its jobs must carry the Firebase backend and the mode itself is policy.

The base branch resolves through four layers, narrowest first (`config.EffectiveBaseBranch`, the one function every layer resolves through): the checkout's committed `fugaro.yaml` when its text writes `git.base_branch`, then the installation config's `repos.<r>.base_branch`, then the project's default base branch — the installation config's top-level `base_branch`, which `fugaro project policy publish` writes into the policy node — then `main`. The file's key is judged on whether it is written, never against `main`: a file that sets nothing takes the project's default, while one that writes `main` means `main` even where the project runs on another branch.

A published policy is read by the run itself, not by the launcher: it lives at `config/policy/shared` in the project's Realtime Database, and the run reads it with its own Firebase identity before it starts. Each key in that node is then the ceiling **for that key**: a key the node does not set keeps the value the job's environment was deployed with, so a policy published only to set `budget.allowed_models` leaves the mode, the caps and the kill switches exactly as they were, and one that names a mode replaces it. `budget.*`, `model_prices`, `allow_repos` and `routing` take effect in this release. A run checks two things before any git credential exists and before anything is cloned: that the storage slug it was launched for (its `FUGARO_RUN`) is the slug of the repository its task names, and that a published `allow_repos` admits that repository. A slug that belongs to another repository stops the run, and so does a repository the list does not admit — a policy published with an empty `allow_repos` therefore admits nothing at all. That is not the same as an installation that has published no policy: with no node under the marker there is no allow-list, and only the slug binding is checked. Only a local invocation — a `fugaro exec --provider fake`, which the CLI resolves as local because no backend claims the process — is exempt from the two checks: it has no job identity to bind to, so neither applies to it. A missing Cloud Run execution name is not what makes a run that one: `Local`'s zero value means the cloud, and a job whose environment was edited after launch carries no execution name either, so a process in the cloud that no backend claims is not waved through: the run refuses it before any git credential, because it has no job name to place it in a job with (the git credential would otherwise be scoped to whatever remote that environment names). `fugaro run` makes the same two checks before it creates an execution. A repository the list does not admit is refused with the run's own message (`projectpolicy.NotAdmitted`'s, one step earlier), while the slug binding and the release skew — a policy whose `version` is newer than the binary, which only this side can see — are worded by the launcher itself, the skew refusal quoting, for a node ahead of the binary, the release that introduced the version on the node (the `projectpolicy.VersionSince` table beside `projectpolicy.Version`, one row per policy version, which every too-new refusal reads — the launcher's, `fugaro project policy`'s, `fugaro doctor`'s and the run's own — and none when the table has no row for that version), and the release the policy model ships in only for a node *behind* the binary. The launch-side checks are advisory, since a launcher may start a job directly, and the run's own check is the one that counts. `providers` is decoded, validated and accepted by a run, but never applied: a run routes by the copy in its own job's environment (§5). `routing` is **applied**: the run rewrites the Claude pins the published switch names from the canonical ID to the route's own ID, once, under the same gateway that routes and prices the call (`internal/runner/routing.go`, called from `resolvePolicy`) — so a policy published with `routing.claude` sends that project's Claude calls where the switch says, and `fugaro project policy publish` writes the block from the operator's own config (§7). §5's policy-key table says what each of them does in this release. The repo settings' keys can only tighten whatever results. The node beside it, `config/limits/policyRules`, records which generation of the database's security rules is deployed, and that marker is what makes a refusal readable: before the owner runs `fugaro update --firebase-project` with a Fugaro that deploys the policy rules, the policy node is left unwritten — an administrator's IAM credentials can write it by hand, and `fugaro project policy publish` refuses until the marker is there, because a policy published before the rules is one the runs it is meant to bound cannot read — and a run whose job carries no backend behaves exactly as it did before the policy existed. Once the marker is deployed, a policy that cannot be read or decoded **stops the run** — it never falls back to the ceiling the job environment was deployed with, because that ceiling is the one the published policy was meant to replace. The halt names the one cause that is not tampering: an older CLI's `fugaro update --firebase-project` redeploys rules from before the policy nodes and leaves the marker in place, so a policy that was published becomes unreadable and the fix is to run `fugaro update --firebase-project` again with an up-to-date Fugaro.

<!-- rigor-order:start -->
The **rigor level** has its own order inside that rule ([docs/rigor-modes/spec.md](rigor-modes/spec.md), D6, D20, LD3, D3294): for the level the narrowest rank that sets it wins, and the ranks, weakest first, are Fugaro's own default, which is `pro`; the repo settings' `defaults.rigor.default`; a `defaults.rigor.areas` rule the run's repository and paths match through its `match` alone, which is the project's claim about every repository of it; the repo settings' `defaults.rigor.repos` entry for the run's repository; a `defaults.rigor.areas` rule naming the run's repository in a `members` entry, which is the project's answer for a named part of that repository and so ranks above its answer for the whole of it (D3294); the repository's own `rigor.default`; a rule of the repository's own `rigor.areas`; and last the run's own request, the strongest rank of them all (the spec's "per-task override is strongest"). Unlike every other key, a narrower layer may set a **lower** level than a wider one: this is a default and not a floor, so a project that wants a floor says so with one — `fugaro rigor floor`, its own command over the local project config's `review_floor` (SD10, §7), never a flag on `fugaro rigor set`. The level is written with the commands §7 lists: `fugaro rigor set MODE` writes `defaults.rigor.default` of this machine's own repo settings file, and `fugaro rigor set MODE --area GLOB --name NAME` writes one rule of `defaults.rigor.areas`; both write that file and end with `next: fugaro update`, whose Layer stage publishes it, so no second command is ever needed. A repository's level lives in the repo settings, keyed by its `owner/name`: `defaults.rigor.repos.<owner/name>` is the level a run of that repository starts from, `fugaro rigor set MODE --repo <owner/name>` writes it, and a rule for one repository is a `defaults.rigor.areas` rule with a `members` entry naming it, written by `fugaro rigor set MODE --area GLOB --name NAME --repo <owner/name>` (§7). A repository's own `rigor.default` and `rigor.areas` in its `fugaro.yaml` are refused on the default branch and dropped and named on any other ref, with that command as the fix, and `--layer repo` is refused for both keys. An empty `rigor:` block — `rigor: {}`, the key written with nothing under it, or a block whose every member is one of those two keys — is refused on the default branch too: it stops being the repository's own opt-in, which is a `rigor.repos` entry now. The one form a repository still sets is the scalar shorthand `rigor: critical`, which is not lifted: it says what a block carrying only `default` says. The two `areas` lists are the one place the merge rule of §4 does not replace a list with a narrower layer's: a repository's own rules and the project's are both in effect (D20c) — a repository file's own keys are dropped before that merge from release A on, so the rules a repository's paths meet in a run are the project's member areas — and each list is read at its own rank — the strictest rule that matched in a list says what that list sets, and the narrower list's answer is the one that stands. Every rule that matched is named in the run's record (`result.json`'s `rigor.areas`) and on `fugaro diagnose`'s `Rigor:` line, while `fugaro runs ls`'s `MODE` column names the level the run is at, and the pull request the run opens carries the same answer in its status line (`rigor: critical (area payments)`). The resolver also takes a run's own request, the rank above every layer: `fugaro run --mode` settles the level whether it raises or lowers what the layers set, and only a floor holds it, because a floor sits outside every layer; a level a launch **carried** from a record rather than one a caller typed on this run may only raise it and never lower it (LF5 §3a), and the two launchers that carry one are a `--pr` follow-up, which keeps the level its pull request records (F14), and a task filed from a parent run, which carries the parent's own answer (D1844) — so a record older or weaker than the configuration the run now reads never takes it below that configuration, `--path` declares the paths the run will touch so the area rules can be matched before it starts, and a run's record says `from: request` when the request is what decided. A level a run has reached never falls within that run (D22).
<!-- rigor-order:end -->

A workflow takes a template only when it names one (`workflows.<name>.template`), or when the file has no `workflows:` at all (then one workflow, `default`, takes `template:` or the project's `default_template`). A workflow that names no template takes nothing from any template. The names before 0.53.0 (`profile`, `profiles`, `default_profile`) are refused, each naming its new one.

A workflow's **job shape** is a different selection on a different key: `workflows.<name>.job_shape` names a job shape of the *published policy* (§5, phase 3 of [project-centric/implementation-plan.md](project-centric/implementation-plan.md)), which is the Cloud Run job's shape — its cpu and memory — and not the repo settings' workflow template. A file may carry both `template` and `job_shape`. A workflow that names none runs on `standard`, which serves every forge (job-model P4; `internal/runner`'s `ProjectJobDefaultJobShape`, the one function the launcher and the runner's own checks both ask, so one repository's workflow cannot resolve onto two job shapes) — while a policy that defines no job shape leaves the repository on its per-repository job, which is what a project that published nothing gives it. Writing `job_shape: standard` says exactly what omitting the key says, which is what makes it run with no policy or a policy without job shapes too. The selection is refused, never resolved to another job shape: `policy publish` refuses a `job_shapes:` block that does not define `standard`, and a run refuses a workflow whose `job_shape` the published policy does not define (`internal/runner`'s checkJobShape; a project that has published no policy at all refuses an explicit selection other than `standard` too, because nothing defines it). What a job shape *holds* — its cpu and memory — is applied where the job is built: `fugaro setup` deploys one Cloud Run job and one job service account per (job shape, provider, Claude account) for every job shape a local config names (§10), a launch that resolves such a job shape runs on that job — **every repository runs on the shared job its job shape serves**, and the checkout mode no longer keeps one off it (D2304) — while a repository the published policy serves no job shape for, and one on a forge no shared job serves, keep their per-repository jobs, decided before the launch takes a claim, and a run on a shared job holds the repository to the project's `allow_repos` (`internal/runner`'s `admissionCheck`), a `baked` workflow included now that it lands on one. A job shape that mounts a Claude OAuth token in its `secrets:` is still refused (`fugaro setup` refuses it: the field is how a job shape states accounts, design [project-named-oauth-tokens.md](project-named-oauth-tokens/spec.md) D4), and a launch selects no account: a run's credential is the routing table's, and `fugaro run --token` is refused naming `--pool`. Which runs actually work on a shared job today is [below](#which-runs-work-on-a-shared-job-today) — in short, every gate the tree carries is open, and the design's live end-to-end check has not been run. A launch that cannot read the repository's own workflows — `fugaro run --repo …` from a machine with no checkout of it — keeps the per-repository job, as it does today. A policy that carries no `job_shapes:` block changes nothing: the jobs stay per repository, and a workflow that names a `job_shape` other than `standard` there is refused at run start, because nothing defines it.

**The policy is version 16 from fugaro 0.53.0, the release whose node says `job_shapes`**
(`projectpolicy.Version`, and the `projectpolicy.VersionSince` table beside it names the release
each version came in — 1 is the model, 0.8.0; 2 is the job-shape gate, 0.8.5; 3 is the account axis,
0.9.0; 4 is the Bitbucket token block, 0.14.0; 5 is the pools' owner and roster, 0.23.0; 6 is the
binaries block, 0.24.0; 7 is the model grades, 0.24.0; 8 is the binaries block's carrier in the
owner's local project config, 0.26.0; 9 is the one-path pool, 0.26.0; 10 is the designated reports
repository, 0.26.0; 11 is the version an identity-issuing installation publishes, 0.30.0; 12 is the
one that carries the pause switch, 0.36.0; 13 is the one whose pause is an on-exhausted list, 0.38.0; 14 is the
one whose account reach may be a workspace pattern, 0.40.0; 15 is the one whose account record states
`allow_data_to` alone, 0.41.0; 16 is the one that says `job_shapes`, 0.53.0 — which is
the release a refusal for a node *ahead* of the binary quotes, never 0.8.0, the release the model
ships in).
Version 16 renames the node's `profiles` to `job_shapes` ([rename-profile/](rename-profile/reconciliation.md),
D5492), and a version 16 node that still says `profiles` is refused by name. **The step from 15 is
not shape-free**: this release refuses an older node until `fugaro update`'s policy stage has renamed
the key in place, and the credentials service carries it forward in memory meanwhile.
Version 15 drops the account's `allow_repos` mirror: the account record states `allow_data_to`
alone, and an account's reach is that member and nothing else ([no-repo-credential-tie/](no-repo-credential-tie/spec.md),
D3800, R1). Since the account list was retired the member is derived at publish and lists the enrolled repositories and the qualifying `allow_repos` patterns, which is every repository the project admits except one named only by a bare `*`, an entry with a wildcard provider or owner, or a concrete name nobody enrolled, with no version bump ([retire-allow-data-to/](retire-allow-data-to/spec.md), D4206). A node of the release behind still reads, because this release's decoder folds the
retired spelling into `allow_data_to` — an account's reach is not something a release may silently
lose — and a credentials service of the release behind refuses a version 15 node by version, which
is the lockstep `fugaro update` — the one command the upgrade is — closes in the same run.
**The step from 14 is shape-free**: the bump drops a member this release only ever reads as a
fallback, so a version-14 node is a version-15 node in everything but the number, and it keeps its
bytes while `fugaro update`'s policy stage moves it in place.
Version 14 widens an account's `allow_data_to` — and the project's reach derived from it — to the
grammar the secret lists already take: a literal owner and `*` inside a segment, no bare `*`
(`ws/*`, never `*`; [workspace-pattern-enrolment/](workspace-pattern-enrolment/spec.md), D3935 and
D3937). A credentials service of the release behind refuses such an entry at every version, with a
member error no message about the release can explain, so the bump is the lockstep that turns that
into the documented refusal: the service refuses a version 14 node by version, and `fugaro update` —
the one command the upgrade is — raises the node and moves the service in the same run, naming the
window the two stages leave, a call in between refused. **The step from 13 is shape-free**: the bump
widens the grammar of a member rather than adding one, so a version-13 node is a version-14 node in
everything but the number, and it keeps its bytes while `fugaro update`'s policy stage moves it in
place.
Version 13 makes the `pause` block an ordered list of steps: `pause.on_exhausted` says what the
credentials service does when a credential is exhausted past the in-job floor — `halt` the run or
`pause` it until the credential resets — and the list ends in one of those two
([credsrv-on-exhausted/](credsrv-on-exhausted/) D3853). A node that states none pauses as every
release has — the one-element `[pause]` — so **the step from 12 is shape-free**: it keeps its bytes
while `fugaro update`'s policy stage moves it in place. A credentials service of the release behind
reads the block tolerantly — it skips a member it does not know — so without the bump it would read
a node carrying `on_exhausted` as one that pauses. The bump is the lockstep that turns that silence
into a refusal: the service refuses a version 13 node by version, and `fugaro update` — the one
command the upgrade is — raises the node and moves the service in the same run, naming the window
the two stages leave, a call in between refused.
Version 12 adds the `pause` block's `mode` member: a project that writes `pause: {mode: off}` makes
a run halt at once on an exhausted credential, with the credential's reset time in the message,
instead of suspending until it recovers ([model-credentials-routing/](model-credentials-routing/)
R11, the owner's answer of 2026-12-07). A node that states none pauses as every release has, so
**the step from 11 is shape-free**: it keeps its bytes while
`fugaro update`'s policy stage moves it in place. A credentials service of the release behind reads
the block strictly and refuses the whole node once it carries `mode`, so the bump is the lockstep
that bounds that refusal: the node it refuses is a version 12 one, and `fugaro update` — the one
command the upgrade is — raises the node and moves the service in the same run, naming the window
the two stages leave, a call in between refused.
Version 11 (0.30.0) is the node that came before it: it adds no member, and what it marks is the release in which a launcher stops minting a run's
identity ([launcher-does-not-mint/](launcher-does-not-mint/spec.md), LM21, D3124). The grant that
let every launcher and operator sign a token for any run's identity is taken away and the
credentials service issues a run's identity instead, as a one-time ticket a launcher asks for and
the run itself claims. A CLI of the release behind does not know the issuer's routes at all — it
signs the run's identity with the grant this release removes — so the bump is the lockstep that
turns its launch into the documented refusal: a node written in version 11 makes such a CLI refuse
it, with the sentence that names this release and the upgrade. **The step from 10 is shape-free**:
a version-10 node is a version-11 node in everything but the number, so it keeps its bytes while
`fugaro update`'s policy stage moves it in place, and a job image of the release behind is refused
a version-11 node (`policyImageGate`) rather than serving a run whose identity it would mint
itself. Version 10 (0.26.0) is the node that came before it, and it adds `reports_commit` — the one
repository a report run may open its pull request in
(`reports_commit.repo`, spelled `owner/name` the way the whole tree spells a repository) and the
folder inside it (`reports_commit.dir`, `docs/fugaro-reviews-mirror`, a folder `run-digest` never writes, unless the project
says otherwise), the designation [periodic-reviews/](periodic-reviews/) R9 reads. Its carrier is the
owner's local project config, the `binaries:` carrier's shape: `fugaro.yaml` has no such key (that
file is in the checkout the run's own agent writes, and a key there would let a prompt-injected agent
designate the repository its own reports are committed to), this layer file refuses it by name (it is
the launcher's to write, and this member decides where every report of the project lands), the runs
bucket's shared config refuses it for that same reason, and `fugaro settings set` does not carry it.
An agent's `project policy publish` may not move it either: the managed gate refuses a member no rule
reads, and the decider is the owner. A block with no `repo` is refused where it is read, because a
designation that designates nothing reads as one, and a folder that is absolute or walks out of the
checkout is refused with it. The node's block is kept while the config says nothing and a written
empty block takes the designation away (D987, the rule the `binaries` block follows), and
`fugaro project policy show` prints the member either way, so a project that commits no report
anywhere is one an operator reads. **The step from 9 is shape-free**: a node with no
`reports_commit` designates nothing, which is what a project that never named one means, so a
version-9 node keeps its bytes and only its number moves. What the bump buys is the lockstep every
policy member takes (P8) and not more: a version-9 reader lists the member in its unknown keys and
decodes past it, so a node carrying a designation is safe-by-default while that reader ignores it —
the bump is what `fugaro update` migrates, and a job image of the release behind is refused a
version-10 node (`policyImageGate`, which names `fugaro image refresh`), which is why the step is
shape-free and why the release that ships this ships the node's migration in that same command.
Version 9 (0.26.0) is the node that came before it, and it adds no member: what it changes is what
the members of a `craft_pools`
entry may be. A pool stays on one path — the credentials service selects among a pool's members by
tier and the listed order only breaks a tie (F7), while a run's own gateway holds one upstream per
stage and never retries a call across a secret (F20, D1635) — so a pool naming a member of each half
is a pool whose order can mean nothing, and this release refuses one in one sentence that names the
two members and the fix: two pools, one per half. The rule is held at the two doors a person
reaches: `fugaro accounts pool add` refuses to write such a pool, and the read of a published node
refuses one (`config.ValidatePublishedPools`, which `projectpolicy.Decode` runs, so the runner, the
credentials service, `fugaro doctor` and `fugaro update` itself all meet it). A pool that already
crosses is repaired rather than refused, because a refusal at the load of an installation's own
config would leave `fugaro update` unable to read the file its own repair is written into: the
update splits every crossing pool of that config in the craft migration it already runs, and the
policy chain's step from 8 splits the node's, repointing each craft that named the pool to the half
its own model routes to. **The step from 8 is not shape-free, and that is what the update's own
window costs.** Version 8's step moved the number and nothing else, so a version-8 reader read a
version-7 node as it stands; this one rewrites the pools it finds crossed, so a version-8 node —
and a version-7 one, because the chain's last step is what decides — is refused by this release's
readers until the policy stage has migrated it. An installation is in that state for the length of
the update's earlier stages, the images stage above all, where this release's base image becomes the
one a launch resolves while the node is still the release behind's; the refusal names the move that
is already running (`fugaro update`, whose policy stage rewrites the node in place at this release's
version). Nothing a run holds is touched: a run in flight keeps its record, its ledger and its
counters, and every write it makes still lands (docs/design/update-in-flight.md). A node whose pools
each name one half's members changes only its number.

Version 8 (0.26.0) is the node that came before it, and it adds no member either: `binaries`
arrived on it at version 6, and until that release only a hand-written node could carry one. What arrives is its carrier — the `binaries:` block of the owner's local project config, the
`local` layer of `fugaro settings`, which is the one place an owner states it: `fugaro.yaml` has no
such key (D986 — that file is in the checkout the run's own agent writes, and a key there would let
the coder admit the very payload the rule refuses), and neither has this layer file, whose keys are
fixed (`layerTopKeys`) and which refuses `binaries` by name. So an operator states the grant in the
config `fugaro update` already reads, and both publish doors carry it onto the node: the node's
block is kept while the config says nothing, and a written empty block takes the admission away
(D987). The bump is the lockstep every policy member takes (P8): a job image of the release behind
is refused a version-8 node rather than serving runs under a grant its own image does not enforce,
and `fugaro update` is what moves both — the node in its policy stage, the image behind its own
confirmation. The window `fugaro update` is itself in is not a refusal for a version-8 reader, and
that release is built so that it is not: the update migrates the node in its policy stage and moves
the credentials service onto this release's image in the stage immediately after it, with nothing
running between the two, and a node one shape-free step behind is read as it stands
(`projectpolicy`'s `ReadsVersion`: the 7 → 8 step moves the version member and nothing else), so no
version-8 reader of the project's — the service, the launcher, the runner — refuses a v7 node while
an installation is between them. The order is the one the owned binary can be held to: the service
that this update installs is never handed a node it has not migrated yet. Every installation
republishes its policy for version 8, and the migration carries a version-7 node forward in place:
the shape did not change, so a node with no `binaries` block admits nothing — which is what a
project that never set one means — and nothing the owner had edited into the node is lost. Version
9's step is not shape-free, and what that costs the same window is stated with version 9 above.

Version 7 (0.24.0) is the node that came before it; the grades it added are retired since
[grade-engines](grade-engines/README.md), and `fugaro update` turns them into engines. Version 7 adds `model_grades.strong` and
`model_grades.strongest` — the model each rung of the escalation ladder runs and the credential or
pool its calls go out on, the pair a craft carries (docs/outer-loop-escalation, D2039) — and they are
the project's own: `defaults.model_grades` in this layer is the file an owner writes them in, and a
repository's own `model_grades:` block is dropped and named by the lift (`config.LiftedKeys`), so no
repository chooses one. A version-6 reader would decode past `model_grades`
as a top-level key it merely lists in its unknown keys, so it would run every rung on whatever its
own configuration said while the owner believed the grades were published — the bump is what makes it
refuse the node ("refresh the runner image") instead, and a launch onto such a job image is refused
by the launcher before the execution exists (`internal/cli`'s `policyImageGate`, which names `fugaro
image refresh --repo … --workflow …` for a per-repository image and `fugaro update --base base` for
a `checkout: clone` workflow, whose job image is the installation's base image), so the run never
reaches bootstrap to halt on the node.

Version 6 (0.24.0) is the node that came before it. Version 6 adds `binaries.allow` (the doublestar
path globs, relative to the repository root, that a run may add a binary at) and
`binaries.max_bytes` (the cap an admitted binary is held to, 2 MiB unless the project lowers it). A
version-5 reader would decode past `binaries` as a top-level key it merely lists in its unknown
keys, so it would enforce no rule at all while the owner believed a list was published, and a
version-5 node is refused by this release's runs and by `fugaro project policy publish`, both
naming `fugaro update`. **The block is enforced by a run's own finalize, over both roads a binary
can take into the branch** (D988, D989; [binary-allow-rule/](binary-allow-rule/) tasks AR3 and AR4):
a binary the project admits at that path and within the cap is committed with the run's work, and
one it does not admit is refused by name — and the run's own commits are read the same way, so a
payload the agent committed itself fails the run even though the branch keeps it. A node with no
`binaries` block admits no binary, which is what a project that never set one means.

Version 5 (0.23.0) is the node that came before that. Version 5 adds `owner` and
`allowed_users` to every `craft_pools` entry — the account the pool belongs to and the other people
it is served to, both spelled by email — and the explicit `legacy_open` marker a pool that predates
owners carries. A pool written now must name its owner *where it is published*: `fugaro project
policy publish` refuses one, while an installation's own config keeps loading without it, so a pool
written before owners existed still starts a run on this release. Such a pool is what the migration
`fugaro update` runs marks instead (D1942): every ownerless pool of the published node comes out
with `legacy_open`, so a reader can tell a pool that predates owners from one whose owner is still
to be named. **The credentials service reads the owner and the roster at the grant** (DS3.2): a
launch's slip that names a pool — a craft's `access` may name one — or a project-shared `fugaro_p_`
credential some pool lists among its members is granted only to that pool's `owner` and to the
people its `allowed_users` names, and a launcher that is neither gets no slip at all, refused
before anything is written and with no credential of the call in the answer. The rule is
`config.Pool.Serves`, read where the slip is issued; a roster is therefore resolved at every issue
and never remembered, so a person taken off one is refused at that person's next launch, while a
`legacy_open` pool serves whoever asks — which is what keeps a run that worked before the upgrade
working after it, and what makes the marker a gate and not a reminder. A name no pool governs, a
bundle entry's own name above all, is granted exactly as it was: a slip that names no pool is a
launch nothing has changed for. A refused grant costs the run its slip and not its launch — the
launcher warns and the run starts without one, and the credentials only a slip serves are refused
at the call (R9). A
version-4 reader refuses a version-5 node — the two members sit *inside* a pool entry, which its
own decode reads strictly, so it is unreadable there rather than listed in the unknown keys — and
the other direction refuses too: a version-4 node is refused by this release's runs, by `fugaro
project policy publish` and by `fugaro doctor`, and all three name `fugaro update`, whose migration
rewrites the node in place and keeps the members it carries. `fugaro update` itself reads it carried
forward, which is what makes the upgrade one run: its repository stage runs *before* the stage that
migrates the node, and the repository root is applied with what it reads there — whether this
repository's Bitbucket credential is brokered, and what the node's image catalog and map say — so it
reads the document the migration of that same run is about to write
(`projectpolicy.ReadCarriedForwardShapeFree`, from the shape-free floor up, and below it the refusal
the strict read gives, where the node needs the operator's republish). The delete-then-publish is
what this release names for a node *below* the migration chain's first step — versions 1 and 2,
which 0.8.0 and 0.8.5 wrote and no step reaches — where a republish is the only move and rebuilds
the node from the operator's own config.

Version 4 (0.14.0) is the node that came before that, and this release keeps it. Version 4 added
`bitbucket_token.allow_repos` (the repositories the project's Bitbucket credential may reach),
`bitbucket_token.proxy` (published as `true` wherever the block is; the local `project_secrets.bitbucket-token.proxy` setting is gone) and
the owner-allow-listed `bitbucket_api_roots`, together with the rules that hold a job shape mounting
`bitbucket-token` to that block: its own exact `allow_repos`, a subset of the block's, and no such
mount on a GitHub job shape. The block is policy-wide and derived whether or not a job shape mounts the
token, because a proxied run is launched in a job that does not hold the credential and reads the
block as its admission source. A version-3 reader would decode past `bitbucket_token` as a
top-level key it merely lists in its unknown keys, so the bump was what made it refuse the node
("refresh the runner image") rather than run a Bitbucket job shape whose own `allow_repos` is the
only gate — and the other direction refuses too: a version-3 node is refused by this release's
runs and by `fugaro project policy publish`, and both name `fugaro update`, whose migration
rewrites it in place and keeps the members it carries — version 3 is the first version its chain
reaches, so this is the bump whose node an installation no longer has to republish.

Version 3 (0.9.0) is the node that came before that: `profiles.<p>.claude_accounts` and the
`accounts` block that gates it say which account each job of a job shape serves, and one job per
(job shape, provider, account) is what `fugaro setup` deploys (§10). A reader from before that release
cannot run such a node at all — `claude_accounts` is a member *inside* a job shape entry, which its
own job shape decode refuses — so the version field is what turns that into the documented refusal,
with the upgrade as the remedy, rather than an unknown-field error naming a field and no move. What
a version-3 runner enforces beyond version 2's gate — the job shape's exact `allow_repos`, every
account it lists covering every repository on that list, and no Anthropic API key mounted beside
them — is §10's subject.

Version 2 (0.8.5) is the gate that came before it, and this release keeps it: **a run in a project
job is admitted only when the job shape its job's name pins admits its repository**. A
runner image from before that release decodes a `profiles` block and ignores it — project jobs run
the installation's base image, which can lag the CLI that publishes — so a launcher that pointed
such a run at another repository of the project's `allow_repos` would run it with that job shape's
secrets. That bump closes it: a version-1 runner refuses a version-2 node ("refresh the runner
image") instead of running past a gate it does not know. The other direction refuses too: a node
older than the binary is refused by this release's runs, by `fugaro run` before the execution
exists and by `fugaro doctor` (`policy-older-than-binary`), and `fugaro project policy publish`
will not write over it; remove it with `fugaro project policy publish --delete`, then publish
again with this Fugaro — after reading the list you are about to lose with `fugaro project policy
show`, because a publish with no node seeds the list from your config: a repository you had added
by hand (`fugaro project repos add`) is dropped, and one you had removed (`fugaro project repos
rm`) comes back when the config still names it. The node's `clone_urls` block and any `routing`
block a person wrote go with it, since a publish carries them only from a node it replaces —
`clone_urls` excepted when your own config states a block of its own, which `fugaro project
clone-url set` writes and the publish that follows takes from there. Repair the list from the diff
the publish prints (`fugaro project repos add` / `rm`), per installation; a shared job's runs halt
in between.

### What ties a repository to a project

**Three things, all of them data** ([project-centric/spec.md §4.3](project-centric/spec.md#43-enrollment-open-question-2-an-allow-list-in-the-policy-checked-by-the-runner)): the repository's default-branch `fugaro.yaml` names the project (`project:`, which the runner enforces); the project's published **allow-list** (`allow_repos` in `config/policy/shared`, checked by the run before it mints a git token or takes a lease and, advisory, by `fugaro run` before launch); and provider-side access, the GitHub App installed on the repository — the thing a run needs to mint its own git token, so a repository the App is not installed on cannot run even when the list admits it. There is **no registration record**: the first draft proposed one written at first use, and no principal can write it — launchers are viewers, and a run's token writes only its own `runs/`, `spend/` and `agents/` nodes. What is durable about "which repositories have run here" is therefore read, not written: the runs bucket's `runs/<slug>/` prefixes and Firestore's `spendDaily` records (the credentials the CLI already holds read both), which is what `fugaro project repos ls` prints beside the allow-list, and the GitHub App's own installed-repositories list (read with the App key, behind `--github-app-key`), which is what `fugaro project sync` offers the missing ones from. Discovery stays **optional and explicit**: nothing enrolls a repository but an operator's command, and `sync` writes one batch with no confirmation.

**A workspace pattern is a whole enrolment for the default image.** A repository the allow-list admits by a pattern (`bitbucket/ws/*`) needs no `repos:` entry: it launches, reaches its account and its provider key as an enrolled one does, and a workflow with no `workflow_images` key runs the default image. A workflow on any other catalog entry needs the repository named in `allow_repos`.

### Which runs work on a shared job today

**Every gate in the tree is open; no run has been recorded on one.** The two gates this section used to name — the launch gate and the provider gate — are both open, and what remains is the live check: Check 53 of `docs/gcp-live-checklist.md` (the plan's Task 3.7, `docs/project-centric/implementation-plan.md`), the design's phase 3 end-to-end check, is OWNER-RUN and **NOT RUN**. So this section states what the code does, read off the code rather than off a job, not that a run has completed on a shared job.

- **The launch gate is open.** `checkout: clone` shipped in 0.9.0: `cloneShipped` is true (`internal/cli/recipes_skew.go`), live Check 38 passed on 2026-10-17 (the owner's ruling: `docs/gcp-live-checklist.md`'s own Check 38 record has still to be written up), and a `checkout: clone` launch of a current base image passes this gate — whether it reaches a shared job is the job shape's decision above, not the checkout's (D2304). (Before the flip this was a second gate: a launch was refused on every image a release could build, and only a dev build with that gate opened reached a shared job.) What a launch still checks is the job image's release — `cloneSince`, fugaro 0.7.5.
- **The provider gate is open (`projectJobGitHubAppID`).** A project job's environment carries `FUGARO_GITHUB_APP_ID` (`providers.EnvGitHubAppID`; owner ruling of 2026-10-17, plan task 3.5 step 4): `internal/infra` sets it for every GitHub job from the App ID the installation's own local config records (`internal/infra/projectjobs.go`; the environment otherwise holds the installation's identity, the bucket, Vertex's project and region and the budget backend's address and web key, `projectJobEnv`) — one App per project, and a config that records no App ID, or two different ones, is refused at `fugaro setup` before a plan exists — and `modules/project/job.tf` requires it, so a job deployed without it fails the plan rather than halting its runs. `TestProjectJobCarriesTheGitHubAppID` pins the ID in the golden plan, with no key material beside it. The App's **key** stays the `github-app-key` Secret Manager secret the job shape mounts (`FUGARO_GITHUB_APP_PRIVATE_KEY`), read by the job's own account. Those are the two halves `internal/gitprov/providers`' github arm builds the provider from, and it refuses without either, so a GitHub run whose workflow the launch gates admit opens its provider rather than stopping there. The plan's Task 3.3 step 6 (the runner reading the ID from the policy) is not what a run depends on: a shared job carries the variable exactly as a per-repository job does. What the job does **not** carry is the table just below.
- **Bitbucket repositories reach one now, and what still keeps their runs unserved is the deployment rather than the provider list.** `fugaro setup` deploys the job for a Bitbucket job shape — `internal/infra`'s `sharedJobProviders` admits `bitbucket` beside `github` (docs/shared-jobs-default's I1, and `SharedJobProvider` is the one place the deployer and the launcher both read it), and S5 is the default job shape `fugaro update` writes and a shared Bitbucket job is deployed from — while a launch keeps a repository whose job shape the published policy does not define on its per-repository job. **What this bullet said until I1 landed was the provider list's own state, and Global Constraint 6 reads as it does because of one drift.** The owner ruled on 2026-10-27 that Bitbucket repositories run in shared project jobs too (D460), and on 2026-11-13 that such a job holds **no token at all** (D2302): the credentials service's Bitbucket proxy serves it, pairing the verified run identity to the repositories the job's own job shape admits — the same pairing the service makes for a GitHub shared job's class, which `internal/credsvc`'s `pairShared` extends to a job shape's list. **The drift is in the sentence, and the code's half of it is built and deployed**: Global Constraint 6 says the service refuses a caller whose account belongs to a shared project job. On this tree the **code** no longer refuses that account — B5.1 landed the shared class on the credential route its own pairing answers (`internal/credsvc`'s `pairShared`, the `case ClassShared` of the credential route, and S2 extends the same pairing to a Bitbucket job shape) — and the service reads the job shape's repositories from the published node, so no deployment step admits the class. The constraint's own sentence is therefore stale. A shared `github` **coding** job is no longer kept off the service by the launch: it *is* given the address now, on the same switch a repository's own job is judged with (B5.2), and the service admits its account for the repositories its job shape admits (B5.1, G21). The job keeps every mount it has (G17): the address arrives first and the drop is B5.7's flip. Its **review-only variant** is not kept off that way, and is not meant to be: the deployer derives one from every shared coding job (`internal/infra`'s `ProjectReviewJobs`) and writes the service's address on it (`reviewVariant`), because a variant mounts nothing at all — no App key, no review key and no Claude token — so the service is where its read-only token and its model calls come from. A shared Bitbucket job is the opposite case — it mounts nothing, so it cannot run without the address, and the deployer is what puts it on the job (`internal/infra`'s `ProjectJobs`) — which is why the pairing is the whole of how such a job's runs reach Bitbucket. C3.9 is where the constraint's own text is rewritten.

These still differ from a per-repository job, because the shared job's environment deliberately leaves out what the per-repository job takes from one repository's config. **The model variables are not among them, and the published policy is where a run reads them**: the node's `providers:` block and its `model_prices` — which `fugaro project policy publish` writes from the operator's own config (`internal/cli`'s `policyProviders`) — are the routes, the price overrides and the allow-list a run on a shared job goes by, and `internal/runner`'s `resolvePolicy` reads them there and cuts the routes to the repository the run is for (`ProvidersFor`). So a run on a shared job resolves a provider-served coder, its price and its allow-list exactly as a per-repository job's deployment lets it (check 580). The node is the source rather than the launch's own config because it is the one object a launcher cannot write: a route names the host a repository's code goes to and the secret that holds its key, and a price is what a call is charged at against the owner's cap, so a launcher that supplied either would send the job shape's provider key and the repository's code to a host of its own choosing and could price its way around the ceiling. The provider's **key** comes from the credentials service: a job shape mounts no secret (job-model P5).

| Missing from a shared job | Effect |
|---|---|
| `FUGARO_CHECKOUT` | nothing: no run reads it (D3440). Whether a run clones is the absence of a usable baked checkout in its image, so a shared job's run works on the checkout the project's catalog image baked for its repository, and clones blobless — with `mise install` — when there is none |
| the job's own `FUGARO_MODEL_PROVIDERS` and `FUGARO_MODEL_PRICES` | a job every repository of a job shape shares may not hold one repository's table: the routes, the prices and the allow-list such a run goes by are the published policy's, which the runner reads and cuts to the repository the run is for |
| `FUGARO_COMPUTE_PRICES` | the region's list prices are used, not the local config's override |
| `FUGARO_BUDGET_GRACE` | the default grace applies |
| `workflows.<n>.secrets` | a repository's own secrets are never mounted on a shared job, and a job shape mounts none |

**A job shape is cpu and memory** (job-model P5). It names no Claude account, secret, repository list or timeout class: `job_shapes.<shape>.claude_accounts`, `secrets`, `allow_repos` and `timeout_class` are ignored where a file still holds them, and `fugaro update` removes them from the local config. Every credential a run uses comes from the credentials service.

## 3. The minimal fugaro.yaml

```yaml
version: 2
project: acme
gcp_project: acme-fugaro
```

Three cases need more:

- `git.base_branch:` when the branch is not the project's default;
- `template: <name>` when the project has no `default_template`, or the repository wants another template;
- `git.provider:` when the repo settings does not set it.

`fugaro config init` writes this file for you, in a checkout whose project publishes the repo settings (`--template` and `--base-branch` cover the first two cases; it refuses to overwrite an existing `fugaro.yaml`). A repository moves to `version: 2` only after `fugaro update` of this release: until then `fugaro config init` writes version 1, and a version-1 file still reads.

## 4. Overriding a template

```yaml
version: 2
project: acme
gcp_project: acme-fugaro
workflows:
  api:
    template: java-service
    commands: { test: [./gradlew test -x integrationTest] }
    secrets: [{ name: db-password, env: DB_PASSWORD }]
```

The merge rules (design §4):

| Value | Rule |
|---|---|
| map (`git`, `git.pr`, `agent`, `agent.models`, a workflow, `image`, `commands`, `rerun_failed`, `resources`, `timeouts`, `rebuild`) | merged key by key, recursively |
| scalar (string, number, bool, duration) | the narrower layer's value replaces the wider one when the key is present, even as `""`, `0` or `false` |
| list (`git.pr.labels`, `image.apt`, `image.setup`, `commands.reports`, `cache`, `secrets`, `rebuild.paths`, and any repo-only list) | replaced whole, **never appended**. To add to a template's list, repeat it; `fugaro config show` prints the list that results. `agent.crafts.<craft>.skills` is the exception: the project's list and the repository's are **joined**, the project's first |
| `null` or an empty value (`key:`) | "not set here": the wider layer's value stays. This is today's meaning of null |
| `[]` | an empty list replaces the wider one, which clears it. `agent.crafts.<craft>.skills: []` is the exception: it adds nothing to the join and clears nothing from it |

In a version-2 file the six `commands` keys (`build`, `test`, `lint`, `fix`, `render`, `probe`) are lists, so both rules apply to each: a repository's `commands.test` replaces its template's own list, and `[]` on `lint`, `fix`, `render` or `probe` clears a command the template set. `test` needs at least one item; `build` may be left out or `[]` (no build). In a version-1 file the six keys are strings, as they always were.

A rerun counts when the test it follows finished, so every test suite writes its own report or has its own line in `commands.test`; after a failed list of two or more lines, the last verify runs the whole test once more.

A version-2 `commands.test` or `commands.build`, in a repository or in a template, may instead be a list of named shards, each run only when its `when` matches (never mixed with plain lines; the replace rule above holds for the whole list):

```yaml
commands:
  test:
    - name: api
      when: { changed: ["src/api/**"], env: [RUN_E2E] }   # either selects it
      run: [./gradlew test]
    - name: unit                                           # no when: always runs
      run: [make test]
```

A template's build shards need every teammate's CLI and the installation at this release: an older CLI refuses the file, so run `fugaro update` first. `fugaro run --env NAME=VALUE` sets a variable `when.env` matches; its value reaches test shards' commands only, never a build shard's; the value is not a secret. An agent narrows an in-between test or build verify with `--shard`; the final verify can't be narrowed. The check gate runs every shard of a sharded build or test step, also one behind `when.env` (without its variable). A shard's own `reports` and `rerun_failed` replace the workflow's for it, and `config publish --executable-changes` reports a change to a template shard's `rerun_failed`.

Two exceptions: a workflow that sets `dockerfile:` drops its template's `image:` block (a repository with bespoke needs writes its own Dockerfile, and `image` and `dockerfile` are mutually exclusive today); and top-level `template:` applies only to a file with no `workflows:` — with `workflows:`, each workflow names its own template.

### Preflight commands

Commands that must all exit 0 in the job before the agent starts, so a missing tool, a dead service or a bad secret fails the run before any model call. A workflow lists its own in `fugaro.yaml` (version 2 only; a template may not):

```yaml
workflows:
  default:
    commands:
      preflight:
        - java -version
        - FUGARO_SERVICES=postgres fugaro-services start && psql -h localhost -U postgres -c 'select 1'
```

The project lists commands for every repository in the repo settings (§6):

```yaml
preflight:
  - git lfs version
```

- **Union.** The project's commands run first, then the workflow's; an exact repeat runs once. A repository can add to the project's list and never remove from it.
- **Which runs.** Implement, hotfix and follow-up runs, before the first stage. Review, diagnose, artifact, evaluate and rebase runs skip it.
- **How.** Each command is its own `sh -c` in the checkout, so `cd` and `export` do not carry over. Start a service in the same command that checks it; there is no network beyond the image's `egress` hosts. Changes to the checkout are undone, except git-ignored files. The whole list has 5 minutes, including starting the image's services for each command.
- **Failure.** The first failing command ends the run with the class `preflight_failed`, and nothing is pushed or opened. A paused run whose resume fails here cannot be resumed again: continue it with `fugaro run --pr N`. With no pull request, start over with `fugaro run --continues RUN-ID --task-file FILE`: the new run keeps the chain's limits, but not the work on the paused run's branch.
- **What to list.** Only what every run needs, and in the project's list only what every repository can pass. Not the test suite: a follow-up sent to fix failing tests would be refused. A Docker check always fails, because a Cloud Run job has no Docker.
- **Changing a list.** These commands run as shell, so a `fugaro` command that changes either list needs `--executable-changes` (§8). Edit the project's in the layer file, then run `fugaro config publish --executable-changes` in your own terminal.
- **Before adding one.** Upgrade every CLI, run `fugaro update` and let every job image rebuild: an older CLI or image refuses the key.

### Plain settings

A registry URL or a username is configuration, not a secret. `env:` in the repo settings sets it as an environment variable, for the project or for a template:

```yaml
env:                                  # every workflow of every repository
  REGISTRY_URL: https://registry.example.com
templates:
  maven-library:
    env:                              # wins over the project's, name by name
      REGISTRY_USERNAME: ci-user
    secrets:
      - { name: registry-password, env: REGISTRY_PASSWORD }
```

Change it with `fugaro config env`, which prints each old and new value and publishes it:

```sh
fugaro config env ls
fugaro config env set REGISTRY_URL=https://registry.example.com
fugaro config env add REGISTRY_USERNAME=ci-user --template maven-library
fugaro config env rm REGISTRY_USERNAME --template maven-library
```

- **Order, later wins.** The image's `ENV`, the project's `env:`, the template's `env:`, a declared secret. An empty value sets the variable to empty.
- **Clash with a secret.** A template that has one name in both `env:` and its own `secrets:` (or a publication's) is refused. Between levels the secret wins, and the plain value is dropped from that workflow.
- **Names and values.** A name follows a secret's rules: upper-case and not reserved. A value is text. A login does not belong in a URL here; one that is recognised is refused. Values are readable by anyone who can read the repo settings, so a password goes in `secrets:`.
- **Where to set it.** Not in a repository's `fugaro.yaml`, which is refused. A hand edit needs `--executable-changes` (§8), because a value can decide where a password is sent; `fugaro config env` needs no flag. Its `add`, `set` and `rm` need a managed project, and an agent's session may only run `ls`.
- **Before adding one.** Upgrade every CLI, run `fugaro update` and let every job image rebuild: an older CLI or image refuses the key.

### Merge rules

`merge:` says what the orchestrator may merge. Put it in the repository's `fugaro.yaml`; it is read at the base branch, never from the pull request.

```yaml
merge:
  rules:
    - A change to docs/ only may merge.
    - Ask a person about any change to authentication.
  tests: ci       # or run
  method: merge   # or squash, rebase
```

- **`rules`.** 1 to 50 one-line sentences of at most 300 characters. The project's shared rules go before them; with no rules in either, nothing merges.
- **`tests`.** `ci` (default): the host's checks prove the tests. `run`: the run's own final tests on that commit are needed as well.
- **Before adding it.** Upgrade every CLI, run `fugaro update` and let every job image rebuild: an older CLI or image refuses the key.

## 5. Where each key may be set

`fugaro settings` is the table below as a command: it prints one row per key with the value a run gets, the layer that decided it, the built-in default and the state of the read, and `fugaro settings set KEY --layer project` writes one into the repo settings' own file rather than by hand. A repository key the layer holds under `defaults:` takes either spelling at that layer, and the two are one write: `fugaro settings set agent.max_budget_usd 20 --layer project` and `fugaro settings set layer.defaults.agent.max_budget_usd 20 --layer project` write the same document, because the short spelling — the one the table below names — is mapped to `layer.defaults.<key>` in the one resolver the read and the write both use. A `--layer` the command line omits follows the key's merge rule: a ceiling lands in the repo settings where the key has one and in this machine's own config where it does not, since a ceiling written into the repository it bounds is one that repository can lower, while every other merge rule keeps the narrowest layer the key may be set in, which is usually the repository's own file. `--layer` names a layer outright, and a layer the key does not have is refused, naming the layers it does. A key may be set only in the layers listed; the repo settings refuses the rest, naming the key. The Why column says why a key sits where it does; a row whose Why says the owner kept it settable in a repository is one the repo-override ruling kept there, while the keys that ruling moved to the project — every role's, craft's and level's model, a retired grade's, the two `rigor:` keys, and `ab.rate` — no longer list it: a file that still writes one is refused on the default branch and dropped and named on any other ref, and `ab.rate`'s home is the layer file's own `ab:` block, which this table does not govern ([repo-override-rulings](repo-override-rulings/README.md)):

<!-- scope-table:start -->
| Key | May be set in | Why |
|---|---|---|
| `version` | repo | it is the repository's own |
| `project` | repo | it identifies the repository and anchors the repo settings |
| `gcp_project` | repo | it identifies the repository and anchors the repo settings |
| `template` | repo | it chooses a template; the project chooses its default with default_template |
| `git.provider` | project, repo |  |
| `git.base_branch` | repo | a project-wide base branch in the launcher-writable repo settings would let a bucket writer point image builds at an unreviewed branch; the project's default base branch is the owner's, published to the policy node instead; the owner kept it settable in a repository |
| `git.author` | repo | it is the repository's own; the owner kept it settable in a repository |
| `git.pr.labels` | project, repo | the owner kept it settable in a repository |
| `git.pr.reviewers` | repo | reviewers are people of one repository; the owner kept it settable in a repository |
| `git.pr.early_draft` | project, repo | the owner kept it settable in a repository |
| `git.pr.checkpoints` | project, repo | the owner kept it settable in a repository |
| `git.pr.title_pattern` | project, repo |  |
| `git.pr.title_fallback_prefix` | project, repo |  |
| `readonly_paths` | repo | the run reads it from the start commit of the repository's own file, so an agent's edit does not switch it off for the run that makes it |
| `merge.rules` | repo | it is read from the repository's file at its base branch, never from the pull request it judges |
| `merge.tests` | repo | it is read from the repository's file at its base branch, never from the pull request it judges |
| `merge.method` | repo | it is read from the repository's file at its base branch, never from the pull request it judges |
| `agent.auth` | project, repo |  |
| `agent.model` | project, override |  |
| `agent.models.coder` | project |  |
| `agent.models.reviewer` | project |  |
| `agent.models.background` | project |  |
| `agent.models.vision` | project |  |
| `agent.models.diagnose` | project |  |
| `agent.crafts.coder.model` | project |  |
| `agent.crafts.coder.access` | repo | it names a credential or pool the local config (never the repo settings) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here |
| `agent.crafts.review.model` | project |  |
| `agent.crafts.review.access` | repo | it names a credential or pool the local config (never the repo settings) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here |
| `agent.crafts.senior-review.model` | project |  |
| `agent.crafts.senior-review.access` | repo | it names a credential or pool the local config (never the repo settings) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here |
| `agent.crafts.security-review.model` | project |  |
| `agent.crafts.security-review.access` | repo | it names a credential or pool the local config (never the repo settings) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here |
| `agent.crafts.merge-judge.model` | project |  |
| `agent.crafts.test-selector.model` | project |  |
| `agent.crafts.merge-judge.access` | repo | it names a credential or pool the local config (never the repo settings) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here |
| `agent.crafts.test-selector.access` | repo | it names a credential or pool the local config (never the repo settings) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here |
| `agent.crafts.coder.skills` | project, repo |  |
| `agent.crafts.review.skills` | project, repo |  |
| `agent.crafts.senior-review.skills` | project, repo |  |
| `agent.crafts.security-review.skills` | project, repo |  |
| `model_grades.strong.model` | none | the grades are retired: an engine's strength replaces them, so a repository's entry is dropped and named where it is written and refused on the default branch (D3298) |
| `model_grades.strongest.model` | none | the grades are retired: an engine's strength replaces them, so a repository's entry is dropped and named where it is written and refused on the default branch (D3298) |
| `agent.review_rounds` | project, repo, override | the owner kept it settable in a repository |
| `agent.max_budget_usd` | project, repo, override | the owner kept it settable in a repository |
| `agent.instructions` | repo | it names a file in the repository; the owner kept it settable in a repository |
| `agent.review` | repo | it names a file in the repository; the owner kept it settable in a repository |
| `agent.max_output_tokens.coder` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `agent.max_output_tokens.reviewer` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `agent.max_run_tokens` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `agent.first_line_review` | project, repo | the owner kept it settable in a repository |
| `agent.first_line_rounds` | project, repo | the owner kept it settable in a repository |
| `agent.levels.l1.model` | project |  |
| `agent.levels.l1.effort` | project, repo | it is ignored: set crafts.<craft>.effort instead |
| `agent.levels.l1.none` | project, repo | the owner kept it settable in a repository |
| `agent.levels.l1.focus` | project, repo | the owner kept it settable in a repository |
| `agent.levels.l2.model` | project |  |
| `agent.levels.l2.effort` | project, repo | it is ignored: set crafts.<craft>.effort instead |
| `agent.levels.l2.none` | project, repo | the owner kept it settable in a repository |
| `agent.levels.l2.focus` | project, repo | the owner kept it settable in a repository |
| `agent.levels.l3.model` | project |  |
| `agent.levels.l3.effort` | project, repo | it is ignored: set crafts.<craft>.effort instead |
| `agent.levels.l3.none` | project, repo | the owner kept it settable in a repository |
| `agent.levels.l3.focus` | project, repo | the owner kept it settable in a repository |
| `agent.adversarial_rounds` | project, repo | the owner kept it settable in a repository |
| `agent.review_stop_fraction` | project, repo | the owner kept it settable in a repository |
| `agent.workspace_beat` | project, repo | it is a run's own behaviour and not a bound: a project whose deployment shape says the beat is not needed sets it for every repository of it, a repository replaces it, and a run that sends no beat is slower at a call and never less correct (D2985); the owner kept it settable in a repository |
| `agent.recipe` | project, repo, override | the owner kept it settable in a repository |
| `agent.oauth_token` | repo, override | it names a credential identity that only the repository's own, PR-reviewed fugaro.yaml may choose among names the local config (never the repo settings) allow-lists. The name chooses no credential: a run's credential is the routing table's, the task records the name, and `fugaro run --token` is refused naming `--pool`. A follow-up of a run that recorded an account launches on the table with one note |
| `agent.compression` | override | it changes what the model sees on every call, and no value but the empty one it defaults to is admitted, so a repository's file sets nothing by writing it; a template is the same launcher-writable bucket object agent.oauth_token already distrusts for the identical reason |
| `agent.triage` | repo | it turns a review round's own stage off, and a launcher writes the task and the repo settings that travels in it; only the repository's own, PR-reviewed fugaro.yaml — read from the base branch — may set it, the reason agent.compression and agent.oauth_token are refused to a layer; the owner kept it settable in a repository |
| `agent.review_against_task` | repo | it turns off the check every review stage makes of a run's own work, and a launcher writes the task and the repo settings that travels in it; only the repository's own, PR-reviewed fugaro.yaml — read from the base branch — may set it, the reason agent.triage beside it and agent.compression are refused to a layer; the owner kept it settable in a repository |
| `agent.ci` | repo | it changes how the repository's own commands behave, so only its own fugaro.yaml opts in |
| `budget.mode` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `budget.per_run_usd` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `budget.allowed_models` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `budget.per_day_usd` | repo | it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it; the owner kept it settable in a repository |
| `governance.review_ratio` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `governance.review_floor_calls` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `governance.max_subagents` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `governance.stage_budget` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `governance.stage_tokens` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `governance.stage_timeout` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `governance.tiers` | project, repo | it is a guardrail Fugaro ships: the repo settings sets it for every repository of the project (a top-level key of the layer file, like claude_models) and a repository can only tighten it, because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6); its enforcement is part of Fugaro Subscription Edition, whose `ee/governance/` holds the policy and the tripwires; the owner kept it settable in a repository |
| `workflows.*.template` | repo | it chooses a template |
| `workflows.*.job_shape` | repo | it chooses a job shape of the project policy; the policy is the project's, so a repository picks among the job shapes it defines and never writes them; the owner kept it settable in a repository |
| `workflows.*.base` | template, repo |  |
| `workflows.*.checkout` | template, repo | the owner kept it settable in a repository |
| `workflows.*.image.node` | template, repo |  |
| `workflows.*.image.jdk` | repo | it is refused on every base |
| `workflows.*.image.apt` | template, repo |  |
| `workflows.*.image.setup` | template, repo |  |
| `workflows.*.image.skip_build_scripts` | template, repo |  |
| `workflows.*.image.tools` | template, repo |  |
| `workflows.*.image.key_files` | repo | it names a file in the repository |
| `workflows.*.dockerfile` | repo | it names a file in the repository |
| `workflows.*.commands.build` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.test` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.lint` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.fix` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.render` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.probe` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.preflight` | repo | use the project's top-level preflight |
| `workflows.*.commands.rerun_failed` | template, repo | the owner kept it settable in a repository |
| `workflows.*.commands.reports` | template, repo | the owner kept it settable in a repository |
| `workflows.*.cache` | template, repo | the owner kept it settable in a repository. A template's entry may also set `rollover` (`week`, `month` or `none`; default `month`) and `warm` (a command that seeds a miss; it is executable, below). `rollover: none` lets the entry grow until it is too large to write and keeps a bad archive until the 180-day rule. An entry may also set `shards` (the test shards that use it): it is restored just before the first of them runs, in test verifies only, and its `warm` runs then too, only while the agent has changed nothing. On a local run, `warm` and `mise install` reach the network only through an HTTP proxy: SSH does not work there. Run `fugaro update` before a template uses `rollover`, `warm` or `shards` |
| `workflows.*.secrets` | template, repo | a template may declare the names a shared workflow needs; the owner's workflow_secrets rule decides which repository may fetch each value |
| `workflows.*.publications` | template, repo |  |
| `workflows.*.env` | template | set it for the project or a template with fugaro config env |
| `workflows.*.resources.cpu` | template, repo |  |
| `workflows.*.resources.memory` | template, repo |  |
| `workflows.*.timeouts.total` | template, repo, override |  |
| `workflows.*.timeouts.stage` | template, repo |  |
| `workflows.*.timeouts.verify` | template, repo |  |
| `workflows.*.timeouts.render` | template, repo |  |
| `workflows.*.timeouts.finalize_reserve` | template, repo |  |
| `workflows.*.rebuild.check` | template, repo |  |
| `workflows.*.rebuild.max_age` | template, repo |  |
| `workflows.*.rebuild.lockfiles` | template, repo |  |
| `workflows.*.rebuild.base` | template, repo |  |
| `workflows.*.rebuild.paths` | template, repo |  |
| `workflows.*.inputs.max_files` | template, repo | the owner kept it settable in a repository |
| `workflows.*.inputs.max_bytes` | template, repo | the owner kept it settable in a repository |
| `workflows.*.inputs.max_total_bytes` | template, repo | the owner kept it settable in a repository |
| `workflows.*.test_selection.loop_budget` | repo | it is the repository's own |
| `workflows.*.test_selection.final_budget` | repo | it is the repository's own |
| `workflows.*.test_selection.full_ci.workflow` | repo | it is the repository's own |
| `workflows.*.known_failures.workflow` | repo | it is the repository's own |
| `workflows.*.known_failures.max` | repo | it is the repository's own |
| `workflows.*.needs` | repo | it is a repository's own reference to an entry of the project's image catalog, and the entries themselves are the project's (D1155); the owner kept it settable in a repository |
| `workflows.*.ab.reviewer_arm` | repo | it asks for a second review of this repository's own runs, and the challengers that review is admitted against are the project's (the top-level ab: block, D556), so the repository's own, PR-reviewed file is where the ask is stated; the owner kept it settable in a repository |
| `ab.rate` | none | the repository's opt-out of sampling is the repo settings' `ab.repos.<owner/name>`, in the `ab:` block of the layer file's own, whose rate and every other leaf are the project's (D556) |
| `followup.trusted` | repo | it decides whose comments steer a run with the repository's credentials; the owner's project block is the default and a repository's own list replaces it whole (an explicit `[]` trusts nobody); the owner kept it settable in a repository |
| `followup.allow_public` | repo | it decides whose comments steer a run with the repository's credentials; the owner's project block is the default and the repository's own value replaces it; the owner kept it settable in a repository |
| `rigor.default` | project |  |
| `rigor.areas` | project |  |
| `rigor.repos` | project | it is the level one repository of the project runs at, which the repo settings states for repositories it does not own: a repository's own level is its `defaults.rigor.repos.<owner/name>` entry, written by `fugaro rigor set MODE --repo <owner/name>` |
| `planning.decoupling` | project, repo | the owner kept it settable in a repository |
| `security.patterns` | project, repo | it is a guardrail: the repo settings states the rows every repository of the project treats as security-sensitive and a repository can only add to them — the list in force is Fugaro's floor, then the project's rows, then the repository's, unioned by row name (D1506) — so neither layer can drop what another said, and `**` is refused in both because that is the layer's `always_level_3`. 0.22.0 decodes and validates both halves, and the readers resolve them: what a run matches a change against, what `fugaro security paths` prints and what `fugaro doctor` counts are that one resolution of the floor, the project's rows and the repository's, each row carrying the layer it came from (SC9). SC10 landed the other half: `always_level_3`, and the per-run request that goes with it, `fugaro run --security` — the task's own `security: true` — turn review level 3 on when the run resolves its levels; the owner kept it settable in a repository |
<!-- scope-table:end -->

`git.pr.title_pattern` is a regular expression a pull request title should match, in RE2 syntax (Go's): no lookaround, no backreferences. `git.pr.title_fallback_prefix` goes in front of a title that does not match it. A repository's value replaces the project's.

`defaults.engines` and `defaults.engine` are retired: a repos file that still carries either loads, with the block ignored and named. Engines live in the local config (`engines` is the catalog, `engine` the pick: `default`, `repos` and `areas`), written by `fugaro engines set` and `use`; `fugaro update` moves what an earlier release wrote here. `engines_removed` lists the engines `fugaro engines rm` removed (`NAME: true`): `fugaro update` takes them off the published policy unless a pick or `extends` still names one, and moves none of them back, and `fugaro engines set NAME` takes a name off the list. A pick is cleared with `fugaro engines use --none`. Order, lowest to highest: the project default, a path rule, the repository's own entry, a rule that names the repository, then `--engine`. [multi-model.md](multi-model.md#engines) has the commands.

`governance` is a top-level key of the layer file (§6) like `claude_models`, and it is the one block the layer may **loosen**: it is the guardrail the project sets for every repository of the project, not a default a repository replaces. Every governance key is a bound whose smaller value is the stricter one — a stage budget as a fraction of the per-run cap, a token ceiling, a stage timeout, the review ratio, the fan-out cap, and each tier of `governance.tiers` with its expected cost, expected duration and own fan-out — so a repository's own `governance:` block can only tighten it, and a looser value is dropped and recorded rather than applied. What the layer cannot do is move the cap itself: the deployed per-run cap stays the ceiling, and a stage budget is a fraction under it, never the cap (G6, D330). A tier is no exception and is the point of the rule: `governance.tiers.<tier>.expected_usd` says what a run of that tier is *expected* to cost, so an expectation above the deployed cap is a figure the run still stops at the cap for, and no tier key raises or replaces one (G6, D330). One key of the block is enforced today: a stage that runs past its `stage_timeout` stops the run, which records a checkpoint report and opens a draft pull request. The rest of the block is what the gateway reads in a later task.

`security` is a top-level key of the layer file as well (§6), and it is the project's half of what counts as security-sensitive ([security-classification/](security-classification/), D1501): the paths a run matches the change it made against to decide whether that change reaches the adversarial review level. Both halves are read (below), and the list in force is Fugaro's own floor, then the layer's rows, then the repository's own — unioned by row name, so the first writer keeps a name and a layer can only ever add, never drop what another layer said (D1506). The block is where a project states the trees that matter to *its* situation once, rather than asking every repository of the project to repeat them. Its rows carry the three keys a repository's row does (`name`, `match`, `category`; §5's `security.patterns` row) and are read by the same rules — a doublestar glob relative to the repository root, a name the floor does not already spend, one of the seven categories — refused at the row's own index when they are not. Beside them, `always_level_3` is the layer's alone: the switch that asks for the adversarial review level for every change of every repository, and the answer D1503 points a whole-repository rule at, because a `**` pattern is refused in both layers — a pattern that matches everything is not a pattern, it is this setting. A repository may not write `always_level_3`: putting every change of every repository of the project through the adversarial level is not one repository's call — the repository's own file refuses the key, and the per-run request that goes with the switch is `fugaro run --security`, which writes the task's own `security: true` (SC10). Nor may any layer clear another's: a repository's row that repeats a name the floor or the layer already spent is dropped by the union, never applied over it.

**0.22.0 decodes and validates both halves; the readers are what resolve them into the one list in force.** The block is part of the layer file's shape, so both files are judged against the rules above at publish and validate time, and a row the rules refuse is reported there. The two readers of a file's own bytes measure a row with the same rules before they match it, so a row they refuse is dropped from the list rather than matched as written: `fugaro security paths` names the row and the reason on stderr, and doctor counts the list without it. The resolution is what a run matches a change against, what `fugaro security paths` prints and what `fugaro doctor` counts: Fugaro's own floor, then the repo settings' rows, then the repository's own, unioned by row name, each row carrying the layer it came from (SC9) — so a project's row is a level a change reaches, and a repository's own row is one too. The command reads the repository's own block at the base branch and the repo settings out of this machine's cached copy of the published one; it opens no bucket, and a machine that holds no cached layer — or holds one the repository's file does not anchor to, since a layer applies only to a file that names its `project:` and `gcp_project:` — says which of the two it is on stderr rather than printing the floor's rows and the repository's as if the project had written none. Doctor counts the three sources separately, and the one row it reports is one **this repository's own file** wrote that matches no path in the base (D1503): the repo settings' row is shared by every repository of the project, so a row naming a tree this repository does not have is the ordinary case — it is counted like the floor's rows and never measured, because a finding nobody can repair is worse than none. `always_level_3` and the per-run request that goes with it turn review level 3 on when the run resolves its levels (SC10): `true` is the switch and `fugaro run --security` is the request, and both are raise-only, so neither has a value that asks for less and the level's own `none` in a layer does not defeat either. What the key still costs is the image gate: a job image older than 0.22.0 decodes both files strictly and refuses the key whole at bootstrap, so writing it in the layer needs every job image of the project on 0.22.0, and writing it in `fugaro.yaml` needs that repository's image on 0.22.0. Writing `always_level_3` needs one release more: 0.22.0 decodes the key and acts on nothing, so an image built from it runs every change of the project a level short in silence, which is why the launch gates refuse a job image older than 0.23.0 for it, the release whose runner reads the switch. The per-run request is a task field and not a file, so it has a gate of its own: `fugaro run --security` refuses a job image older than 0.23.0, the release whose runner reads the field, because a runner that predates it refuses the whole task at bootstrap.

Outside this table: secrets' values live in Secret Manager and are never in any layer — and a secret name is stored **project-wide by default**: `fugaro secrets set NAME` with no flag writes the project's own container, whose reach is decided per name rather than by enrolment — the repositories the name's own `project_secrets.<name>.allow_data_to` list names, or, for a provider key or a Claude account, every repository the project admits (`infra.ProjectSecretCandidate`; SECURITY.md's "the reach is…"), each of them still bounded by what a published policy admits — until phase 3 gives the mounts to a job shape, `--repo` is what asks for one repository's own copy instead (of a name with a project-wide meaning: a secret a workflow declares is a repository-level secret, accepted and ignored for now under D2313, so its entry stays valid, a shared job mounts only the project's secrets, and `--repo` for one answers a notice), and where the project holds a copy it is the one a run uses — a repository's own copy no longer wins over it ([project-centric/spec.md §6.3](project-centric/spec.md); `fugaro doctor` lists the copy each name resolves to per name, and warns when a name is stored both ways). A project-scope secret is not a layer and cannot be set in one — a workflow's `secrets` is a name and the variable a run exports it as, which a template or a repository's own file may declare (§5), and a name with a project-wide meaning cannot be shared through a workflow's block (a workflow's own secret is shared once for the project through the operator-local `workflow_secrets` block instead — [project-workflow-secrets/](project-workflow-secrets/)); per-person Claude tokens are a later project; the individual layer is flags and env only. `claude_models` (§6) has no row here on purpose: it is a top-level key of the layer file, not a `fugaro.yaml` key at all, so it exists in no repository's file to be scoped — a repository cannot write it even in principle, which is the whole point of the key (§8).

The published policy's own keys are outside this table too — they are set in the node (`config/policy/shared`) and in no layer, and the node *is* the ceiling for the keys it names (§2). What a run does with each of them in this release:

| Policy key | What the run does with it today |
|---|---|
| `version` | must be the version this Fugaro reads; anything else stops the run (release skew, P8). `fugaro run` refuses the launch before it creates an execution, naming the release that introduced the version on the node (a version above every release this binary knows is answered with the upgrade alone); a node older than the binary is refused with the release the model ships in |
| `budget.mode`, `budget.per_run_usd`, `budget.max_run_tokens`, `budget.allowed_models` | applied: the ceiling for the keys the node names, the environment's for the rest |
| `model_prices` | applied: the price table the run's caps are computed with. Its member names are **keyed by the model ID escaped** (RTDB refuses a key holding `.` or `/`, and the documented `deepseek/deepseek-v4-flash` carries one), and every reader decodes them back — the operator reads model IDs in `policy show`, the diff and `--json`, and a run prices the model it calls |
| `allow_repos` | applied: the run refuses a repository the list does not admit (and a slug that is not the task's own repository), before any git credential exists; `fugaro run` refuses an unadmitted repository earlier, with the run's own message |
| `providers` | decoded, validated and accepted, and **applied on a shared job**: there a run holds no route table of its own, so it routes by the node's block cut to the repository the run is for (`internal/runner`'s `resolvePolicy`), which is what its switch resolution and its prices use. A run on a **per-repository** job still routes by the providers its own job carries (`FUGARO_MODEL_PROVIDERS`), and the node's block is what a published switch is validated against when it is written and read |
| `binaries` | decoded, validated and accepted, **applied at finalize**: the block is the owner's grant of the paths a run may add a binary at (`binaries.allow`, doublestar globs relative to the repository root, validated by the same four checks `rigor.areas` and `rebuild.paths` share plus the length bound) and how large one may be (`binaries.max_bytes`, 2 MiB unless the project lowers it), and **the rule is read twice at finalize, because a binary reaches the branch by two roads** ([binary-allow-rule/](binary-allow-rule/) tasks AR3 and AR4; D988, D989, D997). The first reading is what a commit finalize would make — the run's untracked files and the ones the agent staged itself: a file the project admits at that path and within the cap is committed with the run's work, and one it does not admit is refused by name and held out of the commit. The second is the run's own diff (`committedRange...HEAD`, the range the review stage is handed), read over the paths the run's own commits added, so a payload the agent committed itself — or one the fix gate's or the digest step's own commit swept in — fails the run too; the run does not rewrite the commits the agent made (D989), so **the branch carries that file all the same and a person has to delete it**, which is the difference the refusal states between the two readings. Both readings ask one question, and the tolerances are one rule's: a binary the run merely *edited* is not an addition and is left alone, a path a base that moved on already holds a file at is subtracted rather than charged to the run, a rename reads as a delete plus an add and the blob ids say it is a move of a tracked file, and a range nothing could read refuses the run rather than passing it. The **challenger arm's** own leftover commit is read the same way (`shadow.go`), so the two arms' records agree about what the run did. The coder is told the rule before it writes: the implement brief names the admitted paths and the cap (D992, and a project that admits nothing gets no clause, because there is no path to name), the pull request's status section carries a bounded `binaries: …` line naming the admitted files, so a reader knows an unreadable file is in the diff without opening it (D993), and the refusal itself names the two readers who have a fix and that no file in the repository can widen the list — a person adds a path in the owner's project config and publishes it, while `fugaro.yaml` carries no binaries key at all. It is the one key of this table whose *written block* is a statement at publish time and not at admission time: `binaries: {allow: []}` is how an operator takes the published admission away on purpose (a file that says nothing keeps the list the node already carries, D987), while the database keeps no member for an empty list, so the node never *holds* that spelling: an empty block and a write of nothing leave the same node, and both admit nothing — a node carries a block with a value member in it (the globs, a lowered cap) or it carries none. A version-5 reader lists the key as unknown and enforces no rule at all, which is why the node is version 6. **The owner states it in the `binaries:` block of the local project config from fugaro 0.26.0** ([binary-allow-rule/](binary-allow-rule/), plan task AR1): the key is that config's and never `fugaro.yaml`'s (D986 — that file is in the checkout the run's own agent writes), and this layer file has none either — `layerTopKeys` does not list `binaries`, so a layer that writes it is refused by name — the block's own members are the node's (`allow`, `max_bytes`, spelled the same in both documents), and both publish doors carry what the config states onto the node while a config that states nothing keeps the node's block; a version-7 reader knows the member and enforces no rule with it, which is why the node is version 8 from that release |
| `model_grades` | **retired** ([grade-engines](grade-engines/README.md)): a node that still carries the block decodes and no run reads it; `fugaro update` turns each grade into an engine with a `strength` and removes the block. A version-6 reader lists the key as unknown and runs every rung on whatever its own configuration said, which is why the node is version 7 |
| `crafts`, `craft_credentials`, `craft_pools` | **applied**: the project's named model credentials, the ordered pools of them, and the credential or pool each of a run's six crafts sends its calls out on ([model-crafts/spec.md](model-crafts/spec.md) §1–§3). `fugaro project policy publish` writes all three from the operator's own config, and a project that defines none publishes none — no member at all, so its node is byte for byte what it was before they existed. A run reads `crafts` to resolve a stage's model and its access, and the credentials service reads `craft_credentials` and `craft_pools` on every call, so the pool a craft's `access` names is the list that serves it, in the order the node lists its members. **A pool naming a member of each half of a run is refused here**, at `pools.<name>.members[i]`, in one sentence that names the two members and the fix (two pools, one per half): the service selects among a pool's members by tier and the listed order only breaks a tie, while the run's own gateway holds one upstream per stage and never retries a call across a secret, so neither half can walk an order that spans them (`config.ValidatePublishedPools`, which `projectpolicy.Decode` runs — the runner, the credentials service, `fugaro doctor` and `fugaro update` itself all meet the refusal, and `fugaro accounts pool add` will not write such a pool). A crossing pool a node already carries is **repaired rather than refused**, because a refusal at the read of an installation's own config would leave the migration that repairs it unable to read the file it writes: the policy chain's step from 8 splits it into one pool per half and repoints each craft that named it (§2). **The three members are the ones 0.24.0 published and version 9 adds no member**: what the version moves is the crossing rule above, so a node whose pools each name one half changes only its number |
| `routing` | **applied**: with the gateway on, the run rewrites the Claude pins the switch names — `routing.claude.models` is the opt-in list (D1a) — from the canonical ID (`claude-sonnet-5-5`) to the route's own ID (`anthropic/claude-sonnet-5.5`), so the pin the agent is given, the route the gateway sends the call to and the row it is charged from all name one model. A switch this run cannot resolve (a model no job route claims, two routes claiming one model) **halts the run** rather than falling back to the direct path, and `via: auto` is skipped for a Vertex run, which serves Claude under the project's own credential. With the gateway off nothing changes: the pins keep Claude's IDs and the switch has nothing to act on |
| `job_shapes` | decoded, validated and **refused when unusable**: the block must define `standard` (the job shape a workflow that names none runs on, whatever its forge; `fugaro update` writes it into a config that has none), and cpu and memory must be a shape Cloud Run accepts. A job shape is cpu and memory and serves every forge (job-model P5, P4): `timeout_class`, `secrets`, `allow_repos`, `claude_accounts` and `provider` are dropped on read, and `fugaro update` removes a `standard-<provider>` job shape no workflow names. `projectpolicy.Admits` requires the project's `allow_repos`, and `projectpolicy.JobShapeFor` refuses a job shape the policy does not define: a workflow whose `job_shape` the published policy does not define halts at run start (`internal/runner`'s checkJobShape). `policy publish` writes the block from the operator's config (its `job_shapes:` key) and `project show` prints each job shape with the job it maps to |
| `reports_commit` | decoded, validated and accepted, **not applied**: the block is the one repository a report run may open its pull request in (`reports_commit.repo`, spelled `owner/name` the way the whole tree spells a repository, matched to the repository a run is running in through `task.Slug`) and the folder inside it (`reports_commit.dir`, `docs/fugaro-reviews-mirror`, a folder `run-digest` never writes, unless the project says otherwise). A block with no `repo` is refused where it is read (`ValidReportsCommit`, the `routing`/`budget` shape), because a designation that designates nothing reads as one, and a folder that is absolute or walks out of the checkout is refused with it. **No run reads it yet**: the commit run that would is [periodic-reviews/](periodic-reviews/) R9, so today the block is what a publish keeps and a run accepts. The owner states it in the `reports_commit:` block of the local project config ([periodic-reviews/](periodic-reviews/) R14): the key is that config's and never `fugaro.yaml`'s (that file is in the checkout the run's own agent writes, and a key there would let a prompt-injected agent designate the repository its own reports are committed to), and this layer file has none either — `layerTopKeys` does not list it, so a layer that writes it is refused by name, because the file is the launcher's and this member decides where every report of the project lands — while both publish doors carry what the config states onto the node and a config that states nothing keeps the node's designation (a written empty block is how it is taken away on purpose, D987). An agent's `project policy publish` refuses it: the managed gate refuses a member no rule reads, and the decider is the owner. `fugaro project policy show` prints it either way, so a project that commits no report anywhere is one an operator reads. A version-9 reader lists the key as unknown and decodes past it, which is why the node is version 10 |

A key in the `providers` row is not an unknown key: the CLI knows it and does not refuse it the way it refuses a misspelt one (§2, [project-centric/spec.md](project-centric/spec.md)). The two rows differ for a reason worth stating: `providers` has no effect on a run, `routing` decides where that run's Claude calls go and what they cost, so publishing a switch is a live change to every repository of the project.

`test_selection` turns on budgeted test selection for a workflow ([test-selector](test-selector/spec.md)); absent is off and `{}` is on with the defaults. `loop_budget` (default 10m) is the test time of each verify in the loop, `final_budget` (default 30m, or `loop_budget` if longer) that of the last one, and `full_ci.workflow` names the CI workflow whose base-branch runs feed the history. It does not work with a sharded `commands.test`. Add it only after `fugaro update`: an older release refuses the key.

`known_failures` names the CI `workflow` whose failing base-branch tests a workflow's runs leave alone ([known-failing-tests](known-failing-tests/spec.md)); absent is off. `max` (0 to 200, default 10) is the most failing tests before new runs are refused; `fugaro run --fix-ci` launches anyway, to fix them. The list comes from the workflow's `fugaro-junit*` artifacts, so the job's `commands.reports` must name each test as CI does. It needs GitHub, and the App's optional **Actions: Read**; CI that cannot be read warns and launches with no list. A pull request whose only failures are listed is ready, and names them. Add it only after `fugaro update`: an older release refuses the key.

The test command must run every file `FUGARO_TEST_SELECTION` lists, or say which it did not: a file that already passed on the commit, in this run or an earlier one of its chain, is left out of the list, and with none left the test is not run. Some test files are never selected, even when the change edits them, unless an earlier report named them: those under `testdata`, `vendor`, `node_modules` or a directory starting with a dot, and those not named as a Go, Python, Ruby, Java, Kotlin, JavaScript or TypeScript test (a shell script, for one). Full CI covers them.

## 6. The repo settings file

```yaml
# fugaro/project-repos.yaml, in gs://fugaro-runs-acme-fugaro
version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  git:
    provider: github
    pr: { labels: [fugaro] }
  agent:
    review_rounds: 2
    recipe: standard
templates:
  java-service:
    description: Gradle service with Postgres
    image: { tools: { java: "temurin-17" } }
    commands:
      build: ./gradlew assemble
      test: ./gradlew test
      reports: ["**/build/test-results/**/*.xml"]
    cache:
      - { key: [gradle/libs.versions.toml], paths: [~/.gradle/caches] }
    resources: { cpu: 4, memory: 16Gi }
    timeouts: { total: 2h }
  node-web:
    image: { tools: { node: "22" } }
    commands: { build: npm run build, test: npm test }
default_template: java-service
# An explicit Claude model ID a route the installation config already
# defines also serves (mixed-credentials.md §4): provider name -> one
# "anthropic/<id>" per line, never a pattern.
claude_models:
  openrouter: ["anthropic/claude-sonnet-5.5"]
# What every repository of the project treats as security-sensitive
# (security-classification/ §5): the paths a run matches a change against to
# decide whether it reaches the adversarial review level. always_level_3, the
# layer's own switch, is described below. 0.22.0 decodes and validates the
# block; a run, `fugaro security paths` and `fugaro doctor` read it.
security:
  patterns:
    - { name: payments, match: "internal/payments/**", category: credentials }
# Commands that must all exit 0 in the job before a coding run's first agent
# stage, in every repository the settings apply to.
preflight:
  - git lfs version
```

**The layer's own `version` is 1 or 2.** Version 1 writes each of a template's six `commands` keys as a string, as above, and still reads. Version 2 writes them as lists of lines, exactly as a repository's file does — `commands: { build: [./gradlew assemble], test: [./gradlew test] }`. The owner moves the layer to `version: 2` by editing it and publishing; `fugaro update` does not rewrite it, because an older CLI on another admin's machine would refuse a version-2 layer. `[]` on `lint`, `fix`, `render` or `probe` clears a command a template would otherwise supply; `test` needs at least one item; `build` may be left out or `[]` (no build).

`preflight` ([preflight commands](#preflight-commands)) is a top-level key and not one under `defaults:`, where a repository's value would replace it. Every entry is a non-empty command, in a layer of either version. It has no `fugaro settings set` spelling: edit the layer file and publish it.

`claude_models` is the one top-level key (`version`, `project`, `gcp_project`, `defaults`, `templates`, `default_template`, `claude_models`, `governance`, `ab`, `jobs`, `security`, `preflight`, `env`) that adds to the **local** config rather than to a repository's file: it names a route only the owner defines and says which Claude model that route also serves, so a senior review can be routed to it. It may only add an explicit `anthropic/<id>` to a provider the installation config already lists — never create a provider, never change its `base_url`, `auth`, `secret` or any other member, never name a class of models. An entry is appended to that route's own `models`, so it is held to the route-entry rule as well: at most 100 characters, the same bound a route entry carries (`config.CheckModelPattern`), because the gateway applies that rule to the merged table and a longer ID would otherwise leave it refusing to start every run whose job carries the route. The refusal for a claim the installation config cannot take is at the surfaces that hold that whole config: `fugaro config publish` refuses to publish the object at all when a name is not defined, a list is empty, or an entry overlaps another route's pattern, and `fugaro validate` refuses the checkout for the same reasons. A run cannot make that check — its route table is the job's own `FUGARO_MODEL_PROVIDERS`, written per repository with only the providers that list that repository in `allow_data_to` — so a claim naming a provider this repository's job does not carry is a route **this repository does not have**: the claim is dropped for that run, and only a pin on the claimed ID is refused, as a model no provider serves. That is deliberate, because the layer is installation-wide: one claim naming a provider the owner did not list for every repository must not fail the bootstrap of repositories that never name the claimed model, let alone those that do not use a provider at all. The price is not the layer's to set: it comes from the operator's `model_prices`, and never from the built-in catalog — the catalog prices only the models a *route* lists, and the layer's claim is in no route the deployed job carries (below) — so a claimed ID with no `model_prices` row fails the run as unpriced, and the layer cannot make a call cheaper than the ceiling says. The claim reaches a run through the layer (it is never written into the deployed job's `FUGARO_MODEL_PROVIDERS`), so removing it from the layer puts the refusal back on the next launch.

Reserved keys, refused with a message: `environments` (the image catalog, Phase 2, blocked on the base image consolidation) and `extends` (templates do not extend each other in this release). The object has a 64 KiB limit.

Its shape is checked strictly, with the shared config's trust rules: one document, holding a mapping; no anchors, aliases, merge keys, tags or repeated keys; no unknown or reserved keys; no key outside its scope (§5); no credential-shaped value (an Anthropic, OpenRouter, GitHub, Slack, Google API, Bitbucket or AWS key, a PEM private key, or a service-account key file — as a key or a value, anywhere, including inside a comment); and `project` and `gcp_project` equal to what it is read for.

## 7. Commands

The settings family comes first, because it is the one door over every document this page describes: a project-layer key is read with `fugaro settings` and written with `fugaro settings set --layer project`, and the commands below it are the narrower views and the publishing path. The rigor mode's two keys have a dedicated door of their own — `fugaro rigor set`, which writes those same rows through the same write path with the mode's checks beside them — and the review floor is no layer key at all: `fugaro rigor floor` is its command (SD10). Both families write through the one write path, and neither is a second command after the edit — a write of this machine's layer file ends by naming `fugaro update`, which is what publishes, and a repository's own file is published by the owner's own merge to the base branch instead.

| Command | What it does |
|---|---|
| `fugaro settings [KEY\|GLOB ...] [--repo R \| --all-repos] [--layer L] [--grep RE] [--changed] [--why] [--offline] [--json]` | Every setting as one row per key: the value a run gets, the layer that decided it (`WINS`), the built-in default and the state of the read — `ok`, `unpublished` for a local file that differs from the published object, or `unread: <reason>` for a layer that could not be read, which is never shown as a default. Positional arguments are a key, a prefix or a glob, `--repo owner/name` reads one repository's `fugaro.yaml`, `--changed` keeps the rows a layer decides, and `--why` adds one indented line per layer that sets the key, with the value that layer holds and whether it won or was ignored. It writes nothing anywhere — no file, no cache, no cloud object — so it runs in a coding agent's session too |
| `fugaro settings get KEY [--repo R] [--json]` | One row of the same read. A key no layer sets prints its default row and exits 0; an unknown key exits non-zero with the nearest registry names |
| `fugaro settings set KEY VALUE... [--layer L] [--repo R] [--add V \| --remove V \| --add-entry F=V \| --remove-entry N] [--ask] [--executable-changes] [--no-apply] [--dry-run] [--json]` | Writes one key into the layer's own file — `local` the local project config, `project` the local layer file, `repo` a checkout's `fugaro.yaml`, and `default` is never a target — through the shared comment-preserving editor, with a backup and an atomic write. A one-key write prints three lines (what changed, where it is saved, who reads the publish) and the log holds the diff and the rest; a widening, a key unset or an edit of several keys keeps its diff on screen. `--layer repo` with no `--repo` uses the current checkout and refuses when the directory is not one. A string-list key takes its whole list as VALUE..., or one item with `--add`/`--remove`, a map or an object list `--add-entry`/`--remove-entry`, and a list emptied that way is refused rather than written, except the project's own `followup.trusted` and `verifier_accounts`. A widening — a ceiling raised or removed, a name added to a ceiling or trusted list, a `followup.*` key turned on — is the owner's own step: a coding agent's session is refused it at every layer, a repository's own file included (D4031). `--ask` puts back the confirmation a project whose marks say it is managed would otherwise skip, and `--executable-changes` is what allows a write that takes a workflow's commands or image steps away, which run as shell in every run of the repositories that take them. `--dry-run` prints what the edit would do and writes nothing, and `--json` prints that document in the shape `schemas/settings-write.schema.json` describes. A write runs the steps its key declares itself — the published policy node for a key the machine's own config carries, the repo settings file for a project-layer key, and none at all for a write into a checkout's `fugaro.yaml`, which is live once the change is merged — and `--no-apply` saves the change and runs none of them, leaving them owed to `fugaro apply` |
| `fugaro settings unset KEY [--layer L] [--repo R] [--ask] [--executable-changes] [--no-apply] [--dry-run] [--json]` | Removes the key so the layer below decides again, rather than writing a default in its place, which would be indistinguishable from a deliberate pin; a key no layer sets is a sentence and exit 0. Removing a ceiling crosses the same boundary as raising one, and the flags are the set row's, over the same three files. `--json` prints the removal's document with `--dry-run`, which writes nothing |
| `fugaro rigor set MODE [--area GLOB [--name NAME]] [--layer LAYER] [--repo REPO] [--ask]` | Writes `defaults.rigor.default` of this machine's own repo settings file — or, with `--area`, one rule of `defaults.rigor.areas`, which needs `--name` for a glob the layer does not carry yet and renames the one a glob it already carries — through the settings family's own write path: the diff, the backup and the atomic write, and this one file and nothing else. `--layer repo` is refused for both, with the command that states the level here instead, and `--layer local` is refused too, because a rigor mode lands in the repo settings file and nowhere else; `--repo` names the repository the write is about, as `owner/name` or as a path to its checkout, and without it the write is about the whole project. The level a write for a repository is compared against is the one this machine's repo settings resolves for it, so a repository running laxer than its project is the widening step there too. A glob two rules share is refused, because one glob addresses one rule. A level below what the project resolves to today is the sensitive direction, so a coding agent's session is refused it; `hotfix` is refused in either form, naming `fugaro run --mode hotfix`. The write prints the review floor beside it and cannot lower it: the floor is outside every layer, and `fugaro rigor floor` is the command that changes one. A project that has published no layer and has no local file of its own gets one here; a project that has published a layer is never written over, and with no local file the refusal names `fugaro update`, whose Layer stage seeds the file from the published one. A write of this machine's layer file ends with `next: fugaro update`, whose Layer stage publishes it |
| `fugaro rigor floor [show \| set MODE LEVELS \| unset MODE]` | The review floor: per rigor mode, the review levels a run of that mode must run whatever a lower layer asks for. It lives in this machine's project config's `review_floor` — outside every layer, so no repository and no layer moves it — and `fugaro project policy publish` copies it into the policy node the runner fails closed on, so a change here reaches runs at the next `fugaro update`. `show` prints the floor one line per mode and `--json` prints the same answer as a document, and the read tells the two ways a file can name none apart, because they mean different things at publish: a file that says nothing about the key keeps the node's floor standing, while a written `review_floor: {}` is a floor of nothing, which is what takes the published one away. `set MODE LEVELS` writes one mode's floor from a comma-separated list of `l1`, `l2` and `l3` — the floor is the whole list, so a level it drops stops being required — and refuses an empty list, which `unset MODE` is for; `unset MODE` removes one mode's entry and, when that was the file's last one, leaves the key standing as the empty mapping rather than deleting it, because the two spellings mean different things. A removal and a lowering are the owner's own step, and a coding agent's session is refused the write and the removal outright, shown neither the diff nor the sentence |
| `fugaro config show [--workflow W] [--json] [--project-layer FILE] [--offline]` | The resolved config of the checkout. Every value is printed with its source (`default`, `project`, `template <name>`, `repo`), the repo settings' generation and sha256, and the resolved config's sha256 |
| `fugaro config repos [--json]` | The published repo settings: text, generation, sha256 |
| `fugaro config publish [FILE] [--executable-changes] [--ours[=KEY]] [--theirs[=KEY]] [--message MSG]` | Publishes the repo settings; from this machine's own layer file, merged key by key with what was published since its last publish or pull (§8). It ends by saying how many repositories read it at their next run |
| `fugaro config status [--json]` | Per published document (`layer`, `project`): `up to date`, `unpublished changes`, or `the bucket moved`, and the steps still owed. One metadata read; it writes nothing |
| `fugaro config diff [--document layer\|project]` | The key-level changes of this machine's working copy against the generation it was last published or pulled at. Writes nothing |
| `fugaro config pull [--ours[=KEY]] [--theirs[=KEY]] [--message MSG]` (`--message` is accepted and ignored) | Merges both published documents into this machine's working copies and records their generations. A key changed here and in the bucket is a conflict: nothing is written until `--ours` or `--theirs` settles it. With no recorded generation the published repo settings replace the file, which is backed up. A key of `<project>.local.yaml` is never touched |
| `fugaro config history [--document layer\|project] [--limit N] [--json]` | Each published generation, newest first: its time, the user, host and Fugaro version the publisher recorded, its message and the keys it changed. Those four are the publisher's own claims, not an audit trail. Needs a runs bucket that keeps object generations |
| `fugaro config rollback GEN [--document layer\|project] [--executable-changes] [--message MSG]` | Publishes generation GEN of a document again as a new generation, so history is never rewritten. Refused in a coding agent's session |
| `fugaro config list [--json]` | The installations this machine holds, from the local files alone. Publishing and pulling never add or drop one |
| `fugaro config init [--template P] [--base-branch B]` | Writes the minimal file into a checkout that has none |
| `fugaro validate [--json] [--offline] [--project-layer FILE]` | Resolves exactly as the runner will when the project config is selected (otherwise from the cache, saying so). `--project-layer` checks a layer file before it is published, and lets CI without bucket access validate a minimal file |
| `fugaro project policy publish [--seed-repos] [--delete] [--remove-routing] [--remove-allowed-models]` | Builds the project's policy from this machine's project config — the `budget` block, the providers (their secrets by **name**, never a value), `model_prices` (a file that states none keeps the published ones; `model_prices: {}` publishes none), `budget.allowed_models` (a file that states none keeps the published list; `--remove-allowed-models` drops it, and a run then keeps the list its job was deployed with, or allows every model where there is none), the allow-list and the `routing` block — and writes it to `config/policy/shared` with an ETag-guarded write; the diff follows the write, so a failed write prints no diff and says the shared node is as it was. A publish writes no per-repository record; an account serves every repository the project admits, and nothing a job shape or a repository names narrows it. The diff also **warns** when the node it wrote carries a member an older Fugaro refuses whole: a `credentials` block, which stops every older launcher and publish of the project, or `routing.claude.via: cascade`, which stops those **and** every run an older runner image launches — the cost is the whole installation's until it is upgraded, so the operator reads it beside the values. It refuses without the rules marker and refuses a node written by a newer Fugaro. `allow_repos` is seeded from the operator's `repos:` and the shared config's list, and only when the node is absent or `--seed-repos` is passed, so a later publish never re-adds a name an operator removed. `--delete` removes the policy — the `config/policy/repos/*` children first and the shared node last, so a launch mid-delete still sees the policy and keeps its tighter ceiling instead of briefly falling back to the looser one its job's environment carries — and removes the children whether or not the shared node is still there, because a delete that failed on the node leaves them behind and "nothing to delete" on the strength of an absent node would leave that policy text forever; it goes through the same rules-marker gate as a publish, and refuses while runs are in flight. `routing` is written where the operator writes it — this config — and because a published switch is applied by every run of the project (§5), a publish refuses to **drop** an active route the config does not account for, refuses to **turn the credentials cascade off** — a node carrying `routing.claude.via: cascade` with a config that names no Claude switch is refused with its own sentence, because the cascade decides which credential carries a Claude call and never where the call goes, and it is what hands a run the project's other credentials (and, where the chain names a paid source, the paid tiers) — and refuses a config that writes a switch in the same state: the block is kept as the node has it, or rewritten from the config, and nothing else. `--remove-routing` is how the operator says the block goes away **on purpose**, for a node whose switch is not in this config; without it, a config silent about Claude never turns the node's switch off — a node whose switch is an active route, or the cascade, is refused with its own sentence rather than carried over in silence, and an inert block the node already carries is kept as it is — which is why the two together (a config that writes a switch *and* `--remove-routing`) are refused |
| `fugaro project policy show [--json]` | The published policy: its version, its budget block, its allow-list, its providers with each secret's **name**, `require_zdr` and `price_policy`, `model_prices` one line per model under the ID the operator priced it by with the rates it carries, and the `routing` block when the node carries one (a run applies it, §5, and `fugaro project policy publish` writes it from the operator's config) |
| `fugaro project show [--json]` | The effective project: the caps the installation's nodes carry (global, defaults, per repository), the policy, the allow-list with where each entry came from, and the repositories **running now** — the run registry holds the runs in flight, so that list is what is running at this moment, never a history — then the two differences an operator needs, repositories running that the allow-list does not admit and allow-list entries that are not running now (the registry cannot tell "not now" from "never", and the output says so; `fugaro project repos ls` is where a durable answer comes from, from the runs bucket and the spend history rather than from the registry) |
| `fugaro project repos ls [--json]` | One row per repository — the repositories this machine's config holds and the concrete names the published allow-list admits — with the image its job runs, its workflows, its Claude accounts, whether the allow-list admits it and which entry does, and whether this machine's config holds it. The **enrolled** against the **seen**: then the published `allow_repos` with each entry's source, and then, in a section of its own, the repositories that have run in this project — read from the two durable places, the runs bucket's `runs/<slug>/` prefixes and Firestore's `spendDaily` (a project with no Firebase backend, or one whose database holds no history mark, has its spend history *not read* and the listing says which of the two it was, rather than printing an empty history; a read that **fails** is an error, and the command then prints nothing at all) — each with its canonical name where this machine's config names it and its storage slug where it does not, marked admitted or not, and a slug saying why it cannot be passed to the remedy as it stands (a slug is a hash of a name: nothing here can turn it back into a provider/owner/name). The seen list is **never** merged into the rows: a repository read as enrolled on the strength of having run is the misreading the two sections exist to prevent, and its two sources are not one window — the bucket's prefixes are listed with no window at all, only `spendDaily` is read over one — so each entry names the sources it was read from and no window is printed over the list. `--json` prints the same answer as one versioned document, with the rows, the allow-list and the seen list as members of it. Nothing is written: this is a read of what is enrolled and what has run, never a registration |
| `fugaro project repos add <provider/owner/name \| owner/name> [--allow-list-only] [--no-apply]` | Enrols a repository, printing its plan and asking nothing, and does the whole enrolment rather than leaving the steps to the operator: the checkout's `fugaro.yaml` read for its workflows and its base branch and written only for the `gcp_project` anchor line (through the write gate, in that checkout), the repository's `repos:` entry (stating only the `provider` and `base_branch` that differ from the project's) and its `workflow_images` keys written into this machine's project config, the canonical entry added to the published `allow_repos` through the same ETag-guarded write the publisher uses, the policy node published from that config, and the repository's job set deployed with its `roles/run.invoker` grant. `--no-apply` is the same enrolment with those last two steps saved instead of run: the write lands, the two steps are owed, and `fugaro apply` runs them — every other management command spells the flag the same way. Each step is idempotent and the run is resumable: over a repository already enrolled nothing is written and each step says so, and over an enrolment a failure left half done the missing steps are done and the finished ones are left alone. The provider comes from this machine's project config, then the checkout's `fugaro.yaml`, then its origin remote (with no checkout, from the config or the argument's prefix); the workflows and the base branch come from the checkout's `fugaro.yaml` (with none, the remote's), and the image its job runs from the project's own catalog and map; the App ID and the account names come from the project's other repositories. A value it cannot read is refused before anything is written, with the one command that supplies it. A repository on the project's shared jobs needs no checkout: its `fugaro.yaml` is read from its remote. One with a root of its own is deployed from its checkout and without one refuses, naming `--allow-list-only`; without a checkout, a repository the allow-list does not admit is added to it first, because its remote is read through the credentials service, which reads only what the list admits; the entry stays if that read then fails. The next `fugaro update` deletes none of the jobs it deployed. The mapping it writes starts from the map the published node holds, so enrolling a repository cannot take another's mapping away, and it is mapped and never **built**: the first image build is billable and it is `fugaro image build <entry>`'s. `--allow-list-only` writes the published allow-list entry and nothing else — what this command did before the enrolment converged — and is how `*`, the list's own every-repository entry, is written: bare `*` is refused, because a wildcard has no provider, no checkout, no workflows and no image to converge |
| `fugaro project repos rm <provider/owner/name \| owner/name \| *>` | Un-enrolls a repository: removes one entry. It asks nothing, and is refused, with nothing written, while a live run reads a repository the removal would stop admitting: it names the runs (`fugaro runs ls`). Removing `*` is the same command. Both print the resulting allow-list, so the operator sees the enrollment they just changed. It removes the enrolment store by store — the published allow-list entry, this machine's `repos:` entry and its `repo_images:` entry, and the repository's Cloud Run jobs (its workflow job and its check job) and its Cloud Scheduler job, with the allow-list entry written last so a removal a failure left half done is finished by running it again — and it **keeps** the repository's Terraform state and the repository root's own IAM members, the job accounts' and the build account's grants: the state is what an apply of that root plans from and the grants are members only such an apply deletes, so the root goes by hand, [how-to/offboarding.md](how-to/offboarding.md) lays the sequence out, and its last step is the state removal. It also names, before and after the write, what it deliberately leaves — the provider's App installation, the built images, the secrets and their versions, the run history, every pull request a run opened and the remote branch — and it ships no `--purge`. The job a run of the repository may still be executing is kept with its record and its ledger |
| `fugaro project repos status [REPO] [--json]` | The doctor for a repository's enrolment, and the one command that answers "why does this repository not run" without an operator reading six commands' output: with a canonical name it prints that repository's rows in full, and with none one line per repository this project knows with the failing rows under it. The rows are the nine facts that decide whether a run of it can start — the provider App's installation (or the Bitbucket token that admits it), the credential container's **enabled version** (the fact the empty `github-app-key` container lost, and the one that makes the readiness gate plan no job at all), each `claude_accounts` entry's stored token, the `repo_images` key and whether the entry's image is built, the credentials service's record of serving it, the repository's job and its job account's `run.invoker` grant on that service, this machine's project config's `repos:` entry for it, and the last run with its outcome. **Every failing row names the one command that puts it right** — `fugaro secrets set` for a container with no enabled version, `fugaro image build <entry>` for an entry nothing built, `fugaro update` for a missing job, `fugaro project repos add` for a repository nothing admits — because a row that says what is wrong and not what to type is the state the empty container already put the operator in. It is **read-only on every path, `--json` included**, and it reads a credential's presence and never its value: a container's name, whether it holds an enabled version, and that version's age. The exit status is nonzero when a row that blocks a launch fails and zero otherwise, and a warning row never changes it — a row whose read did not answer included, because "I could not look" is not "it is broken". A repository named on the command line that no half of the enrolment knows is a row of its own and a nonzero exit, never an empty screen: a read that answered nothing and a read that did not answer are different facts. `--json` prints the same answer as one versioned document, which is the shape the desktop console reads |
| `fugaro project sync [--bitbucket <workspace>] [--bitbucket-project <key>] [--check] [--github-app-id <id>] [--github-app-key]` | Discovery, on purpose and never automatic: lists the provider's repositories — the GitHub App's **installed repositories** (the App's own API, asked with its JWT and a metadata-only installation token) by default, or a Bitbucket workspace's own with `--bitbucket <workspace>` (Bitbucket's API, narrowed to one project with `--bitbucket-project <key>`) — and offers the ones the allow-list does not already admit, in **one batch, with no confirmation** — then writes them through the same ETag-guarded path `fugaro project repos add` uses. It never removes an entry, so a repository the App has since dropped keeps its enrollment until an operator removes it. `--check` prints that same difference and **writes nothing**: the published allow-list is read and left exactly as it was, so a workspace can be read before anything is decided. The App ID comes from `--github-app-id` or from this machine's project config; the private key is read from Secret Manager only behind `--github-app-key`, after a one-line notice, and that flag is **refused in a coding agent's session** (the value must never reach an agent's process), exactly as `--check-github-app` is. The Bitbucket token is a workspace or project access token, read from stdin or from a hidden prompt — **never from an argument**, which the process's command line and the shell's history would keep — held in memory only for the listing, and named nowhere in its output. Nothing is asked: the batch is written and then printed, so the typed confirmation this command used to take is gone, and no flag answers anything. **Install the App on the repositories you mean to run, and no wider**: what this command enumerates is exactly the installation's grant, so an installation scoped to selected repositories can only ever offer those, while "all repositories" of an account makes every repository created in it afterwards readable through the App — and offered by the next `sync` — including ones nobody meant to run. The same reason is why the installation, and not a person's grant, is the right scope for a run: the App's key is the boundary, and nothing here reads a wider grant than the one it holds |

**Lists take one set of verbs.** `add` and `rm` change one item, `set` replaces the list, `ls` prints the published list and marks what this machine's config would change. `fugaro project trusted` (`followup.trusted`), `fugaro project verifiers` (`verifier_accounts`) and `fugaro project binaries` (`binaries.allow`) are the project's own; `fugaro settings add KEY VALUE` and `fugaro settings rm KEY VALUE` edit any other list key, and `fugaro settings set KEY VALUE...` writes it whole.

`fugaro run` prints `repo settings: <project> generation <n> (sha256 <sha>)` before launching, when one applies; and, for every template that supplied one of the launched workflow's `commands.*` keys, `commands: from template <name> (<keys>; repo settings generation <n>)`.

`fugaro doctor` adds, inside a checkout whose project publishes the repo settings: which layer applies (or why none does); a warning when the repository's last run launched without the layer or on an older generation; a warning when the repository's per-repository copy (the one Cloud Build and the daily image check read) differs from the published object; and, per workflow, a warning when its job image was built from image settings other than what it resolves to now.

It also reports the project's policy, for any installation with a budget backend (nothing here changes anything: doctor only reads). An info line says whether a policy is published and which version — and it reads the node the way a run does, so a node the deployed rules do not carry the marker for is reported as written but governing nothing (with `fugaro update --firebase-project` as the way to make it govern) — or that there is none, or that the installation has no backend to publish one to. Warnings follow for the nine states that need the operator: a policy **newer than this Fugaro** (upgrade — to the release that introduced the node's version, from `projectpolicy.VersionSince`, when the table has a row for it), a policy **older than this Fugaro** (a node a person or a release before this shape wrote: `fugaro update` migrates in place the versions the migration chain reaches — versions 3 (0.9.0) and 4 (0.14.0), which are the ones its chain carries — its policy stage rewriting the node at this Fugaro's version and keeping the members it carries; a version below the chain's first step is one no step reaches, and publishing over an older node is refused, so there the hand move is still to read the list out with `fugaro project policy show`, remove the node with `fugaro project policy publish --delete` and publish again), an **empty `allow_repos`** in a published policy (which is deny-all, not "no policy": enroll a repository), **a repository this machine's config names that the allow-list does not admit** (the state `fugaro project repos rm` leaves behind, which refuses that repository's runs before they mint a git token: `fugaro project repos add` enrolls it), the installation's **jobs still on an older runner image** (a policy published now is one those runs do not read — `fugaro image refresh`, then `fugaro update`), the **deployed rules older than the marker** `config/limits/policyRules` (an older CLI's `fugaro update --firebase-project` redeployed the pre-policy template while the marker stayed, so a published policy is unreadable and every budget-on run halts: re-run `fugaro update --firebase-project` with a current Fugaro), **a rules marker below the generation that carries the policy nodes** (`projectpolicy.PolicyRulesVersion`: it records rules that predate the policy nodes while claiming a generation, so no run reads a policy and `fugaro project policy publish` refuses: the same `fugaro update --firebase-project`, which records this release's generation), **a rules marker below the generation this Fugaro deploys but at or above that one** (generation 1 or 2 while this release deploys generation 3: the rules carry the policy nodes, so the published policy is read and enforced and publishing another is not refused — what they predate is this release's own document, which adds the mobile app's mailbox **and binds the user claim to a device node** (`config/admin/devices/<uid>`, mobile plan P6.4/D166: an account with no node reads and writes nothing at all, and nothing mints one yet — the pairing command is plan task P6.6 and is not built, so the node has to be added by hand), so `fugaro update --firebase-project` from a Fugaro that deploys the current generation is the fix; the skew is reported as what is absent, not as a policy nothing reads), and the opposite skew, **deployed rules newer than this Fugaro** (the marker records a generation above this binary's, so a policy published under them **is** read — `projectpolicy.Read` takes a marker at or above its own generation as deployed — while the rules document itself is a shape this binary cannot verify and must not deploy its own over: `fugaro update --firebase-project` is the wrong move here and refuses the state itself rather than relying on the operator's reading — a marker above the binary's generation stops it before anything is planned, so an older binary cannot downgrade a newer installation's rules or rewrite the marker down — and the fix is a newer Fugaro first: `brew upgrade dimipaun/tap/fugaro`, then `fugaro update`).

`fugaro runs ls` adds a LAYER column once any listed run carries the repo settings: `gen N`, `gen N (not applied)` for a run that resolved without it (a launch from outside a checkout whose `fugaro.yaml` at the ref didn't name the layer's project and `gcp_project`), or `-` for a run with none. `fugaro diagnose` adds a `Config:` line: `repo settings generation N (sha256 <short>)`, with `, not applied` and `; resolved sha256 <short>` appended when they apply; a run with no layer but a resolved sum shows `no repo settings; resolved sha256 <short>` instead.

## 8. Publishing safely

**`--executable-changes` is a CLI check, not an access control.** It gates the repo settings through `fugaro config publish`, `fugaro config rollback`, `fugaro settings set|unset --layer project` and the update stage, which refuses too; `fugaro workflow add|rm` and `fugaro settings --layer repo` gate a repository's `fugaro.yaml` the same way; whoever can write the bucket object directly (for example with `gcloud storage cp`) bypasses the guard below and the sha256 trail. Since the 0.7.0 bucket IAM hardening ([bucket-iam/spec.md](bucket-iam/spec.md)), that is operators only (and, for its own copy, a repository's own build account): a launcher's direct write is refused with a 403. An installation whose operator has not yet run `fugaro setup` to apply the 0.7.0 grants still has every launcher holding `roles/storage.objectAdmin`, with the old, wider bypass, until they do.

`fugaro config publish` refuses in a coding-agent session, before anything else. That is what "only from your own terminal" means here. Since 0.7.0 it is also operator-only in effect: a launcher's own terminal gets the operator-role refusal ([bucket-iam/spec.md](bucket-iam/spec.md)), the same as any other write to `fugaro/`.

One exception: a **managed** project, whose gate exists so that the same session that runs `fugaro update` can also publish the layer that update writes. There an agent's session reaches the deterministic gate instead of this refusal, and the gate admits a layer only on the terms [managed-agent-converge/spec.md](managed-agent-converge/spec.md) §4.2 lists — among them that **no executable key changes, whatever `--executable-changes` says**, because a flag the session itself can pass is not the owner's consent (D1015(e)). The flag below is unchanged for a person's own publish at their terminal, which is the only place an executable change is made.

**`--executable-changes`.** `fugaro update`, `fugaro apply` and a `settings` write's after-steps take no such flag; their refusal names `fugaro config publish --executable-changes`. The project's `preflight` and `env`, and the keys of `config.ExecutableKeys` (a template may set all but `commands.preflight`):

<!-- executable-keys:start -->
- `workflows.*.commands.build`
- `workflows.*.commands.test`
- `workflows.*.commands.lint`
- `workflows.*.commands.fix`
- `workflows.*.commands.render`
- `workflows.*.commands.probe`
- `workflows.*.commands.preflight`
- `workflows.*.commands.rerun_failed`
- `workflows.*.image.apt`
- `workflows.*.image.setup`
- `workflows.*.image.tools`
- `workflows.*.image.skip_build_scripts`
- `workflows.*.cache.warm`
- `workflows.*.publications`
- `workflows.*.env`
<!-- executable-keys:end -->

— values that run as shell, that a command reads to decide where it sends a password or what it loads (`env`), or that (`image.skip_build_scripts`) control whether shell a template already describes runs, in the job or in the image build. `commands.render` and `commands.probe` are gated like `commands.build`: an artifact recipe's render and probe steps run the workflow's own text as shell in the job. `commands.reports` is not gated: it only lists paths to collect, and runs nothing. `inputs.*` is not gated either: the caps are numbers, and they bound what a launcher may attach, not anything a template runs. `config publish` refuses a change to any of these keys, or to the project's `preflight` or `env`, in either direction (`image.skip_build_scripts` going from `false` to `true` is reported too, not only the unsafe direction), unless `--executable-changes` is given, printing each one's before and after under an `EXECUTABLE CHANGES` banner first; changing `default_template` itself is gated the same way, whenever either the old or the new default template sets one of these keys.

**The merge.** The bucket is the source of truth and the local file a working copy. A publish reads the object, merges this machine's changes against the generation it last published or pulled (the base) and the published object, key by key, and writes the result under a generation precondition; if another publisher wrote in between, it reads and merges again, up to three times. Keys changed on one side only land; a key changed on both sides to different values is a conflict, which writes nothing and prints base, yours and published values until `--ours` or `--theirs` (bare for every conflict, `=KEY` for one) settles it. A removed key stays removed; one the bucket changed too is a conflict. Where this machine has no recorded base, the published project document's keys win. For the repo settings nothing then says which side is newer, so `fugaro update` refuses a file that differs from the published one and names the keys: `fugaro config pull` replaces it whole and backs it up (with `--ours` it keeps your keys), `fugaro config publish` publishes yours. `fugaro config pull` runs the same merge into the working copy, and so does `fugaro update` at its plan, which then applies exactly the generations it read, whatever is published after; `fugaro config status` shows the rest.

**One project file and its local file.** `<project>.yaml` is the project document: at rest, after a publish or a pull, it holds the published generation's bytes, comments included. The exception: a derived or retired key the file already held is put back, and a write that carries an unknown key or cannot move or cut a key by whole lines (`repo_claim_deployed_at` among them) re-renders the file. This machine's own keys (`user`, `commit_name`, `commit_email`, `endpoints`, `orchestrator_daemon`, `update_check`, the recorded generations, the owed `setup_pending`, `rigor_pending` and `node_removals`, and `credentials_service.repo_claim_deployed_at`) live in `<project>.local.yaml` beside it, mode 0600, and never leave this machine; every read joins the two, and every write splits them. A project key in `<project>.local.yaml` is refused by name. A write backs the file up first as `<project>.yaml.bak-<UTC>Z`, and only the newest 10 such backups are kept; a hand-named backup is never touched.

**The project document.** `<project>.yaml` is published to `fugaro/project-config.yaml` by the same merge, in the `policy` step of `fugaro apply` and of `fugaro update`; `fugaro/config.yaml` is still written beside it for one release, for teammates on the release behind. It is never published from a coding agent's session: an agent's own project-key changes stay in its local file until the owner runs `fugaro apply`, and every stage the session runs reads the last pulled document instead. A project's `config_mirror: {repo, dir}` makes the credentials service commit the generations a publish writes outside a coding agent's session to a branch of that repository ([SECURITY.md](../SECURITY.md)); a rollback is not mirrored. A failed mirror never fails the publish, and `fugaro apply` mirrors the current generation.

**Who published what.** Every write of the layer or the project document records `fugaro-user`, `fugaro-host`, `fugaro-version` and, from `--message`, `fugaro-message` (one line, at most 200 characters) as object metadata, which `fugaro config history` lists. While an update holds the lease, `fugaro apply` says so in one line: the change applies at the next update.

**The write.** It is made under a generation precondition, so a concurrent publisher is never overwritten, and a diff against the previous object is shown first. The exact bytes are then copied to `builds/<slug>/project-repos.yaml` for each repository the installation config lists. `fugaro doctor` reports a repository whose copy differs from the published object.

**Residual caveats, now that Task 14 and Task 15 have both shipped.** Neither Cloud Build's render step nor the daily check job verifies this copy's sha256 against the canonical `fugaro/project-repos.yaml` — neither account can read that object at all. Cloud Build's render step only refuses a copy whose sha256 changed between submission and render (`_PROJECT_LAYER_SHA256`); the daily check job verifies nothing, trusting the copy as published, the same trust its neighboring build record already carries (design §8, §11's residual risk: a repository-controlled build step holding `objectUser` on its own `builds/<slug>/` could rewrite its own copy, confined to that one repository and the build secrets it already has access to).

**The threat model (design §11):**

- **Who can write.** Operators, since the 0.7.0 bucket IAM hardening. An installation whose operator has not yet run `fugaro setup` to apply the 0.7.0 grants still has every launcher holding `roles/storage.objectAdmin` too (see the lead note above).
- **What a hostile or careless layer could do.** Replace build or test commands for every repository that takes a template: this already takes effect, through the embedded layer every launch carries, with no human reviewing the change first. The project's `preflight` runs in every repository the layer applies to, with or without a template. Since Task 14 and Task 15 shipped, add `image.apt`, `image.setup` or `image.tools` (as dangerous as `image.setup`: it names tools installed into the image) or turn off `image.skip_build_scripts`, which then runs in Cloud Build, including on the nightly rebuild, with no human launching anything. `commands.lint` and `commands.fix` are executable keys too, like `commands.build` and `commands.test`, and so are `commands.render` and `commands.probe` since 0.8.0. Also: raise `resources` or `timeouts`; change `agent.model` or `recipe`; point `base` at another shipped kind; loosen the guardrails for every repository of the project (`governance`, §5) — a larger stage budget or stage timeout, a higher review ratio or fan-out cap — up to the per-run cap, which is the one thing it cannot move; or hide any of this, since a plain bucket write leaves no review trail. And, since the claim shipped, add one explicit Claude model ID to a route the installation config already defines (`claude_models`, §6), which sends that route's model to the provider the owner set up under the owner's own terms — nothing more: the layer cannot create a route, change a route's `base_url`, `auth`, `secret` or `allow_data_to`, name a provider the operator did not define, claim a class of Claude models, or set a price.
- **What already bounds it.** The repo settings cannot hold policy keys, `followup.*`, `base_branch`, `reviewers`, `dockerfile` or `instructions` (§5); the policy ceiling (dollars, tokens, allowed models) still comes from the owner and only tightens, and the governance the layer may loosen is bounded by that same ceiling: the per-run cap is what it may not move, and every stage budget is a fraction under it (G6); a template may declare a workflow secret's *name* (§5), but the value stays in the owner's Secret Manager entries and the project's `workflow_secrets` record is the bound — the credentials service serves a name to a repository only when the record's rule admits that repository, so the layer chooses which admitted names the runner exports and never which repository may fetch one (F19); base images stay `config.Bases`; and every run records the layer's sha256 and generation, which `fugaro runs ls`, `diagnose` and `doctor` show. A `claude_models` claim (§6) is bounded by the route it names: the traffic still goes to a provider the owner defined, under that provider's `allow_data_to` (so a repository the owner did not list for it never gets that route in its job at all — the claim is dropped for that repository's run, and a pin on the claimed ID is refused as a model no provider serves, never sent), the claim is one explicit ID rather than a class, the run needs `budget.mode: enforce` like any other provider model, and the price is the owner's `model_prices`', never the layer's and never the built-in catalog's.
- **The fix, shipped in 0.7.0.** [bucket-iam/spec.md](bucket-iam/spec.md) narrows the bucket grant so only operators (and, for its own copy, a repository's own build account) can write `fugaro/` and `builds/<slug>/`. Each installation's operator applies it by running `fugaro setup`; until they do, the bucket stays writable by every launcher (see the lead note above).

**The readiness gate fires on what the planning config can see.** A project job is held back at
deploy time only where the config making the plan can read the policy node, which means the
readiness gate blocks a *deploy* only where the config making the plan can see a policy, because
that config is what it reads the node through. A config that names **no** `budget.rtdb_url` sees no
policy at all, so the gate never fires for it, whatever the project has published: nothing refuses
that deploy, and the job goes out unable to read a policy that may well exist. That is a gap in the
gate, accepted by the owner on purpose, not a rule a policy would close.

## 9. Rollout (0.6.0)

The order:

1. Release 0.6.0.
2. Every teammate's CLI, and every CI job or pin that runs `fugaro`, moves to 0.6.0.
3. Per repository, run `fugaro image refresh`. This moves its job images and its check job to a 0.6.0 base. Before the repo settings is published there is nothing for it to copy: it writes no `builds/<slug>/project-repos.yaml` (decision L6, a build without a layer never touches a copy), so this step is safe to run against every repository regardless of whether its project has published one yet.
4. Only then publish the repo settings with `fugaro config publish`. It warns, listing repositories whose build records predate 0.6.0.
5. Only then merge a minimal or template-using `fugaro.yaml`.

What an older CLI does, in a repository with the repo settings: a minimal or template-using file is refused as invalid, so there is no silent misrun; a full file runs with today's behaviour, without the project defaults.

Step 5 is safe once Task 14 and Task 15 have shipped (§8): the project's `defaults:` and a template's `commands.*`, `resources` and `timeouts` all take effect at once, through the layer every launch embeds, and a template's `image.apt`, `image.setup` and `image.skip_build_scripts` reach every image a build produces — a human-triggered `image build`/`image refresh` and the unattended nightly rebuild alike.

## 10. Not yet

- **The 0.7.0 bucket IAM hardening** ([bucket-iam/spec.md](bucket-iam/spec.md)): narrows who can write `fugaro/project-repos.yaml` and `builds/<slug>/project-repos.yaml` from every launcher to operators only (§8). Until it ships, the residual risk in §8's "Residual caveats" stands: a repository-controlled build step can rewrite its own `builds/<slug>/` copy, and neither Cloud Build's render step nor the daily check job can tell it from a legitimate one.
- The image catalog (`environments:`): Phase 2, blocked on the base image consolidation — see [layered-config/spec.md §9](layered-config/spec.md#9-the-image-catalog-phase-2-blocked-on-the-base-image-consolidation).
- `extends` (a template extending another).
- `fugaro config extract` (suggesting the repo settings from several repositories' files).
- **`fugaro project show`'s running-now list is still the registry's** (phase 4's discovery surface, [project-centric/implementation-plan.md](project-centric/implementation-plan.md)): the commands that write and read `config/policy/shared` ship in 0.9.5 (§7), `fugaro doctor` reports the policy's state and `upgrade` says that a job's environment copy of the ceiling is inert for the keys a policy governs (§7), and the discovery answer has shipped too — `fugaro project repos ls` prints the enrolled against the seen from the runs bucket and `spendDaily`, and `fugaro project sync` offers the App's installed repositories (§7, [§2](#what-ties-a-repository-to-a-project)). What `project show` still prints for "running now" is the run registry's runs in flight, and it says so; the durable answer is one command away rather than in that output. What no command does yet is enroll a repository the App has dropped-and-reinstalled under a name the list names differently, or reconcile an enrollment against a repository that no longer exists: `repos rm` is the only way out, by hand.
- **A live end-to-end run on a shared job** (phase 3 of [project-centric/implementation-plan.md](project-centric/implementation-plan.md)): the clone half is live as of 0.9.0 (`cloneShipped` is true, `internal/cli/recipes_skew.go`; the flip landed after live Check 38 passed on 2026-10-17 (the owner's ruling: `docs/gcp-live-checklist.md`'s own Check 38 record has still to be written up)), and phase 3's Task 3.5 (the retirement of a repository root) is done: **`fugaro update` retires a repository's root in every update** — its Terraform state and the jobs it deployed, keeping its secret containers, and naming a job a run holds so a later update retires it. What is in the tree: the node carries the job shapes, decodes and validates them (a job shape that names a job Cloud Run cannot deploy is refused where it is published, §5), `policy publish`/`project show` write and print them, a run refuses a workflow whose `job_shape` the policy does not define (fail closed), `fugaro setup` deploys one Cloud Run job and one job service account per (job shape, provider, Claude account) for every job shape a local config names, a launch whose workflow resolves a job shape runs on that job — **every repository runs on the shared job its job shape serves**, a `baked` workflow exactly as a `clone` one, the job shape deciding it and not the workflow's checkout (D2304, D2305) — and a run in it applies the job shape's cpu, memory, timeout, secrets and admission list; a launch that selects a Claude account the job shape's job does not run as is refused (a job shape serves accounts by listing them in its own `claude_accounts`, and one job per account is deployed for it). What is not yet there is the check: Check 53 of `docs/gcp-live-checklist.md` (phase 3's Task 3.7) is OWNER-RUN and has not run, so no run has completed on a shared job end to end ([§2](#which-runs-work-on-a-shared-job-today)). An older binary meets the selection as an unknown config key and refuses the file (its decoder knows no `job_shape:`), so the skew is a refusal at validation and never a run on a job shape nobody selected.
- **The published policy's `providers` block, on a per-repository job** (the other half of phase 1b of [project-centric/implementation-plan.md](project-centric/implementation-plan.md)): the node carries it and a per-repository job's run decodes, validates and accepts it, but does not route by it — such a run routes by the providers its own job carries, so the block is what a published switch is validated against when it is written and read, not what that run routes by. A shared job's run is the half that is served: it holds no route table of its own, so it routes by the node's block cut to the repository the run is for (§2, "Which runs work on a shared job today"), and §5's policy-key table says so. (`routing` is no longer one of these: a run applies the published switch, §5. `allow_repos` stopped being one of these earlier: a run and `fugaro run` both apply it, §5.)
- Per-person Claude tokens.
