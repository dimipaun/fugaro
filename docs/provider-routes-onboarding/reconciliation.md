# Reconciliation: provider routes onboarding

Checked against `origin/main` at `2b8b73234` on 2026-12-04. **Where this document disagrees with
[spec.md](spec.md), this document wins.**

Owner: Dimi Paun (the spec's header names none; the person who asked for it). Numbers taken:
decisions **D3730–D3739** (D3730–D3737 used), checks **1000–1009** (none used). Both blocks were
free on `main` and in the documents of every open pull request (highest seen: D3719, Check 991).

## 1. What the spec got wrong about its own premise

The spec was written from a session on the 0.32.x CLI. Release 0.33.1 and `main` already carry a
change that removes its headline problem: `fugaro models add <catalog id>` writes the OpenRouter
route (#4658, `2b68939ea`). The owner saw this during the review of the first draft of this
document and dropped the spec's first proposal (D3736). What is left is smaller, and the plan is
sized to it.

## 2. Assumptions

- **A1.** "The setup skill" is `plugin/skills/setup/` (the spec writes `skills/setup/`).
- **A2.** "A well-known provider" means: a user reaches an OpenRouter-served model without learning
  the `providers:` block by hand. That is already true for a catalog model (F1).
- **A3.** The three owner-run commands the spec's session needed (`secrets set`, `models add`,
  `models use`) keep their current names; nothing here renames a command.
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
- **F4 Exists (withdrawn finding).** An earlier draft called the hints "circular" (`models use`
  names `models add`, which needed a route). On `main` that is correct for a catalog model, because
  `models add` creates the route; the "No command creates a route" refusal in `modelsUseClaimCheck`
  is about `claude_models` routes only (D785) and is accurate. *Consequence:* no change.
- **F5 Gap.** A first-time project cannot store a provider key until it has a repository job:
  `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go`) refuses a credentials-service table
  that binds no run to a repository, so the bundle container is never created. The refusal in
  `bundleStore.apiErr` (`internal/cli/creds.go`) says "apply the installation with the credentials
  service on, then set the first credential" and names neither `fugaro setup` nor the merge that
  must come first. Observed on project `sandbox` on 2026-12-04: `fugaro setup`, run after the merge,
  created the credentials service in its first apply. *Consequence:* T1 and T3.
- **F6 Gap.** `fugaro secrets set <name>` for a name that is not a stored provider's falls through
  to repository scope, and with no `fugaro.yaml` in the checkout it fails in `cloudEnv.repoSlug`
  (`internal/cli/cloud.go`) with "cannot tell the git provider of <repo>". The conventional
  `<entry>-api-key` name (`config.ProviderSecretConvention`) is never stated at that failure.
  *Consequence:* T1 adds a hint where a `-key` name misses the convention. The exact call site is
  U2.
- **F7 Stale.** The `accounts add` help (`internal/cli/accounts_add.go`) says what carries a key
  credential's key to a model call "is not installed by this command yet", while
  `accountsAddKeyServingLine` (`internal/cli/accounts_add_converge.go`) says a provider key's home
  is the credentials service's bundle and the service serves a routed call from it. Which is true at
  run time is U1. *Consequence:* T2 makes the two agree.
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

## 5. Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| **D3730** | Capability map and spec item 5 | Four modules (as first drawn), drop item 5 | 2026-12-04: **as recommended** for item 5 (dropped). The map **amended after review** to three modules (D3736): `secret-ordering`, `key-credential-help`, `setup-guidance` |
| **D3731** | How is the first provider entry created: a new `provider add` verb or `provider set --preset` | New verb | 2026-12-04: as recommended. **Amended after review: moot** (F1); superseded by D3736 |
| **D3732** | Where presets come from | Built into the binary | 2026-12-04: as recommended. **Amended after review: moot** (F1) |
| **D3733** | May `provider add` run in an agent session | Refused always | 2026-12-04: as recommended. **Amended after review: moot** (F1); `models add` already refuses it in an agent session |
| **D3734** | What to do about `accounts add --type openrouter` | Reword help and closing line | 2026-12-04: as recommended. Scope stays: make the help agree with the closing line (F7), subject to U1 |
| **D3735** | The credentials-service ordering | Name it in messages and docs only | 2026-12-04: as recommended. Whether `setup` should deploy the service is not asked: it already did on `sandbox` (F5) |
| **D3736** | Drop `provider add`, the preset registry and D3731–D3733 | Drop, keep three small modules | 2026-12-04: **as recommended** |
| **D3737** | The `allow_data_to: *` default of `models add` | Record as an open item, no change | 2026-12-04: **as recommended** (O1) |

## 6. Open tensions

None. D3731–D3733 are moot, not in conflict with D3736.

## 7. Open items

- **O1.** Should `models add` default a new OpenRouter route to the current repository instead of
  every repository? Owner's, a change to a typed write; not in this plan.
- **O2.** Is `accounts add --type openrouter` the future home of provider keys, making the
  `providers:` block redundant? Owner's and the model-crafts design's (`docs/model-crafts`); this plan
  only fixes its help text.
- **O3.** Cloud Build step `credential` failed twice on `sandbox` with "the metadata server answered
  404" while the runner image was `fugaro-base:0.32.3` and the CLI 0.33.1. Not diagnosed; report
  separately.

## 8. UNVERIFIED

- **U1.** Whether a run serves an `accounts add --type openrouter` credential today. Settled by a
  `fugaro run` on a project with that credential and no `providers:` entry, run by the owner.
- **U2.** The exact call site that produces the `cloudEnv.repoSlug` failure for `secrets set` with a
  name no provider owns. T1 finds it first.
- **U3.** Whether the 0.33.1 release notes list #4658; checked in the code and the installed help,
  not in a release document.
