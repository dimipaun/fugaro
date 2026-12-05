# Reconciliation: provider routes onboarding

Checked against `origin/main` at `2b8b73234` on 2026-12-04, amended after review round 1 the same
day. **Where this document disagrees with [spec.md](spec.md), this document wins.**

Owner: Dimi Paun (the spec's header names none; the person who asked for it). Numbers taken:
decisions **D3730–D3739** (D3730–D3738 used). **No check number is reserved.** A first draft
reserved Checks 1000–1009; review found Check 1000 already in use (`docs/gcp-live-checklist.md`, the
front agent), and this plan has no live check, so the reservation is dropped. The highest decision
seen on `main` and in open pull requests is D3719.

## 1. What the spec got wrong about its own premise

The spec was written from a session on the 0.32.x CLI. Release 0.33.0 and `main` already carry a
change that removes its headline problem: `fugaro models add <catalog id>` writes the OpenRouter
route (#4658, `2b68939ea`; contained in tags v0.33.0 and v0.33.1; the v0.33.0 release notes do not
list it). The owner saw this during the first draft of this document and dropped the spec's first
proposal (D3736). What is left is smaller, and the plan is sized to it.

## 2. Assumptions

- **A1.** "The setup skill" is `plugin/skills/setup/` (the spec writes `skills/setup/`).
- **A2.** "A well-known provider" means a user reaches an OpenRouter-served model without learning
  the `providers:` block by hand. That is already true for a catalog model (F1).
- **A3.** The owner-run commands the spec's session needed (`secrets set`, `models add`,
  `models use`) keep their names; nothing here renames a command.
- **A4.** The Cloud Build `credential` step failure seen in the same session (a 404 from the
  metadata server) is a separate defect, not part of this spec (O3).

## 3. Spec concept against what the repository already has

| Spec concept | What `main` has |
| --- | --- |
| `models provider add <preset>` creates the first entry | `models add <id>` creates `providers.openrouter` for a model only the built-in catalog knows (`modelsAddOpenRouterRoute`, `internal/cli/models_add.go`), with `base_url`, `secret` `openrouter-api-key`, a fee and `allow_data_to: *`, as a typed (owner-terminal) write |
| a built-in OpenRouter preset | the constants `modelsOpenRouterRoute`, `modelsOpenRouterBaseURL`, `modelsOpenRouterSecret`, `modelsOpenRouterFeePct` in the same file |
| agent-session refusal of the widening write | `edit.Typed` and `modelsAddTypedWhy` in `runModelsAdd`; `modelsProviderWidening` in `internal/cli/models_provider.go` for `provider set` (D2617) |
| a key's conventional name | `config.ProviderSecretConvention` and `config.ReservedProviderSecret` (`<entry>-api-key`, reserved for that provider) |
| `models ls` / `craft ls` say a model has no route | `craft ls` prints `model_servable`; `models search` prints `route`; `modelsUseModelCheck` refuses an unrouted model and names `models add` |
| the enforce-mode requirement | `config.CheckProviderGateway` (`internal/config/providers.go`) refuses a provider model unless `budget.mode` is `enforce`, with the fix in the message |

## 4. Findings

- **F1 Exists.** `models add` already creates the OpenRouter route for a catalog model. Spec problems
  1, 4 and 6 and its first proposal are moot. *Consequence:* the `provider add` verb, the preset
  registry and the three decisions about them are removed from the plan (D3736).
- **F2 Wrong.** The spec cites `skills/setup/reference/decisions.md`; the file is
  `plugin/skills/setup/reference/decisions.md`. Its "services reference" is
  `services-and-images.md`, which is about images, not models. *Consequence:* T3 edits
  `decisions.md` and `docs/multi-model.md`.
- **F3 Rule.** D2613 (`docs/config-ownership`) fixed the model-provider commands as
  `models provider set|rm`. A new verb would amend it. *Consequence:* moot with F1, noted so the
  amendment is not reopened by accident.
- **F4 Wrong (amended after review).** The first draft called `modelsUseClaimCheck`'s sentence "No
  command creates a route: providers.<n> is a hand edit" accurate. It is stale for the route
  `openrouter`: since #4658 `models add <catalog id>` creates it. It stays true for a Claude ID,
  which `models add` refuses (D785). *Consequence:* declined as a task: only a `claude_models` pin
  that names an undefined route reaches the sentence, so the impact is low (recorded in the plan's
  declined note, not tasked).
