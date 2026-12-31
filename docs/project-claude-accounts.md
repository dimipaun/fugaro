# Project Claude accounts: named OAuth tokens for the whole project

Status: **0.9.0, released.** The released Fugaro is 0.54.0, and 0.9.0 is the first release any of this page works on:
an earlier binary reads none of it. `fugaro update` is the whole upgrade. The page is kept out
of the docs hub on the site until the hub lists it. The original design is
[project-named-oauth-tokens/spec.md](project-named-oauth-tokens/spec.md); where it describes a job
per account, this page wins.

**A job carries no account.** The credentials service holds every account's token and attaches one to
each model call. A job shape is cpu and memory, so `job_shapes.<shape>.claude_accounts` is ignored
and `fugaro update` removes it.

Every command on this page is labelled with **where it runs**:

- **per installation** — on the machine that holds the project config
  (`~/.config/fugaro/projects/<project>.yaml`), usually an owner's. A teammate's machine holds the
  same file but not the rights.
- **per repository checkout** — inside a checkout of the repository, in your own terminal.

A token's value is never an agent's: it is read only from stdin or a hidden prompt, never from an
argument, a flag or the environment.

**§12 to §17 are the vocabulary built on top of this page.** An account is one type of a
**credential** (§12), credentials group into ordered **pools** (§13), and the five **crafts** of a
run — coder, first-line review, senior review, security review and the escalation ladder's merge
judge — choose the model they run (§14). What serves a craft's calls is the project's **routing
table** (§17): each model matches one entry, and the entry's ordered chain of sources — the
launcher's pool, a named pool, the project's Anthropic key, a provider key or Vertex — is where the
call goes.

## 1. What a named account is

A named account is:

- **a name**, `claude_accounts.<name>` in the project's local config (§2 writes it). The reserved name
  `default` is the unsuffixed `claude-oauth-token`, declared by its `project_secrets` entry alone.
- **a token**, `claude-oauth-token-<name>`, stored twice: as an entry of the credentials service's
  bundle, which is the copy runs are served from (§10), and **project-wide** in the project's Secret
  Manager, which `fugaro update` copies into the bundle only where the bundle has no entry.
- **no job**: jobs are per (job shape, catalog entry) (§5), and adding or removing an account changes
  none of them.
- **no list**: an account serves every repository the project admits, and the project's
  `allow_repos` is the only gate, asked at each call (§3).

**No launcher's own credentials read a token**, and a run holds none either: the service attaches it
to the call. **But a launcher can have a run spend it** — it writes the task text of the runs it
starts — so what bounds an account's reach is `allow_repos` and the project's budget, not the
launcher's own credentials ([SECURITY.md](../SECURITY.md)).

Only the owner's own terminal declares or stores an account: an agent's session on a managed project
is refused, with the line to run.

## 2. Add an account: one command

**Per installation**, in your own terminal — in a checkout or not:

```bash
fugaro accounts add <name> --shared
```

Without `--shared`, `fugaro accounts add <name>` stores a token of your own in your own pool (`mine`
by default), served to the runs you launch and to nobody else; it writes no config and converges
nothing, and in a checkout whose `fugaro.yaml` has `gcp_project:` it needs no local config. The rest of this page is the project's account, which is `--shared`.

That one command is the whole of it. It writes the account's `claude_accounts.<name>` entry, its
credential (§12) and its pool (§13); the token is stored **project-wide** and in the credentials
service's bundle; the account's `broken` or `exhausted` mark is cleared; and the installation is
converged through the stages `fugaro update` runs. Its last lines say what is left: nothing,
`fugaro creds set` where the bundle could not be written, and `fugaro update` where the
installation's plan would remove something. The update does not stand in for `creds set`.

**The token is read from stdin or at one hidden prompt, and neither is an argument, a flag or an
environment variable.** A managed project takes only the prompt, at the owner's own terminal. The
value is held in memory, cleared after the store, and never written to a file, a log or a message.

`--claude` (`fugaro accounts add acme-team --shared --claude`) runs Anthropic's own login first, on that same
terminal, and Fugaro reads none of what it prints; you then paste the token at the hidden prompt
above. It needs a terminal, and it stops before running anything when `CLAUDE_CODE_OAUTH_TOKEN` or
`ANTHROPIC_API_KEY` is exported, because either one decides which account a login lands on. After the
login, one line says it printed the token: clear your terminal's scrollback.

