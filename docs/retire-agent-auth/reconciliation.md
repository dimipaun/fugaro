# Retire agent.auth: reconciliation

Checked against `origin/main` at `31146c3ab` on 2026-12-05. **Where this document disagrees with
[spec.md](spec.md), it wins.** Decisions D3760–D3768 are open: each carries a recommendation and an
empty answer cell for the owner.

## What the spec means

The spec is one line: "any trace of agent.auth should be gone!" The owner's reason, given with it:
credentials are chosen by the project's routing table and pools (docs/model-credentials-routing), so a
repository has no auth mode. Release 2 of that plan (X2, #4728, shipped in 0.34.0) already refuses the
key on a repository's default branch and in a project layer, and `fugaro update` strips
`defaults.agent.auth` from the published layer (X5, #4893). What is left is the code, tests, schemas,
docs and scripts that still read, write, name or teach the key.

## Assumptions

- A1. "Trace" means the key `agent.auth` and `defaults.agent.auth`, the values it took (`vertex`,
  `api-key`, `oauth`, `cascade`) where they mean an auth mode, the Go names that carry it
  (`config.Agent.Auth`, `LayerAgent.Auth`, `AgentAuths`, `KnownAgentAuth`, `DefaultAgentAuth`,
  `AuthCascade`, `AuthAPIKey`, `AuthOAuth`, `authVertex`, `poolVertexAuth`, `modelAuth`,
  `servedAuth`), and the words "auth mode". It does not mean `providers.<p>.auth` (how a provider key
  is sent: `bearer` or `x-api-key`), `rtdb.Auth`, Firebase Auth, `mcpauth`, or the routing table's
  source kinds `vertex` and `anthropic`, which are other concepts.
- A2. Every run resolves `agent.auth` to its default, `vertex`, today: the default branch refuses the
  key, any other ref drops it (except the runner, F4), and the layer's key is stripped. So every branch
  of the code that tests the value takes its `vertex` arm on `main` now.
- A3. The removal changes no behaviour a run on `main` shows today: each reader collapses to the arm
  `vertex` takes (R1). A reader whose `vertex` arm is itself a bug is a finding, not a silent fix.
- A4. One plan, shipped across one or more CLI releases and one console release; no version gate
  beyond what D3763 settles.

## Spec concept and what the repository already has

| Spec concept | What `main` has |
| --- | --- |
| "agent.auth gone" for users | X2 refuses it on the default branch and in a layer (`config.retiredRefusals`, `CodeRetiredRefused`, `TestRetiredKeysAreRejectedWithTheFix`) |
| Stripping old documents | X5 `update_layer_routing.go` strips `defaults.agent.auth` from the published layer; X3 `localcfg.RetireRelease2Members` empties the installation's members; `config.RetiredKeyNotes` names the key in a file |
| A guard against readers | `internal/config/retired_readers_guard_test.go` sweeps the serving path (credsvc, gateway, routing resolve, pool rule, slip chain, pricing) for `Agent.Auth` and `Access` readers |
| The replacement | `internal/routing` table and pools; `infra.CredentialsServiceServesChains`; `agent.BuildEnv`'s `ChainServed` arm |

## Findings

Measured with `git grep -n -i 'agent\.auth\|agent_auth\|auth: oauth\|auth mode'`: 1425 lines in 356
files: 68 Go source files (277 lines), 133 Go test files, 109 files under `docs/`, 20 under `scripts/`,
7 schemas, 6 console, 2 website, 2 `deploy/`, `README.md`, `SECURITY.md`, one `.claude/rules` file; the
plugin none. The Go names of A1 (`Agent\.Auth|AuthCascade|AuthAPIKey|AuthOAuth|AgentAuths|KnownAgentAuth|DefaultAgentAuth|authVertex`)
are read 161 times in 37 non-test Go files and 252 times in tests.

- **F1 (Gap, user-visible).** Three files still teach the refused key: `README.md`'s example
  `fugaro.yaml` (`auth: oauth  # oauth | api-key | vertex | cascade`) and its "Spend caps" bullet,
  `deploy/sandbox/fugaro.yaml` (`agent: { auth: oauth, ... }`) and `internal/config/example.yaml`. A
  user who copies the README is refused on the default branch. Fixed first (R3, RA1).
- **F2 (Wrong).** `fugaro lift` still proposes writing the key into a project layer:
  `internal/lift/models.go` `authEdit` ("project: agent.auth -> ...") and `AuthOptions`. The layer
  refuses that key since X2. Deleted (R2, RA2).
- **F3 (Exists, dead).** The mixed-account rule is dead after #4901: `config.CheckMixBudget` returns at
  once unless the auth is `api-key`; `internal/cli/run.go`'s `mixedStageAccount`, `mixedRunAccount` and
  the `case "api-key"` arm of the default-account check run only for `api-key`;
  `internal/infra/spec.go`'s `mixedStageAccounts` only under `api-key`. Deleted (RA3, RA12).
- **F4 (Wrong, security path).** A2 is not true of the runner. `internal/runner/runner.go` resolves the
  repository's file with `config.ResolveKeepingRetired` (CS6), which keeps a retired key a non-default
  ref writes. A run on a branch cut before X2 whose file says `agent.auth: oauth` still takes the
  oauth arms: `agent.BuildEnv`'s, `accountchoice.go`'s account walk, `runstore.ModelBasis`'s
  subscription basis. `internal/cli/models_write.go` is the other caller. D3762.
- **F5 (Gap, security path).** The credentials-service switch is two arms: `infra.CredentialsServiceServes(installed, auth)`
  (true only for `cascade`, `api-key`, `oauth`) or `CredentialsServiceServesChains`. Under A2 the first
  is always false and `CredentialsServiceAddress(installed, "vertex")` still hands the address (D3326).
  Removing the auth must keep exactly the chain arm and the address; a test pins both (RA12, RA4).
- **F6 (Gap).** `--context` needs `agent.auth: cascade` (`internal/cli/run.go`, the `--context`
  refusal names "today agent.auth: cascade alone"). No file may write that now, so its `vertex` arm is a
  refusal that names a fix nobody can follow. D3768.
- **F7 (Gap).** `fugaro exec` in a local run (`run.d.Local`) chooses its credential by the auth:
  `cascadeLocalRefusal` tells the user to "use agent.auth api-key or oauth locally", and the live test
  `internal/e2e/live_gateway_test.go` runs a fixture with `auth: api-key`. Under A2 a local run is a
  Vertex run on the developer's ADC. D3764.
- **F8 (Rule: a field never changes meaning).** `fugaro watch --json` writes `runs[].auth` as a
  required string (`internal/watch/json.go`), `-` since D3070 when there is no mode; the console decodes
  it as required (`console/src/shared/schema.ts`, `required(run, 'auth', ...)`) and draws it
  (`live.ts`, `authModeOf`). `watch --json` has no version field. The run's registry entry carries
  `auth` (`budget.AgentEntry`, written by `runner/budget_session.go`; the database rules validate the
  leaf, `rules.json.tmpl`); `fugaro budget --json` carries it `omitempty`. Removing the key from
  `watch --json` breaks every deployed console. D3763.
- **F9 (Rule: update in flight).** A run in flight on an older image writes `auth` into its registry
  entry. Dropping the rules leaf would refuse that write and freeze the run's entry. The leaf stays
  while an image that writes it can run (D3763).
- **F10 (Exists, wire).** `oauth_account` (`runstore.Record`, `runstore.Summary`, `runindex`,
  `runview`; `result.schema.json`, `run-summary.schema.json`) is still written: `recordCredential`
  stores the credential the service answered with. Only its descriptions say "agent.auth: oauth
  workflow". `model_basis` is derived from the auth (`runstore.ModelBasis`), so a new record is always
  `api_list`; the served subscription's dollars are already split per call by the gateway
  (`gateway.Notional`). D3767, R4.
- **F11 (Gap, migration).** Three readers of the old key exist to migrate, not to run:
  `config.dropRetiredKeys` plus `RetiredKeyNotes` (a file or layer that still writes it),
  `update_layer_routing.go` (strips `defaults.agent.auth`), and the routing migration
  (`internal/routing/migrate.go`, `internal/cli/update_routing_migrate.go` via `res.SourceOf("agent.auth")`
  and `cfg.Agent.Auth`, `internal/cli/update_repoauth.go`'s `repoAuthSources`,
  `internal/craft/legacy.go`). The last group reads the decoded field, so deleting the field needs them
  to read the raw document first. D3761.
- **F12 (Rule: update is the whole upgrade).** The strict decoder (`decodeBytes`, `KnownFields`) reads
  the whole file before the retired-key drop. With `Agent.Auth` deleted, a branch file that writes the
  key would fail as an unknown key instead of being dropped and named. The drop must happen on the tree
  before the strict decode, or the key stays in the retired-key table that `decodeBytes` consults (RA20).
- **F13 (Gap, infra).** `infra.repoCtx.reachesVertex` is `Agent.Auth == "vertex" || chain.Vertex`.
  Under A2 the first term is true for every repository, so every installation plans
  `enable_vertex = true` and `credentials_vertex_on` (the credentials service's Vertex role). Dropping
  the term turns both off for an installation whose table names no Vertex chain. `apis.tf` never
  disables an API, but the service's custom role binding goes. Whether any call reaches Vertex with no
  chain naming it is U1; RA12 pins the answer.
- **F14 (Exists).** The settings registry keeps two retired rows, `agent.auth` and
  `layer.defaults.agent.auth` (`internal/settings/registry.go`, `meta_agent.go`, `meta_layer.go`),
  published in `schemas/settings.schema.json` with a `retired` note. D3766.
- **F15 (Open).** History. 14 release-notes files, the superseded plans
  (`docs/credentials-belong-to-models`, `docs/keys-through-service`, `docs/credentials-service`,
  `docs/mixed-credentials`, `docs/named-oauth-tokens`, ...), `docs/model-credentials-routing` itself and
  the live checklist's records of past checks name the key as it was. D3760.
- **F16 (Open).** 20 live-check scripts set or read the key. Some are for checks already passed or
  withdrawn (Check 810 is "kept for the record and never run"); `check-885-retired-keys.sh` writes the
  key on purpose, to see it refused. D3765.
- **F17 (Gap, docs tested).** Current-state documents still teach the modes as live: `SECURITY.md` and
  `website/content/security.md` (eight lines each, pinned by docs tests), `.claude/rules/credentials-service.md`,
  `docs/multi-model.md`, `docs/dogfooding.md`, `docs/project-layer.md`, `docs/git-providers.md`,
  `console/README.md`, `console/docs/json-contract.md`. Two CLI help texts name it
  (`internal/cli/secrets.go`, `internal/cli/setup.go`), and `init`'s `--ask` help
  (`internal/cli/init.go`: "It also asks which agent.auth the project takes", the prompt behind F2), and `website/content/cli-reference.md` is
  generated from them (`go run ./ee/clidoc`).
- **F18 (Exists, comments).** The credentials service, the creds package, the policy and the gateway
  read no auth any more; they name it in comments only (`credsvc/pool.go` names `ValidAuthMode`, which
  no longer exists; `creds/select.go`, `projectpolicy/policy.go`, `gateway/gateway.go`). RA13.
- **F19 (Exists, ee).** `ee/ab/launch.go` defaults `a.Auth` from the arm's base; `ee/ab/admit.go` reads
  it. RA19.
- **F20 (Gap, laconic).** `internal/cli/testdata/laconic_allowlist.txt` holds 14 messages that name
  the key; they go with their messages (each task) and the allow-list shrinks with them.

## Resolutions (one defensible answer)

- **R1.** Every reader collapses to its `vertex` arm, which is what every run takes on `main` (A2);
  the other arms and their tests are deleted, not ported. A task that finds a `vertex` arm that is
  wrong reports it and does not fix it (CLAUDE.md, fix rounds add no behaviour).
- **R2.** `fugaro lift`'s auth proposal is deleted (F2).
- **R3.** The README, the sandbox file and the example config stop teaching the key first, in a task
  with no dependency (F1).
- **R4.** `runstore.ModelBasis(auth)` goes; a new record writes `api_list`. Readers keep both values,
  because old records carry `subscription` (F10). No field changes.
- **R5.** No contract task: every kept edge ends at deleting one struct field, which no stub can stand
  in for (a deleted field does not compile). The readers are removed in parallel, by package, while the
  field still exists; one task deletes it after.
- **R6.** The final guard extends `retired_readers_guard_test.go`'s idea to the whole tree with an
  allow-list, rather than adding a second mechanism.
- **R7.** No `fugaro.yaml`, project-layer or task version bump: the key is already refused (X2, D3072).

## Decisions

| # | Question | Options (recommended first) | Recommendation and why | Answer |
| --- | --- | --- | --- | --- |
| D3760 | Are history documents rewritten? | (a) No: release notes, superseded or finished plans' `spec.md`/`reconciliation.md`/`implementation-plan.md`, and the live checklist's records stay as written; the guard allow-lists them by path. (b) Rewrite every mention. (c) Keep release notes only. | (a). They record what was true then; rewriting them falsifies the record and touches ~90 files for no reader. | |
| D3761 | How long does the migration reader live? | (a) For good, as data: the key stays one row of the retired-key table (named and dropped from a branch file, stripped from a layer), and the routing migration reads the old value from the raw document, never from `Config`. (b) One more release, then removed: an installation that skips that release fails its layer read and a branch file fails strict decode. (c) Removed now. | (a). It costs one table row and one raw read, and every installation at any older release still converges with `fugaro update` alone (CLAUDE.md hard rule). (b) and (c) need an operator step for a skipped release. | |
| D3762 | Does the runner still honour a retired key on a non-default ref (`ResolveKeepingRetired`, CS6)? | (a) No: the runner reads with `Resolve`, so every ref drops the key and names it; `ResolveKeepingRetired` is deleted. (b) Keep honouring it until a later release. | (a). Under release 2 no job carries a credential, so an oauth arm honoured from an old branch can only fail; one reader everywhere is simpler and closes F4. | |
| D3763 | What happens to the run feed's `auth` key? | (a) `watch --json` keeps `runs[].auth` and always writes `-` (its D3070 meaning, "no auth mode"); the console stops drawing it and accepts it absent; the registry entry and `budget --json` stop writing it (it is `omitempty`, so absent is already valid); the rules leaf stays while an older image can write it. The guard allow-lists those three spots. (b) Remove `runs[].auth` now: every deployed console refuses the document. (c) Add a version to `watch --json` and bump it. | (a). It is the only option that keeps every deployed console working (F8, F9). Removing the key for good waits for a `watch --json` version, which is its own change. | |
| D3764 | How does a local `fugaro exec` authenticate? | (a) As today: Vertex on the developer's ADC through the gateway; `cascadeLocalRefusal`'s advice goes; the live e2e fixture moves to Vertex. (b) Pick `ANTHROPIC_API_KEY` from the environment when set, else Vertex: an implicit mode. (c) Read the project's routing table locally: its own spec. | (a). It is what runs today (A2) and adds nothing. (b) reintroduces an auth mode under another name. | |
| D3765 | What happens to the live-check scripts that set the key? | (a) Delete the scripts of checks recorded passed or withdrawn that exist only to exercise an old mode; rewrite the pending ones without the key; keep `check-885-retired-keys.sh` (it writes the key to see it refused) on the allow-list. (b) Leave all 20 as history on the allow-list. | (a). A script an owner may still run must not set a refused key; a withdrawn one is dead code. The list per script is RA21's first step, checked against `docs/gcp-live-checklist.md`. | |
| D3766 | Do the settings rows `agent.auth` and `layer.defaults.agent.auth` go? | (a) Yes, with no settings version bump: a row is one registry key, and keys come and go within version 1. (b) Keep them as retired rows, the place `fugaro settings agent.auth` explains the retirement. (c) Remove them and bump the settings document to version 2. | (a). Precedent: rows such as `batch.seal_key.public_key` and `agent.models.diagnose` left `schemas/settings.schema.json` while its `version` stayed 1. The spec asks for no trace, and `validate` already explains the refusal with the fix. | |
| D3767 | Do `oauth_account` and `model_basis` change? | (a) Keep both names; reword `oauth_account`'s descriptions ("the Claude account the credentials service served last"); `model_basis` keeps both values for old records and new ones write `api_list` (R4). (b) Rename `oauth_account` to `claude_account`, bumping `result`, `run-summary` and the run index's versions. | (a). The field still means the account a run held (F10); only its wording names the auth. A rename costs three version bumps and every reader. | |
| D3768 | What does `--context` need once no repository can be `cascade`? | (a) Out of scope: the refusal stays (its `vertex` arm, R1) with its wording freed of the key, and a follow-up spec decides what `--context` needs. (b) In scope: `--context` needs only the service's address on the job (F5's address arm). | (a). (b) changes what a run may read, which is a security decision beyond removing a key. | |

D3769 is reserved and unused.

## Open tensions and open items

- O1. The owner's launch pause on credits (2026-11-27) may still stand; the plan launches nothing.
- O2. `docs/model-credentials-routing`'s R25 left the published policy's retired members in the
  format for a later release with a gate; this plan does not take them out (they are not `agent.auth`).

## UNVERIFIED

- U1. Whether any model call reaches Vertex for a repository whose table names no Vertex chain (F13).
  Settles: RA12's test against `routing.Resolve` and the credentials service's Vertex arm; the owner's
  Check if the answer is yes.
- U2. Whether any JSON document carries the resolved `config.Agent` (it has `yaml` tags only, so JSON
  would spell it `Auth`). No `"Auth"` key was found in a schema or the console; RA20 confirms by
  building with the field gone.