- **F5 Gap.** A first-time project cannot store a provider key until a repository is enrolled:
  `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go`) builds the credentials-service table
  from the local config's `Repos` that have a workflow and refuses an empty one, so the bundle
  container is never created. Per-repository jobs are gone under always-shared (AS4 merged); the
  table is still keyed by repository, and the refusal's word "job" is stale. The refusal in
  `bundleStore.apiErr` (`internal/cli/creds.go`) says "apply the installation with the credentials
  service on, then set the first credential" and names neither `fugaro setup` nor the merge that
  must come first. It assumes one cause where there are several: a workspace project's bundle has
  no job table by design (`openBundleStore` serves both), and a project not on the Firebase backend
  is another. `bundleStore` holds no config (`svc`, `project`, `id`), so the cause has to be read in
  `openBundleStore(ctx, lc)`, which has it. Observed on project `sandbox` on 2026-12-04:
  `fugaro setup`, run after the merge, created the credentials service in its first apply.
  *Consequence:* T1 names the setup ordering only where the config names no repository with a
  workflow, says `fugaro update` otherwise, gives no setup advice for a workspace, and says "no
  repository is enrolled", never "job".
- **F6 Gap.** `fugaro secrets set <name>` for a name that is not a stored provider's falls through
  to repository scope; with no `fugaro.yaml` in the checkout it fails in `cloudEnv.repoSlug`
  (`internal/cli/cloud.go`) with "cannot tell the git provider of <repo>". The path is
  `resolveSecretRepo` in `internal/cli/secrets.go`, which reaches `repoSlug`; the same case fails
  elsewhere in `secrets.go` when `repoSlug` succeeds. The `<entry>-api-key` convention is never
  stated at that failure. *Consequence:* T4 attaches a hint to that failure (D3738).
- **F7 Stale.** The `accounts add` help (`internal/cli/accounts_add.go`) says what carries a key
  credential's key to a model call "is not installed by this command yet", while
  `accountsAddKeyServingLine` (`internal/cli/accounts_add_converge.go`) says a provider key's home
  is the credentials service's bundle and the service serves a routed call from it, using
  `providers.<n>`'s address and auth. `providerKeyFacts` (`internal/cli/creds.go`) refuses a key
  credential unless `providers.<n>` is declared. So the help is stale, and `providers:` is a
  prerequisite of a key credential, not something it replaces. *Consequence:* T2.
- **F8 Gap.** `plugin/skills/setup/reference/decisions.md` topic 3 (a) does not link
  `docs/multi-model.md`, (b) does not say before a provider coder is chosen that
  `config.CheckProviderGateway` requires `budget.mode: enforce` with a per-run cap, and (c) does not
  state the order merge, `fugaro setup`, then the key. *Consequence:* T3.
- **F9 Open.** `models add` opens a new OpenRouter route to every repository of the project
  (`allow_data_to: *`). The command prints this and refuses it in an agent session, but the breadth
  is a policy choice. *Consequence:* open item O1; T3's guidance tells the user to narrow it with
  `models provider set --allow-data-to`.
- **F10 Exists.** Spec item 5 (`models ls` / `craft ls` route gap) is covered (section 3).
  *Consequence:* declined (D3730).
- **F11 Rule.** `.claude/rules/credentials-service.md` says the service "is deployed for every
  installation: `fugaro update` deploys it", while `infra.CredentialsJobAccounts` refuses to deploy
  it for an installation whose local config names no repository with a workflow. The rule and the
  code disagree for a first-time project, and the owner (2026-12-04) questioned the requirement
  itself under always-shared. *Consequence:* open item O2; T1 and T3 state the code's behaviour as
  it is today and say so.
- **F12 Gap.** The refusal in `providerKeyFacts` tells the user to run `fugaro models add <provider>`;
  `models add` takes a model ID, so `models add openrouter` creates nothing. `providerKeyFacts` is
  called with the credential's name as the provider name, and `models add` only ever creates
  `providers.openrouter`, so the corrected advice holds for the name `openrouter` alone.
  *Consequence:* T1 says so.
- **F13 Gap.** `modelsProviderRefuseNew` and the `models provider set --help` text
  (`internal/cli/models_provider.go`, copied into `website/content/cli-reference.md`) still say only
  to write the entry in the file and never say that `models add <catalog id>` creates the
  `openrouter` route. This is spec problem 1's refusal and help. *Consequence:* T5, after T1 and T2
  because all three write the shared files (F14, F16).
- **F14 Convention.** CLAUDE.md bounds an `internal/cli` message at 140 characters
  (`maxMessageChars`, `laconic_census_test.go`). The bundle refusal is longer, embeds a task id
  ("Task C1.18") and is pinned in `internal/cli/testdata/laconic_allowlist.txt`, which only shrinks
  (`TestLaconicAllowlistOnlyShrinks`, `laconicAllowlistMax`). A task that rewrites an allowlisted
  message edits that file and the constant. *Consequence:* T1 and T5 own them, in order.