`claude setup-token` is Anthropic's own command and the only way to mint a token: Fugaro never mints
one. Run it as the person or team whose subscription the token belongs to — one token per
account, signing in to the account that name is for. What Claude Code does when a machine already
holds a token for another account (whether it logs out first, takes a flag, or wants a separate
profile) is not verified by Fugaro, no live check having been run
([named-oauth-tokens/spec.md](named-oauth-tokens/spec.md) §7, U2): `claude setup-token --help` in
your own install is the authority, and nothing here depends on the answer, because what is stored is
whatever value you paste.

**Every command on this page carries placeholders, never a value:** `<name>` is the account's name
and `<token>` is the value you paste.

**What the command does not do:**

- **The `default` account's token**, which `accounts add` will not define. Store it where the service
  reads it with `fugaro creds set claude-oauth-token`. Once the project has a routing table (§17) no
  run is served it: no source and no pool can name `default`.
- **Storing a token with `fugaro secrets set claude-oauth-token-<name>`** writes the project-wide copy
  alone. It is not a rotation (§8): an entry the bundle already holds is never replaced from it.
- **A repository copy** (`fugaro secrets set claude-oauth-token-<name> --repo acme/webapp`).
  **A repository copy does not reach a project job.** No run is served from it.
- **Reading the names back** — per installation, names only, never a value: `fugaro creds ls` lists
  what the service holds, and the project-wide copies are

  ```bash
  fugaro secrets ls --project-wide
  ```
- **Removing an account.** `fugaro accounts rm <name>` is the inverse and converges the same way: it
  takes the declaration and the secret together. Its first write removes the account's
  `claude-oauth-token-<name>` entry (`credential-<name>-key` for a key credential) and its two
  review-signing keys from the credentials bundle in one version, so a failed removal is safe to run
  again; a key credential's `provider-key--<provider>` entry stays. The account leaves every shared pool
  that lists it: the other members keep their order, and a pool it was the only member of stays, empty
  (§13), with its routes and the crafts that name it. The command refuses before it writes or deletes
  anything where the publish that follows could not be made (a conflict in the project config, an install
  that would be refused, a publish that needs a confirmation with no terminal), where a published craft
  this config does not state names the account, or where only the published policy types it. A name no longer declared whose
  token is gone but whose review-signing keys remain loses only those keys. The command is the owner's: a coding agent's session is refused before anything is read, a
  caller who is not a project admin before anything is written, and it writes nothing while a live
  run is served by the account, naming those runs (a run that has had no model answer yet is not
  seen). The bundle's last credential is refused until another is set with `fugaro creds set`.

## 3. What the command writes

The account lives in the operator's local config — `~/.config/fugaro/projects/<project>.yaml`, per
installation, never published to the runs bucket — next to `providers` and `project_secrets`:

```yaml
# per installation: the project's local config
claude_accounts:
  acme-team: {}

project_secrets:
  claude-oauth-token: {}   # declares the default account
```

The `credentials` and `pools` entries written beside it are §12's and §13's.

**An account names no repositories.** It serves every repository the project's `allow_repos` admits,
and the published `accounts.<name>.allow_data_to` is derived from that list at publish, never
hand-written. `fugaro update` removes a leftover `allow_data_to` from the local config. No job shape
and no repository entry names an account.

**The call-time rule (R1).** The credentials service decides a call from two published facts —
the project's `allow_repos` and the account's derived list — and reads no per-repository record: for a
call about a repository, **an account is a candidate when
the project's `allow_repos` admits the repository**, and it serves every repository the project admits
except one the derived list leaves out (a bare `*`, a wildcard provider or owner, or a concrete name nobody enrolled).
A repository dropped with `fugaro project repos rm` stops at once, with no account edit. Pools filter
their members by the same rule, and a call no account may serve halts `no_candidate_credentials`.

**What a publish prints is one count line per account**: `+ account acme-team: 2 repositories`, never
the repositories themselves.

## 4. The names an account may not take

`fugaro accounts add`, `fugaro validate` and `fugaro project policy publish` refuse these where the
name is written (`ValidateClaudeAccounts`,
[`internal/config/claude_accounts.go`](../internal/config/claude_accounts.go)). **Fix:** pick another
name.

- **`default`** is the unsuffixed `claude-oauth-token`.
- **`bitbucket-token`** is the Bitbucket token's own name in the bundle, so an account taking it would
  leave one name meaning two credentials.
