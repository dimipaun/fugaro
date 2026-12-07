# Retire agent.auth: reconciliation

Checked against `origin/main` at `31146c3ab` on 2026-12-05. **Where this document disagrees with
[spec.md](spec.md), it wins.** Decisions D3760–D3769 are all answered by the owner on 2026-12-05 and
settled: eight as recommended, D3764 and D3768 not (their answers reshape RA4, RA9, RA10, RA11 and
RA25, and add O6 and O7).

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
- A2 (amended after review). A run from the default branch resolves `agent.auth` to its default,
  `vertex`: the default branch refuses the key and the layer's key is stripped. A branch file that still
  writes it is kept by `runner.ResolveConfig` (`ResolveKeepingRetired`), which the runner, a local
  `fugaro exec` and the CLI's launch reads of that branch (`run.go`, `project_job.go`) all go through
  (F4). Only those branch-file runs still reach a non-`vertex` arm.
- A3. The removal changes no behaviour of a run from the default branch: each reader collapses to the
  arm `vertex` takes (R1). Branch-file runs change, and that is D3762 and D3764. A reader whose `vertex` arm is itself a bug is a finding, not a silent fix.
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

- **F1 (Gap, user-visible).** Two files still teach the refused key: `README.md`'s two example files
  (`auth: oauth  # oauth | api-key | vertex | cascade`, and a second with `auth: api-key`) and its
  "Spend caps" bullet, and `deploy/sandbox/fugaro.yaml` (`agent: { auth: oauth, ... }`);
  `internal/config/example.yaml` only says "A repository has no auth mode". A user who copies the
  README is refused on the default branch. Fixed first (R3, RA1).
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
  subscription basis. `runner.ResolveConfig` wraps it, so the CLI's launch reads of a branch file
  (`run.go`'s ref auth, `project_job.go`) and a local `fugaro exec` honour it too; `launch_budget.go`'s
  `checkoutConfig` oauth checks read the checkout the same way. `internal/cli/models_write.go` calls it
  directly for the migration (F25). D3762.
- **F5 (Gap, security path).** The credentials-service switch is two arms: `infra.CredentialsServiceServes(installed, auth)`
  (true only for `cascade`, `api-key`, `oauth`) or `CredentialsServiceServesChains`. Under A2 the first
  is always false and `CredentialsServiceAddress(installed, "vertex")` still hands the address (D3326).
  Removing the auth must keep exactly the chain arm and the address; a test pins both (RA12, RA4).
- **F6 (Gap, amended after review).** On a repository's own job `--context` passes today wherever the
  service is installed: `CredentialsServiceAddress(installed, "vertex")` is true. Only its refusal text
  is stale ("today agent.auth: cascade alone"). The refusal that always fires under `vertex` is the
  shared-profile one (`ServiceSwitchedAuth("vertex")` is false), whose fix names a switch no file can
  set. D3768: (b), a shared job is gated on the service's address alone (RA4, O6).
- **F7 (Gap).** `fugaro exec` in a local run (`run.d.Local`) chooses its credential by the auth:
  `cascadeLocalRefusal` tells the user to "use agent.auth api-key or oauth locally", and the live test
  `internal/e2e/live_gateway_test.go` runs a fixture with `auth: api-key`. A local run whose file
  writes nothing is a Vertex run on the developer's ADC; one whose file writes `api-key` goes through
  the gateway on the developer's `ANTHROPIC_API_KEY` today (amended after review). D3764: not settled
  here; a local run keeps today's credential choice (the exec hold, R8) until its own spec (O7).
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
  workflow". `model_basis` is derived from the auth (`runstore.ModelBasis`), so a new record is
  `api_list` except on a branch file the runner keeps (F4) — always, once RA11 lands; the served subscription's dollars are already split per call by the gateway
  (`gateway.Notional`). D3767, R4.
- **F11 (Gap, migration).** Three readers of the old key exist to migrate, not to run:
  `config.dropRetiredKeys` plus `RetiredKeyNotes` (a file or layer that still writes it),
  `update_layer_routing.go` (strips `defaults.agent.auth`), and the routing migration
  (`internal/routing/migrate.go`, `internal/cli/update_routing_migrate.go` via `res.SourceOf("agent.auth")`
  and `cfg.Agent.Auth`, `internal/cli/update_repoauth.go`'s `repoAuthSources`,
  `internal/craft/legacy.go`). The last group reads the decoded field, so deleting the field needs them
  to read the raw document first. D3761.
- **F12 (Rule: update is the whole upgrade).** The strict decoder (`decodeBytes`, `KnownFields`) reads
  the whole file before the retired-key drop; its callers are `resolve`, `config.AgentOf`, `RepoOf` and
  `SecurityOf` (`credsvc/workflowsecrets.go` reads `RepoOf`, `cli/security.go` reads `SecurityOf`).
  `decodeTree` (`lifted_drop.go`) strictly decodes the tree too, in resolve's layer arm, its
  keep-retired arm and `AgentOf`; RA20 drops the key from the tree before every one of these decodes,
  the keep-retired arm included, or the migration's own read fails on the files it migrates. With `Agent.Auth`
  deleted, a file that writes the key would fail as an unknown key in each, and the credentials service
  would start refusing that repository's workflow secrets. RA20 moves the drop into `decodeBytes`.
- **F13 (Gap, infra).** `infra.repoCtx.reachesVertex` is `Agent.Auth == "vertex" || chain.Vertex`.
  Under A2 the first term is true for every repository, so every installation plans
  `enable_vertex = true` and `credentials_vertex_on` (the credentials service's Vertex role). Dropping
  the term turns both off for an installation whose table names no Vertex chain. `apis.tf` never
  disables an API, but the service's custom role binding goes, which runs in flight through
  `vertexThroughService` may need. Whether any call reaches Vertex with no chain naming it is U1.
  Collapsing to the `vertex` arm (R1) keeps the term true; narrowing it is D3769.
- **F14 (Exists).** The settings registry keeps two retired rows, `agent.auth` and
  `layer.defaults.agent.auth` (`internal/settings/registry.go`, `meta_agent.go`, `meta_layer.go`),
  published in `schemas/settings.schema.json` with a `retired` note. D3766.
- **F15 (Open).** History. 14 release-notes files, the superseded plans
  (`docs/credentials-belong-to-models`, `docs/keys-through-service`, `docs/credentials-service`,
  `docs/mixed-credentials`, `docs/named-oauth-tokens`, ...), `docs/model-credentials-routing` itself and
  the live checklist's records of past checks name the key as it was. D3760.
- **F16 (Open).** 20 live-check files (13 checks' scripts and their `_test.sh`) set or read the key. Some are for checks already passed or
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

- **F21 (Gap, found in review).** Several readers have a third arm, for an auth they could not read
  (`""`, an unreadable document), which behaves unlike `vertex`: `credentialsServiceLaunchEnv` hands the
  address on the shared-profile path for `""` and not for `vertex`; `claudeAccountAllowed` admits a
  non-account value for `""` and refuses it for `vertex`; the default-account check's `default:` arm.
  These arms stay as they are (R1 as amended).
- **F22 (Gap, security path, found in review).** `runner/gateway.go`'s `vertexNamedByTheFile` is true
  whenever the resolution's `Retired` names `agent.auth`, and `Resolve` fills `Retired` when it drops
  the key. So D3762 (a) alone would send a branch file that writes the key onto the job's own Vertex
  identity, which X8 removed. RA11 makes `vertexNamedByTheFile` ignore a dropped key, so such a run
  takes the service path a file without the key takes. That run gets model access it does not have
  today (today it fails), which is why D3762 is the owner's.
- **F23 (Rule: a field never changes meaning, found in review).** `config.Config.SHA256()` is
  `json.Marshal` of the resolved config, written as `config_sha256` (run record, summary, `runview`,
  `config show --json`). Deleting `Agent.Auth` (RA20) changes every resolved sum, so the same file sums
  differently under the release before and after. The field keeps its meaning (a digest of the resolved
  config, which any struct change already moves); no version bump. RA20's notes say so.
- **F24 (Exists, found in review).** Symbols cross the reader tasks' files: `infra.CredentialsServiceServes`
  and `CredentialsServiceAddress` (called from `budget_stops.go`, `validate.go`, `init_credentials.go`,
  `run.go`), `config.CheckCascadeGateway` (`run.go`), `runner.GatewayOn`, `ServiceSwitchedAuth`,
  `RoutingInertReason` (`claude_gate.go`, `run.go`, `validate.go`), `modelAuth`, `servedAuth`
  (`agentenv.go`, `directcall.go`, `cost.go`, `stephook.go`, `triage_stage.go`),
  `checkProjectJobAccount` (`runner.go`), `checkoutAgentAuth`, `repoServiceAuth`,
  `credentialsServiceLaunchEnv` (`launch_budget.go`, `launch_batch.go`, `launch_identity.go`),
  `config.ServiceServedAuths` (`init_credentials.go`), and `agent.EnvSpec.Auth` and `GatewayVars`
  (`runner.go` and a dozen tests). The plan keeps each signature until RA27.

- **F25 (found in review).** `models_write.go`'s `readCheckoutConfigs` uses `ResolveKeepingRetired` on
  purpose: the routing migration (`update_routing_migrate.go`'s `routingRepo` and `legacyInput`) reads
  `agent.oauth_token` and the crafts' and grades' `access` from it, not only `agent.auth`. The function
  stays for the migration; only `agent.auth` moves to a raw read (`config.RetiredAuthOf`), because only
  its field is deleted (D3761, RA8).

## Resolutions (one defensible answer)

- **R1 (amended after review).** Every reader collapses to its `vertex` arm, which is what every run
  takes on `main` (A2), and keeps its `""` arm where it has one (F21); the other arms and their tests
  are deleted, not ported. A task that finds a `vertex` arm that is
  wrong reports it and does not fix it (CLAUDE.md, fix rounds add no behaviour). Two exceptions, both
  the owner's: a local run's arms are held (R8, D3764), and the shared-profile arm of
  `credentialsServiceLaunchEnv` takes the answer a repository's own job takes, the address (D3768).
- **R2.** `fugaro lift`'s auth proposal is deleted (F2).
- **R3.** The README, the sandbox file and the example config stop teaching the key first, in a task
  with no dependency (F1).
- **R4.** `runstore.ModelBasis(auth)` goes; a new record writes `api_list`. Readers keep both values,
  because old records carry `subscription` (F10). No field changes.
- **R5.** No contract task: every kept edge ends at deleting one struct field, which no stub can stand
  in for (a deleted field does not compile). The readers are removed in parallel, by package, while the
  field still exists; one task deletes it after.
- **R6.** The final guard follows `retired_readers_guard_test.go`'s pattern (a path sweep with an
  allow-list whose every entry must still match), widened to the whole tree in a file of its own.
- **R7.** No `fugaro.yaml`, project-layer or task version bump: the key is already refused (X2, D3072).
- **R8 (the exec hold, D3764; a contract).** A local `fugaro exec` (`Deps.Local`) authenticates exactly
  as on `main`: the runner reads the `agent.auth` its file writes from the raw document
  (`config.RetiredAuthOf`, RA8) into one value a local run's `modelAuth` returns (`vertex` when the file
  writes none), and every arm only a local run reaches stays as it is: `agent.BuildEnv`'s and
  `GatewayVars`' `api-key` and `oauth` arms, `gatewayUpstream`'s `api-key` and local `vertex` arms,
  `cascadeLocalRefusal`, `checkBudget`'s local Vertex refusal, and the live gateway fixture. A cloud run
  never reads the raw value. The key is still dropped from the local run's `Config` and named, as on
  every ref (D3762); only its credential choice reads the raw value. RA20 can delete the field because
  the hold reads bytes, not `Config`, so the field's removal is not ordered after the exec spec. The
  guard allow-lists exactly these lines (RA25) until that spec lands (O7).

## Decisions

| # | Question | Options (recommended first) | Recommendation and why | Answer |
| --- | --- | --- | --- | --- |
| D3760 | Are history documents rewritten? | (a) No: release notes, superseded or finished plans' `spec.md`/`reconciliation.md`/`implementation-plan.md`, and the live checklist's records stay as written; the guard allow-lists them by path. (b) Rewrite every mention. (c) Keep release notes only. | (a). They record what was true then; rewriting them falsifies the record and touches ~90 files for no reader. || **As recommended (a)** (owner, 2026-12-05). Settled. |
| D3761 | How long does the migration reader live? | (a) For good, as data: the key stays one row of the retired-key table (named and dropped from a branch file, stripped from a layer), and the routing migration reads the old value from the raw document, never from `Config`. (b) One more release, then removed: an installation that skips that release fails its layer read and a branch file fails strict decode. (c) Removed now. | (a). It costs one table row and one raw read, and every installation at any older release still converges with `fugaro update` alone (CLAUDE.md hard rule). (b) and (c) need an operator step for a skipped release. || **As recommended (a)** (owner, 2026-12-05). Settled. |
| D3762 | Does the runner still honour a retired key on a non-default ref (`ResolveKeepingRetired`, CS6)? | (a) No: the runner reads with `Resolve`, every ref drops the key (and the other retired keys, which no runner file reads) and names it — and so do the CLI's launch reads and a local `fugaro exec`, which go through `runner.ResolveConfig` — `ResolveKeepingRetired` stays for the migration alone (F25), and `vertexNamedByTheFile` ignores a dropped key, so such a run takes the service path (F22): new model access for runs that fail today. (b) No, but such a run is refused at bootstrap with the fix (remove the key or rebase on the default branch). (c) Keep honouring it until a later release: then RA9, RA10, RA14 and RA17, which already collapse the branch file's auth, wait too. | (a). Under release 2 no job carries a credential, so an honoured oauth arm can only fail; the service path is the one every other run of the repository takes, under the same table and budget. (b) is the cautious choice if the owner does not want an old branch to gain the path silently. || **As recommended (a)** (owner, 2026-12-05): every ref drops the key and names it, and such a run takes the credentials service's path. Settled. A local run's credential is D3764's (R8). |
| D3763 | What happens to the run feed's `auth` key? | (a) `watch --json` keeps `runs[].auth` and always writes `-` (its D3070 meaning, "no auth mode"); the console stops drawing it and accepts it absent; the registry entry and `budget --json` stop writing it (it is `omitempty`, so absent is already valid); the rules leaf stays while an older image can write it. The guard allow-lists those three spots. (b) Remove `runs[].auth` now: every deployed console refuses the document. (c) Add a version to `watch --json` and bump it. | (a). It is the only option that keeps every deployed console working (F8, F9). Removing the key for good waits for a `watch --json` version, which is its own change. || **As recommended (a)** (owner, 2026-12-05). Settled. |
| D3764 (amended after review) | How does a local `fugaro exec` authenticate? | (a) Vertex on the developer's ADC through the gateway, for every file: a local file that writes `api-key` moves from `ANTHROPIC_API_KEY` to ADC; `cascadeLocalRefusal`'s advice goes; the live e2e fixture moves to Vertex. (b) Pick `ANTHROPIC_API_KEY` from the environment when set, else Vertex: an implicit mode. (c) Read the project's routing table locally: its own spec. | (a). It is a change only for a local file that still writes the retired key, and the credential is the developer's own, not a job's. (b) reintroduces an auth mode under another name. || **Not as recommended: (c)** (owner, 2026-12-05): exec's authentication is not settled in this plan; it becomes its own spec and plan (O7). Until then a local run keeps today's behaviour (R8, the exec hold). Settled. |
| D3765 | What happens to the live-check scripts that set the key? | (a) Delete the scripts of checks recorded passed or withdrawn that exist only to exercise an old mode; rewrite the pending ones without the key; keep `check-885-retired-keys.sh` (it writes the key to see it refused) on the allow-list. (b) Leave all 20 as history on the allow-list. | (a). A script an owner may still run must not set a refused key; a withdrawn one is dead code. The list per script is RA21's first step, checked against `docs/gcp-live-checklist.md`. || **As recommended (a)** (owner, 2026-12-05). Settled. |
| D3766 (amended after review) | Do the settings rows `agent.auth` and `layer.defaults.agent.auth` go? | (a) Keep them as retired rows with no default value: they are the settings projection of the retired-key table D3761 keeps (`TestRegistryCoversEveryConfigField` requires a row for every `config.Scopes` key), and `fugaro settings agent.auth` explains the retirement. (b) Remove them, with the `Scopes` row, which reverses D3761 (a). (c) Remove them and bump the settings document to version 2. | (a). It follows from D3761 (a); the rows lose only their `vertex` default. (b) and (c) cost the migration reader. || **As recommended (a)** (owner, 2026-12-05). Settled. |
| D3767 | Do `oauth_account` and `model_basis` change? | (a) Keep both names; reword `oauth_account`'s descriptions ("the Claude account the credentials service served last"); `model_basis` keeps both values for old records and new ones write `api_list` (R4). (b) Rename `oauth_account` to `claude_account`, bumping `result`, `run-summary` and the run index's versions. | (a). The field still means the account a run held (F10); only its wording names the auth. A rename costs three version bumps and every reader. || **As recommended (a)** (owner, 2026-12-05). Settled. |
| D3768 | What does `--context` on a shared project job need once no repository can be `cascade` (F6)? | (a) Out of scope: the shared-profile refusal stays (its `vertex` arm, R1) with its wording freed of the key, and a follow-up decides. (b) In scope: a shared job is gated on the service's address alone, as a repository's own job already is. | (a). (b) lets runs on shared jobs read context repositories they cannot today, a security decision beyond removing a key. || **Not as recommended: (b)** (owner, 2026-12-05): the refusal goes, and a shared job is gated on the service's address alone, as a repository's own job is. Shared-job runs can then read context repositories they cannot read today; RA4 carries it with `--security`, and O6 names what the service still fences. Settled. |

| D3769 | Does the installation's Vertex enablement narrow once the auth is gone (F13)? | (a) No, not in this plan: `reachesVertex` keeps answering true, so `enable_vertex` and the service's Vertex role do not move; narrowing them to tables that name Vertex is its own change once U1 is settled. (b) Yes, in RA12: they follow the table's Vertex chains only. | (a). (b) removes an IAM role that runs in flight may use (`vertexThroughService`), and U1 is not settled by a hermetic test. || **As recommended (a)** (owner, 2026-12-05). Settled. **Reversed 2026-12-07** (owner): the narrowing stands, (a) no longer holds. **Amended 2026-12-06**: (b)'s narrowing landed ahead of RA12, in the model-credentials-routing fix for the stale `repos.<r>.vertex` record (owner 2026-12-06): where a table governs, `RepoSpec.ReachesVertex` is the table's answer, so the record clears for a repository whose chains name no Vertex. A table that names Vertex anywhere still plans `enable_vertex` and the service's role (`ChainsNameVertex`); only a project whose chains name Vertex nowhere loses them, and no chain naming Vertex is a call no run makes (U1). |

## Open tensions and open items

- O1. The owner's launch pause on credits (2026-11-27) may still stand; the plan launches nothing.
- O2. `docs/model-credentials-routing`'s R25 left the published policy's retired members in the
  format for a later release with a gate; this plan does not take them out (they are not `agent.auth`).
- O3 (review round 3, left open). The in-flight registry write is pinned only by a `firebase`-tagged
  emulator test (RA17); the rules leaf is optional (`rules.json.tmpl` requires only `repo` and
  `requestedBy`), which is why D3763 holds, but no hermetic test says so.
- O4 (review round 3, left open). The same-level test-file rule (plan conventions) is a rule, not a
  proof: two level-1 tasks in `internal/runner` or `internal/cli` may still both need one test file. A
  run that meets it rebases on the sibling that merged first.
- O5 (review round 3, left open). RA20, RA27 and RA28 are compile-driven sweeps of many files; each
  says how it splits if it passes a run's cap.
- O6 (D3768, for RA4's in-job security review). Once a shared project job is handed the address on its
  profile alone, the credentials service is what fences a context read, and it fences it three ways
  (`internal/credsvc/github.go`): `callScope`'s `profileJobScope` serves a profile-job call only with a
  claim set whose job is the one the published policy maps the run's repository to;
  `admitContextRepos` serves only repositories the run's `fcr` claim names (what the launcher signed),
  then re-reads the project's published `allow_repos` on every call and refuses on an unreadable
  policy. Residual, for the review: (1) a context repository is held to the project's `allow_repos`,
  never to the shared profile's own `allow_repos`, which admits the run's repository only; (2) the person's `view` access to a context repository is checked by
  the launcher (`run_allowlist.go`, `requireAccess`), not by the service; (3) the address now reaches
  every shared-job run, not only `--context` ones, so their git and model traffic takes the service's
  path, as a repository's own job's already does.
- O7 (D3764). Local exec routing: its own spec (owner 2026-12-05). Until it lands, the exec hold (R8)
  stands and RA25 allow-lists its lines.

## UNVERIFIED

- U1. Whether any model call reaches Vertex for a repository whose table names no Vertex chain (F13).
  Settles: a live read of the credentials service's log on the owner's installation; not needed while
  D3769 (a) stands. D3769's 2026-12-06 amendment answers it by construction for a governed project: a
  table that names Vertex nowhere plans no Vertex for the service to serve, so there is no such call.