- **F15 Convention.** CLAUDE.md requires a row in `docs/status.md` for a new spec. *Consequence:*
  this pull request adds it.
- **F16 Convention.** `internal/cli`'s help is copied into `website/content/cli-reference.md`, and
  `ee/clidoc`'s `TestCliReferenceIsCurrent` fails on drift. *Consequence:* T2 and T5 regenerate it,
  T5 after T2.
- **F17 Gap.** `docs/credentials-service/runbook.md` §3 quotes the bundle refusal and gives "Run
  `fugaro update` — it deploys the service on every installation" as the fix;
  `docs_credentials_runbook_test.go` pins the prefix "the credentials service's bundle container
  <id> is not in project". A shortened message leaves the runbook stale with its test still green.
  *Consequence:* T1 keeps that prefix; T3 updates the runbook with the first-time caveat.

## 5. Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| **D3730** | Capability map and spec item 5 | Four modules (as first drawn), drop item 5 | 2026-12-04: **as recommended** for item 5 (dropped). The four-module map was **amended after review** to three modules (D3736); review then added two text-only tasks to them (D3738) |
| **D3731** | How is the first provider entry created: a new `provider add` verb or `provider set --preset` | New verb | 2026-12-04: as recommended. **Amended after review: moot** (F1); superseded by D3736 |
| **D3732** | Where presets come from | Built into the binary | 2026-12-04: as recommended. **Amended after review: moot** (F1) |
| **D3733** | May `provider add` run in an agent session | Refused always | 2026-12-04: as recommended. **Amended after review: moot** (F1); `models add` already refuses it in an agent session |
| **D3734** | What to do about `accounts add --type openrouter` | Make the help agree with the closing line | 2026-12-04: as recommended (asked as "reword help and closing line"; the closing line is already right, F7). Scope: the help only |
| **D3735** | The credentials-service ordering | Name it in messages and docs only | 2026-12-04: as recommended. Whether `setup` should deploy the service is not asked: it already did on `sandbox` (F5) |
| **D3736** | Drop `provider add`, the preset registry and D3731–D3733 | Drop, keep three small modules | 2026-12-04: **as recommended** |
| **D3737** | The `allow_data_to: *` default of `models add` | Record as an open item, no change | 2026-12-04: **as recommended** (O1) |
| **D3738** | Add the hint on a failing `-key` name (F6, T4), fix the stale `provider set` refusal and help (F13, T5) and the wrong command in `providerKeyFacts` (F12, T1), all as text-only tasks; decline F4 | Yes | 2026-12-04: **confirmed as recommended** | **Amended after review**: added by review round 1, not asked of the owner. **Open item: confirm** |

## 6. Open tensions

None. D3731–D3733 are moot, not in conflict with D3736.

## 7. Open items

- **O1.** Should `models add` default a new OpenRouter route to the current repository instead of
  every repository? Owner's, a change to a typed write; not in this plan.
- **O2.** `.claude/rules/credentials-service.md` says `update` deploys the credentials service for
  every installation; the code does not for one whose config names no repository with a workflow
  (F11). Asked 2026-12-04; the owner answered with a question, not an option: repository jobs are
  gone under always-shared, so why does the service still need one? Not settled. The facts: the
  service refuses a table that binds no run to a repository (`CredentialsJobAccounts`), and the
  message calls that a "job", which is stale. The code comment on `CredentialsJobAccounts` says
  what the repository row is for: resolving a run's slug and admitting the repository's own build.
  Nothing found says a provider key, which is project-wide, needs one, so the dependency looks
  invented (owner, 2026-12-04: "why do we invent these fake dependencies?"). UNVERIFIED that the
  service has no other reason for it. Recommendation: file it as a defect (deploy the service, with
  its bundle, on an empty table) in its own spec; until then T1 and T3 describe today's behaviour
  and both ordering sentences go when it lands.
- **O3.** Cloud Build step `credential` failed twice on `sandbox` with "the metadata server answered
  404" while the runner image was `fugaro-base:0.32.3` and the CLI 0.33.1. Not diagnosed; report
  separately.
- **O4.** D3738 was added by review, not asked. **Closed 2026-12-04: confirmed.**
- **O5.** Review round 3 was the last allowed. Not checked by any round: whether an existing marker
  tells a workspace owner's config from an installation's (T1 names it first or stops), whether the
  plugin lint skips backticked spans, and the v0.33.0 release-notes claim in section 1 beyond one
  reviewer's check.

## 8. UNVERIFIED

- **U1.** Whether a `fugaro run` serves an OpenRouter model for a project whose route came from
  `models add`. Not run here; the owner's first run settles it.