- **A name that ends in `-review`**: the suffix is reserved (`ReviewVariantSuffix`). A name that merely
  mentions review is an ordinary account name.

A job shape states no account, no secret and no repository list: its `claude_accounts`, `secrets` and
`allow_repos` are ignored where a file still holds them (`RetiredJobShapeKeys`,
[`internal/config/config.go`](../internal/config/config.go)), and `fugaro update` removes them.

## 5. What `fugaro update` deploys

**Per installation**, `fugaro setup` and `fugaro update` deploy one Cloud Run job per
`(job shape, catalog entry)`. Every one runs as the same service account, which holds no secret
grant, and mounts no secret. `fugaro update` retires a job per account that an earlier release
deployed; until then that job still holds the token it was deployed with
([SECURITY.md](../SECURITY.md)).

Read back what is published, per installation:

```bash
fugaro project policy show
```

It prints the job shapes and, for each account, the repositories its token may be used by (§3). An
account that reaches no enrolled repository is not published.

**Deleting the policy loses what only the node holds.** No upgrade needs it. After
`fugaro project policy publish --delete`:

- **Read the list out first: the publish that follows rebuilds it.** It seeds `allow_repos` from this
  machine's config (`seedAllowRepos`), so a repository you had removed with `fugaro project repos rm`
  comes back when the config still names it, and one you had added by hand with
  `fugaro project repos add` is dropped. After the publish, repair the list with
  `fugaro project repos add <owner/name>` and `fugaro project repos rm <owner/name>`.
- The node's `clone_urls` block and any `routing` block a person wrote are dropped with it.
  `fugaro project clone-url set` writes the first in your own config, which the publish reads.
- Runs of a shared job halt in between: a run whose project has published no policy stops before the
  agent starts.

## 6. Launch a run as a named account

**Per repository checkout**, on the command line:

```bash
# per repository checkout
fugaro run --pool acme-team
```

The name chooses no credential: a run's credential is the routing table's (§17), and the task records
the name, or `default` with none. `fugaro run --token` is refused naming `--pool`, which picks the pool a
chain's `launcher-pool` source resolves to (`fugaro accounts add --shared` writes a pool of one named after the
account). A follow-up (`--pr N`) of a run that recorded an account launches on the table with one note.
`agent.oauth_token` in `fugaro.yaml` is retired and picks no account (§16).

To see the project's accounts, **per repository checkout** (names only, no Secret Manager call and no
value):

```bash
fugaro accounts ls
```

It prints `default` first, then every `claude_accounts` name, sorted, with each one's state where the
project's database answers. A name the `credentials` block declares a
key credential is not in that list: it is no Claude account's token.

After the names it prints the `credentials` block, one line per entry, as
`NAME (TYPE, served by HALF)`: `the credentials service` for every type that has a value (§12).

`fugaro runs ls` grows an `ACCOUNT` column
once one of the runs it lists has an account, and `fugaro diagnose` prints an `Account:` line when
that account is not `default`.

## 7. How a refusal reads, and what to do

No door asks which account a job holds: a job holds none. What can stop a run is:

- **At the launch, before any execution exists:** the project's `allow_repos` does not admit the
  repository, or its job is not deployed. **Fix:** `fugaro project repos add <owner/name>`, or
  `fugaro update`.
- **In the run, before it takes a budget lease:** the runner asks `allow_repos` again from the policy
  it read itself, independently of the launcher that started it.
- **At a model call:** the credentials service has nothing to serve it with
  (`no_candidate_credentials`). The chain's pools are empty, the bundle lacks their tokens, or the
  repository is not admitted. **Fix:** `fugaro doctor` names a token the bundle lacks (§9),
  `fugaro accounts pool ls` an empty pool and `fugaro routing ls` a model with no route.

An account whose token was refused (`broken`) or whose limit is spent (`exhausted`) is skipped;
`fugaro accounts ls` shows it. A `broken` one stays skipped until its token is replaced and its mark
cleared (§8).

## 8. Rotation, revocation and reach

**Rotate with the command that added the account.** Per installation, in your own terminal:

```bash
claude setup-token
fugaro accounts add <name> --shared
```

Paste the new token at the prompt. It replaces the bundle entry and the project-wide copy, clears a
`broken` or `exhausted` mark and leaves the account's pools as they are. If it
prints `fugaro creds set …`, run that: the bundle still holds the old token.

