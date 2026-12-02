# One provider key per provider: reconciliation

Owner: Dimi Paun. Date: 2026-12-02. Checked against `origin/main` at `7e6b92a8d`. **Where this disagrees with [spec.md](spec.md), this wins.** Numbers: decisions D3670–D3679 (main's highest is D3629, open pull requests' D3659), findings F1–.

One capability; no capability map.

## Assumptions

- A1. "Same value" is the owner's expectation, not a fact: nothing in the code or `fugaro creds ls` shows a value, and `ls` shows no source marker.
- A2. "OpenRouter" stands for any provider a project's `providers.<name>` block names; the fix is for every provider key, not one.

## Findings

**F1 — Reverses a ruling.** The per-repository family is the owner's D3008 (keys-through-service, 2026-11-20: "one entry per repository; a shared key is copied once for each") and R2 (the caller never names an entry; the service derives it from the run's verified repository, `creds.Identity.Slug`). O8 of that reconciliation named the cost this spec now objects to (rotating a shared key is one write per repository). This spec departs from D3008; the reconciliation records it as an amendment, not an oversight.

**F2 — The entry is the access binding, not only a copy.** `ReadProviderKey(b, slug, credential)` answers the entry or `ErrorProviderNotServed`; a repository with no entry is refused rather than served another's key (`docs/keys-through-service/contract-provider.md`, "What a routed call never carries"). Collapsing to one entry per provider removes the only thing that says which repositories may spend a provider key. Something else must say it (D3670).

**F3 — What an entry holds.** `ProviderKeyEntry` (`internal/credsvc/provider_wire.go:365`): `Slug`, `Credential`, `BaseURL`, `Auth` (`bearer`/`x-api-key`), `Source` (container id and version the copy read, D3014) and the value. `BaseURL` and `Auth` are the two routing facts (`providerFacts`, `internal/credsvc/bundle.go:1448`); the writer reads them from the project's `providers.<name>` block (`providerKeyValueNode`, `internal/cli/creds.go:2516`). They are identical for every repository of one provider, so the spec's item 2 needs no new home: they live once in the project entry beside the key.

**F4 — A project-wide provider key already exists.** `config.ProviderKeySecret = "provider-key"` (`internal/config/claude_accounts.go:142`), `KindProvider`, TierC (`internal/credsvc/bundle.go:997`), spelled `provider-key--project` on the account axis (`ProviderKeyAccount`, line 188). It is one key, not one per provider name. Whether it can carry several providers is UNVERIFIED (U1); if not, "one entry per provider" is a new family, not a reuse.

**F5 — The name `openrouter-api-key` is not safe as a family.** Provider names are the owner's free text (`ValidProviderName`), a provider may be legally named `anthropic-api-key` (the contract's own reason for `--project`), and `credential-<name>-key` is already read as a tier B Anthropic key (F33 of keys-through-service). A per-provider project entry needs a marker outside `config.ClaudeAccountNameRE` and the existing families (for example `provider-key--<provider>`); a bare `openrouter-api-key` would be an unmarked spelling a provider named that way can collide with.

**F6 — The loader refuses a whole document for a key it does not know** (`internal/cli/recipes_skew.go:1080`, `repoCredentialSince = "0.27.0"`, `bundleReaderRequirement` at `internal/cli/creds.go:1246`). A new entry family therefore needs the existing reader-version guard on every writer, and the service must be updated before a writer writes the new entry. `fugaro update` deploys the service first; the order is the same as KS1's, and it is a gate only because an old service would refuse the document silently-whole, which the CLAUDE.md "a writer never judges a reader's release" rule allows.

**F7 — Four writers and one reader touch the family:** `fugaro creds set` of a provider key (`internal/cli/creds.go:908`) and the runner credential's `creds set` (line 2714, the helper `accounts add` and `secrets set` reach per the comment at `recipes_skew.go:1086`, UNVERIFIED U2), `fugaro init`/setup's `RepoCredentialKey` write (`internal/cli/init_credentials.go:488`), and `update`'s Anthropic copy (`internal/cli/update_keys.go:342`, writes `anthropic-api-key--project` per repository). All must write the new entry; the reader (`provider_wire_bundle.go`'s `readProviderKey`) must read it.