**When runs pick it up:** at their next model call, new runs and running ones alike. The service reads
the bundle at `latest` and keeps it for at most 30 seconds (`BundleCacheTTL`,
[`internal/credsvc/bundle.go`](../internal/credsvc/bundle.go)); a call already in flight finishes on
the old token.

**A minute later, check the mark** with `fugaro accounts ls`: a call that used the old token during
that window can mark the account `broken` again. If it says `broken`, run
`fugaro accounts clear <name>`. Then revoke the old token at Anthropic: nothing here does that.

**To replace the served token alone**, write the bundle entry (`claude-oauth-token` for the `default`
account):

```bash
fugaro creds set claude-oauth-token-<name>
```

It clears no mark, so make the same check a minute later. `fugaro accounts clear <name>` is only for
an account `accounts ls` shows as `broken` or `exhausted`; with no mark it is an error.

**`fugaro secrets set claude-oauth-token-<name>` does not rotate anything.** It stores a new
project-wide version, which no run reads, and `fugaro update` never replaces an entry the bundle
already holds (`readAccount`,
[`internal/cli/update_keys_accounts.go`](../internal/cli/update_keys_accounts.go)). For the same
reason, disabling that secret's versions in Secret Manager revokes nothing.

**To take a token out of service**, per installation:

- reversibly, take it out of each pool that lists it: `fugaro accounts pool rm <pool> <name> --shared`,
  and `fugaro accounts pool add <pool> <name> --shared` puts it back,
  last in the order;
- for good, `fugaro accounts rm <name>` (§2), then revoke the token at Anthropic. It refuses while a
  live run is served by the account;
- a leaked token: revoke it at Anthropic first. That is the only step that stops it outside Fugaro.

**No setting repoints a stage to another account.** `stages.<stage>.claude_account` (`plan`,
`implement`, `review_first`, `review`, `adversarial`, `triage`, `fix`) is retired: a launch skips it
with one note, and `fugaro update` removes it. Change the pool (§13) or the routing table (§17).

**Which repositories the accounts may reach** is the project's `allow_repos`, changed with
`fugaro project repos add <owner/name>` and `fugaro project repos rm <owner/name>`.

## 9. What `fugaro doctor` reports

- **`account-in-bundle`** — the credentials bundle holds each account's token, which is what a run is
  served from. Its fix is the exact line to run. Where the bundle could not be read, it says so.
- **`claude-accounts-stored`** — every named account has a stored copy in Secret Manager. It says
  nothing about the bundle.

## 10. How a token reaches a call

The credentials service ([credentials-service](credentials-service/README.md)) holds every token in
one Secret Manager secret, the bundle, which its own service account alone is granted. A run's gateway
sends each model call to the service under the run's own identity; the service checks the repository
against `allow_repos`, walks the routing table (§17), attaches a token and forwards the call. The
token never enters the job.

What that leaves: **a run can spend a token but not read it**, for as long as the run lives. A hostile
run's reach is the chains its models match, within the project's budget.

## 11. Limits of this release

- **A GitHub run on a shared job reaches its provider.** The job carries no App ID and mounts no App
  key (`projectJobEnv`, [`internal/infra/jobsurvivors.go`](../internal/infra/jobsurvivors.go)): the
  credentials service resolves the App, signs, and answers the run's installation token. A Bitbucket
  repository's runs go through the service's Bitbucket proxy, and `checkout: clone` is shipped
  (`cloneShipped`, [`internal/cli/recipes_skew.go`](../internal/cli/recipes_skew.go)). It has no
  mounted secret: every credential a run uses comes from the credentials service. What else it does
  not carry is the table in
  [repo-settings.md §"Which runs work on a shared job today"](repo-settings.md#which-runs-work-on-a-shared-job-today):
  no `FUGARO_CHECKOUT` (which no run reads any more), no local compute-price override and the default
  budget grace.
  A run's routes, prices and allow-list are the published policy's, never the launching machine's.
  **No live check has proved a run end to end on a shared job:** the plan's own
  (`docs/project-centric/implementation-plan.md` Task 3.7) has not been run.
- **No per-account budget dimension.** The budget schema is keyed by model, repository, project and
  person, never by credential: a run on a named account adds to the notional (subscription,
  unbilled) counters, and the account's own limits are Anthropic's, not Fugaro's
  ([named-oauth-tokens/spec.md](named-oauth-tokens/spec.md) §9).
- **Unverified without a live check:** whether one account's token serves several concurrent runs
  comfortably (a sizing question, design §7 U3), and how Claude Code mints a second token on a machine
  that already holds one (§2, U2).

## 12. Credentials: the account names, typed

The account above is one type of a more general thing: a **credential** — a name and a type, in the
same local config, in a `credentials:` block. The types Fugaro reads are:

| Type | What it authenticates with | Served by | Declared by |
| --- | --- | --- | --- |
| `claude-oauth` | a Claude subscription's OAuth token, which is what every account of this page is | the credentials service | `fugaro accounts add <name> --type claude-oauth` |
| `anthropic` | an Anthropic API key | the credentials service | `fugaro accounts add <name> --type anthropic` |
| `openrouter` | an OpenRouter key; the credential's name **is** the provider entry's name ([multi-model.md](multi-model.md) §2) | the credentials service | `fugaro accounts add <name> --type openrouter` |
| `vertex` | nothing — it is built in, and it is never defined | the run's own gateway | no command: it exists in every installation |

`fugaro accounts add <name> --type claude-oauth` writes the entry beside the account block it has
always written (§3), and that is what makes the name one a pool (§13) may list. It also puts the
token in a **pool of one named after the account** — `pools.<name>.members = [<name>]` — unless
`--pool <name>` names another pool, which the token joins with the members that pool already has. A
pool the command declares is the project's: `principal: {kind: project, id: <project>}` and no owner,
so it publishes as legacy-open and serves every run; a pool it joins is left as it was. A
key credential gets no pool: no pool walks a provider key. The pool takes the credential's own name,
which is the one collision §13's namespace rule admits. Without the flag, a name no credential holds
is a `claude-oauth` add: the entry and the pool of one, on an account already declared too. A name the config already defines with another type is
**refused** rather than retyped: a type decides which half of a run serves the name, and the file is
where a type is changed.

A credential carries a **name and a type and no grant of its own**. A credential a pool lists serves every repository the project admits, as its account
entry does, and the pool narrows nothing.

**Three of the four types are declarable by this command.** `--type claude-oauth` stores the account's
own token as above; `--type openrouter` and `--type anthropic` read a **key exactly as the token is
read** (§2). No job mounts any of them: the credentials service serves each from its bundle. An
`openrouter` key needs its `providers.<name>` entry first, and the command stores it in the bundle
once for the project, as `provider-key--<name>`. An `anthropic` key is stored project-wide as
`credential-<name>-key` and is served once `fugaro creds set credential-<name>-key` — a bundle
writer, refused in a coding agent's session — has written the value there too.
`vertex` stays **built in** and is refused as such, and `openai` and `codex-oauth` keep refusing as
**not yet**: Claude Code speaks the Anthropic Messages API and the gateway never rewrites a request
body, so a type whose provider does not answer that API needs a design of its own. Nothing stops the
owner defining any of the four by hand in this prefix's `credentials:` block, and the project's own
key path is unchanged: `fugaro secrets set` stores a key the project holds.

**A write converges the older keys.** Every write of this local config
converges the craft vocabulary first
([`internal/cli/init_install.go`](../internal/cli/init_install.go)'s `writeLocalConfig`): each `claude_accounts`
entry gains a `credentials` entry of the type every one of them is, and the crafts below (§14) gain
the accesses its stage keys named, so an installation that never writes a `credentials:` block itself
keeps the same names. `fugaro update` runs it, then removes the retired `stages.<stage>.claude_account`
keys (§8). `claude_accounts` and `default_claude_account` stay.

## 13. Pools: an ordered list of credentials

A **pool** is a name, a strategy and an ordered list of members, where each member is a credential
the same file defines or the built-in `vertex`. Pools and credentials **share one namespace**: a pool
may not take a credential's name, except as that credential's **own pool of one** — the pool whose
only member is the credential the name holds, which is what a subscription token is put in
(D3176).

```yaml
# per installation: the project's local config
credentials:
  - name: acme-main
    type: claude-oauth
  - name: acme-spare
    type: claude-oauth
pools:
  - name: acme-claude
    strategy: failover
    members: [acme-main, acme-spare]
```

`fugaro accounts pool add <name> <member>...` **adds** the members the pool lacks, in the order given,
and creates a pool that does not exist; `fugaro accounts pool set <name> <member>...` replaces the
**whole list** of one that does (D5110). On `add`, `--strategy failover|round-robin` says how the list
is walked, and a new pool with no strategy is `failover`. `fugaro accounts pool rm <name>` removes the pool and **clears the crafts whose access
named it**, on the same bytes, rather than leave an access pointing at nothing.
`fugaro accounts pool ls` prints each pool's strategy, its members in order, which half of a run
serves them.

`fugaro accounts pool rm <name> <member>...` takes members out: the rest keep their order. `fugaro
accounts pool move <member> --to <pool> [--from <pool>]` moves one to a pool that exists, in one edit;
`--from` may be left out when one pool lists it. `fugaro accounts pool rename <old> <new>` renames a
pool.

**A pool may be empty.** It stays, with its routes, and serves nothing: the edit that empties it says
where each route's runs go now, marking a paid source, and a launch warns `pool <name> is empty: add an
account`. A shared pool cannot be emptied while the job images or the credentials service are older
than this release: run `fugaro update` first. A token in no pool and a route to an empty pool are
`fugaro doctor` warnings.

Without `--shared` these edit your own pools, each in one call at the credentials service, so two
writers keep both changes. A rename of your own pool moves your designation with it, and is refused
while a live or paused run of yours may use the pool.

`fugaro accounts pool rename <old> <new> --shared` changes the published policy, this config, the
project config and everyone's designation, in that order; stopped part way, the same command finishes
it. It is your own terminal's alone, and is refused while a live or paused run may use the pool or the
new name is taken. A config on another machine says the old name until it takes the project config, a
repository's `fugaro.yaml` is not edited, and a token contributed under the old name is withdrawn
under it.

With `--shared`, the three writes edit this config file. `ls` reads it too or, in a checkout on a
machine with no local config, the config an operator published; it reads your own pools at the
credentials service, and `--json` reads the project's database for its figures. A coding
agent's session may run the shared writes but `rename`, which name only accounts this config already
declares (D3425), and is refused for your own pools. A shared write whose policy could not be published,
such as one that leaves a routed pool unable to serve its model, is refused with the file unchanged; a
config that already could not be published may still be edited, so it can be repaired one command at a
time.

**A pool's members are all served by one half of a run, and a pool may not name members of both.**
An `openrouter` or `vertex` member is walked by the run's own gateway; a `claude-oauth` or
`anthropic` member is walked by the credentials service, which **selects by tier within a run — a
subscription before an API key** (D154). Neither half can walk an order that spans them — the
service serves by tier, with the listed order only breaking a tie, and a gateway holds one upstream
per stage — so a pool that names a member of each is **refused where it is declared**: `fugaro
accounts pool add` and `pool set`, the two doors a new member list comes through, turn it down in one sentence that
names the two members and the half each is served by. The fix the sentence names is two pools, one
per half, with each craft's access naming the one its stages need; `fugaro accounts pool ls` says
which half serves a pool's members. A pool an earlier release wrote is read as it stands — an
installation's own config keeps loading, `fugaro update`'s own load included — and the step that
splits such a pool into one pool per half ships in the same release as this rule.

**A pool of two or more Claude OAuth credentials rotates among its tokens by its own rule.** The
project's `subscription_spread` switch is **retired** (D3177): a pool is walked by the `rule` it
declares — `ordered`, `round-robin` or `failover` (§17) — and a pool written before rules existed
keeps the `strategy` it named, `failover` where it named none. So a pool that served nothing while
the switch was off walks its tokens from the release that retires it, and `fugaro update` says so,
one line per pool, before it writes anything. What
replaces the switch is the rule written where the pool is.

## 14. Crafts: which model, and whose credential

There are five **crafts**: `coder`, `review` (the first-line review), `senior-review`,
`security-review` and the escalation ladder's `merge-judge`, which a judge run's single stage is
charged to. Each craft has **two halves** — the model it runs, and the **access**: what its calls go
out on — and the two halves **inherit separately**, so a craft that sets one half keeps the other
half it follows:

| Craft | Follows |
| --- | --- |
| `review` | `coder` |
| `security-review` | `senior-review` |
| `merge-judge` | `coder` |

**A craft's access is no longer a craft key.** What serves a craft's calls is the chain the project's
**routing table** resolves the craft's model to (§17), and the table is the project's own choice in
this machine's config — never a repository's. A model no entry of the table matches is a run that
cannot start, and `fugaro routing ls` names it. The keys that used to make this choice are **retired**
in the repository's `fugaro.yaml` — `agent.oauth_token` and
`agent.crafts.<craft>.access` — and `fugaro update` reports each one it finds and writes the table it
was standing in for (§16).

**Where the model half may be written:**

- a craft's **model** is `agent.crafts.<craft>.model`, and the repo settings may set it for every
  repository of it, because it chooses a model and never a credential
  ([repo-settings.md](repo-settings.md)).
- a **source** the table names must be one the installation **holds** — a credential or a pool of §12
  and §13, a provider key, or `vertex` — and a name no layer holds is reported by `fugaro routing ls`
  and by `fugaro validate`, and refused at the launch, before the run's first call.

`fugaro craft ls` is the read that answers the question the three documents answer only by hand:

Its columns are `CRAFT`, `MODEL`, `MODEL FROM`, `CHAIN` and `SERVES`, one row per craft: the
**model** and where it came from (the layer that wrote it — `repo`, `local` or `project` — the craft
it was inherited from, or `default`), the **chain** the project's routing table resolves that model
to (`docs/model-credentials-routing`), and whether a run **serves** it — `yes`, or `no:` and the
first refusal, a model no entry of the table matches among them. It is **offline**: it reads this checkout's
`fugaro.yaml`, this installation's own config and the repo settings file the last cloud read cached,
and reaches no bucket, no database and no host. `--json` prints the versioned document the console
reads.

**What a run resolves and what serves it** — the two limits this page carried while the crafts were
being read only, and what stands in their place:

- **A craft's model is what its stages run.** A stage's model is the first of these rungs that
  answers, most specific first: a review level's own model
  (`agent.levels.l1/l2/l3.model`), **the craft's model**, `agent.models.<role>` and `agent.model`. A
  craft that sets no model therefore resolves exactly as it did before, and both `agent.models` and
  `agent.model` keep every meaning they have. The resolved model is written where the run's own
  readers already read a stage's model, so the pins the agent is given, the gateway's allow-list, the
  price row `cost.go` charges and the run record's `StageTiming.Model` name one answer
  ([multi-model.md](multi-model.md), [models-commands/spec.md](models-commands/spec.md)).
- **The published node is what serves a run.** `fugaro project policy publish` writes the crafts, the
  credentials, the pools and the routing table **from this installation's own config**, and a run is
  served from the node: the credentials service reads a pool's members there on every call, and the
  run's own gateway reads the craft whose stages it runs. So the pool a chain names is the list that
  serves the craft's calls, in the order the node lists its members, on the one half §13 keeps a pool
  on ([repo-settings.md](repo-settings.md)).

## 15. Aliases are retired

`claude_account_aliases` and the command that edited it are gone: a repoint changed no model call's
credential. `fugaro update` writes each alias's account into `default_claude_account` and every
`stages.<stage>.claude_account` that named it, and removes the block. Until then the file loads and
reads exactly that way. To move keys from one account to another, use `fugaro accounts switch` (§16).

## 16. Moving every key from one account to another: one command

`fugaro accounts switch` moves the keys of **your local project config** that name an account:

- `default_claude_account`;
- each `stages.<stage>.claude_account`, which is retired (§8).

**Neither key picks a run's credential.** To move what runs spend, change the pool's members (§13) or
the routing table (§17); a craft's access is not moved either, and the command names the crafts it
left.

```bash
# per installation, in your own terminal
fugaro accounts switch <from> <to>
fugaro accounts switch <from> <to> --dry-run
```

`switch` prints one line per key it rewrites, as in `default_claude_account: old-team -> acme-team`,
writes them in one edit, and converges through the stages `fugaro update` runs. It asks nothing, and
its last line is what is left: nothing, or `fugaro update`. `--dry-run` prints the keys and the diff
and writes nothing.

- **Nothing is deleted.** `claude_accounts` and `credentials` keep both names, with their tokens, so
  a switch is reversible by running it the other way.
- **`<to>` must already be declared here**, in `claude_accounts` — never `default`.
- **`<from>` may be a declared account or `default`**, never a **pool** or one of a pool's
  **members** (§13). The refusal names the command that settles it.
- **A switch changes new launches only.** Nothing here rewrites a running run's record, ledger or
  counters ([design/update-in-flight.md](design/update-in-flight.md)).

## 17. The routing table: which source serves a model

§12 and §13 name the credentials and the pools; the **routing table** is what spends them. It is the
project's own — it lives in **this machine's config**, under `model_routing:`, and a repository's
`fugaro.yaml` has no such key.

The table is one list of entries. Each entry matches a model or a pattern and names an ordered
**chain** of **sources**, the first usable one of which serves the call:

| Source | What it is |
| --- | --- |
| `launcher-pool` | the pool the run's launcher designated for their own runs |
| `pool:NAME` | a pool this project declares (§13) |
| `anthropic` | the project's Anthropic key |
| `provider:NAME` | a provider key this project declares, by name ([multi-model.md](multi-model.md)) |
| `vertex` | the built-in Vertex (§12) |

```yaml
# per installation: the project's local config
model_routing:
  - match: "claude-*"
    chain:
      - {kind: launcher-pool}
      - {kind: anthropic}
  - match: "claude-sonnet-5-5"
    chain:
      - {kind: pool, pool: acme-claude}
      - {kind: anthropic}
```

A call goes out on the **first usable source** of its entry's chain: a source this repository is not
admitted to (§3), or a pool whose members are all spent, is **skipped** and the next one serves —
which the run records and the console marks as a fallback. **The most specific match wins**: an exact
ID over a pattern, and the longer pattern over the shorter, so `claude-*` and one exact model sit
beside each other. A model **no entry matches is refused**: a run that would call it cannot start, and
`fugaro routing ls` says so per model. Nothing is downgraded silently — a source that should serve
another model says so in the entry, `provider:openrouter@claude-sonnet-5`.

`fugaro routing ls` prints the table and, under it, one row per model a run of this project can be
served on, with the entry that answers it and why. `fugaro routing set <pattern> <source>...` writes
one entry — replacing the entry that pattern already answers, where it stands — and
`fugaro routing rm <pattern>` takes one out. Both are the **owner's**, refused in a coding agent's
session for the reason §13 gives, and both write nothing while the table they would leave is one the
checks refuse, each refusal naming the fix. The table reaches a run through the published policy,
which `fugaro update` publishes.

**The table replaced the craft access keys.** A craft's model resolves to the entry that matches it,
and `fugaro craft ls` prints that entry's chain in its `CHAIN` column (§14). The repository keys that
used to make this choice — `agent.oauth_token` and `agent.crafts.<craft>.access` — are
**retired**: `fugaro update` reports each one it finds and writes the table it was standing in for,
and the release after refuses them (§16). `fugaro run --pool` names, for one run, the pool a chain's
`launcher-pool` source resolves to; `--token` is retired with the keys it named.

**A pool's own members.** A pool is a name, a `rule` and the members it walks, in order; its
`principal` is who its tokens are handed to, and its `owner` stays the email of the person it is
served to (§13). `fugaro accounts pool designate` records which pool your own runs go out on — what a
chain's `launcher-pool` source resolves to — and `fugaro accounts pool contribute` puts your own
token into a pool that takes contributions, with `withdraw` and `rm-member` taking it back out.
`fugaro accounts pool ls` prints each pool with its rule, its members and the half that serves them.

**What this release leaves on the bridge.** A configuration the checks would refuse — a Claude model
through a provider before the live check that admits it, a Vertex model with no checked-in spelling —
is **not** written into the table: `fugaro update` leaves it where it was and names it, one line per
entry, so a run that depended on it is served as it was. The repository's old record,
`creds/repoauth/<slug>`, is still written beside the table for this release, so a run whose image
predates the table still resolves.

## See also

- [project-named-oauth-tokens/spec.md](project-named-oauth-tokens/spec.md) — the design, its
  decisions (D1 to D10) and its threat model.
- [named-oauth-tokens/spec.md](named-oauth-tokens/spec.md) — the repository-level feature this
  one carries to the project job.
- [repo-settings.md](repo-settings.md) — job shapes, `job_shape` and the repo settings, and which
  layer may write each craft key.
- [multi-model.md](multi-model.md) — the provider route a craft's access may name, and the gateway
  that serves it.
- [models-commands/spec.md](models-commands/spec.md) — `fugaro models` and the model keys a run
  reads today.
- [gcp-setup.md](gcp-setup.md) — the page that creates the GCP project a shared job runs in.
- [SECURITY.md](../SECURITY.md) — what a job holds, and what the credentials service serves it.