**F8 — The `--project` Anthropic entries are D3008's, not leftovers.** `update_keys.go:342` writes `repo-credential--<slug>--anthropic-api-key--project` as "the repository's own Anthropic key"; a repository may hold its own key distinct from the installation's `anthropic-api-key` (a repository-scope secret). Removing one without comparing values would change which key a repository spends. They can be removed only where equal (item 3 of the spec), and an installation where they differ keeps both.

**F9 — Value comparison needs no new surface.** `update`'s copy already holds each value in memory to write it (`update_keys.go`, KS12). Equality is a byte comparison in that process, printing none; `fugaro creds ls` (names only, never a value) stays as it is. The source marker (D3014) can also prove equality without reading a value: two entries copied from the same container and version hold the same value. A plain `creds ls` cannot compare, so the owner's own question ("same value?") is answered by an `update` line, not by `ls`.

**F10 — `fugaro creds ls` is owner-only in an agent session** (`credsOwnerOnly`, `internal/cli/creds.go:120`; comment calls it a speed bump). Separate task already briefed (`brief-creds-ls-agent-session.md`); not part of this spec.

**F11 — Convergence rules that CLAUDE.md fixes.** An installation at the previous version converges inside `update` with a test; a repeat update changes nothing; no operator step; every skip or refusal says its real cause; no value in a log, audit line or error (`.claude/rules/credentials-service.md`); the service writes exactly one audit line per refusal; independent components ignore what they do not know (an old service reading a newer bundle is F6's case).

**F12 — Security path.** `internal/credsvc/**`, `internal/cli/creds.go` and the bundle schema (`schemas/creds-bundle.schema.json`) are credentials-service files: an independent review is required and `fugaro creds set` is never run by an agent (`.claude/rules/credentials-service.md`). `SECURITY.md` and `website/content/security.md` change together if the access rule changes (D3670), regenerated with `go run ./internal/clidoc`.

**F13 — Rotation.** One entry per provider makes rotating a key one write (O8 of keys-through-service withdrawn); `creds set` takes `repos` today (`creds.go:908`), so its repository list stops being needed for a project-wide key.

## Decisions

| # | Question | Recommendation | Alternative and cost | Answer |
| --- | --- | --- | --- | --- |
| **D3670** | With one key per provider, what says which repositories may spend it (F2)? | The project entry names the repositories it serves, as a list on the one entry; a repository not listed is refused as today. Access stays per repository, the key is stored once. | Any repository of the project may use it, limited only by the published policy's allow-list: simplest, but a repository with no entry today (deliberately) would become served. | **Not the recommendation** (2026-12-02): any repository of the project may use the project entry, limited only by the published policy's allow-list. Followed through in F14 and T1. |
| **D3671** | What is the entry's name (F5)? | A marked project family, `provider-key--<provider>`, beside the existing `provider-key--project`. | A bare `openrouter-api-key` as the spec says: shorter, collides with a provider named like a credential. | `provider-key--<provider>` (2026-12-02; the recommendation). |
| **D3672** | Do the per-repository entries survive as an override (F8)? | Yes where a repository's value differs from the project entry: the reader prefers the repository's own, else the project's; `update` deletes only entries it proved equal. | Remove every per-repository entry: loses a repository's own key where it differs, so `update` must refuse or ask, and nothing here may ask. | Per-repository entries kept only where the value differs; the reader prefers the repository's entry and falls back to the project's; `update` deletes only entries it proved equal (2026-12-02; the recommendation). T1 raises what D3670 does to it. |
| **D3673** | Do the Anthropic `--project` entries collapse into `anthropic-api-key` (F8)? | Yes where equal, by the same in-memory comparison as D3672; kept where different. | Leave them (D3008 stands for Anthropic keys): no work, the owner's second point unanswered. | Collapse into `anthropic-api-key` where equal, kept where different (2026-12-02; the recommendation). |
| **D3674** | Is D3008 amended or reversed (F1)? | Amended: one key per provider, per-repository entry only as the override of D3672. | Reversed outright: simpler bundle, but D3672's override has no home. | Amended: one key per provider, the per-repository entry only as D3672's override (2026-12-02; the recommendation). |

**F14 — What D3670 changes (the owner's answer, not the recommendation).** (1) A repository with no entry today becomes served: the provider route (`internal/credsvc/forward.go`, the provider handler) reads the policy's `providers` block, refuses a provider the block does not name and a call when `requestNoAllowListRefusal(shared)` is non-empty, then checks the model against `provider.Models`; today the entry lookup follows, and an absent entry is `provider_not_served`. After D3670 an absent per-repository entry falls back to the project entry. (2) The allow-list is **project-wide**: `providers.<name>.models` has no repository dimension, so after D3670 every repository of the project may spend the provider key on every model the block lists. The only per-repository discrimination left is the repository's admission in the published node (UNVERIFIED U5 whether it reaches the provider route). (3) What the allow-list must guarantee, pinned by tests: a provider call is refused `provider_not_allowed` when the block names no such provider, when no allow-list is published, and when the model is not in `provider.Models`, each with its one audit line and no value; and a project entry is read only after those three pass. (4) `ErrorProviderNotServed` narrows to "neither a repository entry nor a project entry". (5) `SECURITY.md` states the new rule: the provider key is the project's, not the repository's.

**F15 — The allow-list is already fail-closed.** `requestNoAllowListRefusal` refuses a provider call where the project publishes no allow-list, so D3670 serves no repository on a project that published none. This is the guarantee F14(3) asks for and it exists; the plan pins it rather than adds it.

## Open tensions

- **T1 — D3670 against D3672.** D3672 keeps a repository entry only where its value differs, as an override. Before D3670 an entry was also the binding (F2): a repository without one could not spend the key. After it, an override can no longer mean "only this repository may" and a repository cannot be refused a provider by omitting its entry. Two consequences the owner should see: (a) an installation that deliberately gave a provider key to one repository and kept it from the others now serves all of them on the project key, if the project key exists; (b) `update` deleting a proven-equal repository entry changes nothing a run can see, but deleting the **last** repository entry of a provider on a project with no project entry would unserve the repository, so `update` writes the project entry first and deletes only after it reads it back. Not settled by the answers; the plan implements (b) and lists (a) under Open items for the owner's reading. Decision D3675 (open): where an installation wants a provider kept from some repositories, is the published admission the tool (recommended, nothing new), or a per-repository deny list on the entry (a new field, a reader-version gate)?

## Open items

- O1. Which providers an installation holds today beyond OpenRouter and Anthropic (the owner's `creds ls` shows only those two).
- O2. Whether `repo-credential--<repo>--<name>` entries written by `fugaro init` for new repositories (`init_credentials.go:488`) should stop being written at all once D3670 lands.

## UNVERIFIED

- U1. Whether `provider-key--project` (`KindProvider`) can hold more than one provider, or is a single key.
- U2. That `accounts add --type openrouter` and `secrets set` of a provider's secret reach `providerKeyBundleWrite`; the comment at `internal/cli/recipes_skew.go:1086` says so, the call chain was not traced.
- U3. Whether the two OpenRouter-named per-repository entries and the sandbox Anthropic entry hold equal values: values are never read here.
- U5. Whether a repository's admission in the published node (`proxy: true` admission) reaches the provider route and could keep one repository off a provider after D3670.
- U4. Whether the credentials-belong-to-models or model-credentials-routing plans change who may use a provider key (their access record, CM6/CM9); neither plan was read for this.
